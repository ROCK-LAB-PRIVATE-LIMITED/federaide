package tui

import (
	tea "github.com/charmbracelet/bubbletea"
	"github.com/rock-lab/fedlite/internal/config"
	"os"
	"strings"
	"testing"
)

func TestRegressionContractorDraft(t *testing.T) {
	m := regModel(t)
	m.contractorCommand(nil)
	p := m.contractorPanel
	key := func(keys ...any) {
		for _, k := range keys {
			m.contractorKey(regKey(k))
		}
	}
	key(tea.KeyEnter)
	for i, preset := range contractorPresets {
		if preset.Format == "text" {
			p.cursor = i
			break
		}
	}
	key(tea.KeyEnter)
	field := func(step contractorStep, value string) {
		t.Helper()
		if p.step != step {
			t.Fatal("wrong step", p.step, step, p.err)
		}
		p.input.Reset()
		key(value, tea.KeyEnter)
	}
	field(contractorName, "bad name")
	if p.err == "" {
		t.Fatal("invalid name accepted")
	}
	field(contractorName, "fixture")
	exe, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	field(contractorExecutable, exe)
	if p.step != contractorArguments {
		t.Fatal(p.err)
	}
	key(tea.KeyEnter, "temporary", tea.KeyEsc)
	if p.editingArg || len(p.draft.Arguments) != 0 {
		t.Fatal("cancelled argument retained", p.draft.Arguments)
	}
	key(tea.KeyEnter, "first", tea.KeyEnter, tea.KeyUp, tea.KeyEnter)
	p.input.Reset()
	key("second", tea.KeyEnter)
	if len(p.draft.Arguments) != 1 || p.draft.Arguments[0] != "second" {
		t.Fatal("argument editing", p.draft.Arguments)
	}
	key(tea.KeyUp, tea.KeyDelete, tea.KeyDown, tea.KeyEnter)
	field(contractorFolder, t.TempDir())
	field(contractorTimeout, "86401")
	if p.err == "" {
		t.Fatal("timeout")
	}
	field(contractorTimeout, "90")
	field(contractorExitCode, "256")
	if p.err == "" {
		t.Fatal("exit code")
	}
	field(contractorExitCode, "42")
	key(tea.KeyDown, tea.KeyUp, tea.KeyEnter, tea.KeyDown, tea.KeyEnter)
	if p.step == contractorAllowReply {
		field(contractorAllowReply, "yes")
		field(contractorDenyReply, "no")
	}
	if p.step != contractorReview || p.draft.TimeoutSeconds != 90 || p.draft.PermissionExitCode != 42 || !strings.Contains(m.renderContractors(120, 40), "fixture") {
		t.Fatal("review", p.step, p.err)
	}
	key(tea.KeyDown, tea.KeyUp)
	cmd := m.contractorKey(regKey(tea.KeyEnter))
	if cmd == nil || p.cancel == nil {
		t.Fatal("missing probe", p.err)
	}
	key(tea.KeyEsc)
	m.finishContractorTest(contractorTestResult{panel: p})
	if !p.cancelled || p.err != uiText("contractor_probe_cancelled") {
		t.Fatal("cancelled test reported success", p.err)
	}
	if _, ok := config.Contractor(p.draft.ToolName()); ok {
		t.Fatal("cancelled draft persisted")
	}
}
