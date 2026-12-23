package tools

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/go-images/heif"
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/selfupdate"
	_ "golang.org/x/image/bmp"
	_ "golang.org/x/image/webp"
)

const maxImageAttachmentBytes = 64 << 20

const lowMemoryPNGBytes = 1 << 20

// ImageRequestLimits shares the worker's output limits with the model sender.
func ImageRequestLimits() (bytes, frames, fileBytes int) {
	if lowMemoryPDF.Load() {
		return 6 * lowMemoryPNGBytes, 6, lowMemoryPNGBytes
	}
	return 48 << 20, 20, 16 << 20
}

func checkAttachmentPixels(width, height int, maxPixels int64) error {
	if width < 1 || height < 1 || int64(width) > maxPixels/int64(height) {
		return fmt.Errorf("image dimensions %dx%d exceed the %d-pixel decode limit", width, height, maxPixels)
	}
	return nil
}

// AttachmentPNGs normalizes a file referenced by an older chat or inline
// image. New read and & attachments are already normalized before this point.
func AttachmentPNGs(ctx context.Context, path string, maxFrames int) ([]string, error) {
	result, err := renderImageToPNGs(ctx, path, pdfPageRange{defaultCount: maxFrames, maxCount: maxFrames})
	return result.paths, err
}

func renderImageToPNGs(ctx context.Context, path string, request pdfPageRange) (renderedPDF, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	info, err := os.Stat(path)
	if err != nil {
		return renderedPDF{}, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxImageAttachmentBytes {
		return renderedPDF{}, fmt.Errorf("expected a regular image file of at most %d MiB", maxImageAttachmentBytes>>20)
	}
	lowMem := lowMemoryPDF.Load()
	hash, err := hashFilePrefix(ctx, path, lowMem)
	if err != nil {
		return renderedPDF{}, err
	}
	cacheDir := filepath.Join(config.SysDir(), "image_pages", fmt.Sprintf("v2_%s_%t", hash, lowMem))
	if result, ok, _ := loadCachedPDFPages(ctx, cacheDir, request); ok {
		return result, nil
	}
	if !lowMem {
		return renderImageFrames(ctx, path, cacheDir, request, false)
	}
	exe, err := selfupdate.Executable()
	if err != nil {
		return renderedPDF{}, err
	}
	cmd := exec.CommandContext(ctx, exe, "--render-image", path, cacheDir,
		strconv.Itoa(request.first), strconv.Itoa(request.last), strconv.Itoa(request.defaultCount), strconv.Itoa(request.maxCount))
	output, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		return renderedPDF{}, ctx.Err()
	}
	if err != nil {
		return renderedPDF{}, fmt.Errorf("image worker: %s (%w)", strings.TrimSpace(string(output)), err)
	}
	result, ok, err := loadCachedPDFPages(ctx, cacheDir, request)
	if err == nil && !ok {
		err = fmt.Errorf("image worker did not produce the requested frames")
	}
	return result, err
}

func RunImageRenderWorker(args []string) int {
	if len(args) != 6 {
		fmt.Fprintln(os.Stderr, "usage: --render-image <source> <cache> <first> <last> <default-count> <limit>")
		return 2
	}
	var bounds [4]int
	for i := range bounds {
		n, err := strconv.Atoi(args[i+2])
		if err != nil || n < 0 {
			fmt.Fprintln(os.Stderr, "invalid image frame range")
			return 2
		}
		bounds[i] = n
	}
	request := pdfPageRange{first: bounds[0], last: bounds[1], defaultCount: bounds[2], maxCount: bounds[3]}
	if _, err := renderImageFrames(context.Background(), args[0], args[1], request, true); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}

func renderImageFrames(ctx context.Context, path, cacheDir string, request pdfPageRange, lowMem bool) (renderedPDF, error) {
	file, err := os.Open(path)
	if err != nil {
		return renderedPDF{}, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return renderedPDF{}, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxImageAttachmentBytes {
		return renderedPDF{}, fmt.Errorf("expected a regular image file of at most %d MiB", maxImageAttachmentBytes>>20)
	}
	var magic [12]byte
	if _, err := file.ReadAt(magic[:], 0); err != nil {
		return renderedPDF{}, err
	}
	maxPixels, maxDim, outputPixels := int64(40_000_000), 2400, 4_000_000
	if lowMem {
		maxPixels, maxDim, outputPixels = 16_000_000, 1200, 1_200_000
	}
	total := 1
	var animation gifSequence
	if bytes.HasPrefix(magic[:], []byte("GIF8")) {
		gifPixels := maxPixels
		if lowMem {
			gifPixels = 4_000_000
		}
		animation, err = indexGIF(ctx, file, gifPixels)
		if err != nil {
			return renderedPDF{}, err
		}
		total = len(animation.frames)
	}
	first, last, err := request.bounds(total)
	if err != nil {
		return renderedPDF{}, fmt.Errorf("start frame %d exceeds total frames (%d)", request.first, total)
	}
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		return renderedPDF{}, err
	}
	orientation := uint16(1)
	emit := func(frame int, img image.Image) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		outPath := pdfPagePath(cacheDir, frame)
		if isCachedPDFPage(outPath) {
			return nil
		}
		img = downscaleImageInt(img, maxDim, outputPixels)
		if orientation != 1 {
			img = orientedJPEG{Image: img, orientation: orientation}
		}
		return writeImageAttachmentPNG(outPath, img, lowMem)
	}
	if total > 1 || animation.frames != nil {
		err = animation.render(ctx, file, first, last, lowMem, emit)
	} else {
		src := io.NewSectionReader(file, 0, info.Size())
		var img image.Image
		ext := strings.ToLower(filepath.Ext(path))
		if string(magic[4:8]) == "ftyp" || ext == ".heic" || ext == ".heif" {
			img, err = decodeHEICAttachment(src, maxPixels, lowMem)
		} else {
			if bytes.HasPrefix(magic[:], []byte{0xff, 0xd8, 0xff}) {
				orientation = jpegOrientation(src)
				if _, err := src.Seek(0, io.SeekStart); err != nil {
					return renderedPDF{}, err
				}
			}
			var cfg image.Config
			cfg, _, err = image.DecodeConfig(src)
			if err == nil {
				err = checkAttachmentPixels(cfg.Width, cfg.Height, maxPixels)
			}
			if err == nil {
				_, err = src.Seek(0, io.SeekStart)
			}
			if err == nil {
				img, _, err = image.Decode(src)
			}
		}
		if err == nil {
			err = emit(1, img)
		}
	}
	if err != nil {
		return renderedPDF{}, err
	}
	if err := config.AtomicWriteFile(filepath.Join(cacheDir, "count.txt"), []byte(strconv.Itoa(total)), 0o644); err != nil {
		return renderedPDF{}, err
	}
	result := renderedPDF{first: first, total: total}
	for frame := first; frame <= last; frame++ {
		result.paths = append(result.paths, pdfPagePath(cacheDir, frame))
	}
	return result, nil
}

