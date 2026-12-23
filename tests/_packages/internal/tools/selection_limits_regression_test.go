package tools

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRegressionSelectionLimits(t *testing.T) {
	d := t.TempDir()
	put := func(name, data string) string {
		p := filepath.Join(d, name)
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	note := put("z.txt", "first\nsecond\nthird\n")
	put("a/nested.txt", "nested content")
	put(".git/config", "ignored")
	put("sheet.pdf", "not a document")
	put("skip/hidden.txt", "excluded")
	put("big.txt", strings.Repeat("large", 60000))
	selected := func(p string) bool { return filepath.Base(p) != "skip" }
	for _, low := range []bool{false, true} {
		for _, forward := range []bool{false, true} {
			s, e := CollectTextSelection(t.Context(), d, []string{d, note}, selected, low, forward)
			if e != nil || s.Limited != low || strings.Count(s.Text, "second") != 1 || strings.Contains(s.Text, "excluded") || strings.Contains(s.Text, "ignored") || strings.Contains(s.Text, "large") == low || strings.Contains(s.Text, "big.txt") == (low && forward) || strings.Index(s.Text, "nested content") < strings.Index(s.Text, "second") || (len(s.media) == 1) != forward {
				t.Fatalf("low=%v forward=%v %v %d %.140s", low, forward, e, s.Files, s.Text)
			}
		}
		folder, e := readTextFolder(t.Context(), d, true, low, 256)
		if e != nil || folder.skipped != 1 || len(folder.media) != 1 || len(folder.names) != 3 || strings.Contains(folder.text, "ignored") {
			t.Fatal(folder, e)
		}
		tiny, e := readTextFolder(t.Context(), d, true, low, 2)
		if e != nil || tiny.skipped != 5 || tiny.text != "" || len(tiny.media) > 0 {
			t.Fatal(tiny, e)
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, e = readTextFolder(ctx, d, true, low, 100); !errors.Is(e, context.Canceled) {
			t.Fatal(e)
		}
		if _, e = CollectTextSelection(ctx, d, []string{d}, selected, low, true); !errors.Is(e, context.Canceled) {
			t.Fatal(e)
		}
	}
	old := lowMemoryPDF.Swap(true)
	defer lowMemoryPDF.Store(old)
	read := func(target string, from, to int) string { return ReadPath(t.Context(), d, target, from, to, 0, 0, nil) }
	if s := read("z.txt", 2, 2); !strings.Contains(s, "second") || strings.Contains(s, "first") || strings.Contains(s, "third") {
		t.Fatal(s)
	}
	if s := read("", 0, 0); !strings.Contains(s, "second") || !strings.Contains(s, "sheet.pdf") || strings.Contains(s, "largelarge") {
		t.Fatalf("%.300s", s)
	}
}

func TestSelectionClipboardBeyondForwardingBudget(t *testing.T) {
	dir := t.TempDir()
	selected := func(string) bool { return true }
	for _, n := range []int{1, 3} {
		var paths []string
		var want strings.Builder
		for i := 0; i < n; i++ {
			name := string(rune('a'+i)) + ".txt"
			path := filepath.Join(dir, name)
			text := strings.Repeat("x", (2<<20)/n+1) + "終\n"
			if err := os.WriteFile(path, []byte(text), 0600); err != nil {
				t.Fatal(err)
			}
			paths = append(paths, path)
			if i > 0 {
				want.WriteString("\n\n")
			}
			want.WriteString("--- " + name + " ---\n" + text)
		}
		for _, low := range []bool{false, true} {
			for _, forward := range []bool{false, true} {
				got, err := CollectTextSelection(t.Context(), dir, paths, selected, low, forward)
				if err != nil || got.Limited != (low || forward) {
					t.Fatal(n, low, forward, err, got.Limited)
				}
				if !got.Limited && (got.Files != n || got.Text != want.String()) {
					t.Fatal("incomplete clipboard copy", n, len(got.Text))
				}
				if (low && len(got.Text) > 256<<10) || (forward && len(got.Text) > 2<<20) {
					t.Fatal("selection exceeded budget", len(got.Text))
				}
			}
		}
	}
}
