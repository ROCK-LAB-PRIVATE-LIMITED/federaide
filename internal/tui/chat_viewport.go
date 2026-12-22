package tui

import (
	"strings"

	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// The alternate-screen chat owns its transcript so each resize can reflow it.
type chatViewport struct {
	model      viewport.Model
	followTail bool
	dirty      bool
	width      int
	chatWidth  int
	alignment  string
	screenTop  int
	visible    []string
	overflow   map[int]chatOverflowRow
}

func newChatViewport() *chatViewport {
	vp := viewport.New(80, 20)
	vp.MouseWheelEnabled = true
	vp.MouseWheelDelta = 3
	return &chatViewport{model: vp, followTail: true, dirty: true}
}

func (m *Model) updateChatViewport(msg tea.Msg, previousCount int, previousExpanded bool, previousTheme string) {
	vp := m.chatViewport
	if m.pendingClearBeforeFlush {
		m.pendingClearBeforeFlush = false
		vp.followTail = true
		vp.dirty = true
	}
	if len(m.items) != previousCount || m.expanded != previousExpanded || m.sty.ThemeName != previousTheme {
		vp.dirty = true
	}
	switch msg.(type) {
	case aiStartMsg, aiDeltaMsg, thoughtMsg, aiEndMsg, turnEndMsg,
		toolCallMsg, toolPreviewMsg, terminalFileChangesMsg, ideExternalMsg, toolResultMsg, toolErrorMsg, logMsg, reindexDoneMsg,
		confirmReqMsg, termInputReqMsg:
		vp.dirty = true
	case tea.KeyMsg:
		// Answering or deferring a prompt can change an existing tool card.
		vp.dirty = vp.dirty || len(m.activeTools) > 0
	}
}

func (m *Model) scrollChatViewport(msg tea.KeyMsg) bool {
	vp := m.chatViewport
	switch msg.String() {
	case "pgup", "ctrl+u":
		vp.model.HalfPageUp()
	case "pgdown", "ctrl+d":
		vp.model.HalfPageDown()
	case "esc":
		vp.followTail = true
		m.compOpen = false
		m.compNavigated = false
		m.syncLayout()
		return true
	case "end":
		if m.activeInputValue() != "" {
			return false
		}
		vp.followTail = true
		return true
	default:
		return false
	}
	vp.followTail = vp.model.AtBottom()
	return true
}

func (m *Model) renderChatViewport() string {
	vp := m.chatViewport
	vp.visible = nil
	w, h := max(1, m.width), max(1, m.height)
	if m.overlay != overlayNone {
		return m.renderOverlayWithActivity(w, h)
	}

	bottom := fitLines(m.renderBottomArea(), w)
	if len(bottom) >= h {
		return strings.Join(bottom[len(bottom)-h:], "\n")
	}
	top := fitLines(m.renderHeader(), w)
	headerRows := max(0, h-len(bottom)-3)
	if len(top) > headerRows {
		switch headerRows {
		case 0:
			// Keep at least one header row when the composer leaves room.
			top = top[:min(1, h-len(bottom)-1)]
		case 1:
			top = top[:1]
		default:
			top = append(top[:headerRows-1], top[len(top)-1])
		}
	}
	vp.model.Width = w
	vp.model.Height = h - len(top) - len(bottom)
	chatWidth, alignment := GetChatWidthPercent(), GetChatAlignment()
	if vp.dirty || vp.width != w || vp.chatWidth != chatWidth || vp.alignment != alignment {
		var blocks []string
		rowIndex := 0
		clear(vp.overflow)
		for index := 0; index < len(m.items); {
			it, end := chatDisplayItem(m.items, index)
			index = end
			rendered := it.Render(m.sty, w, m.expanded)
			if strings.TrimSpace(rendered) != "" {
				if item, ok := it.(chatOverflowItem); ok {
					for _, row := range item.overflowRows() {
						if vp.overflow == nil {
							vp.overflow = make(map[int]chatOverflowRow)
						}
						vp.overflow[rowIndex+row.offset] = row
					}
				}
				blocks = append(blocks, rendered)
				rowIndex += strings.Count(rendered, "\n") + 2
			}
		}
		vp.model.SetContent(strings.Join(blocks, "\n\n"))
		vp.width, vp.chatWidth, vp.alignment = w, chatWidth, alignment
		vp.dirty = false
	}

	if vp.followTail {
		vp.model.GotoBottom()
	} else {
		vp.model.SetYOffset(vp.model.YOffset)
		if vp.model.AtBottom() {
			vp.followTail = true
		} else if vp.model.Height > 1 {
			vp.model.Height--
			palette := m.sty.Palette
			jump := lipgloss.NewStyle().
				Foreground(lipgloss.Color(ContrastInk(palette.Primary, palette.OnPrimary, palette.FgBase))).
				Background(lipgloss.Color(palette.Primary)).
				Padding(0, 1).
				Bold(true).
				Render(uiText("jump_to_latest_esc"))
			bottom = append([]string{m.rollLine("follow-chat", jump, w, false)}, bottom...)
		}
	}

	vp.screenTop = len(top)
	vp.visible = fitLines(vp.model.View(), w)
	for i := range vp.visible {
		if row, ok := vp.overflow[vp.model.YOffset+i]; ok {
			vp.visible[i] = m.rollChatRow(row, false)
		}
	}
	lines := append(top, vp.visible...)
	return strings.Join(append(lines, bottom...), "\n")
}

func fitLines(s string, width int) []string {
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		if lipgloss.Width(line) > width {
			lines[i] = TruncateANSI(line, width, "…")
		}
	}
	return lines
}
