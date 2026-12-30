package termux

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

func TestGitLinkerPreservesCommand(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix fixture")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "git")
	if err := os.WriteFile(path, []byte(`test "$TERMUX_EXEC__PROC_SELF_EXE" = "$0" && test -f git && printf '%s|%s|%s' "$MARKER" "$1" "$2"`), 0700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), path, "fetch", "one argument")
	cmd.Dir = dir
	cmd.Env = []string{"MARKER=kept", "TERMUX_EXEC__PROC_SELF_EXE=old"}
	viaLinker(cmd, "/bin/sh")
	out, err := cmd.Output()
	if err != nil || string(out) != "kept|fetch|one argument" {
		t.Fatalf("%q %v", out, err)
	}
	for _, e := range []error{os.ErrPermission, &os.PathError{Op: "open", Path: path, Err: os.ErrPermission}, &os.PathError{Op: "fork/exec", Path: path, Err: os.ErrNotExist}} {
		if linker, _ := Launcher(e); linker != "" {
			t.Fatal("unexpected fallback")
		}
	}
}
