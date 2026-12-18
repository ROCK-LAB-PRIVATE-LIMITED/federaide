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
	if _, ok := m.backgroundKey(tea.KeyMsg{Type: tea.KeyCtrlR}); ok {
		t.Fatal("the session switcher intercepted the recording shortcut")
	}
	if _, ok := m.backgroundKey(tea.KeyMsg{Type: tea.KeyCtrlCloseBracket}); !ok {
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

func TestIPhoneBackgroundUsesMainScreenAndIndependentScrollback(t *testing.T) {
	previousPhoneMode := iphoneMode.Swap(true)
	t.Cleanup(func() { iphoneMode.Store(previousPhoneMode) })
	first := &backgroundChat{title: "First", items: []ChatItem{&UserMsgItem{Author: "First", Text: "First archived prompt"}}}
	second := &backgroundChat{title: "Second", items: []ChatItem{&UserMsgItem{Author: "Second", Text: "Second archived prompt"}}}
	m := &Model{sizeReady: true, mode: modeChat, width: 40, height: 14, sty: LoadTheme("kitt"), input: textarea.New(),
		backgroundChats: []*backgroundChat{first, second}, items: []ChatItem{&UserMsgItem{Author: "You", Text: "Main prompt"}},
		nativeChatScrollback: nativeChatScrollback{flushedCount: 1}}
	m.input.SetValue("foreground draft")

	previous := m.iphoneBackgroundView()
	m.backgroundKey(tea.KeyMsg{Type: tea.KeyCtrlN})
	if m.syncAltScreenCmd() != nil || m.iphoneBackgroundClearCmd(previous) == nil || m.View() != "" || m.flushFinalizedCmd() != nil {
		t.Fatal("a background switch entered the alternate screen or wrote before clearing the primary screen")
	}
	m.updateInner(backgroundScreenClearedMsg{})
	if cmd := m.flushFinalizedCmd(); cmd == nil || first.flushedCount != 1 || second.flushedCount != 0 || m.flushedCount != 1 {
		t.Fatal("the primary scrollback did not archive the selected background transcript independently")
	}
	if view := m.View(); !strings.Contains(view, "Ctrl+N/P Switch") || strings.Contains(view, "First archived prompt") {
		t.Fatalf("the live view lost the cycle shortcut or duplicated an archived prompt: %s", view)
	}
	previous = m.iphoneBackgroundView()
	m.backgroundKey(tea.KeyMsg{Type: tea.KeyCtrlN})
	if cmd := m.iphoneBackgroundClearCmd(previous); cmd == nil || !m.backgroundClearPending || m.View() != "" {
		t.Fatal("switching between background chats did not wait for a clear")
	}
	m.backgroundKey(tea.KeyMsg{Type: tea.KeyEsc})
	m.updateInner(backgroundScreenClearedMsg{})
	if m.syncAltScreenCmd() != nil || m.flushedCount != 0 || m.flushFinalizedCmd() == nil || m.flushedCount != 1 ||
		m.input.Value() != "foreground draft" || second.flushedCount != 0 {
		t.Fatal("returning to the main chat did not replay its transcript while keeping its draft")
	}
}

func TestBackgroundAlertOnlyShowsOutstandingSessions(t *testing.T) {
	chat := &backgroundChat{title: "Report"}
	m := &Model{mode: modeChat, sty: LoadTheme("kitt"), backgroundChats: []*backgroundChat{chat}}
	for _, state := range []backgroundChat{{}, {queued: true}, {request: confirmReqMsg{}}} {
		chat.queued, chat.request = state.queued, state.request
		if m.backgroundIndicator(40) == "" {
			t.Fatal("the alert hid an outstanding session")
		}
	}
	chat.finish()
	if m.backgroundIndicator(40) != "" {
		t.Fatal("the alert remained visible after all sessions finished")
	}
	m.backgroundKey(tea.KeyMsg{Type: tea.KeyCtrlN})
	if m.activeBackgroundChat() != chat {
		t.Fatal("Ctrl+N did not open the finished chat")
	}
	m.backgroundKey(tea.KeyMsg{Type: tea.KeyCtrlCloseBracket})
	if m.overlay != overlayBackground {
		t.Fatal("Ctrl+] did not open the manager after the alert disappeared")
	}
}
