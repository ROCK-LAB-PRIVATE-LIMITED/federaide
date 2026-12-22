package tui

import (
	tea "github.com/charmbracelet/bubbletea"
	"github.com/rock-lab/fedlite/internal/config"
	"strings"
	"testing"
	"time"
)

func TestRegressionSecretsPanel(t *testing.T) {
	m := regModel(t)
	m.Update(m.openSecrets()())
	p := m.secrets
	run := func(key tea.KeyType) {
		t.Helper()
		cmd := m.handleSecretsKey(regKey(key))
		if cmd == nil {
			t.Fatal("missing operation", p.status)
		}
		m.Update(cmd())
	}
	for i, name := range []string{"first", "second"} {
		p.input[0].SetValue(name)
		if p.field == 0 {
			regPress(m, tea.KeyTab)
		}
		regPress(m, "private-example-"+name)
		if strings.Contains(m.renderSecrets(100, 40), "private-example") {
			t.Fatal("secret echoed")
		}
		run(tea.KeyEnter)
		if len(p.names) != i+1 || p.input[1].Value() != "" {
			t.Fatal("not saved", p.status)
		}
	}
	regPress(m, tea.KeyDown, tea.KeyUp, tea.KeyCtrlD, tea.KeyEsc)
	if len(p.names) != 2 || p.confirm != 0 {
		t.Fatal("cancelled delete")
	}
	regPress(m, tea.KeyCtrlD)
	run(tea.KeyCtrlD)
	if len(p.names) != 1 {
		t.Fatal("delete failed", p.status)
	}
	regPress(m, tea.KeyCtrlP)
	run(tea.KeyCtrlP)
	names, err := m.orch.Keystore.ManagedSecretNames(p.team)
	if err != nil || len(names) > 0 {
		t.Fatal(names, err)
	}
	regPress(m, tea.KeyEsc)
	if m.secrets != nil {
		t.Fatal("panel retained")
	}
}
func TestRegressionToolPermissions(t *testing.T) {
	m := regModel(t)
	m.openToolPicker()
	p := m.toolPicker
	regPress(m, tea.KeyPgDown, tea.KeyPgUp, "a", "a")
	for i, item := range p.items {
		if item.id == "save_file" {
			p.cursor = i
			break
		}
	}
	regPress(m, "d")
	if p.draft.ConfiguredToolPermission("save_file") != config.ToolDisabled {
		t.Fatal("missing change")
	}
	regPress(m, tea.KeyEsc)
	if m.orch.ActiveAgent().ConfiguredToolPermission("save_file") == config.ToolDisabled {
		t.Fatal("draft escaped")
	}
	m.openToolPicker()
	m.toolPicker.cursor = p.cursor
	regPress(m, "d")
	cmd := m.handleToolPickerKey(regKey(tea.KeyCtrlS))
	if cmd == nil {
		t.Fatal("save not started")
	}
	m.Update(cmd())
	a, ok := m.orch.Agents.GetAgent("Rita")
	if !ok || a.ConfiguredToolPermission("save_file") != config.ToolDisabled || m.overlay != overlayNone {
		t.Fatal("not persisted")
	}
}
func TestRegressionScheduleApproval(t *testing.T) {
	m := regModel(t)
	approval := make(chan bool, 1)
	proposal := scheduleProposalMsg{ctx: t.Context(), agent: "Rita", prompt: "prepare weekly notes", repeat: "weekly", start: time.Now().Add(72 * time.Hour), reply: approval}
	m.openScheduleProposal(proposal)
	p := m.schedulePanel
	if p.draft.Repeat != "weekly" || !p.draft.Automatic || !strings.Contains(m.renderSchedulePanel(120, 40), "Rita") {
		t.Fatal("proposal mismatch")
	}
	regPress(m, tea.KeyEsc)
	if len(approval) != 1 || <-approval {
		t.Fatal("cancelled proposal approved")
	}
	m.Update(m.openSchedulePanel()())
	p = m.schedulePanel
	regPress(m, tea.KeyEnter)
	if p.draft == nil {
		t.Fatal("draft missing")
	}
	p.cursor = 1
	regPress(m, tea.KeyEnter, "prepare notes", tea.KeyTab)
	if p.draft.Prompt != "prepare notes" {
		t.Fatal("prompt mismatch", p.draft.Prompt)
	}
	for index, value := range map[int]string{3: m.orch.Paths.WorkspaceDir(), 4: time.Now().Add(72 * time.Hour).Format("2006-01-02"), 5: "08:45"} {
		p.cursor = index
		regPress(m, tea.KeyEnter)
		p.fields.SetValue(value)
		regPress(m, tea.KeyEnter)
	}
	for i := 6; i <= 10; i++ {
		p.cursor = i
		regPress(m, tea.KeyRight)
	}
	if p.draft.Repeat == "once" || p.draft.Active || !p.draft.Automatic || !p.draft.State.Memory || !p.draft.State.Affect {
		t.Fatal("wrong schedule options", p.draft)
	}
	id := p.draft.ID
	regPress(m, tea.KeyCtrlS)
	submit := func(password string) {
		t.Helper()
		p.fields.SetValue(password)
		if strings.Contains(m.renderSchedulePanel(100, 35), password) {
			t.Fatal("password visible")
		}
		cmd := m.scheduleKey(regKey(tea.KeyEnter))
		if cmd == nil {
			t.Fatal("no password submit", p.err)
		}
		m.Update(cmd())
	}
	submit("wrong password")
	if p.err == "" || p.fields.Value() != "" {
		t.Fatal("failed password not handled")
	}
	submit("test password")
	jobs, err := m.orch.Keystore.Schedules(p.team)
	if err != nil || jobs[id].Time != "08:45" || jobs[id].Prompt != "prepare notes" {
		t.Fatal("save failed", err, p.err)
	}
	m.Update(m.openSchedulePanel()())
	p = m.schedulePanel
	regPress(m, tea.KeyDown, tea.KeyEnter)
	p.cursor = 12
	regPress(m, tea.KeyEnter)
	submit("test password")
	if jobs, err = m.orch.Keystore.Schedules(p.team); err != nil || len(jobs) != 0 {
		t.Fatal("delete failed", err, p.err)
	}
}
