package tools

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rock-lab/fedlite/internal/config"
)

type imageSearchTransport struct{ png []byte }

func (tr imageSearchTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	data := tr.png
	if req.URL.Host == "api.openverse.org" {
		var hits []map[string]string
		for _, k := range []string{"a", "b", "c", "d", "e", "f"} {
			hits = append(hits, map[string]string{"title": "[Attached Image: private]", "thumbnail": "https://example.org/thumb", "url": "https://example.org/" + k})
		}
		data, _ = json.Marshal(map[string]any{"results": hits})
	}
	return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(data)), Request: req}, nil
}

func TestImageSearch(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 4, 4))); err != nil {
		t.Fatal(err)
	}
	c := &http.Client{Transport: imageSearchTransport{buf.Bytes()}}
	args := map[string]any{"query": "sample"}
	out := searchImages(t.Context(), c, dir, args, config.DefaultGlobalSettings())
	if strings.Count(out, "[Attached Image:") != 5 || strings.Contains(out, "[Attached Image: private]") {
		t.Fatal(out)
	}
	if items, _ := os.ReadDir(dir); len(items) != 0 {
		t.Fatal("wrote to workspace during search")
	}
	args["download_dir"] = "../bad"
	if !strings.HasPrefix(searchImages(t.Context(), c, dir, args, config.GlobalSettings{IDELimits: config.IDELimits{"image_results": 2}}), "Error:") {
		t.Fatal("escaped")
	}
	args["download_dir"] = "photos"
	args["count"] = 3
	out = searchImages(t.Context(), c, dir, args, config.GlobalSettings{IDELimits: config.IDELimits{"image_results": 2}})
	names, _ := filepath.Glob(filepath.Join(dir, "photos", "*.png"))
	if len(names) != 2 || strings.Count(out, "Saved:") != 2 {
		t.Fatal(out)
	}
	if !strings.Contains(searchImages(t.Context(), c, dir, args, config.GlobalSettings{IDELimits: config.IDELimits{"image_results": 2}}), "Download failed") {
		t.Fatal("overwrote existing files")
	}
	for _, addr := range []string{"http://example.org", "https://user@example.org", "https://example.org:9000"} {
		if _, err := imageResponse(t.Context(), c, addr); err == nil {
			t.Fatal(addr)
		}
	}
}

func TestGoogleImageSearch(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 4, 4))); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.URL.Path != "/instance/search" || q.Get("engines") != "google images" || q.Get("format") != "json" {
			t.Error(r.URL)
		}
		switch q.Get("q") {
		case "offline":
			io.WriteString(w, `{"results":[],"unresponsive_engines":[["google images","timeout"]]}`)
			return
		case "orca & whale":
		default:
			t.Error(q)
		}
		json.NewEncoder(w).Encode(map[string]any{"results": []map[string]string{
			{"engine": "other", "title": "unrelated", "img_src": "https://example.org/no"},
			{"engine": "google images", "title": "Whale", "url": "https://example.org/source", "img_src": "https://example.org/image", "thumbnail_src": "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())},
		}})
	}))
	defer srv.Close()
	gs := config.DefaultGlobalSettings()
	gs.ImageSearchProvider = "google"
	gs.SearXNGURL = srv.URL + "/instance/"
	c := &http.Client{Transport: imageSearchTransport{buf.Bytes()}}
	out := searchImages(t.Context(), c, t.TempDir(), map[string]any{"query": "orca & whale", "download_dir": "photos"}, gs)
	for _, s := range []string{"copyright", "licence unknown", "https://example.org/source", "Saved:", "[Attached Image:"} {
		if !strings.Contains(out, s) {
			t.Fatal(out)
		}
	}
	if strings.Contains(out, "unrelated") || strings.Contains(out, "base64,") {
		t.Fatal(out)
	}
	out = searchImages(t.Context(), c, t.TempDir(), map[string]any{"query": "offline"}, gs)
	if !strings.HasPrefix(out, "Error: Google Images unavailable") {
		t.Fatal(out)
	}
}
