package tui

import (
	tea "github.com/charmbracelet/bubbletea"
	"github.com/rock-lab/fedlite/internal/react"
	"github.com/rock-lab/fedlite/internal/session"
	"strings"
	"testing"
)

func TestRegressionBackgroundRequests(t *testing.T) {
	m := regModel(t)
	sm := session.NewDetachedSession(m.orch.Paths, nil, m.orch.Agents, nil)
	sent := ""
	m.Update(openBackgroundChatMsg{session: sm, title: "Daily", prompt: "summarize", agent: "Rita", queued: true, send: func(text string) bool { sent = text; return true }})
	regPress(m, tea.KeyCtrlN, tea.KeyCtrlF)
	chat := m.activeBackgroundChat()
	if chat == nil || !chat.queued || chat.inputVisible {
		t.Fatal("queued chat accepted input")
	}
	m.Update(startBackgroundChatMsg{sm})
	regPress(m, tea.KeyCtrlF, "follow up", tea.KeyEnter)
	if sent != "follow up" {
		t.Fatal("followup not routed", sent)
	}
	emit := func(msg any) { m.Update(sessionHookMsg{session: sm, background: true, msg: msg}) }
	for _, event := range []any{turnStartMsg{agent: "Rita"}, aiStartMsg{agent: "Rita"}, aiDeltaMsg{agent: "Rita", fullText: "ready"}, aiEndMsg{agent: "Rita"}, toolCallMsg{agent: "Rita", toolName: "read", args: map[string]any{"path": "sample"}}, toolResultMsg{agent: "Rita", toolName: "read", summary: "ok"}, logMsg{agent: "Rita", text: "working"}, toolErrorMsg{agent: "Rita", toolName: "save_file", errMsg: "no file"}, turnEndMsg{agent: "Rita"}} {
		emit(event)
	}
	emit(react.SubagentProgress{ID: 2})
	if len(chat.subagents) != 1 || !strings.Contains(m.renderBackgroundChat(chat), "ready") {
		t.Fatal("missing reply or worker", m.View())
	}
	emit(react.SubagentProgress{ID: 2, Phase: react.SubagentDone})
	if len(chat.subagents) != 0 {
		t.Fatal("worker retained")
	}
	approve := make(chan confirmReply, 1)
	emit(confirmReqMsg{agent: "Rita", toolName: "save_file", replyCh: approve})
	regPress(m, "perhaps", tea.KeyEnter)
	if len(approve) != 0 || chat.request == nil {
		t.Fatal("invalid response accepted")
	}
	chat.requestInput.Reset()
	regPress(m, "no later", tea.KeyEnter)
	if len(approve) != 1 {
		t.Fatal("approval missing")
	}
	if r := <-approve; r.approved || r.comment != "later" {
		t.Fatal(r)
	}
	choice := make(chan string, 1)
	emit(clarifyReqMsg{agent: "Rita", question: "which", options: []string{"one", "two"}, replyCh: choice})
	regPress(m, tea.KeyDown, tea.KeyEnter)
	if len(choice) != 1 || <-choice != "two" {
		t.Fatal("selection lost")
	}
	dispatch := make(chan bool, 1)
	emit(dispatchReqMsg{replyCh: dispatch})
	regPress(m, "yes", tea.KeyEnter)
	if len(dispatch) != 1 || !<-dispatch {
		t.Fatal("dispatch approval lost")
	}
	for _, key := range []tea.KeyType{tea.KeyEnter, tea.KeyCtrlC, tea.KeyTab} {
		reply := make(chan termInputReply, 1)
		emit(termInputReqMsg{agent: "Rita", isSecret: true, replyCh: reply})
		regPress(m, "private-example")
		if strings.Contains(m.renderBackgroundChat(chat), "private-example") {
			t.Fatal("secret echoed")
		}
		regPress(m, key)
		if len(reply) != 1 || chat.secretInput.Value() != "" {
			t.Fatal("secret retained")
		}
		r := <-reply
		if (key == tea.KeyEnter) != (r.input == "private-example") {
			t.Fatal("wrong terminal action", key, r.action)
		}
	}
	regPress(m, tea.KeyCtrlE, tea.KeyPgUp, tea.KeyPgDown, tea.KeyCtrlP)
	if m.activeBackgroundChat() != nil || strings.Contains(m.View(), "follow up") {
		t.Fatal("foreground polluted")
	}
	m.Update(closeBackgroundChatMsg{sm})
	count := len(chat.items)
	emit(logMsg{text: "late"})
	if !chat.done || len(chat.items) != count {
		t.Fatal("accepted late event")
	}
	for i := 0; i < 8; i++ {
		s := session.NewDetachedSession(m.orch.Paths, nil, m.orch.Agents, nil)
		m.Update(openBackgroundChatMsg{session: s, title: "job"})
		m.Update(closeBackgroundChatMsg{s})
	}
	if len(m.backgroundChats) != 5 || m.backgroundChatFor(sm) != nil {
		t.Fatal("old transcript retained")
	}
}
