//go:build !windows

package tui

import (
	"context"
	tea "github.com/charmbracelet/bubbletea"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRegressionClipboardAdapters(t *testing.T) {
	m := regModel(t)
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	script := func(name, body string) {
		t.Helper()
		if e := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body+"\n"), 0700); e != nil {
			t.Fatal(e)
		}
	}
	ctx := t.Context()
	if _, _, ok := readUnixClipboardImage(ctx); ok {
		t.Fatal("empty PATH")
	}
	script("xclip", `case "$4" in TARGETS) echo "image/jpeg";; image/jpeg) printf jpeg;; *) exit 1;; esac`)
	if mime, b, ok := readUnixClipboardImage(ctx); !ok || mime != "image/jpeg" || string(b) != "jpeg" {
		t.Fatal(mime, string(b))
	}
	script("wl-paste", `case "$1" in --list-types) echo "image/gif image/png";; *) printf "$3";; esac`)
	if mime, b, ok := readUnixClipboardImage(ctx); !ok || mime != "image/png" || string(b) != mime {
		t.Fatal(mime, string(b))
	}
	script("osascript", "echo tiff")
	script("sips", `printf converted > "$6"`)
	if mime, b, ok := readDarwinClipboardImage(ctx); !ok || mime != "image/png" || string(b) != "converted" {
		t.Fatal(mime, string(b))
	}
	script("pngpaste", `printf native > "$1"`)
	if _, b, ok := readDarwinClipboardImage(ctx); !ok || string(b) != "native" {
		t.Fatal(string(b))
	}
	out := filepath.Join(bin, "copied")
	t.Setenv("TEST_CLIPBOARD", out)
	for _, cmd := range []string{"pbcopy", "wl-copy"} {
		script(cmd, `/bin/cat > "$TEST_CLIPBOARD"`)
	}
	child, cancel := context.WithCancel(ctx)
	cancel()
	if e := copyTextToClipboard(child, "cancelled"); e != context.Canceled {
		t.Fatal(e)
	}
	dir := m.orch.Paths.WorkspaceDir()
	path := filepath.Join(dir, "included.txt")
	if e := os.WriteFile(path, []byte("copy this line"), 0600); e != nil {
		t.Fatal(e)
	}
	batch := m.openIDE("")().(tea.BatchMsg)
	m.Update(batch[len(batch)-1]())
	defer m.shutdownIDE()
	s := m.ide
	if m.useIDEBrowserSelection(false) != nil || s.message != uiText("mark_files_or_folders_with") {
		t.Fatal(s.message)
	}
	m.mode = modeUnlock
	if m.useIDEBrowserSelection(true) != nil || s.message != uiText("return_to_chat_to_unlock") {
		t.Fatal(s.message)
	}
	m.mode = modeChat
	s.browser.toggleMark(path)
	result := m.useIDEBrowserSelection(false)().(ideBrowserActionMsg)
	if result.err != nil || result.forward {
		t.Fatal(result.err)
	}
	b, e := os.ReadFile(out)
	if e != nil || !strings.Contains(string(b), "copy this line") {
		t.Fatal(e, string(b))
	}
}
