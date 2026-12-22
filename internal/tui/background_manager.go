package tui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

func (c *backgroundChat) status() string {
	switch {
	case c.done:
		return uiText("background_status_finished")
	case c.queued:
		return uiText("background_status_queued")
	}
	switch req := c.request.(type) {
	case confirmReqMsg:
		if req.toolName != "scheduled_run" {
			return fmt.Sprintf(uiText("background_status_tool_approval"), PrettyToolName(req.toolName))
		}
		return uiText("background_status_approval")
	case dispatchReqMsg:
		return uiText("background_status_approval")
	case clarifyReqMsg, termInputReqMsg:
		return uiText("background_status_input")
	}
	if c.activeAI != nil {
		if c.activeAI.Content != "" {
			return uiText("background_status_replying")
		}
		return uiText("background_status_thinking")
	}
	if len(c.subagents) > 0 {
		return fmt.Sprintf(uiText("background_status_subagents"), len(c.subagents))
	}
	for i := len(c.items) - 1; i >= 0; i-- {
		if tool, ok := c.items[i].(*ToolCallItem); ok && tool.Status == ToolStatusRunning {
			return fmt.Sprintf(uiText("background_status_tool"), tool.PrettyName)
		}
	}
	return uiText("background_status_running")
}

func (m *Model) backgroundCounts() (running, waiting, queued int) {
	for _, chat := range m.backgroundChats {
		switch {
		case chat.done:
		case chat.queued:
			queued++
		case chat.request != nil:
			waiting++
		default:
			running++
		}
	}
	return running, waiting, queued
}

func (m *Model) backgroundIndicator(width int) string {
	running, waiting, queued := m.backgroundCounts()
	if running+waiting+queued == 0 {
		return ""
	}
	shortcut := uiText("background_chat_shortcut")
	counts := fmt.Sprintf(uiText("background_counts"), running, waiting, queued)
	text := counts + " · " + shortcut
	if lipgloss.Width(text) > width {
		text = strings.Join(wrapPlainLine(counts, width), "\n") + "\n" + TruncateANSI(shortcut, width, "…")
	}
	return m.sty.ToastWarn.Render(text)
}

func (m *Model) openBackgroundManager() {
	m.backgroundManagerCursor = m.backgroundChatIndex
	m.overlay = overlayBackground
}

func (m *Model) backgroundManagerKey(key tea.KeyMsg) tea.Cmd {
	if key.Paste {
		return nil
	}
	cursor := min(m.backgroundManagerCursor, len(m.backgroundChats))
	switch key.String() {
	case "esc", "ctrl+x":
		m.overlay = overlayNone
	case "up", "k":
		m.backgroundManagerCursor = max(0, cursor-1)
	case "down", "j":
		m.backgroundManagerCursor = min(len(m.backgroundChats), cursor+1)
	case "home":
		m.backgroundManagerCursor = 0
	case "end":
		m.backgroundManagerCursor = len(m.backgroundChats)
	case "enter":
		m.backgroundChatIndex = cursor
		m.overlay = overlayNone
	}
	return nil
}

func (m *Model) renderBackgroundManager(w, h int) string {
	rows := []string{uiText("background_foreground_chat")}
	for _, chat := range m.backgroundChats {
		row := chat.status() + " · " + chat.title
		if chat.agent != "" && !strings.Contains(chat.title, chat.agent) {
			row += " · " + chat.agent
		}
		if chat.prompt != "" {
			row += " · " + chat.prompt
		}
		rows = append(rows, row)
	}
	running, waiting, queued := m.backgroundCounts()
	return m.renderOverlayModal(uiText("background_manager_title"), fmt.Sprintf(uiText("background_counts"), running, waiting, queued), rows,
		min(m.backgroundManagerCursor, len(rows)-1), uiText("background_manager_controls"), w, h)
}
