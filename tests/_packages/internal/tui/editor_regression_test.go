package tui

import (
	tea "github.com/charmbracelet/bubbletea"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func regEditor(t *testing.T, name, initial string) (*Model, func(string), func() string) {
	t.Helper()
	m := regModel(t)
	file := filepath.Join(m.orch.Paths.WorkspaceDir(), name)
	write := func(value string) {
		if err := os.WriteFile(file, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	read := func() string {
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	write(initial)
	batch := m.openIDE(name)().(tea.BatchMsg)
	m.Update(batch[len(batch)-1]())
	file, _ = filepath.EvalSymlinks(file)
	t.Cleanup(m.shutdownIDE)
	if m.ide == nil || m.ide.disk.path != file {
		t.Fatal("open failed", m.ide.message, m.ide.disk.path, file)
	}
	return m, write, read
}
func TestRegressionEditorConflicts(t *testing.T) {
	m, write, read := regEditor(t, "notes.txt", "alpha\nbeta\n")
	s := m.ide
	key := func(keys ...any) {
		for _, k := range keys {
			m.handleIDEKey(regKey(k))
		}
	}
	key(tea.KeyCtrlF, "beta")
	m.Update(m.handleIDEKey(regKey(tea.KeyCtrlF))())
	if s.search.match == nil {
		t.Fatal("search missed beta")
	}
	key(tea.KeyTab, "new", tea.KeyCtrlR, tea.KeyEsc)
	if got := s.buffer.fileText(); got != "alpha\nnew\n" {
		t.Fatal(got)
	}
	key(tea.KeyCtrlZ)
	if s.buffer.fileText() != read() {
		t.Fatal("undo not exact")
	}
	key(tea.KeyCtrlY)
	m.Update(m.handleIDEKey(regKey(tea.KeyCtrlS))())
	if read() != "alpha\nnew\n" || s.buffer.dirty {
		t.Fatal("save failed", s.message)
	}
	write("external\nchange\n")
	m.Update(m.checkIDEChanges(nil)())
	if s.diskConflict || s.buffer.fileText() != read() || !s.showingDiff() {
		t.Fatal("clean reload failed", s.message)
	}
	for _, k := range []tea.KeyType{tea.KeyDown, tea.KeyUp, tea.KeyPgDown, tea.KeyPgUp, tea.KeyLeft, tea.KeyRight, tea.KeyEnd, tea.KeyHome} {
		key(k)
	}
	if out := m.renderIDE(100, 28); !strings.Contains(out, "external") {
		t.Fatal(out)
	}
	key(tea.KeyEsc, tea.KeyCtrlA, "local draft")
	write("other writer updated the file\n")
	m.Update(m.checkIDEChanges(nil)())
	if !s.diskConflict || s.buffer.fileText() != "local draft" {
		t.Fatal("draft lost")
	}
	if cmd := m.saveIDE(false); cmd != nil || !s.confirmOverwrite || !strings.Contains(read(), "other writer") {
		t.Fatal("overwrote on first save")
	}
	m.Update(m.saveIDE(false)())
	if read() != "local draft" || s.diskConflict {
		t.Fatal("confirmed overwrite failed", s.message)
	}
	if cmd := m.openIDE("notes.txt"); len(m.ideScreens) > 1 {
		batch := cmd().(tea.BatchMsg)
		m.Update(batch[len(batch)-1]())
	}
	if len(m.ideScreens) != 1 || m.ide != s {
		t.Fatal("duplicate tab")
	}
}
func TestRegressionCSVMouseAndRestore(t *testing.T) {
	original := "id,name,region\n1,a,us\n2,b,uk\n3,c,fr\n4,d,in\n"
	m, write, read := regEditor(t, "records.csv", original)
	s := m.ide
	tbl := s.table
	if tbl == nil {
		t.Fatal("missing table")
	}
	gutter, w, _, _, header := tbl.layout(m.width, m.ideBodyRows(m.ideViewHeight()), m.idePreferences.CSVBorders)
	top := m.ideTabRows(m.ideViewHeight()) + 1
	mouse := func(x, y int, action tea.MouseAction) {
		m.handleIDETableMouse(tea.MouseEvent{Action: action, Button: tea.MouseButtonLeft, X: x, Y: y})
	}
	mouse(gutter, top+header, tea.MouseActionPress)
	mouse(gutter+w+1, top+header+1, tea.MouseActionMotion)
	mouse(gutter+w+1, top+header+2, tea.MouseActionRelease)
	if a, b, c, d := tbl.bounds(); a != 0 || b != 0 || c != 2 || d != 1 || s.dragging {
		t.Fatal(a, b, c, d)
	}
	mouse(0, top+header+1, tea.MouseActionPress)
	mouse(0, top+header+1, tea.MouseActionRelease)
	if a, b, c, d := tbl.bounds(); a != 1 || b != 0 || c != 1 || d != 2 {
		t.Fatal(a, b, c, d)
	}
	mouse(gutter+w+1, top, tea.MouseActionPress)
	mouse(gutter+w+1, top, tea.MouseActionRelease)
	if a, b, c, d := tbl.bounds(); a != 0 || b != 1 || c != 4 || d != 1 {
		t.Fatal(a, b, c, d)
	}
	for _, button := range []tea.MouseButton{tea.MouseButtonWheelDown, tea.MouseButtonWheelUp, tea.MouseButtonWheelRight, tea.MouseButtonWheelLeft} {
		m.handleIDETableMouse(tea.MouseEvent{Button: button})
	}
	if tbl.top != 0 || tbl.left != 0 {
		t.Fatal("wheel overscroll")
	}
	changed := strings.Replace(original, "us", "Canada", 1)
	write(changed)
	m.Update(m.checkIDEChanges(nil)())
	if s.table.cell(1, 2) != "Canada" || !s.showingDiff() {
		t.Fatal("CSV change missed", s.message)
	}
	m.Update(m.restoreIDETable(false)())
	if s.table.cell(1, 2) != "us" || read() != changed {
		t.Fatal("undo changed disk")
	}
	m.Update(m.restoreIDETable(true)())
	if s.table.cell(1, 2) != "Canada" {
		t.Fatal("redo failed")
	}
}
