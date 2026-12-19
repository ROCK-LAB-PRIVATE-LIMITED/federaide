package react

import (
	"context"
	"errors"
	"time"

	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/i18n"
	"github.com/rock-lab/fedlite/internal/session"
	"github.com/rock-lab/fedlite/internal/tools"
)

// RunScheduledContractor resumes the exact reviewed thread without asking an
// agent to reconstruct the command or choose a session.
func (r *Runner) RunScheduledContractor(ctx context.Context, job config.Schedule) (session.ToolCallRecord, session.ToolOutputRecord, error) {
	target := job.ContractorResume
	if target == nil {
		return session.ToolCallRecord{}, session.ToolOutputRecord{}, errors.New(i18n.T("contractor_thread_unavailable", "The saved contractor thread, profile, or original folder is unavailable."))
	}
	owner := tools.TerminalOwner{Team: r.paths.TeamDir(), Conversation: r.sm.CurrentSessionID(), Agent: job.Agent}
	profile, ok := config.Contractor(target.Tool)
	thread, err := r.keystore.ContractorThread(owner.Team, owner.Agent, target.Reference)
	if err != nil || !ok || thread.Folder != job.Workspace || !thread.Matches(profile) {
		return session.ToolCallRecord{}, session.ToolOutputRecord{}, errors.New(i18n.T("contractor_thread_unavailable", "The saved contractor thread, profile, or original folder is unavailable."))
	}
	permit := func(c context.Context) bool {
		if c.Err() != nil || !r.sm.IsCurrent() {
			return false
		}
		schedules, err := r.keystore.Schedules(owner.Team)
		current, ok := config.Contractor(target.Tool)
		return err == nil && schedules[job.ID].SameDefinition(job) && ok && thread.Matches(current)
	}
	if !permit(ctx) {
		return session.ToolCallRecord{}, session.ToolOutputRecord{}, errors.New(i18n.T("schedule_permission_changed", "The scheduled job or its permissions changed."))
	}
	active, err := resumeSavedContractor(ctx, r.keystore, profile, contractorOwner(owner), target.Reference, thread.Folder, job.Prompt)
	if err != nil {
		return session.ToolCallRecord{}, session.ToolOutputRecord{}, err
	}
	defer active.Stop()
	args := map[string]any{"action": "resume", "resume_ref": target.Reference,
		"folder": r.keystore.RedactManagedText(owner.Team, thread.Folder), "prompt": r.keystore.RedactManagedText(owner.Team, job.Prompt)}
	if r.hooks != nil {
		r.hooks.OnToolCall(owner.Agent, "", target.Tool, args)
	}
	for {
		status := waitForContractor(ctx, active, profile, owner, r.keystore, r.hooks, 5*time.Second)
		if !permit(ctx) {
			if ctx.Err() != nil {
				return session.ToolCallRecord{}, session.ToolOutputRecord{}, ctx.Err()
			}
			return session.ToolCallRecord{}, session.ToolOutputRecord{}, errors.New(i18n.T("schedule_permission_changed", "The scheduled job or its permissions changed."))
		}
		if status.Request != nil {
			if handleContractorRequest(ctx, active, profile, owner, r.keystore, r.hooks, status.Request, permit, nil) {
				continue
			}
		} else if status.State == "running" {
			continue
		}
		status = rememberThread(r.keystore, owner, active, status)
		raw := contractorResult(r.keystore, owner.Team, status)
		if r.hooks != nil {
			r.hooks.OnToolResult(owner.Agent, "", target.Tool, raw)
		}
		return session.ToolCallRecord{ID: active.ID, Name: target.Tool, Args: args}, session.ToolOutputRecord{
			Name: target.Tool, ToolCallID: active.ID, Content: raw, CompressedContent: contractorModelResult(target.Tool, raw),
		}, nil
	}
}
