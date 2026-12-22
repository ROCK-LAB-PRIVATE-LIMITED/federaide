package tui

import (
	"context"
	"strings"
	"testing"

	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/rock-lab/fedlite/internal/config"
)

func TestMCPEditorSelectPasteHistoryAndScroll(t *testing.T) {
	raw := strings.Repeat("long original line ", 4) + strings.Repeat("\nrow", 20)
	editor := &ideScreen{ctx: context.Background()}
	panel := &mcpPanel{editor: editor, results: viewport.New(25, 8)}
	m := &Model{mcpPanel: panel, width: 25, height: 14, sty: LoadTheme("kitt")}
	m.finishMCPLoad(mcpPanelLoadedMsg{panel: panel, raw: raw})
	m.handleMCPMouse(tea.MouseMsg{Action: tea.MouseActionPress, Button: tea.MouseButtonWheelDown, Ctrl: true})
	if editor.buffer.left == 0 {
		t.Fatal("Ctrl+wheel did not scroll the editor horizontally")
	}
	m.handleMCPMouse(tea.MouseMsg{Action: tea.MouseActionPress, Button: tea.MouseButtonWheelDown})
	if editor.buffer.top.line == 0 {
		t.Fatal("wheel did not scroll the editor vertically")
	}
	m.handleMCPPanelKey(tea.KeyMsg{Type: tea.KeyCtrlA})
	if sel := editor.buffer.selection(); sel == nil || editor.buffer.textRange(sel.start, sel.end) != raw {
		t.Fatal("Ctrl+A did not select the config")
	}
	m.finishIDEClipboard(ideClipboardMsg{screen: editor, paste: true, text: "{}"})
	if got := editor.buffer.fileText(); got != "{}" {
		t.Fatalf("paste did not replace selection: %q", got)
	}
	m.handleMCPPanelKey(tea.KeyMsg{Type: tea.KeyCtrlZ})
	if editor.buffer.fileText() != raw {
		t.Fatal("Undo did not restore the config")
	}
	m.handleMCPPanelKey(tea.KeyMsg{Type: tea.KeyCtrlY})
	if editor.buffer.fileText() != "{}" {
		t.Fatal("Redo did not restore the paste")
	}
}

func TestMCPToolPickerExpandsAndTogglesOneServer(t *testing.T) {
	one, two, other := "mcp_test_one", "mcp_test_two", "mcp_other_tool"
	p := &toolPicker{items: []manageableTool{
		{label: "server", group: []manageableTool{{id: one}, {id: two}}},
		{label: "other", group: []manageableTool{{id: other}}},
	}, changed: make(map[string]config.ToolPermission)}
	m := &Model{toolPicker: p, height: 16}
	p.setPermission(other, config.ToolSafe)
	m.handleToolPickerKey(tea.KeyMsg{Type: tea.KeyEnter})
	if len(p.items) != 4 || p.items[1].id != one {
		t.Fatal("server did not expand")
	}
	m.handleToolPickerKey(tea.KeyMsg{Type: tea.KeySpace, Runes: []rune(" ")})
	if p.draft.ToolPermission(one) != config.ToolDefault || p.draft.ToolPermission(two) != config.ToolDefault {
		t.Fatal("server toggle did not enable its tools")
	}
	m.handleToolPickerKey(tea.KeyMsg{Type: tea.KeySpace, Runes: []rune(" ")})
	if p.draft.ToolPermission(one) != config.ToolDisabled || p.draft.ToolPermission(two) != config.ToolDisabled ||
		p.draft.ToolPermission(other) != config.ToolSafe {
		t.Fatal("toggle affected the wrong server")
	}
	m.handleToolPickerKey(tea.KeyMsg{Type: tea.KeyLeft})
	if len(p.items) != 2 {
		t.Fatal("server did not collapse")
	}
}

func TestIPhoneToolReportsStayAheadOfTheCurrentReply(t *testing.T) {
	old := iphoneMode.Load()
	iphoneMode.Store(true)
	t.Cleanup(func() { iphoneMode.Store(old) })
	m := &Model{agentTurns: map[string]*agentTurnState{"Rita": {}}}
	previous, current, other := &AIMsgItem{}, &AIMsgItem{}, &AIMsgItem{}
	report, second := &ToolCallItem{}, &ToolCallItem{}
	m.items = append(m.items, previous)
	m.appendAIItem("Rita", current)
	m.appendAIItem("Gary", other)
	m.appendToolItem("Rita", report)
	m.appendToolItem("Rita", second)
	want := []ChatItem{previous, report, second, current, other}
	for index, item := range want {
		if m.items[index] != item {
			t.Fatalf("unexpected report order at position %d", index)
		}
	}
}

func TestMCPSetupValidatesLocallyAndReturnsToUntouchedEditor(t *testing.T) {
	const raw = `{"mcpServers":{"existing":{"command":"keep"}}}`
	editor := &ideScreen{ctx: context.Background()}
	panel := &mcpPanel{editor: editor, results: viewport.New(80, 10)}
	m := &Model{mcpPanel: panel, width: 80, height: 16, sty: LoadTheme("kitt")}
	m.finishMCPLoad(mcpPanelLoadedMsg{panel: panel, raw: raw})
	report := panel.report
	m.handleMCPPanelKey(tea.KeyMsg{Type: tea.KeyCtrlN})
	if panel.editor == editor || panel.setup == nil {
		t.Fatal("setup did not create its own editor")
	}
	m.finishIDEClipboard(ideClipboardMsg{screen: panel.editor, paste: true, text: `{"new":{"url":"https://example.test"}}`})
	if cmd := m.handleMCPPanelKey(tea.KeyMsg{Type: tea.KeyCtrlS}); cmd != nil || panel.setup.candidate == "" {
		t.Fatal("local validation did not make a review without running a command")
	}
	if strings.Contains(panel.setup.candidate, "existing") {
		t.Fatal("review included an unrelated server")
	}
	m.handleMCPPanelKey(tea.KeyMsg{Type: tea.KeyCtrlE})
	if panel.setup.candidate != "" || !strings.Contains(panel.editor.buffer.fileText(), "example.test") {
		t.Fatal("did not reopen the draft for local edits")
	}
	m.handleMCPPanelKey(tea.KeyMsg{Type: tea.KeyEsc})
	if panel.setup != nil || panel.editor != editor || panel.editor.buffer.fileText() != raw || panel.report != report {
		t.Fatal("leaving setup changed the original editor or tool list")
	}
}
