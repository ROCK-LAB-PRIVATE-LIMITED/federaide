package tui

import (
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/rock-lab/fedlite/internal/react"
	"github.com/rock-lab/fedlite/internal/session"
)

type openBackgroundChatMsg struct {
	session *session.SessionManager
	title   string
	prompt  string
	agent   string
	queued  bool
	send    func(string) bool
}

type startBackgroundChatMsg struct{ session *session.SessionManager }
type closeBackgroundChatMsg struct{ session *session.SessionManager }

type backgroundChat struct {
	nativeChatScrollback
	session       *session.SessionManager
	title         string
	prompt        string
	agent         string
	send          func(string) bool
	items         []ChatItem
	activeAI      *AIMsgItem
	subagents     map[uint64]react.SubagentProgress
	queued        bool
	expanded      bool
	input         textarea.Model
	requestInput  textarea.Model
	secretInput   textinput.Model
	inputVisible  bool
	done          bool
	request       any
	clarifyCursor int
	scroll        int
}

func (h *Hooks) OpenBackgroundChat(sm *session.SessionManager, title, prompt, agent string, queued bool, send func(string) bool) react.Hooks {
	h.send(openBackgroundChatMsg{sm, title, prompt, agent, queued, send})
	return &Hooks{hookQueue: h.hookQueue, session: sm, background: true}
}

func (h *Hooks) StartBackgroundChat(sm *session.SessionManager) {
	h.send(startBackgroundChatMsg{sm})
}

func (h *Hooks) CloseBackgroundChat(sm *session.SessionManager) {
	h.send(closeBackgroundChatMsg{sm})
}

func (m *Model) backgroundChatFor(sm *session.SessionManager) *backgroundChat {
	for _, chat := range m.backgroundChats {
		if chat.session == sm {
			return chat
		}
	}
	return nil
}

func (m *Model) activeBackgroundChat() *backgroundChat {
	if m.backgroundChatIndex < 1 || m.backgroundChatIndex > len(m.backgroundChats) {
		return nil
	}
	return m.backgroundChats[m.backgroundChatIndex-1]
}

func (m *Model) openBackgroundChat(event openBackgroundChatMsg) {
	// Completed transcripts are persisted by the runner. Keep only a small
	// recent set in the switcher, especially on iSH.
	completed := 0
	for i := len(m.backgroundChats) - 1; i >= 0; i-- {
		if !m.backgroundChats[i].done {
			continue
		}
		completed++
		if completed > 4 && m.backgroundChatIndex != i+1 {
			copy(m.backgroundChats[i:], m.backgroundChats[i+1:])
			m.backgroundChats[len(m.backgroundChats)-1] = nil
			m.backgroundChats = m.backgroundChats[:len(m.backgroundChats)-1]
			if m.backgroundChatIndex > i+1 {
				m.backgroundChatIndex--
			}
			if m.backgroundManagerCursor > i+1 {
				m.backgroundManagerCursor--
			}
		}
	}
	chat := &backgroundChat{
		session: event.session, title: backgroundText(event.title), prompt: schedulePromptPreview(event.prompt), agent: backgroundText(event.agent),
		send: event.send, queued: event.queued, expanded: m.expanded,
	}
	if !chat.queued {
		chat.initInputs()
	}
	chat.add(&UserMsgItem{Author: chat.title, Text: backgroundText(event.prompt)})
	m.backgroundChats = append(m.backgroundChats, chat)
}

func (c *backgroundChat) initInputs() {
	c.input, c.requestInput = newBackgroundInput(), newBackgroundInput()
	c.secretInput = textinput.New()
	c.secretInput.EchoMode = textinput.EchoPassword
	c.secretInput.CharLimit = 8192
}

func newBackgroundInput() textarea.Model {
	input := textarea.New()
	input.Prompt = "> "
	input.ShowLineNumbers = false
	input.SetHeight(2)
	input.CharLimit = 8192
	return input
}

