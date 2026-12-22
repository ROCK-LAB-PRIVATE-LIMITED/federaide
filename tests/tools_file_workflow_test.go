package tests

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rock-lab/fedlite/internal/tools"
)

func TestEditRequiresAUniqueMatchAndShowsActualResult(t *testing.T) {
	dir := t.TempDir()
	const file = "nested/notes.txt"
	const original = "one\r\nrepeat\r\ntwo\r\nrepeat\r\n"
	tools.SaveFile(dir, file, original, nil)
	check := func(want string) {
		t.Helper()
		got, err := os.ReadFile(filepath.Join(dir, file))
		if err != nil || string(got) != want {
			t.Fatalf("disk contains %q %v", got, err)
		}
	}
	for _, search := range []string{"", "missing", "repeat"} {
		if result := tools.EditFile(dir, file, search, "changed", nil); !strings.HasPrefix(result, "Error") {
			t.Errorf("accepted %q: %s", search, result)
		}
		check(original)
	}
	if msg := tools.EditFile(dir, file, "two\nrepeat", "two\nনতুন", nil); !strings.Contains(msg, "নতুন") {
		t.Fatalf("wrong edit preview: %s", msg)
	}
	check("one\nrepeat\ntwo\nনতুন\n")
	if msg := tools.EditFile(dir, file, "one\nrepeat\ntwo\nনতুন\n", "", nil); strings.HasPrefix(msg, "Error") {
		t.Fatal(msg)
	}
	check("")
}

func TestSelectedFolderDeduplicatesAndExcludesSubtrees(t *testing.T) {
	dir := t.TempDir()
	for path, data := range map[string]string{"a.txt": "first-token", "child/b.txt": "second-token", "omit/c.txt": "private-token", "binary.dat": "binary\x00token"} {
		tools.SaveFile(dir, path, data, nil)
	}
	roots := []string{dir, filepath.Join(dir, "child", "b.txt")}
	selectFile := func(path string) bool { return filepath.Base(path) != "omit" }
	for _, low := range []bool{false, true} {
		for _, forward := range []bool{false, true} {
			got, err := tools.CollectTextSelection(t.Context(), dir, roots, selectFile, low, forward)
			// Preview lists binary names, forwarding omits them entirely.
			wantFiles := 3
			if forward {
				wantFiles = 2
			}
			if err != nil || got.Files != wantFiles || got.Limited || strings.Count(got.Text, "first-token") != 1 || strings.Count(got.Text, "second-token") != 1 || strings.Contains(got.Text, "private-token") || strings.Contains(got.Text, "binary.dat") == forward || strings.ContainsRune(got.Text, 0) {
				t.Fatalf("low=%v forward=%v: %+v %v", low, forward, got, err)
			}
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if got, err := tools.CollectTextSelection(ctx, dir, roots, selectFile, true, false); !errors.Is(err, context.Canceled) || got.Files != 0 {
		t.Fatalf("cancelled selection %+v %v", got, err)
	}
}
