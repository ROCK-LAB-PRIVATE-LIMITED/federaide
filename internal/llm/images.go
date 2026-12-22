package llm

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/rock-lab/fedlite/internal/tools"
)

const pngDataPrefix = "data:image/png;base64,"

var pngSignature = []byte("\x89PNG\r\n\x1a\n")

// imageParts bounds the image data held in memory for a single request.
type imageParts struct {
	ctx              context.Context
	remaining        int
	frameLimit       int
	passthroughLimit int
}

func newImageParts(ctx context.Context) *imageParts {
	budget, frameLimit, fileLimit := tools.ImageRequestLimits()
	return &imageParts{ctx: ctx, remaining: budget, frameLimit: frameLimit, passthroughLimit: fileLimit}
}

func (p *imageParts) fromPath(path, workspaceDir string) ([]ContentPart, error) {
	if !filepath.IsAbs(path) && workspaceDir != "" {
		path = filepath.Join(workspaceDir, path)
	}
	if p.remaining < len(pngSignature) {
		return nil, fmt.Errorf("request image limit reached")
	}
	if err := p.ctx.Err(); err != nil {
		return nil, err
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if info.Mode().IsRegular() && info.Size() <= int64(min(p.passthroughLimit, p.remaining)) {
		if part, ok := p.readPNG(path); ok {
			return []ContentPart{part}, nil
		}
	}
	paths, err := tools.AttachmentPNGs(p.ctx, path, p.frameLimit)
	if err != nil {
		return nil, err
	}
	var parts []ContentPart
	for _, pngPath := range paths {
		part, ok := p.readPNG(pngPath)
		if !ok {
			return parts, fmt.Errorf("some image frames could not be included within the request image limit")
		}
		parts = append(parts, part)
	}
	return parts, nil
}

func (p *imageParts) readPNG(path string) (ContentPart, bool) {
	f, err := os.Open(path)
	if err != nil {
		return ContentPart{}, false
	}
	defer f.Close()
	var header [8]byte
	if _, err := io.ReadFull(f, header[:]); err != nil || !bytes.Equal(header[:], pngSignature) {
		return ContentPart{}, false
	}
	data, err := io.ReadAll(io.LimitReader(io.MultiReader(bytes.NewReader(header[:]), f), int64(p.remaining)+1))
	if err != nil || len(data) > p.remaining {
		return ContentPart{}, false
	}
	p.remaining -= len(data)
	return pngPart(base64.StdEncoding.EncodeToString(data)), true
}

func pngPart(encoded string) ContentPart {
	return ContentPart{Type: "image_url", ImageURL: &ImageURL{URL: pngDataPrefix + encoded}}
}

func (p *imageParts) fromInline(data string) ([]ContentPart, error) {
	if err := p.ctx.Err(); err != nil {
		return nil, err
	}
	if p.remaining < len(pngSignature) {
		return nil, fmt.Errorf("request image limit reached")
	}
	_, encoded, ok := strings.Cut(data, ";base64,")
	if !ok {
		return nil, fmt.Errorf("expected base64 image data")
	}
	encoded = strings.NewReplacer("\n", "", "\r", "", " ", "", "\t", "").Replace(strings.TrimSpace(encoded))
	decodedLen := base64.StdEncoding.DecodedLen(len(encoded))
	if len(encoded) >= 12 && decodedLen <= min(p.remaining, p.passthroughLimit) {
		var header [9]byte
		if n, err := base64.StdEncoding.Decode(header[:], []byte(encoded[:12])); err == nil &&
			n >= len(pngSignature) && bytes.Equal(header[:8], pngSignature) {
			p.remaining -= decodedLen
			return []ContentPart{pngPart(encoded)}, nil
		}
	}

	return p.convertInline(encoded)
}

func (p *imageParts) convertInline(encoded string) ([]ContentPart, error) {
	const maxBytes = 64 << 20
	if base64.StdEncoding.DecodedLen(len(encoded)) > maxBytes {
		return nil, fmt.Errorf("inline image exceeds the decode limit")
	}
	file, err := os.CreateTemp("", "fedlite-image-*")
	if err != nil {
		return nil, err
	}
	defer os.Remove(file.Name())
	_, err = io.Copy(file, base64.NewDecoder(base64.StdEncoding, strings.NewReader(encoded)))
	closeErr := file.Close()
	if err != nil {
		return nil, err
	}
	if closeErr != nil {
		return nil, closeErr
	}
	return p.fromPath(file.Name(), "")
}
