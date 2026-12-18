package react

import (
	"context"
	"testing"
	"time"

	"github.com/rock-lab/fedlite/internal/config"
)

type proposalHooks struct {
	Hooks
	count int
	start time.Time
}

func (h *proposalHooks) ProposeSchedule(_ context.Context, _, _ string, start time.Time) bool {
	h.count++
	h.start = start
	return true
}

func TestScheduleProposalPassesLocalStartForReview(t *testing.T) {
	hooks := &proposalHooks{}
	reg := &ToolRegistry{entries: map[string]ToolEntry{}}
	registerScheduleProposal(reg, hooks, ModeSafe, func() OperatingMode { return ModeSafe }, config.AgentConfig{})
	entry, _ := reg.Tool(scheduleProposalTool)
	entry.Execute(t.Context(), map[string]any{"prompt": "Summarize notes", "start_at": "2026-02-30 09:15"})
	if hooks.count != 0 {
		t.Fatal("invalid start time reached the proposal editor")
	}
	entry.Execute(t.Context(), map[string]any{"prompt": "Summarize notes", "start_at": "2026-12-24 09:15"})
	if hooks.count != 1 || hooks.start.Format(scheduleStartLayout) != "2026-12-24 09:15" {
		t.Fatalf("start time did not reach the proposal editor: %v", hooks.start)
	}
}

func TestScheduleProposalRejectsFullAutoEvenOnDirectInvocation(t *testing.T) {
	for _, mode := range []OperatingMode{ModeSafe, ModeSemiAuto, ModeFullAuto} {
		t.Run(string(mode), func(t *testing.T) {
			hooks := &proposalHooks{}
			reg := &ToolRegistry{entries: map[string]ToolEntry{}}
			live := mode
			registerScheduleProposal(reg, hooks, mode, func() OperatingMode { return live }, config.AgentConfig{})
			entry, ok := reg.Tool(scheduleProposalTool)
			if !ok || entry.BoundToLLM != (mode != ModeFullAuto) {
				t.Fatal("proposal visibility does not match mode")
			}
			args := map[string]any{"prompt": "Summarize yesterday's notes"}
			live = ModeFullAuto
			entry.Execute(context.Background(), args)
			if hooks.count != 0 {
				t.Fatal("direct call opened a proposal in Full Auto")
			}
			live = ModeSafe
			entry.Execute(context.Background(), args)
			if mode == ModeFullAuto && hooks.count != 0 || mode != ModeFullAuto && hooks.count != 1 {
				t.Fatal("initial Full Auto mode or supported mode was handled incorrectly")
			}
		})
	}
}