func (c *backgroundChat) composer() *textarea.Model {
	if c.request != nil {
		return &c.requestInput
	}
	return &c.input
}

func backgroundText(text string) string {
	if len(text) > 8192 {
		text = text[len(text)-8192:]
	}
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, text)
}

func (c *backgroundChat) add(item ChatItem) {
	if len(c.items) == 32 {
		if c.scrollbackHold == c.items[0] {
			c.scrollbackHold = nil
		}
		c.flushedCount = max(0, c.flushedCount-1)
		copy(c.items, c.items[1:])
		c.items = c.items[:31]
	}
	c.items = append(c.items, item)
}

func (c *backgroundChat) finishReply() {
	if c.activeAI != nil {
		c.activeAI.Streaming = false
		c.activeAI.FinishedAt = time.Now()
		c.activeAI = nil
	}
}

func (c *backgroundChat) finish() {
	c.done, c.request = true, nil
	c.subagents = nil
	c.input, c.requestInput, c.secretInput = textarea.Model{}, textarea.Model{}, textinput.Model{}
	c.finishReply()
	for _, item := range c.items {
		if tool, ok := item.(*ToolCallItem); ok && tool.Status == ToolStatusRunning {
			tool.Status, tool.FinishedAt = ToolStatusCanceled, time.Now()
		}
	}
}

func (c *backgroundChat) finishTool(sty Styles, agent, color, name, summary string, status ToolStatus) {
	_, contractorResult := decodeContractorResult(name, summary)
	_, contractorThreads := decodeContractorThreads(name, summary)
	if !contractorResult && !contractorThreads {
		summary = backgroundText(summary)
	}
	for _, item := range c.items {
		if tool, ok := item.(*ToolCallItem); ok && tool.AgentName == agent && tool.ToolName == name && tool.Status == ToolStatusRunning {
			tool.Summary, tool.Status, tool.FinishedAt = summary, status, time.Now()
			return
		}
	}
	tool := NewToolCallItem(sty, agent, color, name, nil, false)
	tool.Summary, tool.Status, tool.FinishedAt = summary, status, time.Now()
	c.add(tool)
}

func (c *backgroundChat) receive(sty Styles, msg tea.Msg) {
	switch event := msg.(type) {
	case aiStartMsg:
		c.finishReply()
		c.activeAI = NewAIMsgItem(sty, event.agent, event.color, "")
		c.add(c.activeAI)
	case aiDeltaMsg:
		if c.activeAI == nil {
			c.activeAI = NewAIMsgItem(sty, event.agent, sty.Palette.Primary, "")
			c.add(c.activeAI)
		}
		c.activeAI.Content = backgroundText(event.fullText)
	case aiEndMsg, turnEndMsg:
		c.finishReply()
	case logMsg:
		for i := len(c.items) - 1; i >= 0; i-- {
			if tool, ok := c.items[i].(*ToolCallItem); ok && tool.AgentName == event.agent && tool.addTerminalLog(event.text) {
				return
			}
		}
		if strings.TrimSpace(event.text) != "" {
			c.add(&SystemLogItem{Source: event.agent, Text: backgroundText(event.text)})
		}
	case toolCallMsg:
		c.finishReply()
		c.add(NewToolCallItem(sty, event.agent, event.color, event.toolName, event.args, false))
	case toolPreviewMsg:
		for _, item := range c.items {
			if tool, ok := item.(*ToolCallItem); ok && tool.AgentName == event.agent && tool.ToolName == event.tool &&
				!isChatItemFinalized(tool) && event.tool != "search_web" {
				tool.preview, tool.cachedFinalOut = event.text, ""
				break
			}
		}
	case toolResultMsg:
		c.finishTool(sty, event.agent, event.color, event.toolName, event.summary, toolResultStatus(event.toolName, event.summary))
	case toolErrorMsg:
		c.finishTool(sty, event.agent, event.color, event.toolName, event.errMsg, ToolStatusError)
	case react.SubagentProgress:
		if event.Phase == react.SubagentDone {
			delete(c.subagents, event.ID)
		} else {
			if c.subagents == nil {
				c.subagents = make(map[uint64]react.SubagentProgress)
			}
			c.subagents[event.ID] = event
		}
	case confirmReqMsg, clarifyReqMsg, dispatchReqMsg, termInputReqMsg:
		if req, ok := event.(confirmReqMsg); ok {
			req, detail := showContractorApprovalDetails(req)
			if detail != "" {
				c.add(&SystemLogItem{Source: req.agent, Text: detail})
			}
			event = req
		}
		c.request = event
		c.clarifyCursor = 0
		c.requestInput.Reset()
		c.secretInput.Reset()
	}
}

