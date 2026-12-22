//go:build !windows

package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRegressionRecordingCommand(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("PATH", home)
	dir, e := filepath.EvalSymlinks(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	if recorded, e := recordCLI(dir, nil); recorded || e != nil {
		t.Fatal("missing recorder", e)
	}
	if e = os.WriteFile(filepath.Join(home, "asciinema"), []byte("#!/bin/sh\ntest \"$1\" = rec && test \"$2\" = -c || exit 2\nprintf '%s' \"$3\" > \"$4\"\n"), 0700); e != nil {
		t.Fatal(e)
	}
	old := filepath.Join(dir, "footage.cast")
	if e = os.WriteFile(old, []byte("keep"), 0600); e != nil {
		t.Fatal(e)
	}
	if recorded, e := recordCLI(dir, []string{"--prompt", "Ada's notes", "folder with spaces"}); !recorded || e != nil {
		t.Fatal(recorded, e)
	}
	if data, e := os.ReadFile(old); e != nil || string(data) != "keep" {
		t.Fatal("existing recording overwritten")
	}
	b, e := os.ReadFile(filepath.Join(dir, "footage1.cast"))
	if e != nil || !strings.HasSuffix(string(b), ` '--prompt' 'Ada'\''s notes' 'folder with spaces'`) {
		t.Fatal(e, string(b))
	}
}
