package react

import (
	"context"
	"strings"
	"time"

	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/i18n"
)

const scheduleProposalTool = "propose_schedule"
const scheduleStartLayout = "2006-01-02 15:04"

func registerScheduleProposal(reg *ToolRegistry, hooks Hooks, mode OperatingMode, liveMode func() OperatingMode, agent config.AgentConfig) {
	ui, ok := hooks.(interface {
		ProposeSchedule(context.Context, string, string, time.Time) bool
	})
	def := scheduleToolDefinition(scheduleProposalTool,
		i18n.T("schedule_propose_tool", "Open a one-time schedule draft for the user to review and authorize. The user can choose to repeat it."), "prompt", "start_at")
	def.Function.Parameters["required"] = []string{"prompt"}
	def.Function.Parameters["properties"].(map[string]any)["start_at"] = map[string]any{
		"type": "string", "description": i18n.T("schedule_propose_start", "Optional local start time in YYYY-MM-DD HH:MM format."),
	}
	allowed := ok && liveMode != nil && mode != ModeFullAuto && agent.ToolPermission(scheduleProposalTool) != config.ToolDisabled
	reg.entries[scheduleProposalTool] = ToolEntry{Def: def, BoundToLLM: allowed, Execute: func(ctx context.Context, args map[string]any) string {
		if !allowed || liveMode() == ModeFullAuto || ctx.Err() != nil {
			return i18n.T("schedule_propose_blocked", "Schedule proposals require user authorization and are unavailable in Full Auto.")
		}
		prompt, _ := args["prompt"].(string)
		var start time.Time
		if raw, provided := args["start_at"]; provided {
			value, ok := raw.(string)
			var err error
			start, err = time.ParseInLocation(scheduleStartLayout, value, time.Local)
			if !ok || err != nil || start.Format(scheduleStartLayout) != value {
				return i18n.T("schedule_propose_invalid_start", "Use a valid local start time in YYYY-MM-DD HH:MM format.")
			}
		}
		if strings.TrimSpace(prompt) == "" || len(prompt) > 8192 || !ui.ProposeSchedule(ctx, agent.Name, prompt, start) {
			return i18n.T("schedule_propose_declined", "The schedule was not saved.")
		}
		return i18n.T("schedule_saved", "Schedule saved.")
	}}
	if allowed {
		reg.llmDefs = append(reg.llmDefs, def)
	}
}
