//go:build !windows

package tui

import (
	tea "github.com/charmbracelet/bubbletea"
	"strings"
	"testing"
	"time"
)

func TestRegressionEditorTerminal(t *testing.T) {
	m, _, read := regEditor(t, "sample.sh", "printf 'fixture-ready\\n'\n")
	s := m.ide
	t.Setenv("SHELL", "/bin/sh")
	t.Setenv("ENV", "")
	term, e := startIDETerminal(s.ctx, s.disk.path, m.orch.Paths.TeamDir(), 100, 30)
	if e != nil {
		t.Fatal(e)
	}
	defer term.process.Stop()
	s.terminal = term
	s.editorVisible = false
	wait := func(want string) {
		t.Helper()
		until := time.Now().Add(5 * time.Second)
		for {
			lines, _ := term.output(100, 30, 0)
			text := strings.Join(lines, "\n")
			if strings.Contains(text, want) {
				return
			}
			if time.Now().After(until) {
				t.Fatalf("missing %s in %.300s", want, text)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	wait("fixture-ready")
	key := func(k any) { m.handleIDEKey(regKey(k)) }
	key(tea.KeyCtrlT)
	if s.inExecution() {
		t.Fatal("not switched to editor")
	}
	key(tea.KeyCtrlT)
	key(strings.Repeat("x", 65537))
	if s.message != uiText("paste_is_too_large_for") {
		t.Fatal("oversized input accepted")
	}
	key("echo $((123+456))")
	key(tea.KeyEnter)
	wait("579")
	key("exit")
	key(tea.KeyEnter)
	select {
	case <-term.done:
	case <-time.After(4 * time.Second):
		t.Fatal("shell stuck")
	}
	key(tea.KeyUp)
	key(tea.KeyPgUp)
	if s.outputOffset <= 1 {
		t.Fatal("page up")
	}
	key(tea.KeyPgDown)
	key(tea.KeyDown)
	key(tea.KeyDown)
	if s.outputOffset != 0 {
		t.Fatal("scroll underflow")
	}
	key(tea.KeyEsc)
	if s.terminal != nil || s.buffer.fileText() != read() {
		t.Fatal("terminal exit modified file")
	}
}
func TestRegressionIDEInputEncoding(t *testing.T) {
	term := &ideTerminal{}
	for k, want := range map[tea.KeyType]string{tea.KeySpace: " ", tea.KeyUp: "\x1b[A", tea.KeyBackspace: "\x7f", tea.KeyShiftTab: "\x1b[Z", tea.KeyDelete: "\x1b[3~", tea.KeyInsert: "\x1b[2~", tea.KeyPgUp: "\x1b[5~", tea.KeyPgDown: "\x1b[6~", tea.KeyCtrlC: "\x03"} {
		if s := string(term.keyBytes(regKey(k))); s != want {
			t.Errorf("key %v got %q", k, s)
		}
	}
	paste := regKey("α\r\nb")
	paste.Paste = true
	if s := string(term.keyBytes(paste)); s != "α\rb" {
		t.Fatal(s)
	}
	term.bracketedPaste = true
	term.applicationCursor = true
	if s := string(term.keyBytes(paste)); s != "\x1b[200~α\nb\x1b[201~" {
		t.Fatal(s)
	}
	if s := string(term.keyBytes(regKey(tea.KeyLeft))); s != "\x1bOD" {
		t.Fatal(s)
	}
}
