package tui

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/bubbles/textarea"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/mcp"
	"github.com/rock-lab/fedlite/internal/orchestrator"
	"github.com/rock-lab/fedlite/internal/react"
	"github.com/rock-lab/fedlite/internal/session"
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

func TestScopedTerminalApprovalContinuesAfterCtrlT(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	paths := config.NewPaths(t.TempDir())
	keys := config.NewKeystore(paths, false)
	if err := keys.Unlock("fixture-password"); err != nil {
		t.Fatal(err)
	}
	agents := session.NewAgentManager(paths, keys)
	agent := config.AgentConfig{Name: "Rita"}
	if err := agents.SaveAgent(agent); err != nil {
		t.Fatal(err)
	}
	sm := session.NewDetachedSession(paths, nil, agents, nil)
	hooks := NewHooks()
	defer hooks.Close()
	orch := &orchestrator.Orchestrator{Paths: paths, Sessions: sm, Agents: agents, Keystore: keys}
	orch.SetMode(react.ModeSemiAuto)
	m := Model{orch: orch, hooks: hooks, input: textarea.New(), sty: LoadTheme("kitt")}

	reg := react.BuildToolRegistry(paths, keys, nil, nil, nil, agent, orch.Mode(), mcp.NewManager(paths, keys), nil,
		sm, agents, react.ScopeHooks(hooks, sm.Scope()), react.TerminalRuntime{Mode: orch.Mode})
	tool, ok := reg.Tool("run_terminal_command")
	if !ok {
		t.Fatal("missing foreground terminal tool")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	result := make(chan string, 1)
	go func() {
		result <- tool.Execute(ctx, map[string]any{"command": "echo MODE_CYCLE_TEST", "timeout_seconds": 1})
	}()
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	for m.mode != modeConfirm {
		var event tea.Msg
		hooks.mu.Lock()
		if len(hooks.queue) > 0 {
			event, hooks.queue = hooks.queue[0], hooks.queue[1:]
		}
		hooks.mu.Unlock()
		if event != nil {
			m.Update(event)
		}
		select {
		case <-ctx.Done():
			t.Fatal("the scoped tool confirmation never reached the foreground")
		case out := <-result:
			t.Fatalf("the tool returned before the user changed modes: %s", out)
		case <-tick.C:
		}
	}
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlT})
	if m.mode != modeChat || orch.Mode() != react.ModeFullAuto {
		t.Fatal("Ctrl+T did not close the full-auto terminal permission modal")
	}
	select {
	case out := <-result:
		if !strings.Contains(out, "MODE_CYCLE_TEST") {
			t.Fatalf("the terminal command did not proceed after the mode change: %s", out)
		}
	case <-ctx.Done():
		t.Fatal("the terminal command remained blocked after the modal closed")
	}
}
