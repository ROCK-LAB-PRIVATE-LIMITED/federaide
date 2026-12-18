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
	m.openBackgroundChat(openBackgroundChatMsg{session: first, title: "First", prompt: "First prompt", agent: "Rita", send: func(s string) bool {
		firstInput = append(firstInput, s)
		return true
	}})
	m.openBackgroundChat(openBackgroundChatMsg{session: second, title: "Second", prompt: "Second prompt", agent: "Rita", send: func(string) bool {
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
	chat.receive(LoadTheme("kitt"), confirmReqMsg{replyCh: replies})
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

func TestBackgroundManagerShowsQueueAndOpensRequestedSession(t *testing.T) {
	m := &Model{mode: modeConfirm, width: 64, height: 18, sty: LoadTheme("kitt")}
	first := session.NewDetachedSession(nil, nil, nil, nil).Scope()
	second := session.NewDetachedSession(nil, nil, nil, nil).Scope()
	m.openBackgroundChat(openBackgroundChatMsg{session: first, title: "Weekly report", agent: "Rita"})
	m.openBackgroundChat(openBackgroundChatMsg{session: second, title: "Incoming request", agent: "Mateo", queued: true})
	m.backgroundChats[0].receive(m.sty, confirmReqMsg{toolName: "scheduled_run"})
	if _, ok := m.backgroundKey(tea.KeyMsg{Type: tea.KeyCtrlR}); !ok {
		t.Fatal("could not open the session list")
	}
	view := m.renderBackgroundManager(64, 18)
	for _, text := range []string{"0 running", "1 waiting", "1 queued", "Weekly report", "Incoming request"} {
		if !strings.Contains(view, text) {
			t.Fatalf("background list missing %q: %s", text, view)
		}
	}
	m.backgroundManagerKey(tea.KeyMsg{Type: tea.KeyEnd})
	m.backgroundManagerKey(tea.KeyMsg{Type: tea.KeyEnter})
	if chat := m.activeBackgroundChat(); chat == nil || chat.session != second || m.overlay != overlayNone {
		t.Fatal("session picker opened the wrong chat")
	}
	m.Update(startBackgroundChatMsg{second})
	m.Update(sessionHookMsg{session: second, background: true, msg: aiDeltaMsg{agent: "Mateo", fullText: "**Styled reply**"}})
	chat := m.activeBackgroundChat()
	if _, ok := chat.items[len(chat.items)-1].(*AIMsgItem); !ok || chat.queued {
		t.Fatal("the live background reply did not use the main chat renderer")
	}
	chat.receive(m.sty, toolCallMsg{agent: "Mateo", toolName: "read"})
	chat.receive(m.sty, toolResultMsg{agent: "Mateo", toolName: "read", summary: "Task notes"})
	if tool, ok := chat.items[len(chat.items)-1].(*ToolCallItem); !ok || tool.Status != ToolStatusSuccess || tool.Summary != "Task notes" {
		t.Fatal("background tool result did not update the main chat tool card")
	}
	m.backgroundKey(tea.KeyMsg{Type: tea.KeyEsc})
	if m.activeBackgroundChat() != nil || m.mode != modeConfirm {
		t.Fatal("switching background chats disturbed foreground approval")
	}
}

func TestIPhoneBackgroundSwitchClearsBeforePaintingAndRestoresMain(t *testing.T) {
	previousPhoneMode := iphoneMode.Swap(true)
	t.Cleanup(func() { iphoneMode.Store(previousPhoneMode) })
	m := &Model{sizeReady: true, mode: modeChat, input: textarea.New(), flushedCount: 3,
		backgroundChats: []*backgroundChat{{title: "First"}, {title: "Second"}}}
	m.input.SetValue("foreground draft")

	m.backgroundKey(tea.KeyMsg{Type: tea.KeyCtrlN})
	if cmd := m.syncAltScreenCmd(); cmd == nil || !m.backgroundAltScreen || !m.altScreenPending || m.View() != "" {
		t.Fatal("the first background frame could paint before clearing the alternate screen")
	}
	m.updateInner(altScreenEnteredMsg{})
	previous := m.iphoneBackgroundView()
	m.backgroundKey(tea.KeyMsg{Type: tea.KeyCtrlN})
	if cmd := m.iphoneBackgroundClearCmd(previous); cmd == nil || !m.backgroundClearPending || m.View() != "" {
		t.Fatal("switching between background chats did not wait for a clear")
	}
	m.backgroundKey(tea.KeyMsg{Type: tea.KeyEsc})
	if cmd := m.syncAltScreenCmd(); cmd != nil {
		t.Fatal("an outstanding background clear could run after returning to the foreground")
	}
	m.updateInner(backgroundScreenClearedMsg{})
	if cmd := m.syncAltScreenCmd(); cmd == nil || !m.altScreenExiting || m.View() != "" {
		t.Fatal("the foreground could paint before the alternate screen was restored")
	}
	m.updateInner(altScreenExitedMsg{restorePrimary: true})
	if m.backgroundAltScreen || m.altScreenExiting || m.flushedCount != 3 || m.pendingClearBeforeFlush || m.input.Value() != "foreground draft" {
		t.Fatal("restoring the primary screen altered the foreground draft or transcript state")
	}
}
