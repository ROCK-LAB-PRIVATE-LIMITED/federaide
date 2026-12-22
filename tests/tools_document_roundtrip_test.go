package tests

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rock-lab/fedlite/internal/tools"
)

func TestMarkdownPDFPageSelectionAndCache(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	write := func(name string, data []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("layout.css", []byte("@page { size: A4; margin: 36pt; } h1 { color: #125490; font-size: 22pt; } body { font-family: Helvetica; }"))
	swatch := image.NewRGBA(image.Rect(0, 0, 80, 80))
	for i := range swatch.Pix {
		if i%4 == 0 || i%4 == 3 {
			swatch.Pix[i] = 255
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, swatch); err != nil {
		t.Fatal(err)
	}
	write("red.png", buf.Bytes())
	write("report.md", []byte("# Report\n\n**Strong** and *italic* with `code`.\n\n- item one\n- item two\n\n| Key | Value |\n|---|---|\n| cost | 20 |\n\n> quoted text\n\n```go\nvar total = 20\n```\n\n<!-- pagebreak -->\n\n![red](red.png)\n"))
	result := tools.RenderMarkdownToPDF(t.Context(), dir, "", "report.md", "report.pdf", "layout.css", nil, nil)
	preview := tools.ReadPath(t.Context(), dir, "report.pdf", 0, 0, 1, 2, nil)
	var pages []string
	for _, line := range strings.Split(preview, "\n") {
		if path, ok := strings.CutPrefix(line, "[Attached Image: "); ok {
			pages = append(pages, strings.TrimSuffix(path, "]"))
		}
	}
	if len(pages) != 2 || !strings.Contains(preview, "pages 1-2 of 2") {
		t.Fatalf("generation %s, preview %s", result, preview)
	}
	for i, path := range pages {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		img, err := png.Decode(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		var red, ink int
		for y := 0; y < img.Bounds().Dy(); y++ {
			for x := 0; x < img.Bounds().Dx(); x++ {
				pixel := color.NRGBAModel.Convert(img.At(x, y)).(color.NRGBA)
				if pixel.A > 128 && pixel.G < 150 {
					ink++
					if pixel.R > 200 && pixel.B < 80 {
						red++
					}
				}
			}
		}
		if ink < 100 || i == 0 && red != 0 || i == 1 && red < 100 {
			t.Errorf("wrong page %d: ink=%d red=%d", i+1, ink, red)
		}
	}
	hit := tools.ReadPath(t.Context(), dir, "report.pdf", 0, 0, 2, 2, func(msg string) {
		if strings.Contains(msg, "Rendering PDF") {
			t.Error("re-rendered cached page")
		}
	})
	if !strings.Contains(hit, pages[1]) || strings.Contains(hit, pages[0]) {
		t.Fatalf("range %s", hit)
	}
	if msg := tools.ReadPath(t.Context(), dir, "report.pdf", 0, 0, 3, 3, nil); !strings.HasPrefix(msg, "Error") {
		t.Error("accepted missing page")
	}
}

func TestCancelledPDFLeavesExistingDocumentIntact(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	path := filepath.Join(dir, "report.pdf")
	if err := os.WriteFile(path, []byte("prior"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	msg := tools.RenderMarkdownToPDF(ctx, dir, strings.Repeat("work\n", 50), "", "report.pdf", "", nil, nil)
	if b, err := os.ReadFile(path); err != nil || string(b) != "prior" || !strings.Contains(msg, "cancel") {
		t.Fatalf("cancelled export: %s, %v", msg, err)
	}
}
