/*
 * FEDERaiDE-Lite is a TUI agent harness that runs (almost) everywhere.
 * Copyright (C) 2026-2027  ROCK LAB PRIVATE LIMITED
 *
 * This program is free software: you can redistribute it and/or modify
 * it under the terms of the GNU Affero General Public License as published
 * by the Free Software Foundation, either version 3 of the License, or
 * (at your option) any later version.
 *
 * This program is distributed in the hope that it will be useful,
 * but WITHOUT ANY WARRANTY; without even the implied warranty of
 * MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
 * GNU Affero General Public License for more details.
 *
 * You should have received a copy of the GNU Affero General Public License
 * along with this program.  If not, see <https://www.gnu.org/licenses/>.
 */

package tools

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"image/png"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/go-pdfkit/reader"
	"github.com/go-pdfkit/render"
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/selfupdate"
)

var lowMemoryPDF atomic.Bool

func SetLowMemoryPDF(v bool) {
	lowMemoryPDF.Store(v)
}

type pdfPageRange struct {
	first, last, defaultCount, maxCount int
}

func (r pdfPageRange) bounds(total int) (first, last int, err error) {
	if total <= 0 {
		return 0, 0, fmt.Errorf("PDF contains no pages")
	}
	first = max(1, r.first)
	if first > total {
		return 0, 0, fmt.Errorf("start_page %d exceeds total pages (%d)", first, total)
	}
	last = r.last
	if last <= 0 {
		last = total
		if r.defaultCount > 0 {
			last = first + min(r.defaultCount-1, total-first)
		}
	}
	last = min(total, max(first, last))
	if r.maxCount > 0 {
		last = first + min(r.maxCount-1, last-first)
	}
	return first, last, nil
}

type renderedPDF struct {
	paths []string
	first int
	total int
}

func renderSinglePDFPage(doc *reader.Document, pageNum int, outPath, tempDir string, options render.Options, fonts *pdfFontCatalog) (retErr error) {
	defer func() {
		if r := recover(); r != nil {
			retErr = fmt.Errorf("panic rendering page %d: %v", pageNum, r)
		}
	}()
	fonts.unresolved = false
	if err := preparePDFPageFonts(doc, pageNum, fonts); err != nil {
		return err
	}
	img, err := render.Page(doc, pageNum, options)
	if err != nil {
		return fmt.Errorf("render page %d: %w", pageNum, err)
	}
	f, err := os.CreateTemp(tempDir, "page-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()

	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := enc.Encode(f, img.ToNRGBA()); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(f.Name(), outPath); err != nil && !isCachedPDFPage(outPath) {
		return err
	}
	retryPath := outPath + ".font-retry"
	if fonts.unresolved {
		// Keep the first render usable during an outage, then retry missing
		// fonts instead of caching the incomplete page indefinitely.
		_ = config.AtomicWriteFile(retryPath, nil, 0o600)
	} else {
		_ = os.Remove(retryPath)
	}
	return nil
}

func RunPDFRenderWorker(args []string) int {
	if len(args) != 4 && len(args) != 9 {
		fmt.Fprintln(os.Stderr, "usage: --render-pdf <pdf> <outDir> <dpi> <maxPixels> [<first> <last> <defaultCount> <maxCount> <tempDir>]")
		return 2
	}
	dpi, err := strconv.ParseFloat(args[2], 64)
	if err != nil || dpi <= 0 {
		dpi = 72
	}
	maxPixels, err := strconv.Atoi(args[3])
	if err != nil || maxPixels <= 0 {
		maxPixels = 1_200_000
	}
	request := pdfPageRange{}
	tempDir := args[1]
	if len(args) == 9 {
		for i, target := range []*int{&request.first, &request.last, &request.defaultCount, &request.maxCount} {
			*target, err = strconv.Atoi(args[i+4])
			if err != nil {
				fmt.Fprintln(os.Stderr, err)
				return 2
			}
		}
		tempDir = args[8]
	}
	options := render.Options{DPI: dpi, MaxPixels: maxPixels}
	_, err = renderPDFPages(context.Background(), args[0], args[1], tempDir, options, request, true, func(page, total int) {
		fmt.Printf("PAGE %d %d\n", page, total)
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}

func hashFilePrefix(ctx context.Context, path string, lowMem bool) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	buf := make([]byte, 32*1024)
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		n, err := f.Read(buf)
		_, _ = h.Write(buf[:n])
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", err
		}
		if lowMem {
			runtime.Gosched()
		}
	}
	return hex.EncodeToString(h.Sum(nil)[:8]), nil
}

func pdfPagePath(outDir string, page int) string {
	return filepath.Join(outDir, fmt.Sprintf("page-%04d.png", page))
}

func isCachedPDFPage(path string) bool {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return false
	}
	retry, err := os.Stat(path + ".font-retry")
	return err != nil || time.Since(retry.ModTime()) < 2*time.Minute
}

func loadCachedPDFPages(ctx context.Context, outDir string, request pdfPageRange) (renderedPDF, bool, error) {
	raw, err := os.ReadFile(filepath.Join(outDir, "count.txt"))
	if err != nil {
		return renderedPDF{}, false, nil
	}
	total, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || total <= 0 {
		return renderedPDF{}, false, nil
	}
	first, last, err := request.bounds(total)
	if err != nil {
		return renderedPDF{}, false, err
	}
	result := renderedPDF{first: first, total: total}
	for page := first; page <= last; page++ {
		if err := ctx.Err(); err != nil {
			return renderedPDF{}, false, err
		}
		p := pdfPagePath(outDir, page)
		if !isCachedPDFPage(p) {
			return renderedPDF{}, false, nil
		}
		result.paths = append(result.paths, p)
	}
	return result, true, nil
}

