package orchestrator

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/debuglog"
	"github.com/rock-lab/fedlite/internal/react"
	"github.com/rock-lab/fedlite/internal/session"
)

type backgroundChatObserver interface {
	OpenBackgroundChat(*session.SessionManager, string, string, func(string) bool) react.Hooks
	CloseBackgroundChat(*session.SessionManager)
}

// Called with chatLock held before the shared team storage changes.
func (o *Orchestrator) stopBackgroundChats() {
	if o.cancelBackground != nil {
		o.cancelBackground()
		o.backgroundWorkers.Wait()
		o.backgroundContext, o.cancelBackground = nil, nil
	}
}

func (o *Orchestrator) startBackgroundChat(team, title, prompt string, approve func(context.Context, react.Hooks) bool, scheduled ...config.Schedule) bool {
	observer, ok := o.Hooks.(backgroundChatObserver)
	if !ok {
		return false
	}
	o.chatLock.Lock()
	defer o.chatLock.Unlock()
	if o.closed || o.Paths.TeamDir() != team {
		if len(scheduled) > 0 {
			o.pendingSchedules.Delete(schedulePendingKey{team, scheduled[0].ID})
		}
		return true
	}
	if o.backgroundContext == nil {
		o.backgroundContext, o.cancelBackground = context.WithCancel(context.Background())
	}
	ctx, cancel := context.WithCancel(o.backgroundContext)
	paths := o.Paths.Snapshot()
	agent := o.ActiveAgent()
	var job *config.Schedule
	if len(scheduled) > 0 {
		job = &scheduled[0]
		var exists bool
		agent, exists = o.Agents.GetAgent(job.Agent)
		if !exists {
			cancel()
			return false
		}
		paths.SetWorkspaceDir(job.Workspace)
	}
	sm := session.NewDetachedSession(paths, o.DB, o.Agents, o.Memory)
	if job != nil {
		sm.ClearAllContexts(true)
	}
	sm = sm.Scope()

	var lock sync.Mutex
	var queued []string
	accepting := true
	send := func(text string) bool {
		lock.Lock()
		defer lock.Unlock()
		if !accepting || ctx.Err() != nil || len(queued) >= 16 {
			return false
		}
		queued = append(queued, text)
		return true
	}
	take := func(finish bool) []string {
		lock.Lock()
		defer lock.Unlock()
		messages := queued
		queued = nil
		if finish && len(messages) == 0 {
			accepting = false
		}
		return messages
	}

	hooks := observer.OpenBackgroundChat(sm, title, prompt, send)
	runner := react.NewRunner(paths, o.DB, o.Keystore, o.LLMClient, o.Pacer, o.MCP, o.Memory, sm, o.Agents, hooks)
	if job != nil {
		runner = runner.ForSchedule(*job)
	}
	o.backgroundWorkers.Add(1)
	go func() {
		defer o.backgroundWorkers.Done()
		defer observer.CloseBackgroundChat(sm)
		defer cancel()
		if job != nil {
			defer o.pendingSchedules.Delete(schedulePendingKey{team, job.ID})
		}
		defer debuglog.RecoverWorker("orchestrator.backgroundChat")

		if !approve(ctx, hooks) || ctx.Err() != nil {
			return
		}
		mode := o.Mode()
		runCtx := ctx
		if job != nil {
			mode = react.ModeSafe
			var stop context.CancelFunc
			runCtx, stop = context.WithTimeout(ctx, 10*time.Minute)
			defer stop()
		}
		sm.InitAgentSession(agent, o.Agents.AllAgents())
		for text := prompt; text != "" && runCtx.Err() == nil; text = strings.Join(take(true), "\n") {
			sm.AppendTargetedUserMessage(agent.Name, text)
			result, err := runner.RunWithToolInput(runCtx, agent, mode, "", text, func(before bool) []string {
				if before {
					return nil
				}
				return take(false)
			})
			if err != nil {
				if ctx.Err() == nil {
					logTurnFailure(hooks, agent.Name, err)
				}
				return
			}
			sm.BroadcastMessage(agent.Name, result.FullAIResponse, true, result.ToolOutputs, result.ToolCalls, result.AffectSnapshot)
		}
	}()
	return true
}
