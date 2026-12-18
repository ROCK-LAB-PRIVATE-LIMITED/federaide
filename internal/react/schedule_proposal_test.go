package react

import (
	"context"
	"testing"

	"github.com/rock-lab/fedlite/internal/config"
)

type proposalHooks struct {
	Hooks
	count int
}

func (h *proposalHooks) ProposeSchedule(context.Context, string, string) bool {
	h.count++
	return true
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
