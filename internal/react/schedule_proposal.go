package react

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/i18n"
)

const scheduleProposalTool = "propose_schedule"
const scheduleStartLayout = "2006-01-02 15:04"

type contractorScheduleDraftKey struct{}

type ContractorScheduleDraft struct {
	Resume    config.ContractorResume
	Workspace string
}

func ProposedContractorSchedule(ctx context.Context) (ContractorScheduleDraft, bool) {
	draft, ok := ctx.Value(contractorScheduleDraftKey{}).(ContractorScheduleDraft)
	return draft, ok
}

func registerScheduleProposal(reg *ToolRegistry, hooks Hooks, mode OperatingMode, liveMode func() OperatingMode, agent config.AgentConfig) {
	ui, ok := hooks.(interface {
		ProposeSchedule(context.Context, string, string, time.Time, string) bool
	})
	def := scheduleToolDefinition(scheduleProposalTool,
		i18n.T("schedule_propose_tool", "Open a schedule draft for password approval. The tool returns after review. The saved job runs later in a background chat. The schedule defaults to one time. Set resume_ref to schedule a saved contractor thread in its original folder."), "prompt", "start_at", "repeat", "resume_ref")
	def.Function.Parameters["required"] = []string{"prompt"}
	def.Function.Parameters["properties"].(map[string]any)["start_at"] = map[string]any{
		"type": "string", "description": i18n.T("schedule_propose_start", "Optional local start time in YYYY-MM-DD HH:MM format."),
	}
	repeats := config.ScheduleRepeatOptions()
	def.Function.Parameters["properties"].(map[string]any)["repeat"] = map[string]any{
		"type": "string", "enum": repeats, "description": i18n.T("schedule_propose_repeat", "Optional repeat rate. Omit it for a one-time schedule."),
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
		repeat := "once"
		if raw, provided := args["repeat"]; provided {
			value, ok := raw.(string)
			if !ok || !slices.Contains(repeats, value) {
				return i18n.T("schedule_propose_invalid_repeat", "Choose once, hourly, daily, weekly, monthly, or annually.")
			}
			repeat = value
		}
		if raw, provided := args["resume_ref"]; provided {
			ref, ok := raw.(string)
			if !ok || ref == "" || reg.keystore == nil || repeat != "once" || start.IsZero() || !start.After(time.Now()) {
				return i18n.T("schedule_contractor_resume_invalid", "A contractor resume requires a saved reference and a future local start time for a one-time schedule.")
			}
			thread, err := reg.keystore.ContractorThread(reg.team, agent.Name, ref)
			profile, ok := config.Contractor(thread.Tool)
			if err != nil || !ok || !thread.Matches(profile) {
				return i18n.T("contractor_thread_unavailable", "The saved contractor thread, profile, or original folder is unavailable.")
			}
			draft := ContractorScheduleDraft{Resume: config.ContractorResume{Reference: ref, Tool: thread.Tool}, Workspace: thread.Folder}
			ctx = context.WithValue(ctx, contractorScheduleDraftKey{}, draft)
			prompt = continuationPrompt(prompt)
		}
		if strings.TrimSpace(prompt) == "" || len(prompt) > 8192 || !ui.ProposeSchedule(ctx, agent.Name, prompt, start, repeat) {
			return i18n.T("schedule_propose_declined", "The schedule was not saved.")
		}
		return i18n.T("schedule_propose_saved", "Schedule saved. The scheduler will handle the due run in a separate background chat.")
	}}
	if allowed {
		reg.llmDefs = append(reg.llmDefs, def)
	}
}
