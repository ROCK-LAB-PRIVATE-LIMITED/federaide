package tui

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func TestIDELaunchPaths(t *testing.T) {
	m := regModel(t)
	defer m.shutdownIDE()
	dir := t.TempDir()
	t.Chdir(dir)
	if err := os.WriteFile("existing file.go", []byte("package main"), 0600); err != nil {
		t.Fatal(err)
	}
	launch := func(bin string, args ...string) *ideScreen {
		t.Helper()
		ws, _, _, _, _, path, _, problem := parseCLIArgsFull(ideLaunchArgs(bin, args))
		if problem != "" || ws != "" || path == nil {
			t.Fatalf("invalid launch %q %q", ws, problem)
		}
		abs, err := filepath.Abs(*path)
		if err != nil {
			t.Fatal(err)
		}
		batch := m.openIDE(abs)().(tea.BatchMsg)
		m.Update(batch[len(batch)-1]())
		return m.ide
	}
	if s := launch("federaide", "ide", dir); s.browser == nil || s.browser.dir.path != dir {
		t.Fatal("missing folder tree")
	}
	if s := launch(filepath.Join(dir, "ide"), "existing file.go"); s.buffer == nil || s.buffer.fileText() != "package main" {
		t.Fatal("existing file not opened")
	}
	for _, name := range []string{"new file.py", "empty.txt"} {
		s := launch("federaide", "ide", name)
		if s.buffer == nil || s.disk.exists || !s.buffer.dirty {
			t.Fatal("missing named draft")
		}
		want := ""
		if name != "empty.txt" {
			want = "print(42)"
			m.handleIDEKey(regKey(want))
		}
		if _, err := os.Stat(name); !os.IsNotExist(err) {
			t.Fatal("premature write")
		}
		m.Update(m.handleIDEKey(regKey(tea.KeyCtrlS))())
		data, err := os.ReadFile(name)
		if err != nil || string(data) != want || s.buffer.dirty {
			t.Fatal(err, string(data), s.message)
		}
	}
}

func TestIDELaunchShortcut(t *testing.T) {
	dir := t.TempDir()
	shortcut := filepath.Join(dir, "ide")
	exe := filepath.Join(dir, "federaide")
	if err := os.Symlink("federaide", shortcut); err != nil {
		t.Skip(err)
	}
	if installedIDEShortcut(exe) != shortcut {
		t.Fatal("shortcut missing")
	}
	if err := os.Remove(shortcut); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(shortcut, []byte("other"), 0600); err != nil {
		t.Fatal(err)
	}
	if installedIDEShortcut(exe) != "" {
		t.Fatal("claimed unrelated command")
	}
}

func TestIDELaunchUpgrade(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	suffix := ""
	if runtime.GOOS == "windows" {
		suffix = ".exe"
	}
	binary := filepath.Join(dir, "federaide"+suffix)
	if err := os.WriteFile(binary, []byte("fake"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := ensureIDELauncher(binary); err != nil {
		t.Fatal(err)
	}
	if installedIDEShortcut(binary) == "" {
		t.Fatal("upgrade did not add shortcut")
	}
	if err := ensureIDELauncher(binary); err != nil {
		t.Fatal(err)
	}
	other := t.TempDir()
	t.Setenv("PATH", other+string(os.PathListSeparator)+dir)
	if err := os.WriteFile(filepath.Join(other, "ide"+suffix), []byte("unrelated"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(installedIDEShortcut(binary)); err != nil {
		t.Fatal(err)
	}
	if err := ensureIDELauncher(binary); err != nil {
		t.Fatal(err)
	}
	if installedIDEShortcut(binary) != "" {
		t.Fatal("shadowed existing command")
	}
}

func TestIDELaunchUpgradeLaterOnPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix shortcut")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	first, installed, personal := t.TempDir(), t.TempDir(), filepath.Join(home, "bin")
	if err := os.Mkdir(personal, 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", first+string(os.PathListSeparator)+installed+string(os.PathListSeparator)+personal)
	for _, dir := range []string{first, installed} {
		if err := os.WriteFile(filepath.Join(dir, "federaide"), []byte("fake"), 0755); err != nil {
			t.Fatal(err)
		}
	}
	exe := filepath.Join(installed, "federaide")
	if err := ensureIDELauncher(exe); err != nil {
		t.Fatal(err)
	}
	if installedIDEShortcut(exe) == "" || installedIDEShortcut(filepath.Join(first, "federaide")) != "" {
		t.Fatal("wrong installation")
	}
	if err := os.Remove(installedIDEShortcut(exe)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(installed, "ide"), []byte("preserve"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := ensureIDELauncher(exe); err != nil {
		t.Fatal(err)
	}
	if installedIDEShortcut(exe) != filepath.Join(personal, "ide") {
		t.Fatal("no fallback")
	}
}
