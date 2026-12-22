package tui

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/rock-lab/fedlite/internal/mcp"
)

type mcpPanel struct {
	editor        *ideScreen
	results       viewport.Model
	team          string
	teamDir       string
	setup         *mcpSetup
	savedRevision uint64
	status        string
	report        string
	showTools     bool
	loaded        bool
	confirmClose  bool
	cancel        context.CancelFunc
}

type mcpPanelLoadedMsg struct {
	panel   *mcpPanel
	raw     string
	team    string
	teamDir string
	setup   bool
	tools   []mcp.BoundTool
	err     error
}

type mcpPanelDoneMsg struct {
	panel   *mcpPanel
	saved   bool
	refresh bool
	tools   []mcp.BoundTool
	err     error
}

func (m *Model) loadMCPAfterUnlock() tea.Cmd {
	orch := m.orch
	load := func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := orch.InitMCP(ctx, true); err != nil {
			return cmdOutputMsg{title: "MCP", text: uiText("load_failed") + err.Error()}
		}
		return nil
	}
	if m.pendingInitialPrompt == "" || m.mode == modeOnboarding {
		return load
	}
	prompt := m.pendingInitialPrompt
	m.pendingInitialPrompt = ""
	return tea.Sequence(load, func() tea.Msg {
		return initialPromptMsg{prompt: prompt}
	})
}

func (m *Model) openMCPPanel(setup bool) tea.Cmd {
	panel := &mcpPanel{editor: &ideScreen{ctx: context.Background()}, results: viewport.New(0, 0), status: uiText("loading_configuration")}
	m.mcpPanel = panel
	m.overlay = overlayMCP
	m.resizeMCPPanel(m.width, m.height)
	paths, manager := m.orch.Paths.Snapshot(), m.orch.MCP
	return func() tea.Msg {
		raw, err := manager.LoadConfigRawForTeam(paths.TeamDir())
		return mcpPanelLoadedMsg{panel: panel, raw: raw, tools: manager.AllTools(), err: err, team: paths.TeamName(), teamDir: paths.TeamDir(), setup: setup}
	}
}

func (m *Model) finishMCPLoad(msg mcpPanelLoadedMsg) {
	panel := m.mcpPanel
	if panel != msg.panel {
		return
	}
	panel.team, panel.teamDir = msg.team, msg.teamDir
	panel.report = mcpToolReport(msg.tools)
	panel.updateResults()
	if msg.err != nil {
		panel.status = uiText("load_failed") + msg.err.Error()
		return
	}
	buffer, err := (ideDiskFile{text: msg.raw, exists: true}).openBuffer(ideFileLimit())
	if err != nil {
		panel.status = err.Error()
		return
	}
	buffer.hardWrap = true
	panel.editor.buffer = buffer

	panel.loaded = true
	panel.status = ""
	if msg.setup {
		m.beginMCPSetup()
	}
}

func (m *Model) resizeMCPPanel(w, h int) {
	if panel := m.mcpPanel; panel != nil {
		panel.results.Width = max(1, w-1)
		panel.results.Height = max(1, h-6)
		panel.updateResults()
	}
}

func (p *mcpPanel) updateResults() {
	report := p.report
	if p.setup != nil && p.setup.candidate != "" {
		report = p.setup.candidate
	}
	p.results.SetContent(ansi.Hardwrap(report, max(1, p.results.Width), true))
}

