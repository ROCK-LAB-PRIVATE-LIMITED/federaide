package debuglog

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRegressionLogFallback(t *testing.T) {
	dir := t.TempDir()
	for _, k := range []string{"TMPDIR", "TEMP", "TMP"} {
		t.Setenv(k, dir)
	}
	if os.TempDir() != dir {
		t.Skip("cannot isolate fallback file")
	}
	blocked := filepath.Join(dir, "file")
	if e := os.WriteFile(blocked, []byte("keep"), 0600); e != nil {
		t.Fatal(e)
	}
	path, e := Init(filepath.Join(blocked, "unavailable.log"))
	if e != nil {
		t.Fatal(e)
	}
	defer Close()
	if filepath.Dir(path) != dir {
		t.Fatal(path)
	}
	Log("fixture recorded")
	b, e := os.ReadFile(path)
	if e != nil || !strings.Contains(string(b), "fixture recorded") {
		t.Fatal(e)
	}
	if b, e := os.ReadFile(blocked); e != nil || string(b) != "keep" {
		t.Fatal("existing file lost", e)
	}
}
