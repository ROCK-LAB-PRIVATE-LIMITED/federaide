package tui

import (
	tea "github.com/charmbracelet/bubbletea"
	"strings"
	"testing"
	"time"
)

func TestRegressionConcurrentTurns(t *testing.T) {
	m := regModel(t)
	m.Update(turnStartMsg{agent: "Rita", at: time.Now()})
	m.Update(thoughtMsg{agent: "Rita", text: "   "})
	if m.activeAI["Rita"] != nil {
		t.Fatal("empty thought allocated bubble")
	}
	m.Update(thoughtMsg{agent: "Rita", text: "planning"})
	first := m.activeAI["Rita"]
	m.Update(aiStartMsg{agent: "Rita", color: "red"})
	m.Update(aiDeltaMsg{agent: "Zed", fullText: "separate"})
	m.Update(aiDeltaMsg{agent: "Rita", fullText: "hello"})
	m.Update(aiDeltaMsg{agent: "Rita", fullText: "hello there"})
	if first != m.activeAI["Rita"] || first.Thinking != "planning" || first.pendingContent != "hello there" {
		t.Fatal("thought and stream separated")
	}
	for i := 0; i < 2; i++ {
		m.Update(toolCallMsg{agent: "Rita", toolName: "read_file"})
	}
	q := m.activeTools["Rita::read_file"]
	if len(q) != 2 || q[0].Status == q[1].Status || first.Content != "hello there" {
		t.Fatal("queue", len(q))
	}
	a, b := q[0], q[1]
	m.Update(toolPreviewMsg{agent: "Rita", tool: "read_file", text: "preview"})
	m.Update(terminalFileChangesMsg{agent: "Rita", tool: "read_file", changes: "new file"})
	m.Update(toolResultMsg{agent: "Rita", toolName: "read_file", summary: "first output"})
	if a.preview != "preview" || a.fileChanges != "new file" || a.Summary != "first output" || b.Status != ToolStatusRunning {
		t.Fatal("wrong tool promoted", a.preview, a.fileChanges, a.Summary, b.Status)
	}
	m.Update(toolErrorMsg{agent: "Rita", toolName: "read_file", errMsg: "missing file"})
	if b.Summary != "missing file" || b.FinishedAt.IsZero() || m.hasActiveTool("Rita") {
		t.Fatal("error did not finish")
	}
	m.Update(turnEndMsg{agent: "Rita"})
	if m.agentTurns["Rita"] != nil || m.activeAI["Zed"] == nil {
		t.Fatal("turn isolation")
	}
	m.Update(aiEndMsg{agent: "Zed"})
	if m.activeAI["Zed"] != nil {
		t.Fatal("reply still active")
	}
	for _, event := range []tea.Msg{toolResultMsg{agent: "Zed", toolName: "read_file", summary: "late"}, toolErrorMsg{agent: "Zed", toolName: "read_file", errMsg: "late error"}} {
		n := len(m.items)
		m.Update(event)
		if len(m.items) != n+1 {
			t.Fatal("late result lost")
		}
	}
}
func TestRegressionInteractiveInput(t *testing.T) {
	m := regModel(t)
	m.mode = modeChat
	answers := make(chan string, 1)
	m.Update(clarifyReqMsg{agent: "Rita", question: "Which?", options: []string{"A", "B", "C"}, replyCh: answers})
	regPress(m, tea.KeyUp)
	if m.clarifyCursor != 2 {
		t.Fatal(m.mode, m.clarifyCursor)
	}
	regPress(m, tea.KeyUp, tea.KeyDown, tea.KeyDown, tea.KeyEnter)
	select {
	case s := <-answers:
		if s != "A" {
			t.Fatal(s)
		}
	default:
		t.Fatal("missing answer")
	}
	for k, want := range map[tea.KeyType]string{tea.KeyTab: "delegate", tea.KeyEsc: "abort"} {
		ch := make(chan termInputReply, 1)
		m.Update(termInputReqMsg{agent: "Rita", command: "example", prompt: "input?", replyCh: ch})
		regPress(m, k)
		select {
		case r := <-ch:
			if r.action != want {
				t.Fatal(r)
			}
		default:
			t.Fatal("no terminal reply", m.mode)
		}
	}
	m.input.SetValue("界")
	m.insertPastedBlock(strings.Repeat("a", 400))
	regPress(m, tea.KeyBackspace)
	if len(m.pastedBlocks) != 0 || m.input.Value() != "界" {
		t.Fatal("partial token", m.input.Value())
	}
	m.input.SetValue("/tea")
	m.updateCompletions()
	regPress(m, tea.KeyUp, tea.KeyDown)
	if !m.compNavigated {
		t.Fatal("navigation")
	}
	regPress(m, tea.KeyEsc)
	if m.compOpen || m.compNavigated || m.input.Value() != "/tea" {
		t.Fatal("escape changed draft")
	}
	m.updateCompletions()
	regPress(m, tea.KeyTab)
	if !strings.HasPrefix(m.input.Value(), "/team") {
		t.Fatal(m.input.Value())
	}
}
