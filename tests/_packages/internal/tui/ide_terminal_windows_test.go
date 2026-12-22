package tui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWindowsIDERunsFileInInteractiveShell(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	dir := t.TempDir()
	path := filepath.Join(dir, "test program.cmd")
	if err := os.WriteFile(path, []byte("@echo off\r\necho IDE-READY\r\nset /p answer=Enter a value: \r\necho IDE-RECEIVED-%answer%\r\n"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	terminal, err := startIDETerminal(ctx, path, dir, 100, 24)
	if err != nil {
		t.Fatal(err)
	}
	defer terminal.process.Stop()

	waitFor := func(want string) {
		t.Helper()
		tick := time.NewTicker(20 * time.Millisecond)
		defer tick.Stop()
		for {
			lines, _ := terminal.output(100, 24, 0)
			out := strings.Join(lines, "\n")
			if strings.Contains(out, want) {
				return
			}
			select {
			case <-tick.C:
			case <-ctx.Done():
				t.Fatalf("expected %q in the execution pane, got %q", want, out)
			}
		}
	}
	waitFor("IDE-READY")
	terminal.input <- []byte("native reply\r")
	waitFor("IDE-RECEIVED-native reply")
}
