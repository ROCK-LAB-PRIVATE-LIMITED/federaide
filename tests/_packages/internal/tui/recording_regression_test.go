//go:build !windows

package tui

import (
	"bytes"
	"os"
	"os/exec"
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

func TestRecordingViaLinker(t *testing.T) {
	linker := filepath.Join(t.TempDir(), "linker64")
	if err := os.WriteFile(linker, []byte(`#!/bin/sh
test "$TERMUX_EXEC__PROC_SELF_EXE" = "$1" && test "$2" = rec && test "$3" = -c && test "$#" = 5 || exit 2
read -r input
printf '%s|%s|%s' "$input" "$4" "$5"
`), 0700); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	rec := exec.Command("/termux/bin/asciinema", "rec", "-c", "exec 'a b'", "my recording.cast")
	rec.Stdin, rec.Stdout = strings.NewReader("input\n"), &out
	if err := recordViaLinker(rec, linker, rec.Path); err != nil || out.String() != "input|exec 'a b'|my recording.cast" {
		t.Fatal(err, out.String())
	}
}
