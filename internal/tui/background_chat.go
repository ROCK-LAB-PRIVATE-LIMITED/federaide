package tui

import (
	"fmt"
	"strings"
	"unicode"

	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/rock-lab/fedlite/internal/react"
	"github.com/rock-lab/fedlite/internal/session"
)

type openBackgroundChatMsg struct {
	session *session.SessionManager
	title   string
	prompt  string
	send    func(string) bool
}

type closeBackgroundChatMsg struct{ session *session.SessionManager }

type backgroundChat struct {
	session      *session.SessionManager
	title        string
	send         func(string) bool
	lines        []string
	stream       string
	input        textarea.Model
	requestInput textarea.Model
	secretInput  textinput.Model
	inputVisible bool
	done         bool
	request      any
	scroll       int
}

func (h *Hooks) OpenBackgroundChat(sm *session.SessionManager, title, prompt string, send func(string) bool) react.Hooks {
	h.send(openBackgroundChatMsg{sm, title, prompt, send})
	return &Hooks{hookQueue: h.hookQueue, session: sm, background: true}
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
		}
	}
	chat := &backgroundChat{
		session: event.session, title: backgroundText(event.title), send: event.send,
		input: newBackgroundInput(), requestInput: newBackgroundInput(),
	}
	chat.secretInput = textinput.New()
	chat.secretInput.EchoMode = textinput.EchoPassword
	chat.secretInput.CharLimit = 8192
	chat.add(event.prompt)
	m.backgroundChats = append(m.backgroundChats, chat)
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

func (c *backgroundChat) add(text string) {
	if strings.TrimSpace(text) == "" {
		return
	}
	if len(c.lines) == 32 {
		copy(c.lines, c.lines[1:])
		c.lines = c.lines[:31]
	}
	c.lines = append(c.lines, backgroundText(text))
}

func (c *backgroundChat) receive(msg tea.Msg) {
	switch event := msg.(type) {
	case aiDeltaMsg:
		c.stream = backgroundText(event.fullText)
	case aiEndMsg:
		c.add(c.stream)
		c.stream = ""
	case logMsg:
		c.add(event.text)
	case toolCallMsg:
		c.add(PrettyToolName(event.toolName))
	case toolResultMsg:
		c.add(event.summary)
	case toolErrorMsg:
		c.add(event.errMsg)
	case confirmReqMsg, clarifyReqMsg, dispatchReqMsg, termInputReqMsg:
		c.request = event
		c.requestInput.Reset()
		c.secretInput.Reset()
	}
}

func (m *Model) backgroundKey(key tea.KeyMsg) (tea.Cmd, bool) {
	if len(m.backgroundChats) == 0 || m.mode != modeChat || m.overlay != overlayNone {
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
			chat.scroll += max(1, m.height/2)
			return nil, true
		case "pgdown":
			chat.scroll = max(0, chat.scroll-max(1, m.height/2))
			return nil, true
		case "ctrl+f":
			if !chat.done {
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
		case "enter":
			if chat.inputVisible && !chat.done {
				chat.submit()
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

func (c *backgroundChat) submit() {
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
		return
	}
	text := strings.TrimSpace(input.Value())
	if text == "" {
		return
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
				return
			}
			request.replyCh <- confirmReply{comment: "snooze"}
		default:
			return
		}
	case clarifyReqMsg:
		request.replyCh <- text
	case dispatchReqMsg:
		switch choice {
		case "y", "yes", "n", "no":
			request.replyCh <- choice == "y" || choice == "yes"
		default:
			return
		}
	default:
		if !c.send(text) {
			return
		}
		c.add("> " + text)
	}
	c.request = nil
	input.Reset()
	c.scroll = 0
}

func (m *Model) backgroundIndicator(width int) string {
	count := 0
	waiting := 0
	for _, chat := range m.backgroundChats {
		if !chat.done {
			count++
			if chat.request != nil {
				waiting++
			}
		}
	}
	if len(m.backgroundChats) == 0 {
		return ""
	}
	text := uiText("background_chat_completed")
	if count > 0 {
		text = fmt.Sprintf(uiText("background_chat_running"), count)
	}
	if waiting > 0 {
		text = fmt.Sprintf(uiText("background_chat_waiting"), count, waiting)
	}
	return TruncateANSI(m.sty.ToastWarn.Render(text), width, "…")
}

func (m *Model) renderBackgroundChat(chat *backgroundChat) string {
	w, h := max(1, m.width), max(1, m.height-1)
	header := m.sty.ToolName.Render(TruncateANSI(chat.title, w, "…"))
	bottom := []string{TruncateANSI(uiText("background_chat_controls"), w, "…")}
	switch req := chat.request.(type) {
	case confirmReqMsg:
		bottom = append(fitLines(renderConfirmCard(m.sty, req, w), w), bottom...)
		if req.toolName == "scheduled_run" {
			bottom = append([]string{TruncateANSI(uiText("schedule_run_controls"), w, "…")}, bottom...)
		}
	case clarifyReqMsg:
		bottom = append(fitLines(backgroundText(req.question+" "+strings.Join(req.options, " / ")), w), bottom...)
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
	room := max(0, h-1-len(bottom))
	body := lipgloss.NewStyle().Width(w).Render(strings.Join(chat.lines, "\n\n") + "\n" + chat.stream)
	lines := strings.Split(body, "\n")
	chat.scroll = min(chat.scroll, max(0, len(lines)-room))
	end := max(0, len(lines)-chat.scroll)
	visible := lines[max(0, end-room):end]
	return strings.Join(append(append([]string{header}, visible...), bottom...), "\n")
}
