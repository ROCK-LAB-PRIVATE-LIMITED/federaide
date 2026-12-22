package tools

import (
	"context"
	"github.com/rock-lab/fedlite/internal/config"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRegressionWebContent(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	g := config.LoadGlobalSettings()
	g.SearchProvider = "searxng"
	g.SearXNGURL = "https://fixture.invalid"
	g.SearchPacingDelay = 0
	g.MaxSearchResults = 2
	if err := config.SaveGlobalSettings(g); err != nil {
		t.Fatal(err)
	}
	previous := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = previous })
	http.DefaultTransport = fontTransport(func(r *http.Request) (*http.Response, error) {
		status := 200
		h := make(http.Header)
		body := ""
		switch r.URL.Path {
		case "/search":
			if r.URL.Query().Get("q") != "tea & milk" {
				t.Fatal(r.URL)
			}
			body = `{"results":[{"title":"First","url":"https://one.invalid","content":"green"},{"link":"https://two.invalid","snippet":"oolong"},{"title":"excluded"}]}`
		case "/page":
			body = `<html><head><title>discard</title></head><body><header>discard</header><article><h2>Tea</h2><nav>discard</nav><section><p><strong>black</strong><br><em>green</em> <a href="/brew">brew</a></p><hr><blockquote>steep</blockquote><ul><li>oolong</li></ul><pre><code>boil()</code></pre><code>inline</code><table><tr><th>unit</th><td>gram</td></tr></table></section></article><script>discard</script></body></html>`
		case "/challenge":
			h.Set("cf-mitigated", "challenge")
			body = "discard"
		case "/missing":
			status = 404
		case "/text":
			body = "  plain text  "
		default:
			t.Fatal("unexpected request", r.URL)
		}
		return &http.Response{StatusCode: status, Header: h, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	ctx := t.Context()
	log := []string{}
	record := func(s string) { log = append(log, s) }
	results := SearchWeb(ctx, "tea & milk", record)
	if SearchFailed(results) || !strings.Contains(results, "green") || !strings.Contains(results, "oolong") || strings.Contains(results, "excluded") || len(log) == 0 {
		t.Fatal(results)
	}
	for path, words := range map[string]string{"page": "Tea black green brew steep oolong boil inline unit gram", "text": "plain text", "missing": "404", "challenge": "challenge"} {
		out := FetchURL(ctx, "https://fixture.invalid/"+path, record)
		for _, w := range strings.Fields(words) {
			if !strings.Contains(out, w) || strings.Contains(out, "discard") {
				t.Fatal(path, out)
			}
		}
	}
	cancelled, stop := context.WithCancel(ctx)
	stop()
	if !SearchFailed(SearchWeb(cancelled, "tea", nil)) {
		t.Fatal("cancel ignored")
	}
}
func TestRegressionAttachmentPDF(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	ctx := t.Context()
	docs := filepath.Join(dir, "docs")
	if err := os.Mkdir(docs, 0700); err != nil {
		t.Fatal(err)
	}
	write := func(name, text string) {
		if err := os.WriteFile(filepath.Join(docs, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("a.txt", "first line\nsecond line")
	write("b.txt", "other note")
	write("empty.txt", "")
	for _, q := range []string{"check &docs/a.txt and &docs/b.txt now", "check &docs now"} {
		full, _ := ExpandPromptWithDisplay(ctx, dir, q, nil)
		if !strings.Contains(full, "first line") || !strings.Contains(full, "other note") || !strings.HasSuffix(full, " now") {
			t.Fatal(full)
		}
	}
	img := image.NewNRGBA(image.Rect(0, 0, 120, 60))
	img.SetNRGBA(0, 0, color.NRGBA{R: 255, A: 200})
	f, err := os.Create(filepath.Join(docs, "figure.png"))
	if err != nil {
		t.Fatal(err)
	}
	if err = png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	smaller := downscaleImageInt(img, 30, 450)
	if smaller.Bounds().Dx() != 30 || smaller.Bounds().Dy() != 15 {
		t.Fatal(smaller.Bounds())
	}
	write("style.css", "body {text-align:right;color:rgb(10,20,30)} blockquote {border-left: 3px solid #123456} h1 {text-align:center} td {padding:3pt} code {background-color:#eee}")
	md := "# Heading\n\n> quoted line\n> second quote\n\n- [ ] first\n- [x] second\n1. **bold** *italic* ~~strike~~ [link](https://example.invalid)\n\n---\n\n![plot](figure.png)\n\n![again](figure.png)\n\n<!-- pagebreak -->\n\n$$\nx^2 + y^2\n$$\n\n```go\nfunc hello() {}\n```\n\n| Left | Center | Right |\n|:----|:----:|----:|\n" + strings.Repeat("| hello | middle | 33 |\n", 100)
	write("report.md", md)
	for _, low := range []bool{true, false} {
		_, err = renderMarkdownToPDFCore(ctx, dir, "", "docs/report.md", "result.pdf", "docs/style.css", nil, low, nil)
		if err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(filepath.Join(dir, "result.pdf"))
		s := string(b)
		if err != nil || strings.Count(s, "/Type /Page ") < 2 || strings.Count(s, "/Subtype /Image") != 2 || !strings.Contains(s, "/SMask") || !strings.HasSuffix(strings.TrimSpace(s), "%%EOF") {
			t.Fatalf("pages %d image objects %d error %v", strings.Count(s, "/Type /Page "), strings.Count(s, "/Subtype /Image"), err)
		}
	}
}
