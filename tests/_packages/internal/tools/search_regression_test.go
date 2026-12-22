package tools

import (
	"github.com/rock-lab/fedlite/internal/config"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestRegressionSearchPages(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	g := config.LoadGlobalSettings()
	g.SearchProvider = "duckduckgo"
	g.MaxSearchResults = 2
	g.SearchPacingDelay = 0
	prev := lastSearchTime
	lastSearchTime = 0
	defer func() { lastSearchTime = prev }()
	if e := config.SaveGlobalSettings(g); e != nil {
		t.Fatal(e)
	}
	prior := http.DefaultClient
	defer func() { http.DefaultClient = prior }()
	count := 0
	http.DefaultClient = &http.Client{Transport: fontTransport(func(r *http.Request) (*http.Response, error) {
		defer r.Body.Close()
		count++
		if count > 2 {
			return &http.Response{StatusCode: 503, Body: io.NopCloser(strings.NewReader(""))}, nil
		}
		title := "First"
		if count == 2 {
			if r.URL.Query().Get("s") != "1" {
				t.Error("pagination cursor missing", r.URL.RawQuery)
			}
			title = "Second"
		}
		html := `<div id="links" class="results"><div class="result"><div class="result__title"><a href="https://example.invalid/entry">` + title + `</a></div><p class="result__snippet">excerpt</p></div></div><div class="nav-link"><form><input name="s" value="1"></form></div>`
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(html))}, nil
	})}
	s := SearchWeb(t.Context(), "example query", nil)
	if count != 2 || !strings.Contains(s, "1. **First**") || !strings.Contains(s, "2. **Second**") || strings.Count(s, "excerpt") != 2 {
		t.Fatal(s, count)
	}
	if _, e := performDDGSearch(t.Context(), "error", 1); e == nil || !strings.Contains(e.Error(), "503") {
		t.Fatal(e)
	}
}
