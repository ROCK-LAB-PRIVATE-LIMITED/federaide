package tui

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/orchestrator"
	"github.com/rock-lab/fedlite/internal/session"
)

func TestScheduleEditorPromptAndTools(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	paths := config.NewPaths(dir)
	paths.SetTeamDir(filepath.Join(dir, "team"))
	keys := config.NewKeystore(paths, false)
	if err := keys.Unlock("password"); err != nil {
		t.Fatal(err)
	}
	agents := session.NewAgentManager(paths, keys)
	for _, name := range []string{"Rita", "Mateo"} {
		if err := agents.SaveAgent(config.AgentConfig{Name: name}); err != nil {
			t.Fatal(err)
		}
	}
	m := &Model{orch: &orchestrator.Orchestrator{Paths: paths, Agents: agents, Keystore: keys},
		sty: LoadTheme("kitt"), animation: config.DefaultGlobalSettings().Animation, overlay: overlaySchedules}
	prompt := "First task\n" + strings.Repeat("Another task\n", 20) + "Last task"
	job := config.Schedule{ID: "job", Agent: "Rita", Prompt: prompt, Repeat: "daily", Tools: []string{"search_web"}}
	p := &schedulePanel{team: paths.TeamDir(), list: []config.Schedule{job}, cursor: 1, fields: textinput.New()}
	m.schedulePanel = p
	press := func(key tea.KeyType) tea.Cmd {
		_, cmd := m.updateInner(tea.KeyMsg{Type: key})
		return cmd
	}
	if cmd := press(tea.KeyCtrlO); cmd == nil || m.overlay != overlayTools || p.draft.ID != job.ID {
		t.Fatal("Ctrl+O did not open the picker for the selected saved job")
	}
	press(tea.KeyEsc)
	press(tea.KeyUp)
	press(tea.KeyEnter)
	if view := m.renderSchedulePanel(40, 14); !strings.Contains(view, "First task") || strings.Contains(view, "Last task") {
		t.Fatalf("multiline editor did not start at the beginning: %q", view)
	}
	if view := m.renderOverlayWithActivity(30, 8); !strings.Contains(view, "Tab Apply") || !strings.Contains(view, "Esc Cancel") || strings.Count(view, "\n") >= 8 {
		t.Fatalf("short terminal clipped the prompt shortcuts: %q", view)
	}
	press(tea.KeyCtrlEnd)
	if view := m.renderSchedulePanel(40, 14); !strings.Contains(view, "Last task") {
		t.Fatalf("multiline editor did not scroll to the end: %q", view)
	}
	press(tea.KeyEnter)
	m.updateInner(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("New task")})
	if cmd := press(tea.KeyCtrlO); cmd == nil || m.overlay != overlayTools {
		t.Fatal("Ctrl+O did not open the picker while editing the task prompt")
	}
	press(tea.KeyEsc)
	press(tea.KeyTab)
	if got := p.draft.Prompt; got != prompt+"\nNew task" || p.list[0].Prompt != prompt {
		t.Fatalf("prompt edits did not stay in the draft: %q", got)
	}
	press(tea.KeyEnter)
	press(tea.KeyEnter)
	press(tea.KeyEsc)
	if p.draft.Prompt != prompt+"\nNew task" {
		t.Fatal("canceling the prompt editor discarded the previous draft")
	}
	if _, cmd := m.updateInner(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'t'}}); cmd == nil || m.overlay != overlayTools {
		t.Fatal("T did not open the picker without a control key")
	}
	press(tea.KeyEsc)
	p.cursor = 0
	press(tea.KeyLeft)
	if p.draft.Agent != "Mateo" {
		t.Fatalf("Left did not cycle the agent: %s", p.draft.Agent)
	}
	p.cursor = 6
	press(tea.KeyLeft)
	if p.draft.Repeat != "hourly" {
		t.Fatalf("Left did not select hourly: %s", p.draft.Repeat)
	}
	press(tea.KeyLeft)
	if p.draft.Repeat != "once" {
		t.Fatalf("Left did not select a one-time run: %s", p.draft.Repeat)
	}
	press(tea.KeyLeft)
	if p.draft.Repeat != "annually" {
		t.Fatalf("Left did not wrap recurrence: %s", p.draft.Repeat)
	}
	m.updateInner(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'l'}})
	if p.draft.Repeat != "once" {
		t.Fatalf("L did not wrap recurrence forward: %s", p.draft.Repeat)
	}
	p.draft.Workspace, p.draft.Date, p.draft.Time = dir, "2026-02-30", "09:00"
	press(tea.KeyCtrlS)
	p.fields.SetValue("password")
	if cmd := press(tea.KeyEnter); cmd != nil {
		m.updateInner(cmd())
	} else {
		t.Fatal("password entry did not attempt the save")
	}
	if view := m.renderSchedulePanel(40, 14); !strings.Contains(view, "valid start date") || p.draft == nil {
		t.Fatalf("save failure did not identify the field and preserve the draft: %q", view)
	}
	p.draft.Date = "2026-12-18"
	press(tea.KeyCtrlS)
	if cmd := press(tea.KeyEnter); cmd != nil || p.saving || p.err != uiText("schedule_password_empty") {
		t.Fatal("blank password left the password form or contacted the keyring")
	}
	p.fields.SetValue("wrong-secret")
	view := m.renderSchedulePanel(35, 8)
	if strings.Contains(view, "wrong-secret") || !strings.Contains(view, "Enter Save") {
		t.Fatalf("compact password form exposed the password or clipped the action: %q", view)
	}
	if cmd := press(tea.KeyEnter); cmd != nil {
		m.updateInner(cmd())
	} else {
		t.Fatal("password entry did not attempt authorization")
	}
	if view := m.renderSchedulePanel(35, 8); p.edit != "schedule_password_save" || p.fields.Value() != "" ||
		!strings.Contains(view, "Incorrect master password") {
		t.Fatalf("a wrong password did not leave an empty retry field: %q", view)
	}
	press(tea.KeyEsc)
	if p.draft == nil || p.edit != "" || p.err != "" {
		t.Fatal("canceling authorization did not return to the same job draft")
	}
}

