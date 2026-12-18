package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/rock-lab/fedlite/internal/llm"
	"github.com/rock-lab/fedlite/internal/mcp"
)

type mcpSetup struct {
	original  *ideScreen
	candidate string
}

type mcpSetupDraftMsg struct {
	panel     *mcpPanel
	candidate string
	err       error
}

type mcpSetupAppliedMsg struct {
	panel *mcpPanel
	raw   string
	tools []mcp.BoundTool
	err   error
}

func (m *Model) beginMCPSetup() {
	panel := m.mcpPanel
	if panel == nil || !panel.loaded || panel.cancel != nil || panel.editor.pending {
		return
	}
	if panel.editor.buffer.revision != panel.savedRevision {
		panel.status = uiText("mcp_setup_save_edits")
		return
	}
	editor, err := (ideDiskFile{exists: true}).openBuffer(ideFileLimit())
	if err != nil {
		panel.status = err.Error()
		return
	}
	editor.hardWrap = true
	panel.setup = &mcpSetup{original: panel.editor}
	panel.editor = &ideScreen{ctx: context.Background(), buffer: editor}
	panel.showTools, panel.confirmClose = false, false
	panel.status = uiText("mcp_setup_paste")
}

func (m *Model) handleMCPSetupKey(key tea.KeyMsg) (tea.Cmd, bool) {
	panel := m.mcpPanel
	if key.String() == "esc" {
		switch {
		case panel.cancel != nil:
			panel.cancel()
			panel.status = uiText("canceling")
		case panel.setup.candidate != "":
			panel.setup.candidate = ""
			panel.status = uiText("mcp_setup_paste")
		default:
			panel.editor, panel.setup = panel.setup.original, nil
			panel.status = ""
		}
		return nil, true
	}
	if panel.cancel != nil || panel.editor.pending {
		return nil, true
	}
	if panel.setup.candidate != "" {
		switch key.String() {
		case "ctrl+r":
			return m.applyMCPSetup(), true
		case "ctrl+e":
			buffer, err := (ideDiskFile{text: panel.setup.candidate, exists: true}).openBuffer(ideFileLimit())
			if err != nil {
				panel.status = err.Error()
				return nil, true
			}
			buffer.hardWrap = true
			panel.editor.buffer = buffer
			panel.setup.candidate = ""
			panel.status = uiText("mcp_setup_edit_draft")
			return nil, true
		}
		var cmd tea.Cmd
		panel.results, cmd = panel.results.Update(key)
		return cmd, true
	}
	switch key.String() {
	case "ctrl+s":
		candidate, err := mcp.PrepareImport(panel.editor.buffer.fileText())
		m.finishMCPSetupDraft(mcpSetupDraftMsg{panel, candidate, err})
		return nil, true
	case "ctrl+g":
		return m.draftMCPSetup(), true
	case "ctrl+n", "ctrl+t", "ctrl+r":
		return nil, true
	}
	return nil, false
}

func (m *Model) draftMCPSetup() tea.Cmd {
	panel := m.mcpPanel
	text := strings.TrimSpace(panel.editor.buffer.fileText())
	panel.editor.message = ""
	switch {
	case text == "":
		panel.status = uiText("mcp_setup_paste")
		return nil
	case len(text) > 16000:
		panel.status = uiText("mcp_setup_notes_too_long")
		return nil
	case strings.ContainsAny(text, "{}") || strings.Contains(text, "```") || looksLikeMCPSecret(text):
		panel.status = uiText("mcp_setup_notes_only")
		return nil
	}

	client, keys := m.orch.LLMClient, m.orch.Keystore
	agent, team := m.orch.ActiveAgent(), panel.teamDir
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	panel.cancel = cancel
	panel.status = uiText("mcp_setup_drafting")
	return func() tea.Msg {
		defer cancel()
		filter, err := keys.ManagedSecretFilter(team)
		if err != nil || filter.Contains(text) {
			return mcpSetupDraftMsg{panel: panel, err: errors.New(uiText("mcp_setup_notes_only"))}
		}
		model, endpoint, auth := client.ResolveEndpoint(agent)
		response, err := client.Invoke(ctx, llm.ChatRequest{
			Model: model, BaseURL: endpoint, APIKey: auth, MaxOutputTokens: 2000,
			Messages: []llm.Message{
				{Role: llm.RoleSystem, Content: "Convert the supplied MCP install notes into one JSON object with mcpServers and named server definitions. Use only explicit inputs. A local definition uses command, args, and optionally env. A remote definition uses url, optional type (sse or http), and optional headers. Never invent commands, endpoints or credentials. Do not output credential values. If required details are missing, return an empty mcpServers object. Output JSON only."},
				{Role: llm.RoleUser, Content: text},
			},
		})
		msg := mcpSetupDraftMsg{panel: panel}
		switch {
		case ctx.Err() != nil:
			msg.err = ctx.Err()
		case err != nil || response.OutputLimitReached || len(response.ToolCalls) != 0:
			msg.err = errors.New(uiText("mcp_setup_draft_failed"))
		default:
			msg.candidate, msg.err = mcp.PrepareImport(response.Content)
		}
		return msg
	}
}