func (m *Model) handleMCPPanelKey(msg tea.KeyMsg) tea.Cmd {
	panel := m.mcpPanel
	if panel.setup != nil {
		if cmd, handled := m.handleMCPSetupKey(msg); handled {
			return cmd
		}
	}
	switch msg.String() {
	case "esc":
		if panel.cancel != nil {
			panel.cancel()
			panel.status = uiText("canceling")
			return nil
		}
		if panel.loaded && panel.editor.buffer.revision != panel.savedRevision && !panel.confirmClose {
			panel.status = uiText("unsaved_edits_press_esc_again")
			panel.confirmClose = true
			return nil
		}
		m.mcpPanel, m.overlay = nil, overlayNone
		m.syncLayout()
		return nil

	case "ctrl+n":
		m.beginMCPSetup()
		return nil

	case "ctrl+t":
		panel.confirmClose = false
		panel.showTools = !panel.showTools
		return nil

	case "ctrl+s", "ctrl+r":
		if !panel.loaded || panel.cancel != nil || panel.editor.pending {
			return nil
		}
		panel.confirmClose = false
		return m.saveMCPPanel(msg.String() == "ctrl+r")
	}

	panel.confirmClose = false
	if panel.showTools || (panel.setup != nil && panel.setup.candidate != "") {
		var cmd tea.Cmd
		panel.results, cmd = panel.results.Update(msg)
		return cmd
	}
	if !panel.loaded || panel.cancel != nil || panel.editor.pending {
		return nil
	}
	editor := panel.editor
	editor.message = ""
	b := editor.buffer
	width, rows := m.mcpEditorSize()
	if b.moveForKey(msg, width, rows) {
		b.manualScroll = false
		return nil
	}
	var insert string
	switch msg.String() {
	case "ctrl+a":
		b.anchor, b.marked = idePoint{}, true
		b.row = len(b.lines) - 1
		b.col = len(b.lines[b.row].text)
	case "ctrl+c", "ctrl+x", "ctrl+v":
		return m.ideClipboard(editor, msg.Type)
	case "ctrl+z", "ctrl+y":
		if !b.applyHistory(msg.Type == tea.KeyCtrlY) {
			editor.message = uiText("no_more_edits")
		}
	case "backspace", "delete":
		b.deleteAtCursor(msg.Type == tea.KeyBackspace)
	case "enter":
		insert = "\n"
	case "tab", "shift+tab":
		if b.selection() != nil || msg.Type == tea.KeyShiftTab {
			b.indent(msg.Type == tea.KeyShiftTab)
		} else {
			insert = "\t"
		}
	default:
		if msg.Type == tea.KeyRunes || msg.Type == tea.KeySpace {
			insert = string(msg.Runes)
		}
	}
	if insert != "" && !b.insert(insert, width, false) {
		editor.message = uiText("edit_exceeds_the_buffer_limit")
	}
	b.manualScroll = false
	return nil
}

func (m *Model) mcpEditorSize() (width, rows int) {
	return max(1, m.width-m.mcpPanel.editor.buffer.gutterWidth()), max(1, m.height-6)
}

func (m *Model) handleMCPMouse(msg tea.MouseMsg) tea.Cmd {
	panel := m.mcpPanel
	if panel.showTools || (panel.setup != nil && panel.setup.candidate != "") {
		var cmd tea.Cmd
		panel.results, cmd = panel.results.Update(msg)
		return cmd
	}
	if !panel.loaded || panel.cancel != nil || panel.editor.pending {
		return nil
	}
	event := tea.MouseEvent(msg)
	width, rows := m.mcpEditorSize()
	if !event.IsWheel() {
		panel.editor.selectEditorText(event, m.width, rows, 2)
		return nil
	}
	if event.Action != tea.MouseActionRelease {
		delta := 3
		if event.Button == tea.MouseButtonWheelUp || event.Button == tea.MouseButtonWheelLeft {
			delta = -3
		}
		b := panel.editor.buffer
		if event.Ctrl || event.Button == tea.MouseButtonWheelLeft || event.Button == tea.MouseButtonWheelRight {
			b.scrollHorizontal(delta*3, width, rows)
		} else {
			b.scrollVertical(delta, width, rows)
		}
	}
	return nil
}

