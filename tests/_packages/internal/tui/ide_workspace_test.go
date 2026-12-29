package tui

import (
	"os"
	"path/filepath"
	"testing"
)

func TestIDEWorkspace(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "two words.go")
	if err := os.WriteFile(file, []byte("package sample"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{dir, file, filepath.Join(dir, "new.go")} {
		ws, _, _, _, target, _, _, failure := parseCLIArgsFull(ideLaunchArgs("ide", []string{p}))
		if failure != "" || target == nil || ideWorkspace(ws, *target) != dir {
			t.Fatal(p, failure)
		}
		if ideWorkspace("explicit", p) != "explicit" {
			t.Fatal("overrode explicit workspace")
		}
	}
}