func looksLikeMCPSecret(text string) bool {
	text = strings.ToLower(text)
	for _, marker := range []string{"api_key", "api-key", "api key:", "token=", "token:", "secret=", "password=", "authorization:", "bearer ", "sk-", "sk_", "-----begin"} {
		if strings.Contains(text, marker) {
			return true
		}
	}
	return false
}

func (m *Model) finishMCPSetupDraft(msg mcpSetupDraftMsg) {
	panel := m.mcpPanel
	if panel != msg.panel || panel.setup == nil {
		return
	}
	panel.cancel = nil
	panel.editor.message = ""
	if msg.err != nil {
		panel.status = msg.err.Error()
		return
	}
	panel.setup.candidate = msg.candidate
	panel.updateResults()
	panel.results.GotoTop()
	panel.status = uiText("mcp_setup_review")
}

func (m *Model) applyMCPSetup() tea.Cmd {
	panel := m.mcpPanel
	manager, team, candidate := m.orch.MCP, panel.teamDir, panel.setup.candidate
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	panel.cancel = cancel
	panel.status = uiText("saving_and_querying_mcp_servers")
	return func() tea.Msg {
		defer cancel()
		raw, err := manager.AddServers(ctx, team, candidate)
		result := mcpSetupAppliedMsg{panel: panel, raw: raw, err: err}
		if err == nil {
			result.tools, result.err = manager.LoadToolsForTeam(ctx, team, true)
		}
		return result
	}
}

func (m *Model) finishMCPSetupApply(msg mcpSetupAppliedMsg) {
	panel := m.mcpPanel
	if panel != msg.panel || panel.setup == nil {
		return
	}
	panel.cancel = nil
	if msg.raw == "" {
		panel.status = uiText("save_failed") + msg.err.Error()
		return
	}
	panel.editor, panel.setup = panel.setup.original, nil
	buffer, err := (ideDiskFile{text: msg.raw, exists: true}).openBuffer(ideFileLimit())
	if err == nil {
		buffer.hardWrap = true
		panel.editor.buffer = buffer
		panel.savedRevision = buffer.revision
	} else {
		panel.loaded = false
	}
	m.finishMCPSave(mcpPanelDoneMsg{panel: panel, saved: true, refresh: true, tools: msg.tools, err: msg.err})
	if err != nil {
		panel.status = fmt.Sprintf(uiText("mcp_setup_saved_close"), err)
	}
}

func (m *Model) renderMCPSetup(w int) string {
	panel := m.mcpPanel
	title := uiText("mcp_setup_title") + " · " + panel.team
	keys, extra := uiText("mcp_setup_input_keys"), uiText("mcp_setup_ai_privacy")
	status := panel.status
	if panel.editor.message != "" {
		status = panel.editor.message
	}
	body := ""
	if panel.setup.candidate != "" {
		title = uiText("mcp_setup_review_title") + " · " + panel.team
		keys, extra = uiText("mcp_setup_review_keys"), uiText("mcp_setup_review_notice")
		body = panel.results.View()
	} else {
		_, rows := m.mcpEditorSize()
		body = strings.Join(panel.editor.buffer.render(m.sty, w, rows, panel.editor.buffer.selection()), "\n")
	}
	return strings.Join([]string{
		m.rollLine("mcp.setup.title", oneLine(cleanMCPText(title)), w, false), "", body,
		m.rollLine("mcp.setup.status", oneLine(cleanMCPText(status)), w, false),
		m.rollLine("mcp.setup.keys", keys, w, false), m.rollLine("mcp.setup.extra", extra, w, false),
	}, "\n")
}
