package tests

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/rock-lab/fedlite/internal/tools"
)

func TestReadPathKeepsValidUTF8AtByteCap(t *testing.T) {
	dir := t.TempDir()
	data := strings.Repeat("a", 2*1024*1024-1) + "é\nlast"
	if err := os.WriteFile(filepath.Join(dir, "text.txt"), []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, line := range []int{0, 1} {
		marker := "truncated"
		if line == 0 {
			marker = "[line shortened]"
		}
		result := tools.ReadPath(t.Context(), dir, "text.txt", line, line, 0, 0, nil)
		if !utf8.ValidString(result) || !strings.Contains(result, marker) || strings.HasPrefix(result, "Error") {
			t.Fatalf("unexpected response prefix: %.120s", result)
		}
	}
	result := tools.ReadPath(t.Context(), dir, "text.txt", 2, 2, 0, 0, nil)
	if !strings.Contains(result, "lines 2-2 of 2") || !strings.Contains(result, "2: last") || len(result) > 200 {
		t.Fatalf("unexpected range: %.120s", result)
	}
}

func TestFolderAttachmentsLimitOutputAndCancel(t *testing.T) {
	dir := t.TempDir()
	folder := filepath.Join(dir, "docs")
	if err := os.Mkdir(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a.txt", "b.txt"} {
		if err := os.WriteFile(filepath.Join(folder, name), []byte(strings.Repeat("x", 200*1024)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	prompt := "summarize &docs"
	got := tools.ExpandAmpersandRefsContext(t.Context(), dir, prompt, nil)
	if !strings.Contains(got, "--- a.txt ---") || strings.Contains(got, "--- b.txt ---") || !strings.Contains(got, "Skipped 1") {
		t.Fatalf("folder exceeded its aggregate limit: %.180s", got)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if got := tools.ReadPath(ctx, dir, "docs", 0, 0, 0, 0, nil); !strings.Contains(got, context.Canceled.Error()) {
		t.Fatalf("folder traversal ignored cancellation: %s", got)
	}
	if got := tools.ExpandAmpersandRefsContext(ctx, dir, prompt, nil); got != prompt {
		t.Fatalf("canceled prompt was expanded: %s", got)
	}
}
