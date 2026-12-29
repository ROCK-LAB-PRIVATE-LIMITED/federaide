package tui

import (
	tea "github.com/charmbracelet/bubbletea"
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/react"
	"strings"
	"testing"
)

func TestRegressionQueuedPrompts(t *testing.T) {
	m := regModel(t)
	m.orch.SetMode(react.ModeSemiAuto)
	for _, answer := range []string{"yes", "no", "use another path"} {
		m.Update(turnStartMsg{agent: "Rita"})
		m.Update(toolCallMsg{agent: "Rita", toolName: "save_file", args: map[string]any{"filepath": "draft"}})
		approved := make(chan confirmReply, 1)
		option := make(chan string, 1)
		dispatch := make(chan bool, 1)
		terminal := make(chan termInputReply, 1)
		m.Update(confirmReqMsg{agent: "Rita", toolName: "save_file", replyCh: approved})
		m.Update(clarifyReqMsg{agent: "Rita", question: "destination?", options: []string{"first", "second"}, replyCh: option})
		m.Update(dispatchReqMsg{replyCh: dispatch})
		m.Update(termInputReqMsg{agent: "Rita", prompt: "password", isSecret: true, replyCh: terminal})
		if m.mode != modeConfirm || len(m.pendingReqs) != 3 || m.View() == "" {
			t.Fatal("wrong request order", m.mode)
		}
		m.handleSubmit(answer)
		if len(approved) != 1 || m.mode != modeClarify {
			t.Fatal("confirmation blocked")
		}
		r := <-approved
		if r.approved != (answer == "yes") || (answer == "use another path" && r.comment != answer) {
			t.Fatal(r)
		}
		m.handleSubmit("2")
		if len(option) != 1 || <-option != "second" || m.mode != modeDispatch {
			t.Fatal("option mismatch")
		}
		m.handleSubmit("n")
		if len(dispatch) != 1 || <-dispatch || m.mode != modeTermInput {
			t.Fatal("dispatch mismatch")
		}
		m.handleSubmit("  literal value  ")
		if len(terminal) != 1 || (<-terminal).input != "  literal value  " || m.mode != modeChat || strings.Contains(m.View(), "literal value") {
			t.Fatal("terminal input leaked or changed")
		}
		if r.approved {
			m.Update(toolResultMsg{agent: "Rita", toolName: "save_file", summary: "saved"})
		} else {
			m.Update(toolErrorMsg{agent: "Rita", toolName: "save_file", errMsg: "declined"})
		}
		m.Update(turnEndMsg{agent: "Rita"})
		if m.activeToolForAgent("Rita", "save_file") != nil {
			t.Fatal("tool still active")
		}
	}
}
func TestRegressionCLIOptions(t *testing.T) {
	for _, args := range [][]string{{"--workspace", "folder", "-r", "3"}, {"--workspace=folder", "--resume=3"}, {"folder", "-r=3"}} {
		w, n, p, h, _, _, _, err := parseCLIArgsFull(args)
		if err != "" || w != "folder" || n != 3 || p != "" || h {
			t.Fatal(args, w, n, p, h, err)
		}
	}
	for _, args := range [][]string{{"-p"}, {"--prompt=hello", "--resume"}, {"-r", "-p", "hello"}} {
		if _, _, _, _, _, _, _, err := parseCLIArgsFull(args); err == "" {
			t.Fatal("invalid args accepted", args)
		}
	}
	_, _, prompt, help, path, _, _, err := parseCLIArgsFull([]string{"--help", "--ide=source file", "--prompt=hello world"})
	if err != "" || !help || path == nil || *path != "source file" || prompt != "hello world" {
		t.Fatal("options dropped", err)
	}
}
func TestRegressionUnlockAndDismiss(t *testing.T) {
	m := regModel(t)
	m.mode = modeUnlock
	m.handleSubmit("incorrect")
	if m.mode != modeUnlock {
		t.Fatal("wrong password accepted")
	}
	m.handleSubmit("test password")
	if m.mode != modeChat {
		t.Fatal("valid password rejected")
	}
	if err := m.orch.Agents.SaveAgent(config.DefaultAgentConfig("Ada")); err != nil {
		t.Fatal(err)
	}
	regPress(m, tea.KeyCtrlG)
	if m.orch.ActiveAgent().Name != "Ada" {
		t.Fatal("agent shortcut")
	}
	regPress(m, tea.KeyCtrlG)
	if m.orch.ActiveAgent().Name != "Rita" {
		t.Fatal("agent cycle")
	}
	regPress(m, tea.KeyCtrlO)
	if m.toolPicker == nil {
		t.Fatal("tool shortcut")
	}
	regPress(m, tea.KeyEsc)
}

func TestISHDisplayFlag(t *testing.T) {
	_, _, prompt, _, _, args, ish, err := parseCLIArgsFull([]string{"-rec", "-ish", "-p", "hello"})
	if err != "" || !ish || prompt != "hello" || strings.Join(args, " ") != "-ish -p hello" {
		t.Fatal(ish, prompt, args, err)
	}
	_, _, prompt, _, _, _, ish, err = parseCLIArgsFull([]string{"-p", "-ish"})
	if err != "" || ish || prompt != "-ish" {
		t.Fatal("consumed prompt as flag")
	}
	normal := regModel(t)
	m := newModel(normal.orch, normal.hooks, true)
	if m.chatViewport != nil || m.mouseOn || !m.usesPrimaryChat() || normal.chatViewport == nil || IsIPhoneMode() {
		t.Fatal("display flag changed device mode or failed to enable native scrollback")
	}
	m.overlay = overlayTeams
	if m.syncAltScreenCmd() != nil {
		t.Fatal("team picker left primary screen")
	}
}