func (m *Model) backgroundNavigationAllowed() bool {
	return m.mode != modeUnlock && m.mode != modeOnboarding
}

type iphoneBackgroundView struct {
	chat    *backgroundChat
	manager bool
}

func (m *Model) iphoneBackgroundView() iphoneBackgroundView {
	if !iphoneMode.Load() {
		return iphoneBackgroundView{}
	}
	if m.overlay == overlayBackground {
		return iphoneBackgroundView{manager: true}
	}
	if m.overlay == overlayNone && m.backgroundNavigationAllowed() {
		return iphoneBackgroundView{chat: m.activeBackgroundChat()}
	}
	return iphoneBackgroundView{}
}

func (v iphoneBackgroundView) visible() bool {
	return v.manager || v.chat != nil
}

func (m *Model) iphoneBackgroundClearCmd(previous iphoneBackgroundView) tea.Cmd {
	next := m.iphoneBackgroundView()
	if m.inAltScreen || m.altScreenPending || m.altScreenExiting || m.backgroundClearPending ||
		previous == next || (!previous.visible() && !next.visible()) {
		return nil
	}
	m.backgroundClearPending = true
	return tea.Sequence(clearNativeScrollback, tea.ClearScreen, func() tea.Msg { return backgroundScreenClearedMsg{} })
}

func (m *Model) flushBackgroundUpdate(chat *backgroundChat) tea.Cmd {
	flush := m.flushFinalizedCmd()
	return tea.Batch(flush, m.ensureRollTick(chat.scrollbackHold != nil))
}

