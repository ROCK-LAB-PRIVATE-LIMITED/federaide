//go:build !windows

package tests

import (
	"context"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/rock-lab/fedlite/internal/tools"
)

func TestBackgroundJobCtrlAStopsJobWhileIdle(t *testing.T) {
	m, orch, _ := newChatTestModel(t)
	ctx := tools.WithTerminalOwner(context.Background(), tools.TerminalOwner{
		Team: orch.Paths.TeamDir(), Conversation: orch.Sessions.CurrentSessionID(), Agent: orch.ActiveAgent().Name,
	})
	id, err := tools.StartBackgroundJob(ctx, orch.Paths.WorkspaceDir(), orch.Paths.TeamDir(), "read value", nil)
	if err != nil {
		t.Fatal(err)
	}
	if orch.IsBusy() {
		t.Fatal("expected no active agent turn")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlA})
	if got := tools.ControlBackgroundJobWithOptions(ctx, id, "status", tools.TerminalResumeOptions{}, nil); !strings.Contains(got, "not found") {
		t.Fatalf("Ctrl+A did not remove the job: %s", got)
	}
}
