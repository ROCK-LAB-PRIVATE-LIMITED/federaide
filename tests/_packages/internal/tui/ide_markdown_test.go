package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func TestIDEMarkdownPreview(t *testing.T) {
	disk := ideDiskFile{path: "README.MD", text: "# Title\n\n$\\alpha$\n" + strings.Repeat("\n- item", 40), exists: true}
	b, err := disk.openBuffer(4096)
	if err != nil {
		t.Fatal(err)
	}
	b.col = 7
	b.insert(" unsaved", 80, true)
	source, col := b.fileText(), b.col
	m := Model{ide: &ideScreen{buffer: b}, sty: LoadTheme("charmtone-panther"), width: 80, height: 12}
	key := func(k tea.KeyType) { m.handleIDEKey(tea.KeyMsg{Type: k}) }
	key(tea.KeyCtrlE)
	view := ansi.Strip(m.renderIDE(80, 12))
	if b.preview == nil || !strings.Contains(view, "Title unsaved") || strings.Contains(view, "# Title") {
		t.Fatal(view)
	}
	m.handleIDEKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("x")})
	key(tea.KeyPgDown)
	if b.preview.YOffset == 0 {
		t.Fatal("preview did not scroll")
	}
	m.renderIDE(38, 10)
	if b.preview.Width != 38 {
		t.Fatal("resize")
	}
	key(tea.KeyEsc)
	if b.preview != nil || b.fileText() != source || b.col != col || !b.dirty {
		t.Fatal("preview changed source or cursor")
	}
	b.path = "file.go"
	key(tea.KeyCtrlE)
	if b.preview != nil {
		t.Fatal("preview enabled for Go")
	}
}