func runPDFSubprocess(ctx context.Context, pdfPath, outDir string, dpi float64, maxPixels int, request pdfPageRange, onPage func(page, total int)) error {
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return err
	}
	tempDir, err := os.MkdirTemp(outDir, "render-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tempDir)

	exePath, err := selfupdate.Executable()
	if err != nil {
		exePath = os.Args[0]
	}
	cmd := exec.CommandContext(ctx, exePath, "--render-pdf", pdfPath, outDir, strconv.FormatFloat(dpi, 'f', -1, 64),
		strconv.Itoa(maxPixels), strconv.Itoa(request.first), strconv.Itoa(request.last), strconv.Itoa(request.defaultCount),
		strconv.Itoa(request.maxCount), tempDir)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	var stderrBuf bytes.Buffer
	cmd.Stderr = &stderrBuf
	if err := cmd.Start(); err != nil {
		return err
	}
	scanner := bufio.NewScanner(stdout)
	for scanner.Scan() {
		if onPage != nil {
			var page, total int
			if _, err := fmt.Sscanf(scanner.Text(), "PAGE %d %d", &page, &total); err == nil {
				onPage(page, total)
			}
		}
	}
	if scanner.Err() != nil {
		_ = cmd.Process.Kill()
	}
	waitErr := cmd.Wait()
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	if waitErr != nil {
		if msg := strings.TrimSpace(stderrBuf.String()); msg != "" {
			return fmt.Errorf("%s (%w)", msg, waitErr)
		}
		return waitErr
	}
	return nil
}

func renderPDFToPNGs(ctx context.Context, pdfPath string, dpi float64, request pdfPageRange, onPage func(page, total int)) (renderedPDF, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	lowMem := lowMemoryPDF.Load()
	maxPixels := 40_000_000
	if lowMem {
		if dpi <= 0 || dpi > 110 {
			dpi = 110
		}
		maxPixels = 1_500_000
	} else if dpi <= 0 {
		dpi = 200
	}

	hashPrefix, err := hashFilePrefix(ctx, pdfPath, lowMem)
	if err != nil {
		return renderedPDF{}, fmt.Errorf("read PDF: %w", err)
	}
	// Earlier cached pages may predate on-demand font substitution.
	cacheKey := fmt.Sprintf("v5_%s_%gdpi_%dpx", hashPrefix, dpi, maxPixels)
	if info, err := os.Stat(filepath.Join(filepath.Dir(pdfPath), "fonts")); err == nil && info.IsDir() {
		cacheKey += fmt.Sprintf("_fonts%x", info.ModTime().UnixNano())
	}
	outDir := filepath.Join(config.SysDir(), "pdf_pages", cacheKey)
	if result, ok, err := loadCachedPDFPages(ctx, outDir, request); ok || err != nil {
		return result, err
	}
	if !lowMem {
		return renderPDFPages(ctx, pdfPath, outDir, outDir, render.Options{DPI: dpi, MaxPixels: maxPixels}, request, false, onPage)
	}
	if err := runPDFSubprocess(ctx, pdfPath, outDir, dpi, maxPixels, request, onPage); err != nil {
		return renderedPDF{}, err
	}
	result, ok, err := loadCachedPDFPages(ctx, outDir, request)
	if err == nil && !ok {
		err = fmt.Errorf("PDF renderer did not produce the requested pages")
	}
	return result, err
}

func renderPDFPages(ctx context.Context, pdfPath, outDir, tempDir string, options render.Options, request pdfPageRange, worker bool, onPage func(page, total int)) (renderedPDF, error) {
	data, err := os.ReadFile(pdfPath)
	if err != nil {
		return renderedPDF{}, fmt.Errorf("read PDF: %w", err)
	}
	doc, err := reader.Open(data)
	if err != nil {
		return renderedPDF{}, fmt.Errorf("open PDF: %w", err)
	}
	total := doc.PageCount()
	first, last, err := request.bounds(total)
	if err != nil {
		return renderedPDF{}, err
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return renderedPDF{}, err
	}
	result := renderedPDF{first: first, total: total}
	fonts := &pdfFontCatalog{workspace: filepath.Dir(pdfPath), lowMem: worker, noto: notoFallback{ctx: ctx}}
	for page := first; page <= last; page++ {
		if err := ctx.Err(); err != nil {
			return renderedPDF{}, err
		}
		outPath := pdfPagePath(outDir, page)
		if !isCachedPDFPage(outPath) {
			if onPage != nil {
				onPage(page, total)
			}
			if err := renderSinglePDFPage(doc, page, outPath, tempDir, options, fonts); err != nil {
				return renderedPDF{}, err
			}
			if worker {
				runtime.GC()
				runtime.Gosched()
			}
		}
		result.paths = append(result.paths, outPath)
	}
	if err := ctx.Err(); err != nil {
		return renderedPDF{}, err
	}
	if err := config.AtomicWriteFile(filepath.Join(outDir, "count.txt"), []byte(strconv.Itoa(total)), 0o644); err != nil {
		return renderedPDF{}, err
	}
	return result, nil
}