func TestScopedScheduleProposalReturnsAfterPasswordSave(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	paths := config.NewPaths(dir)
	keys := config.NewKeystore(paths, false)
	if err := keys.Unlock("password"); err != nil {
		t.Fatal(err)
	}
	sm := session.NewDetachedSession(paths, nil, nil, nil)
	m := &Model{orch: &orchestrator.Orchestrator{Paths: paths, Sessions: sm, Keystore: keys}}
	start := time.Now().Add(48 * time.Hour).Truncate(time.Minute)
	proposal := scheduleProposalMsg{ctx: t.Context(), prompt: "Summarize notes", agent: "Rita",
		start: start, repeat: "weekly", reply: make(chan bool, 1)}
	m.Update(sessionHookMsg{session: sm.Scope(), msg: proposal})
	panel := m.schedulePanel
	if panel == nil || m.overlay != overlaySchedules || panel.draft.Repeat != "weekly" || !panel.draft.Automatic {
		t.Fatal("foreground proposal did not open the prefilled schedule")
	}
	if items, err := keys.Schedules(paths.TeamDir()); err != nil || len(items) != 0 {
		t.Fatal("proposal saved before authorization")
	}
	m.scheduleKey(tea.KeyMsg{Type: tea.KeyCtrlS})
	panel.fields.SetValue("wrong password")
	m.finishScheduleSave(m.finishScheduleField(panel)().(scheduleSavedMsg))
	if m.schedulePanel != panel || len(proposal.reply) != 0 {
		t.Fatal("bad password closed the proposal or released the caller")
	}
	panel.fields.SetValue("password")
	m.finishScheduleSave(m.finishScheduleField(panel)().(scheduleSavedMsg))
	select {
	case approved := <-proposal.reply:
		if !approved {
			t.Fatal("valid save declined the proposal")
		}
	default:
		t.Fatal("proposal waited for its due time after save")
	}
	if m.schedulePanel != nil || m.overlay != overlayNone {
		t.Fatal("save did not return to the foreground chat")
	}
	early, err := keys.DueSchedules(paths.TeamDir(), start.Add(-time.Minute))
	if err != nil || len(early) != 0 {
		t.Fatal("schedule ran before its start time")
	}
	due, err := keys.DueSchedules(paths.TeamDir(), start)
	if err != nil || len(due) != 1 || due[0].Schedule.Repeat != "weekly" || !due[0].Schedule.Automatic {
		t.Fatalf("saved schedule was not eligible when due: %v, %v", due, err)
	}
}

func TestScopedScheduleProposalDeclinesStaleOrBackgroundChats(t *testing.T) {
	paths := config.NewPaths(t.TempDir())
	sm := session.NewDetachedSession(paths, nil, nil, nil)
	stale := sm.Scope()
	sm.Invalidate()
	m := &Model{}
	for _, event := range []sessionHookMsg{
		{session: stale},
		{session: sm.Scope(), background: true},
	} {
		reply := make(chan bool, 1)
		event.msg = scheduleProposalMsg{ctx: t.Context(), reply: reply}
		m.Update(event)
		select {
		case accepted := <-reply:
			if accepted {
				t.Fatal("accepted a proposal from a stale or background chat")
			}
		default:
			t.Fatal("dropped a proposal without replying")
		}
	}
}