func (m *Model) backgroundKey(key tea.KeyMsg) (tea.Cmd, bool) {
	if !m.backgroundNavigationAllowed() || m.overlay != overlayNone {
		return nil, false
	}
	if !key.Paste && !key.Alt && key.Type == tea.KeyCtrlX {
		m.openBackgroundManager()
		return nil, true
	}
	if len(m.backgroundChats) == 0 {
		return nil, false
	}
	if !key.Paste && !key.Alt {
		switch key.String() {
		case "ctrl+n":
			m.backgroundChatIndex = (m.backgroundChatIndex + 1) % (len(m.backgroundChats) + 1)
			return nil, true
		case "ctrl+p":
			m.backgroundChatIndex = (m.backgroundChatIndex + len(m.backgroundChats)) % (len(m.backgroundChats) + 1)
			return nil, true
		}
	}
	chat := m.activeBackgroundChat()
	if chat == nil {
		return nil, false
	}
	if !key.Paste && !key.Alt {
		switch key.String() {
		case "esc":
			m.backgroundChatIndex = 0
			return nil, true
		case "pgup":
			if iphoneMode.Load() {
				return nil, true
			}
			chat.scroll += max(1, m.height/2)
			return nil, true
		case "pgdown":
			if iphoneMode.Load() {
				return nil, true
			}
			chat.scroll = max(0, chat.scroll-max(1, m.height/2))
			return nil, true
		case "up", "down":
			if req, ok := chat.request.(clarifyReqMsg); ok && chat.inputVisible && len(req.options) > 0 && chat.requestInput.Value() == "" {
				if key.Type == tea.KeyUp {
					chat.clarifyCursor = max(0, chat.clarifyCursor-1)
				} else {
					chat.clarifyCursor = min(len(req.options)-1, chat.clarifyCursor+1)
				}
				return nil, true
			}
		case "ctrl+f":
			if !chat.done && !chat.queued {
				chat.inputVisible = !chat.inputVisible
				if chat.inputVisible {
					if request, ok := chat.request.(termInputReqMsg); ok && request.isSecret {
						return chat.secretInput.Focus(), true
					}
					return chat.composer().Focus(), true
				}
				chat.composer().Blur()
				chat.secretInput.Blur()
			}
			return nil, true
		case "ctrl+t":
			if _, confirming := chat.request.(confirmReqMsg); confirming {
				return m.cycleToolMode(), true
			}
		case "ctrl+e":
			if req, ok := chat.request.(confirmReqMsg); ok && !req.detailsShown {
				if detail := contractorApprovalDetails(req); detail != "" {
					req.detailsShown = true
					chat.request = req
					chat.add(&SystemLogItem{Source: req.agent, Text: detail})
					return nil, true
				}
			}
			chat.expanded = !chat.expanded
			if iphoneMode.Load() && chat.flushedCount > 0 {
				chat.flushedCount = 0
				chat.pendingClearBeforeFlush = true
			}
			return nil, true
		case "enter":
			if chat.inputVisible && !chat.done {
				_, clarifying := chat.request.(clarifyReqMsg)
				userMessage := chat.request == nil || clarifying
				if chat.submit() && userMessage {
					m.flashUserBanner()
				}
			}
			return nil, true
		case "ctrl+c":
			if request, ok := chat.request.(termInputReqMsg); ok {
				request.replyCh <- termInputReply{action: "abort"}
				chat.request = nil
				chat.secretInput.Reset()
				chat.requestInput.Reset()
			}
			return nil, true
		case "tab":
			if request, ok := chat.request.(termInputReqMsg); ok {
				request.replyCh <- termInputReply{action: "delegate"}
				chat.request = nil
				chat.secretInput.Reset()
				chat.requestInput.Reset()
				return nil, true
			}
		}
	}
	if !chat.inputVisible || chat.done {
		return nil, true
	}
	if request, ok := chat.request.(termInputReqMsg); ok && request.isSecret {
		var focus tea.Cmd
		if !chat.secretInput.Focused() {
			focus = chat.secretInput.Focus()
		}
		next, cmd := chat.secretInput.Update(key)
		chat.secretInput = next
		return tea.Batch(focus, cmd), true
	}
	input := chat.composer()
	var cmd tea.Cmd
	if !input.Focused() {
		cmd = input.Focus()
	}
	next, updateCmd := input.Update(key)
	*input = next
	return tea.Batch(cmd, updateCmd), true
}

func (c *backgroundChat) submit() bool {
	input := c.composer()
	if request, ok := c.request.(termInputReqMsg); ok {
		text := input.Value()
		if request.isSecret {
			text = c.secretInput.Value()
			c.secretInput.Reset()
		}
		request.replyCh <- termInputReply{action: "send", input: text}
		input.Reset()
		c.request = nil
		return true
	}
	text := strings.TrimSpace(input.Value())
	if text == "" {
		if req, ok := c.request.(clarifyReqMsg); ok && len(req.options) > 0 {
			text = req.options[c.clarifyCursor]
		} else {
			return false
		}
	}
	choice, comment, _ := strings.Cut(text, " ")
	choice = strings.ToLower(choice)
	switch request := c.request.(type) {
	case confirmReqMsg:
		switch choice {
		case "y", "yes", "n", "no":
			request.replyCh <- confirmReply{approved: choice == "y" || choice == "yes", comment: comment}
		case "snooze":
			if request.toolName != "scheduled_run" {
				return false
			}
			request.replyCh <- confirmReply{comment: "snooze"}
		default:
			return false
		}
	case clarifyReqMsg:
		if selected, err := strconv.Atoi(strings.TrimSpace(input.Value())); err == nil && selected > 0 && selected <= len(request.options) {
			text = request.options[selected-1]
		}
		request.replyCh <- text
	case dispatchReqMsg:
		switch choice {
		case "y", "yes", "n", "no":
			request.replyCh <- choice == "y" || choice == "yes"
		default:
			return false
		}
	default:
		if !c.send(text) {
			return false
		}
		c.add(&UserMsgItem{Author: uiText("background_chat_you"), Text: text, Timestamp: time.Now()})
	}
	c.request = nil
	input.Reset()
	c.scroll = 0
	return true
}

