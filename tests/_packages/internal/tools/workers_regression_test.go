package tools

import (
	"context"
	"image"
	"image/color"
	"image/gif"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Production low-memory mode re-executes the current binary for each document.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "--make-pdf":
			os.Exit(RunMakePDFWorker(os.Args[2:]))
		case "--render-pdf":
			os.Exit(RunPDFRenderWorker(os.Args[2:]))
		case "--render-image":
			os.Exit(RunImageRenderWorker(os.Args[2:]))
		}
	}
	os.Exit(m.Run())
}
func TestRegressionDocumentWorkers(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	dir, e := filepath.EvalSymlinks(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	prev := lowMemoryPDF.Load()
	defer SetLowMemoryPDF(prev)
	SetLowMemoryPDF(true)
	ctx := t.Context()
	var logs []string
	log := func(s string) { logs = append(logs, s) }
	render := func(ctx context.Context, md string) string {
		return RenderMarkdownToPDF(ctx, dir, md, "", "report.pdf", "", nil, log)
	}
	if s := render(ctx, ""); !strings.HasPrefix(s, "Error") {
		t.Fatal(s)
	}
	child, cancel := context.WithCancel(ctx)
	cancel()
	if s := render(child, "never"); !strings.Contains(s, "aborted") {
		t.Fatal(s)
	}
	if s := render(ctx, "# First\n<!-- pagebreak -->\nSecond\n\\newpage\nThird"); !strings.Contains(s, "3 page(s)") {
		t.Fatal(s)
	}
	read := func(name string, start, end int) string { return ReadPath(ctx, dir, name, 0, 0, start, end, log) }
	s := read("report.pdf", 2, 2)
	if !strings.Contains(s, "pages 2-2 of 3") || !strings.Contains(s, "start_page=3") || !strings.Contains(strings.Join(logs, " "), "page 2/3") {
		t.Fatal(s, logs)
	}
	_, part, _ := strings.Cut(s, "[Attached Image: ")
	path, _, _ := strings.Cut(part, "]")
	file, e := os.Open(path)
	if e != nil {
		t.Fatal(e)
	}
	dims, e := png.DecodeConfig(file)
	file.Close()
	if e != nil || dims.Width < 100 || dims.Height < 100 {
		t.Fatal(dims, e)
	}
	if s := read("report.pdf", 6, 7); !strings.Contains(s, "Error") {
		t.Fatal(s)
	}
	pal := color.Palette{color.Black, color.White}
	g := &gif.GIF{}
	for range 3 {
		g.Image = append(g.Image, image.NewPaletted(image.Rect(0, 0, 4, 4), pal))
		g.Delay = append(g.Delay, 5)
	}
	file, e = os.Create(filepath.Join(dir, "frames.gif"))
	if e != nil {
		t.Fatal(e)
	}
	e = gif.EncodeAll(file, g)
	file.Close()
	if e != nil {
		t.Fatal(e)
	}
	if s := read("frames.gif", 1, 2); strings.Count(s, "[Attached Image:") != 2 || !strings.Contains(s, "start_page=3") {
		t.Fatal(s)
	}
}
