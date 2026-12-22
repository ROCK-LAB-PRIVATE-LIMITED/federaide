package orchestrator

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/rock-lab/fedlite/internal/debuglog"
	"github.com/rock-lab/fedlite/internal/i18n"
	"github.com/rock-lab/fedlite/internal/react"
)

type schedulePendingKey struct {
	team, id string
	dueAt    int64
}

func (o *Orchestrator) scheduleLoop(stop <-chan struct{}) {
	tick := time.NewTicker(15 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-stop:
			return
		case now := <-tick.C:
			o.checkSchedules(now)
		}
	}
}

func (o *Orchestrator) checkSchedules(now time.Time) {
	team := o.Paths.TeamDir()
	due, err := o.Keystore.DueSchedules(team, now)
	if err != nil {
		return
	}
	for _, occurrence := range due {
		job := occurrence.Schedule
		if _, exists := o.Agents.GetAgent(job.Agent); !exists {
			continue
		}
		key := schedulePendingKey{team, job.ID, occurrence.DueAt.Unix()}
		if _, pending := o.pendingSchedules.LoadOrStore(key, true); pending {
			continue
		}
		approve := func(ctx context.Context, hooks react.Hooks) bool {
			pending, err := o.Keystore.ScheduleOccurrencePending(team, occurrence, time.Now())
			if err != nil {
				logTurnFailure(hooks, job.Agent, err)
			}
			if !pending || ctx.Err() != nil {
				return false
			}
			run, comment := job.Automatic, ""
			if !run {
				run, comment = hooks.ConfirmToolExecution(ctx, job.Agent, "scheduled_run", map[string]any{
					"prompt": job.Prompt, "folder": job.Workspace, "tools": strings.Join(job.Tools, ", "),
				})
			}
			if ctx.Err() != nil {
				return false
			}
			snooze := !run && strings.EqualFold(strings.TrimSpace(comment), "snooze")
			handled, err := o.Keystore.HandleScheduleOccurrence(team, occurrence, time.Now(), snooze)
			if err != nil {
				logTurnFailure(hooks, job.Agent, err)
			} else if !handled {
				logTurnFailure(hooks, job.Agent, errors.New(i18n.T("schedule_permission_changed", "The scheduled job or its permissions changed.")))
			}
			if err != nil || !handled {
				return false
			}
			if !run {
				message := i18n.T("schedule_skipped", "Scheduled run skipped.")
				if snooze {
					message = i18n.T("schedule_snoozed", "Scheduled run snoozed for 15 minutes.")
				}
				logTo(hooks, job.Agent, message)
				return false
			}
			claimed, err := o.DB.ClaimScheduleRun(job.ID, occurrence.DueAt.Unix())
			if err != nil {
				logTurnFailure(hooks, job.Agent, err)
			} else if !claimed {
				logTo(hooks, job.Agent, i18n.T("schedule_already_claimed", "This occurrence has already been claimed."))
			}
			return err == nil && claimed
		}
		title := i18n.Tf("schedule_background_title", "Scheduled run · %s", job.Agent)
		done := func() {
			defer o.pendingSchedules.Delete(key)
			if err := o.Keystore.CompleteOneTimeSchedule(team, occurrence); err != nil {
				debuglog.Log("complete one-time schedule: %s", debuglog.CompactErr(err))
			}
		}
		if !o.startBackgroundChat(team, title, job.Prompt, backgroundChatKey{jobID: job.ID}, &job, "", approve, done) {
			done()
		}
	}
}
