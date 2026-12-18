package tui

import (
	"testing"

	"github.com/charmbracelet/bubbles/textarea"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/rock-lab/fedlite/internal/orchestrator"
	"github.com/rock-lab/fedlite/internal/react"
)

func TestPermissionModalRechecksWhenModeChanges(t *testing.T) {
	orch := &orchestrator.Orchestrator{}
	orch.SetMode(react.ModeSafe)
	modeReply, mandatoryReply := make(chan confirmReply, 1), make(chan confirmReply, 1)
	modeRequest := confirmReqMsg{agent: "Rita", toolName: "save_file", replyCh: modeReply,
		policy: func() (bool, bool) { return true, orch.Mode() != react.ModeFullAuto }}
	mandatory := confirmReqMsg{agent: "Rita", toolName: "contractor_codex", replyCh: mandatoryReply}

	m := Model{orch: orch, input: textarea.New(), mode: modeConfirm, activeReq: modeRequest, pendingReqs: []any{mandatory}}
	m.updateInner(tea.KeyMsg{Type: tea.KeyCtrlT})
	if orch.Mode() != react.ModeSemiAuto || len(modeReply) != 0 {
		t.Fatal("Semi Auto resolved a tool that still requires approval")
	}
	m.updateInner(tea.KeyMsg{Type: tea.KeyCtrlT})
	if orch.Mode() != react.ModeFullAuto || m.mode != modeConfirm {
		t.Fatal("mode change did not advance to the next required approval")
	}
	if active, ok := m.activeReq.(confirmReqMsg); !ok || active.replyCh != mandatoryReply || len(mandatoryReply) != 0 {
		t.Fatal("Full Auto bypassed a mandatory approval")
	}
	select {
	case reply := <-modeReply:
		if !reply.modeResolved {
			t.Fatal("tool was not told to recheck the live mode")
		}
	default:
		t.Fatal("the mode-dependent approval hung after switching to Full Auto")
	}
}

func TestModeChangeClearsLastEligibleModal(t *testing.T) {
	orch := &orchestrator.Orchestrator{}
	orch.SetMode(react.ModeSemiAuto)
	reply := make(chan confirmReply, 1)
	m := Model{orch: orch, input: textarea.New(), mode: modeConfirm, activeReq: confirmReqMsg{replyCh: reply,
		policy: func() (bool, bool) { return true, orch.Mode() != react.ModeFullAuto }}}
	m.updateInner(tea.KeyMsg{Type: tea.KeyCtrlT})
	if m.mode != modeChat || m.activeReq != nil || len(reply) != 1 {
		t.Fatal("Full Auto left the already-authorized modal open")
	}
}
