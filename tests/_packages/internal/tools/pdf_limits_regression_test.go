package tools

import (
	"bytes"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRegressionPDFAssetErrors(t *testing.T) {
	dir, e := filepath.EvalSymlinks(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	put := func(name, s string) {
		t.Helper()
		if e := os.WriteFile(filepath.Join(dir, name), []byte(s), 0600); e != nil {
			t.Fatal(e)
		}
	}
	put("pdfstyle.css", "img { max-width: 90pt; max-height: 55pt; }")
	put("bad.png", "not a png")
	for name, im := range map[string]image.Image{"wide.png": image.NewGray(image.Rect(0, 0, 1200, 20)), "tall.png": image.NewGray(image.Rect(0, 0, 30, 1200))} {
		var b bytes.Buffer
		if e := png.Encode(&b, im); e != nil {
			t.Fatal(e)
		}
		put(name, b.String())
	}
	put("draft.md", "![logo](../outside.png)\n![broken](bad.png)\n<img src=\"wide.png\">\n![diagram](tall.png)\n\\[x+y\\]\n$$a+b$$\n\\[a\n+b\\]\n```go\nunclosed")
	render := func(md, path, out, css string) (string, error) {
		return renderMarkdownToPDFCore(t.Context(), dir, md, path, out, css, nil, false, func(s string) { t.Log(s) })
	}
	s, e := render("", "draft.md", "", "")
	if e != nil || !strings.Contains(s, "2 image(s), style: pdfstyle.css") || !strings.Contains(s, "outside.png") || !strings.Contains(s, "bad.png") {
		t.Fatal(s, e)
	}
	if s, e = render("$$x+y", "", "", ""); e != nil || !strings.Contains(s, "output.pdf") {
		t.Fatal(s, e)
	}
	if s, e = render("ok", "", "reports/final", ""); e != nil || !strings.Contains(s, "reports/final.pdf") {
		t.Fatal(s, e)
	}
	for _, f := range []string{"draft.pdf", "output.pdf", "reports/final.pdf"} {
		b, e := os.ReadFile(filepath.Join(dir, f))
		if e != nil || !bytes.HasPrefix(b, []byte("%PDF")) || !bytes.HasSuffix(bytes.TrimSpace(b), []byte("%%EOF")) {
			t.Fatal(f, e)
		}
	}
	if e = os.Mkdir(filepath.Join(dir, "busy.pdf"), 0700); e != nil {
		t.Fatal(e)
	}
	for _, tc := range [][4]string{{"", "", "", ""}, {"", "../file.md", "", ""}, {"", "missing.md", "", ""}, {"test", "", "../test", ""}, {"test", "", "", "../style.css"}, {"test", "", "", "absent.css"}, {"test", "", "busy.pdf", ""}, {"test", "", "bad.png/name", ""}} {
		if _, e := render(tc[0], tc[1], tc[2], tc[3]); e == nil {
			t.Error("invalid job accepted", tc)
		}
	}
	if _, e := os.Stat(filepath.Join(dir, "busy.pdf.tmp")); !os.IsNotExist(e) {
		t.Fatal("stale temporary PDF", e)
	}
}
