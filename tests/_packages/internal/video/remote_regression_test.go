//go:build !386

package video

import (
	"bytes"
	"errors"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
)

type regMedia func(*http.Request) (*http.Response, error)

func (f regMedia) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestRegressionRemoteLimits(t *testing.T) {
	calls := 0
	status := 200
	var size int64 = -1
	var raw bytes.Buffer
	raw.WriteString("12345")
	client := &http.Client{Transport: regMedia(func(r *http.Request) (*http.Response, error) {
		calls++
		if status == 0 {
			return nil, errors.New("failed " + r.URL.String())
		}
		return &http.Response{StatusCode: status, ContentLength: size, Body: io.NopCloser(bytes.NewReader(raw.Bytes()))}, nil
	})}
	ctx := t.Context()
	if _, err := publicMediaClient().Transport.(*http.Transport).DialContext(ctx, "tcp", "127.0.0.1:80"); err == nil || !strings.Contains(err.Error(), "no public address") {
		t.Fatalf("expected loopback refusal, got %v", err)
	}
	url := "https://example.invalid/movie.mp4?token=private-example"
	for _, u := range []string{"file:///tmp/video", "https://example.googlevideo.com/file", "http://127.0.0.1:9000/file"} {
		if _, err := fetchBytes(ctx, client, u, 6); err == nil || calls > 0 {
			t.Fatal("invalid URL requested", u)
		}
	}
	for _, n := range []int64{-1, 5} {
		size = n
		if _, err := fetchBytes(ctx, client, url, 4); err == nil {
			t.Fatal("oversized media accepted")
		}
	}
	if b, err := fetchBytes(ctx, client, url, 5); err != nil || string(b) != "12345" {
		t.Fatal(string(b), err)
	}
	for _, code := range []int{403, 404, 0} {
		status = code
		if _, err := fetchBytes(ctx, client, url, 5); err == nil || strings.Contains(err.Error(), "private-example") {
			t.Fatal("signed URL exposed or bad status accepted")
		}
	}
	status = 200
	dir := t.TempDir()
	if youtubeThumbnail(ctx, client, "fixture", dir) != "" {
		t.Fatal("invalid JPEG accepted")
	}
	for _, width := range []int{1100, 18} {
		raw.Reset()
		if err := jpeg.Encode(&raw, image.NewRGBA(image.Rect(0, 0, width, 12)), nil); err != nil {
			t.Fatal(err)
		}
		path := youtubeThumbnail(ctx, client, "fixture", dir)
		if width > 1024 {
			if path != "" {
				t.Fatal("large thumbnail accepted")
			}
			continue
		}
		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		img, err := png.Decode(f)
		f.Close()
		if err != nil || img.Bounds().Dx() != width {
			t.Fatal("bad conversion", err)
		}
	}
}