func decodeHEICAttachment(src io.ReadSeeker, maxPixels int64, lowMem bool) (image.Image, error) {
	maxBytes, maxMemory, maxDecoder := int64(maxImageAttachmentBytes), int64(280<<20), int64(512<<20)
	if lowMem {
		maxBytes, maxMemory, maxDecoder = 16<<20, 80<<20, 128<<20
	}
	options := heif.Options{Limits: heif.Limits{
		MaxBytes: maxBytes, MaxPixels: maxPixels, MaxMemory: maxMemory, MaxDecoderBytes: maxDecoder, MaxTiles: 256,
	}}
	work, err := heif.DecodeWork(src, options)
	if err != nil {
		return nil, fmt.Errorf("read HEIC: %w", err)
	}
	if work > maxPixels*2 {
		return nil, fmt.Errorf("HEIC tiles exceed the image decode budget")
	}
	if _, err := src.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	if lowMem {
		runtime.GC()
		runtime.Gosched()
	}
	result, err := heif.DecodeOptions(src, options)
	if err != nil {
		return nil, fmt.Errorf("decode HEIC: %w", err)
	}
	if result.Nclx != nil && (result.Nclx.Transfer == 16 || result.Nclx.Transfer == 18) {
		return newSDRImage(result.Image, result.Nclx.Transfer), nil
	}
	return result.Image, nil
}

// Tone-map HDR transfer functions once per component value. Per-pixel work
// in the iPhone worker is integer-only, even when downsampling a 10-bit image.
type sdrImage struct {
	image.Image
	curve [1024]uint8
}

func newSDRImage(src image.Image, transfer uint16) *sdrImage {
	out := &sdrImage{Image: src}
	for i := range out.curve {
		v := float64(i) / 1023
		var linear float64
		if transfer == 16 { // PQ.
			p := math.Pow(v, 32.0/2523)
			linear = math.Pow(math.Max(p-3424.0/4096, 0)/(2413.0/128-2392.0/128*p), 16384.0/2610) * (10000.0 / 203)
		} else if v <= 0.5 { // HLG, using an approximately 1,000 nit output.
			linear = math.Pow(v*v/3, 1.2) * (1000.0 / 203)
		} else {
			linear = math.Pow((math.Exp((v-0.55991073)/0.17883277)+0.28466892)/12, 1.2) * (1000.0 / 203)
		}
		linear /= 1 + linear
		if linear <= 0.0031308 {
			v = 12.92 * linear
		} else {
			v = 1.055*math.Pow(linear, 1.0/2.4) - 0.055
		}
		out.curve[i] = uint8(math.Round(v * 255))
	}
	return out
}

func (*sdrImage) ColorModel() color.Model { return color.NRGBAModel }

func (img *sdrImage) At(x, y int) color.Color {
	c := color.NRGBA64Model.Convert(img.Image.At(x, y)).(color.NRGBA64)
	return color.NRGBA{R: img.curve[c.R>>6], G: img.curve[c.G>>6], B: img.curve[c.B>>6], A: uint8(c.A >> 8)}
}

// Bound the PNG bytes supplied by each low-memory frame as well as its pixels.
func writeImageAttachmentPNG(path string, img image.Image, lowMem bool) error {
	level := png.DefaultCompression
	if lowMem {
		level = png.BestSpeed
	}
	encoder := png.Encoder{CompressionLevel: level}
	for {
		file, err := os.CreateTemp(filepath.Dir(path), "image-*.tmp")
		if err != nil {
			return err
		}
		err = encoder.Encode(file, img)
		info, statErr := file.Stat()
		closeErr := file.Close()
		if err == nil {
			err = closeErr
		}
		if err == nil {
			err = statErr
		}
		if err == nil && (!lowMem || info.Size() <= lowMemoryPNGBytes) {
			err = os.Rename(file.Name(), path)
			if err == nil {
				return nil
			}
		}
		_ = os.Remove(file.Name())
		if err != nil {
			return err
		}
		pixels := img.Bounds().Dx() * img.Bounds().Dy()
		img = downscaleImageInt(img, 1200, pixels/2)
		runtime.GC()
		runtime.Gosched()
	}
}
