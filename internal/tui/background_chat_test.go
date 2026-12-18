package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/bubbles/textarea"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/rock-lab/fedlite/internal/session"
)

func TestBackgroundChatCyclePreservesForegroundDraft(t *testing.T) {
	m := &Model{mode: modeChat, input: textarea.New(), width: 64, height: 18, sty: LoadTheme("kitt")}
	m.input.SetValue("foreground draft")
	first := session.NewDetachedSession(nil, nil, nil, nil).Scope()
	second := session.NewDetachedSession(nil, nil, nil, nil).Scope()
	var firstInput []string
	m.openBackgroundChat(openBackgroundChatMsg{first, "First", "First prompt", func(s string) bool {
		firstInput = append(firstInput, s)
		return true
	}})
	m.openBackgroundChat(openBackgroundChatMsg{second, "Second", "Second prompt", func(string) bool {
		t.Fatal("message routed to the wrong chat")
		return false
	}})

	key := func(kind tea.KeyType) {
		t.Helper()
		if _, handled := m.backgroundKey(tea.KeyMsg{Type: kind}); !handled {
			t.Fatalf("unhandled chat shortcut: %v", kind)
		}
	}
	key(tea.KeyCtrlN)
	chat := m.activeBackgroundChat()
	if chat.session != first || chat.inputVisible {
		t.Fatal("automatic chat did not open with its input hidden")
	}
	m.Update(sessionHookMsg{session: first, background: true, msg: aiDeltaMsg{agent: "Rita", fullText: "First live reply"}})
	m.Update(sessionHookMsg{session: second, background: true, msg: aiDeltaMsg{agent: "Rita", fullText: "Second live reply"}})
	if view := m.renderBackgroundChat(chat); !strings.Contains(view, "First live reply") || strings.Contains(view, "Second live reply") {
		t.Fatalf("the transcript mixed sessions: %s", view)
	}
	key(tea.KeyCtrlF)
	chat.input.SetValue("background draft")
	key(tea.KeyCtrlN)
	if m.activeBackgroundChat().session != second {
		t.Fatal("cycle did not reach the second chat")
	}
	key(tea.KeyCtrlP)
	key(tea.KeyEnter)
	if len(firstInput) != 1 || firstInput[0] != "background draft" {
		t.Fatalf("background interjection was lost: %v", firstInput)
	}
	key(tea.KeyEsc)
	if m.activeBackgroundChat() != nil || m.input.Value() != "foreground draft" {
		t.Fatal("returning to the foreground lost its draft")
	}
}

func TestBackgroundApprovalKeepsInterjectionDraft(t *testing.T) {
	chat := &backgroundChat{input: newBackgroundInput(), requestInput: newBackgroundInput()}
	chat.input.SetValue("yes, continue with the summary")
	replies := make(chan confirmReply, 1)
	chat.receive(confirmReqMsg{replyCh: replies})
	chat.submit()
	if len(replies) != 0 {
		t.Fatal("a pending draft answered an approval")
	}
	chat.requestInput.SetValue("n")
	chat.submit()
	if reply := <-replies; reply.approved || chat.input.Value() != "yes, continue with the summary" {
		t.Fatal("denying approval changed the chat draft")
	}
}
