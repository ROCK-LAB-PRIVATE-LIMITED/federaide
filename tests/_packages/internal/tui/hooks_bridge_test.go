package tui

import (
	"strings"
	"testing"

	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/react"
	"github.com/rock-lab/fedlite/internal/session"
)

func TestQueuedHooksExpireWhenSameChatIsReloaded(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	sm := session.NewSessionManager(config.NewPaths(t.TempDir()), nil, nil, nil)
	hooks := NewHooks()
	defer hooks.Close()

	old := hooks.ForSession(sm.Scope())
	old.OnAIMessageDelta("Rita", "old delta")
	old.OnTurnEnd("Rita")
	sm.SetCurrentSession(sm.CurrentSessionID(), nil)

	current := hooks.ForSession(sm.Scope())
	current.OnAIMessageDelta("Rita", "new delta")
	current.OnAIMessageDelta("Rita", "latest delta")
	old.OnLog("Rita", "old late log")
	if len(hooks.queue) != 3 {
		t.Fatalf("expected two old events and one coalesced new delta, got %d", len(hooks.queue))
	}

	var m Model
	for _, event := range hooks.queue[:2] {
		if _, cmd := m.Update(event); cmd != nil || len(m.items) != 0 {
			t.Fatal("stale callback reached the model")
		}
	}
	event := hooks.queue[2].(sessionHookMsg)
	if !event.session.IsCurrent() || event.msg.(aiDeltaMsg).fullText != "latest delta" {
		t.Fatal("current callback was lost or overwritten")
	}
}

func TestSubagentProgressActivity(t *testing.T) {
	var m Model
	first := react.SubagentProgress{ID: 1, Agent: "Rita", WorkerID: "worker-1", Phase: react.SubagentTool, Tool: "read", RemainingPct: 72}
	second := react.SubagentProgress{ID: 2, Agent: "Mira", WorkerID: "worker-1", Phase: react.SubagentReporting}
	m.updateInner(first)
	m.updateInner(second)
	view := m.renderSubagentProgress(120)
	if m.activityRows() != 1 || !strings.Contains(view, "Rita/worker-1 72% left · Read") || !strings.Contains(view, "Mira/worker-1 0% left · Reporting") {
		t.Fatalf("expected one activity row for both workers, got %q", view)
	}
	first.Phase = react.SubagentDone
	m.updateInner(first)
	if len(m.subagents) != 1 || m.subagents[second.ID] != second {
		t.Fatal("finishing one worker removed another worker's progress")
	}
	second.Phase = react.SubagentDone
	m.updateInner(second)
	if m.activityRows() != 0 {
		t.Fatal("finished workers left an activity row behind")
	}
}