func (m *Model) renderBackgroundChat(chat *backgroundChat) string {
	w, h := max(1, m.width), max(1, m.height-1)
	header := m.sty.ToolName.Render(TruncateANSI(fmt.Sprintf("%s · %s", chat.status(), chat.title), w, "…"))
	bottom := []string{TruncateANSI(uiText("background_chat_controls"), w, "…")}
	if iphoneMode.Load() {
		bottom = wrapPlainLine(uiText("background_chat_controls"), w)
	}
	if len(chat.subagents) > 0 {
		line := m.renderBanner("background-subagents", m.sty.DialogTitle.Render(uiText("subagent_activity_title")),
			formatSubagentProgress(chat.subagents), w, false)
		bottom = append([]string{line}, bottom...)
	}
	switch req := chat.request.(type) {
	case confirmReqMsg:
		bottom = append(fitLines(renderConfirmCard(m.sty, req, w), w), bottom...)
		if m.orch != nil {
			bottom = append([]string{TruncateANSI(fmt.Sprintf(uiText("tool_approval_background_mode"), friendlyMode(m.orch.Mode())), w, "…")}, bottom...)
		}
		if req.toolName == "scheduled_run" {
			bottom = append([]string{TruncateANSI(uiText("schedule_run_controls"), w, "…")}, bottom...)
		}
	case clarifyReqMsg:
		bottom = append(fitLines(m.renderClarifyCard(req, chat.clarifyCursor, chat.requestInput.Value(), w), w), bottom...)
	case dispatchReqMsg:
		bottom = append(fitLines(renderDispatchCard(m.sty, req, w), w), bottom...)
	case termInputReqMsg:
		bottom = append(fitLines(renderTerminalInputCard(m.sty, req, w), w), bottom...)
	}
	if chat.inputVisible && !chat.done {
		if request, ok := chat.request.(termInputReqMsg); ok && request.isSecret {
			chat.secretInput.Width = max(1, w-2)
			bottom = append(bottom, chat.secretInput.View())
		} else {
			input := chat.composer()
			input.SetWidth(max(1, w-2))
			bottom = append(bottom, strings.Split(input.View(), "\n")...)
		}
	}
	if len(bottom) >= h {
		return strings.Join(bottom[len(bottom)-h:], "\n")
	}
	top := []string{header}
	if h-len(bottom) > 2 {
		top = append(top, m.brand.render(m.sty, w, m.rollNow, m.animation))
	}
	if iphoneMode.Load() {
		return m.renderInlineChat(chat.items, chat.expanded, &chat.nativeChatScrollback, append(top, bottom...), w)
	}
	room := max(0, h-len(top)-len(bottom))
	var lines []string
	for index := 0; index < len(chat.items); {
		item, end := chatDisplayItem(chat.items, index)
		index = end
		body := item.Render(m.sty, w, chat.expanded)
		if strings.TrimSpace(body) != "" {
			lines = append(lines, fitLines(body, w)...)
			lines = append(lines, "")
		}
	}
	chat.scroll = min(chat.scroll, max(0, len(lines)-room))
	end := max(0, len(lines)-chat.scroll)
	visible := lines[max(0, end-room):end]
	return strings.Join(append(append(top, visible...), bottom...), "\n")
}
