package tools

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestReadRejectsBinaryEvenWhenRequestingALaterRange(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "input.bin")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(64 << 20); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	for _, start := range []int{0, 20} {
		result := ReadPath(t.Context(), dir, "input.bin", start, start, 0, 0, nil)
		if !strings.Contains(result, "binary or non-UTF-8") || len(result) > 300 {
			t.Fatalf("binary read with start=%d returned %q", start, result)
		}
	}
}

func TestTextPreviewKeepsActualHeadAndTail(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	dir := t.TempDir()
	path := filepath.Join(dir, "report.txt")
	var report strings.Builder
	for i := 1; i <= 70; i++ {
		fmt.Fprintf(&report, "line-%02d\n", i)
	}
	if err := os.WriteFile(path, []byte(report.String()), 0600); err != nil {
		t.Fatal(err)
	}
	result, err := defaultTextPreview(t.Context(), dir, filepath.Base(path), "report.txt", 512*1024, 1500, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, included := range []string{"line-01", "line-20", "line-51", "line-70", "30 lines omitted"} {
		if !strings.Contains(result, included) {
			t.Fatalf("missing %q from %q", included, result)
		}
	}
	for _, omitted := range []string{"line-21", "line-50"} {
		if strings.Contains(result, omitted) {
			t.Fatalf("unexpected %q in %q", omitted, result)
		}
	}
	explicit := ReadPath(t.Context(), dir, "report.txt", 25, 27, 0, 0, nil)
	if !strings.Contains(explicit, "line-25") || !strings.Contains(explicit, "line-27") || strings.Contains(explicit, "line-24") {
		t.Fatalf("explicit read range changed: %q", explicit)
	}
}

func TestTerminalCaptureBoundsBinaryAndRetainsTextEnds(t *testing.T) {
	var capture terminalCapture
	capture.ingest([]byte("start\n"), false)
	capture.ingest([]byte{0xe7}, false)
	capture.ingest([]byte{0x95, 0x8c, '\n'}, false)
	for range 4096 {
		capture.ingest(bytes.Repeat([]byte{0}, 1024), false)
	}
	capture.ingest([]byte("prompt:\n"), false)
	short := capture.excerptFrom(0).text()
	if strings.Count(short, "Binary terminal output omitted") != 1 ||
		!strings.Contains(short, "界") || !strings.Contains(short, "prompt:") || capture.length > 300 {
		t.Fatalf("binary output and split UTF-8 were not handled: %q", short)
	}
	chunk := bytes.Repeat([]byte("middle line\n"), 256)
	for range 400 {
		capture.ingest(chunk, false)
	}
	capture.ingest([]byte("last line\n"), true)
	result := capture.excerptFrom(0).text()
	if len(capture.head)+len(capture.tail) != 2*terminalCaptureHalf || !strings.HasPrefix(result, "start\n") ||
		!strings.HasSuffix(result, "last line\n") || !strings.Contains(result, "capture limit") {
		t.Fatalf("retained output bytes=%d, head=%t, tail=%t", len(result), strings.HasPrefix(result, "start"), strings.HasSuffix(result, "last line\n"))
	}
	if recent, _ := capture.recent(capture.length-10, 10); string(recent) != "last line\n" {
		t.Fatalf("absolute read offset did not survive rotation: %q", recent)
	}
}

func TestWorkspaceLinksAndReplacement(t *testing.T) {
	dir, external := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(external, "marker.txt"), []byte("private"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(external, filepath.Join(dir, "outside")); err != nil {
		t.Skip(err)
	}
	if err := os.Symlink(filepath.Join(external, "marker.txt"), filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"outside/marker.txt", "link"} {
		if out := ReadPath(t.Context(), dir, name, 0, 0, 0, 0, nil); !strings.HasPrefix(out, "Error") {
			t.Fatal(out)
		}
		if out := SaveFile(dir, name, "changed", nil); !strings.HasPrefix(out, "Error") {
			t.Fatal(out)
		}
		if out := EditFile(dir, name, "private", "changed", nil); !strings.HasPrefix(out, "Error") {
			t.Fatal(out)
		}
	}
	if out := ReadPath(t.Context(), dir, ".", 0, 0, 0, 0, nil); strings.Contains(out, "private") {
		t.Fatal(out)
	}
	if out := SaveFile(dir, "outside/new/file", "data", nil); !strings.HasPrefix(out, "Error") {
		t.Fatal(out)
	}
	if _, err := os.Stat(filepath.Join(external, "new")); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "script"), []byte("one"), 0700); err != nil {
		t.Fatal(err)
	}
	if out := EditFile(dir, "script", "one", "two", nil); !strings.HasPrefix(out, "Successfully") {
		t.Fatal(out)
	}
	if st, err := os.Stat(filepath.Join(dir, "script")); err != nil || (runtime.GOOS != "windows" && st.Mode().Perm() != 0700) {
		t.Fatal(st, err)
	}
}

func TestPDFStylesRejectLoopback(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("private request") }))
	defer server.Close()
	fetchCSSStylesheetFaces(t.Context(), server.URL+"/style.css")
	if _, err := downloadFontToCache(t.Context(), server.URL+"/sample.ttf", "blocked-fixture"); err == nil {
		t.Fatal("accepted local font")
	}
}