func (m *Model) saveMCPPanel(refresh bool) tea.Cmd {
	panel := m.mcpPanel
	raw := panel.editor.buffer.fileText()
	orch := m.orch
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	panel.cancel = cancel
	panel.status = uiText("saving_configuration")
	if refresh {
		panel.status = uiText("saving_and_querying_mcp_servers")
	}
	return func() tea.Msg {
		defer cancel()
		result := mcpPanelDoneMsg{panel: panel, refresh: refresh}
		if ctx.Err() != nil {
			result.err = ctx.Err()
			return result
		}
		if err := orch.MCP.SaveConfigRawForTeam(panel.teamDir, raw); err != nil {
			result.err = err
			return result
		}
		result.saved = true
		if refresh {
			result.tools, result.err = orch.MCP.LoadToolsForTeam(ctx, panel.teamDir, true)
		}
		return result
	}
}

func (m *Model) finishMCPSave(msg mcpPanelDoneMsg) {
	panel := m.mcpPanel
	if panel != msg.panel {
		return
	}
	panel.cancel = nil
	if !msg.saved {
		panel.status = uiText("save_failed") + msg.err.Error()
		panel.showTools = false
		return
	}
	panel.savedRevision = panel.editor.buffer.revision
	panel.status = uiText("saved_ctrl_r_applies_the")
	if msg.refresh {
		panel.report = mcpToolReport(msg.tools)
		panel.status = uiText("saved_and_refreshed")
		if msg.err != nil {
			panel.report = uiText("refresh_issues") + msg.err.Error() + "\n\n" + panel.report
			panel.status = uiText("saved_see_refresh_issues_under")
		}
		panel.report = cleanMCPText(panel.report)
		panel.showTools = true
		panel.updateResults()
		panel.results.GotoTop()
	}
}

func (m *Model) renderMCPPanel(w int) string {
	panel := m.mcpPanel
	if panel.setup != nil {
		return m.renderMCPSetup(w)
	}
	tab := "JSON"
	var body string
	if panel.showTools {
		tab, body = uiText("tools"), panel.results.View()
	} else if panel.loaded {
		_, rows := m.mcpEditorSize()
		body = strings.Join(panel.editor.buffer.render(m.sty, w, rows, panel.editor.buffer.selection()), "\n")
	}
	title := uiText("mcp") + tab
	if panel.team != "" {
		title += " · " + panel.team
	}
	if panel.loaded && panel.editor.buffer.revision != panel.savedRevision {
		title += uiText("mcp_unsaved")
	}
	status := panel.status
	if panel.editor.message != "" {
		status = panel.editor.message
	}
	return strings.Join([]string{
		m.rollLine("mcp.title", oneLine(cleanMCPText(title)), w, false), "", body,
		m.rollLine("mcp.status", oneLine(cleanMCPText(status)), w, false),
		uiText("mcp_setup_panel_keys"),
		uiText("mcp_save_keys"),
	}, "\n")
}

func mcpToolReport(tools []mcp.BoundTool) string {
	if len(tools) == 0 {
		return uiText("mcp_no_tools")
	}
	slices.SortFunc(tools, func(a, b mcp.BoundTool) int {
		if a.ServerName != b.ServerName {
			return strings.Compare(a.ServerName, b.ServerName)
		}
		return strings.Compare(a.RemoteName, b.RemoteName)
	})
	var report strings.Builder
	fmt.Fprintf(&report, uiText("d_tools"), len(tools))
	var server string
	for _, tool := range tools {
		if server != tool.ServerName {
			server = tool.ServerName
			fmt.Fprintf(&report, "\n%s\n", server)
		}
		desc, _, _ := strings.Cut(tool.Description, "\n\nParameters:")
		desc = strings.TrimPrefix(desc, "["+server+" MCP] ")
		fmt.Fprintf(&report, "  %s", tool.RemoteName)
		if desc != "" && desc != tool.RemoteName {
			fmt.Fprintf(&report, " — %s", desc)
		}
		report.WriteByte('\n')
	}
	return cleanMCPText(report.String())
}

func cleanMCPText(s string) string {
	return strings.Map(func(r rune) rune {
		if r != '\n' && unicode.IsControl(r) {
			return -1
		}
		return r
	}, ansi.Strip(s))
}
