package react

import (
	"context"
	"strings"

	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/i18n"
)

const scheduleProposalTool = "propose_schedule"

func registerScheduleProposal(reg *ToolRegistry, hooks Hooks, mode OperatingMode, liveMode func() OperatingMode, agent config.AgentConfig) {
	ui, ok := hooks.(interface {
		ProposeSchedule(context.Context, string, string) bool
	})
	def := scheduleToolDefinition(scheduleProposalTool,
		i18n.T("schedule_propose_tool", "Open a schedule draft for the user to review and authorize."), "prompt")
	allowed := ok && liveMode != nil && mode != ModeFullAuto && agent.ToolPermission(scheduleProposalTool) != config.ToolDisabled
	reg.entries[scheduleProposalTool] = ToolEntry{Def: def, BoundToLLM: allowed, Execute: func(ctx context.Context, args map[string]any) string {
		if !allowed || liveMode() == ModeFullAuto || ctx.Err() != nil {
			return i18n.T("schedule_propose_blocked", "Schedule proposals require user authorization and are unavailable in Full Auto.")
		}
		prompt, _ := args["prompt"].(string)
		if strings.TrimSpace(prompt) == "" || len(prompt) > 8192 || !ui.ProposeSchedule(ctx, agent.Name, prompt) {
			return i18n.T("schedule_propose_declined", "The schedule was not saved.")
		}
		return i18n.T("schedule_saved", "Schedule saved.")
	}}
	if allowed {
		reg.llmDefs = append(reg.llmDefs, def)
	}
}
