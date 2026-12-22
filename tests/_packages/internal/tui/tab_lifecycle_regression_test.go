package tui

import (
	tea "github.com/charmbracelet/bubbletea"
	"testing"
)

func TestRegressionTabLifecycle(t *testing.T) {
	m, _, read := regEditor(t, "draft.txt", "saved")
	s := m.ide
	key := func(keys ...any) {
		for _, k := range keys {
			m.handleIDEKey(regKey(k))
		}
	}
	key("unsaved", tea.KeyCtrlU)
	if m.ide == s || !m.ide.creating {
		t.Fatal("missing new file prompt")
	}
	key("other.txt", tea.KeyEsc)
	if m.ide != s || len(m.ideScreens) != 1 || !s.buffer.dirty {
		t.Fatal("cancel lost original tab")
	}
	batch := m.handleIDEKey(regKey(tea.KeyCtrlO))().(tea.BatchMsg)
	m.Update(batch[len(batch)-1]())
	if m.ide == s || len(m.ideScreens) != 2 {
		t.Fatal("missing browser")
	}
	key(tea.KeyCtrlP)
	if m.ide != s {
		t.Fatal("wrong active tab")
	}
	key(tea.KeyCtrlN, tea.KeyEsc)
	if m.ide != s {
		t.Fatal("browser did not close")
	}
	s.buffer.marked = true
	key(tea.KeyEsc)
	if s.buffer.marked || s.confirmExit {
		t.Fatal("escape should clear selection first")
	}
	key(tea.KeyEsc)
	if !s.confirmExit || s.message == "" {
		t.Fatal("dirty tab needs confirmation")
	}
	key(tea.KeyEsc)
	if m.ide != nil || read() != "saved" {
		t.Fatal("discard wrote to disk or kept tab")
	}
}
func TestRegressionPendingDiffActions(t *testing.T) {
	m, _, read := regEditor(t, "draft.txt", "saved")
	s := m.ide
	s.pending, s.diffUpdating, s.showDiff = true, true, true
	for _, k := range []any{tea.KeyCtrlD, "ignore", tea.KeyCtrlZ, tea.KeyCtrlY, tea.KeyCtrlS} {
		m.handleIDEKey(regKey(k))
	}
	if s.showDiff || !s.diffHidden || len(s.diffKeys) != 3 || s.diffKeys[2].Type != tea.KeyCtrlS || s.buffer.fileText() != read() {
		t.Fatal(s.diffKeys)
	}
}
