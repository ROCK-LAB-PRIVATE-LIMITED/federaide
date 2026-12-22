package tui

import (
	tea "github.com/charmbracelet/bubbletea"
	"strings"
	"testing"
)

func TestRegressionEditorMouseSelection(t *testing.T) {
	m, _, read := regEditor(t, "long.txt", strings.Repeat(strings.Repeat("abcdef", 35)+"\n", 100))
	s := m.ide
	b := s.buffer
	b.hardWrap = true
	top := 1 + m.ideTabRows(m.ideViewHeight())
	drag := func(action tea.MouseAction, x, y int) {
		m.handleIDEMouse(tea.MouseEvent{Action: action, Button: tea.MouseButtonLeft, X: b.gutterWidth() + x, Y: top + y})
	}
	drag(tea.MouseActionPress, 4, 0)
	drag(tea.MouseActionMotion, 1, 0)
	drag(tea.MouseActionRelease, 1, 0)
	sel := b.selection()
	if sel == nil || s.dragging || b.textRange(sel.start, sel.end) != "bcd" {
		t.Fatal("reversed selection", sel)
	}
	m.handleIDEKey(regKey(tea.KeyEsc))
	if b.marked || m.ide == nil {
		t.Fatal("escape closed selected editor")
	}
	wheel := func(button tea.MouseButton) {
		m.handleIDEMouse(tea.MouseEvent{Button: button, Action: tea.MouseActionPress})
	}
	wheel(tea.MouseButtonWheelDown)
	wheel(tea.MouseButtonWheelRight)
	if b.top.line != 3 || b.left != 9 {
		t.Fatal("scroll position", b.top, b.left)
	}
	wheel(tea.MouseButtonWheelUp)
	wheel(tea.MouseButtonWheelLeft)
	if b.top.line != 0 || b.left != 0 {
		t.Fatal("reverse scroll")
	}
	s.change = &ideExternalChange{}
	s.showDiff = true
	wheel(tea.MouseButtonWheelDown)
	if s.diffOffset != 3 || b.top.line != 0 {
		t.Fatal("diff scroll leaked", s.diffOffset)
	}
	wheel(tea.MouseButtonWheelUp)
	wheel(tea.MouseButtonWheelUp)
	if s.diffOffset != 0 {
		t.Fatal("underflow")
	}
	s.pending = true
	s.diffUpdating = true
	for i := 0; i < 40; i++ {
		m.handleIDEKey(regKey(tea.KeyCtrlZ))
	}
	if len(s.diffKeys) != 32 {
		t.Fatal("unbounded undo queue")
	}
	m.handleIDEKey(regKey(tea.KeyCtrlD))
	if s.showDiff || !s.diffHidden || read() != b.fileText() {
		t.Fatal("navigation changed file")
	}
}
