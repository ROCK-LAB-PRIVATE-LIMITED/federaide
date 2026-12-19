package orchestrator

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/rock-lab/fedlite/internal/affect"
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/contractor"
	"github.com/rock-lab/fedlite/internal/debuglog"
	"github.com/rock-lab/fedlite/internal/i18n"
	"github.com/rock-lab/fedlite/internal/react"
	"github.com/rock-lab/fedlite/internal/session"
)

type backgroundChatObserver interface {
	OpenBackgroundChat(*session.SessionManager, string, string, string, bool, func(string) bool) react.Hooks
	StartBackgroundChat(*session.SessionManager)
	CloseBackgroundChat(*session.SessionManager)
}

func emitVoiceReply(hooks react.Hooks, agent config.AgentConfig, text string, snapshot *affect.AffectSnapshot) {
	if sink, ok := hooks.(interface {
		OnVoiceReply(config.AgentConfig, string, *affect.AffectSnapshot)
	}); ok && text != "" {
		sink.OnVoiceReply(agent, text, snapshot)
	}
}

// Called with chatLock held before the shared team storage changes.
func (o *Orchestrator) stopBackgroundChats() {
	if o.cancelBackground != nil {
		o.cancelBackground()
		o.backgroundWorkers.Wait()
		o.backgroundContext, o.cancelBackground = nil, nil
	}
}

func (o *Orchestrator) startBackgroundChat(team, title, prompt string, key backgroundChatKey, job *config.Schedule,
	dispatchPeer string, approve func(context.Context, react.Hooks) bool, done func()) bool {
	observer, ok := o.Hooks.(backgroundChatObserver)
	if !ok && job != nil {
		return false
	}
	o.chatLock.Lock()
	defer o.chatLock.Unlock()
	if o.closed || o.Paths.TeamDir() != team {
		if done != nil {
			done()
		}
		return true
	}
	if o.backgroundContext == nil {
		o.backgroundContext, o.cancelBackground = context.WithCancel(context.Background())
	}
	ctx, cancel := context.WithCancel(o.backgroundContext)
	paths := o.Paths.Snapshot()
	agent := o.ActiveAgent()
	if job != nil {
		var exists bool
		agent, exists = o.Agents.GetAgent(job.Agent)
		if !exists {
			cancel()
			return false
		}
		paths.SetWorkspaceDir(job.Workspace)
	}
	previous, release := o.backgroundQueue.enqueue(key)
	o.backgroundWorkers.Add(1)
	go func() {
		defer o.backgroundWorkers.Done()
		defer release()
		defer cancel()
		if done != nil {
			defer done()
		}
		defer debuglog.RecoverWorker("orchestrator.backgroundChat")
		o.runBackgroundChat(ctx, previous, observer, paths, agent.Name, job, dispatchPeer, title, prompt, approve)
	}()
	return true
}

func (o *Orchestrator) runBackgroundChat(ctx context.Context, previous <-chan struct{}, observer backgroundChatObserver, paths *config.Paths,
	agentName string, job *config.Schedule, dispatchPeer, title, prompt string, approve func(context.Context, react.Hooks) bool) {
	if ctx.Err() != nil {
		return
	}
	var state config.BackgroundStatePermissions
	if job != nil {
		state = job.State
	} else if policy, err := o.Keystore.IncomingDispatchPolicy(paths.TeamDir(), dispatchPeer); err == nil {
		state = policy.State
	}
	sm := session.NewBackgroundSession(paths, o.DB, o.Agents, o.Memory, state).Scope()
	defer react.CloseContractors(paths.TeamDir(), sm.CurrentSessionID(), true)

	var lock sync.Mutex
	var queued, callbacks []string
	jobs := make(map[string]bool)
	wake := make(chan struct{}, 1)
	signal := func() {
		select {
		case wake <- struct{}{}:
		default:
		}
	}
	notify := func(tool string, event contractor.Event) {
		lock.Lock()
		defer lock.Unlock()
		if event.State == "started" {
			jobs[event.ID] = true
			return
		}
		if !jobs[event.ID] || ctx.Err() != nil {
			return
		}
		if event.State != "waiting" {
			delete(jobs, event.ID)
		}
		callbacks = append(callbacks, contractorFollowUp(tool, event))
		signal()
	}
	accepting := previous == nil
	send := func(text string) bool {
		lock.Lock()
		defer lock.Unlock()
		if !accepting || ctx.Err() != nil || len(queued) >= 16 {
			return false
		}
		queued = append(queued, text)
		signal()
		return true
	}
	take := func() []string {
		lock.Lock()
		defer lock.Unlock()
		messages := queued
		queued = nil
		return messages
	}

	next := func(run context.Context) string {
		for run.Err() == nil {
			lock.Lock()
			if len(queued) > 0 {
				text := strings.Join(queued, "\n")
				queued = nil
				lock.Unlock()
				return text
			}
			if len(callbacks) > 0 {
				text := callbacks[0]
				callbacks[0] = ""
				callbacks = callbacks[1:]
				lock.Unlock()
				return text
			}
			if len(jobs) == 0 {
				accepting = false
				lock.Unlock()
				return ""
			}
			lock.Unlock()
			select {
			case <-run.Done():
				return ""
			case <-wake:
			}
		}
		return ""
	}
	hooks := o.Hooks
	if observer != nil {
		hooks = observer.OpenBackgroundChat(sm, title, prompt, agentName, previous != nil, send)
		defer observer.CloseBackgroundChat(sm)
	}
	if previous != nil {
		select {
		case <-previous:
		case <-ctx.Done():
			return
		}
	}
	agent, exists := o.Agents.GetAgent(agentName)
	if !exists || ctx.Err() != nil {
		return
	}
	if previous != nil {
		lock.Lock()
		accepting = true
		lock.Unlock()
		if observer != nil {
			observer.StartBackgroundChat(sm)
		}
	}
	runner := react.NewRunner(paths, o.DB, o.Keystore, o.LLMClient, o.Pacer, o.MCP, o.Memory, sm, o.Agents, hooks).WithTerminalRuntime(react.TerminalRuntime{ContractorNotify: notify})
	if job != nil {
		runner = runner.ForSchedule(*job)
	} else {
		runner = runner.ForIncomingDispatch(dispatchPeer)
	}
	if !approve(ctx, hooks) || ctx.Err() != nil {
		return
	}
	if job == nil && state != (config.BackgroundStatePermissions{}) {
		current, err := o.Keystore.IncomingDispatchPolicy(paths.TeamDir(), dispatchPeer)
		if err != nil || current.State != state {
			logTo(hooks, agent.Name, i18n.T("background_state_changed", "Background memory or affect permissions changed before the run started."))
			return
		}
	}
	runCtx := ctx
	if job != nil {
		var stop context.CancelFunc
		runCtx, stop = context.WithTimeout(ctx, 10*time.Minute)
		defer stop()
	}
	sm.InitAgentSession(agent, o.Agents.AllAgents())
	if job != nil && job.ContractorResume != nil {
		sm.AppendTargetedUserMessage(agent.Name, prompt)
		call, output, err := runner.RunScheduledContractor(runCtx, *job)
		if err != nil {
			if ctx.Err() == nil {
				logTurnFailure(hooks, agent.Name, err)
			}
			return
		}
		sm.BroadcastMessage(agent.Name, "", true, []session.ToolOutputRecord{output}, []session.ToolCallRecord{call}, nil)
		return
	}
	for text := prompt; text != "" && runCtx.Err() == nil; text = next(runCtx) {
		sm.AppendTargetedUserMessage(agent.Name, text)
		result, err := runner.RunWithToolInput(runCtx, agent, react.ModeSafe, "", text, func(before bool) []string {
			if before {
				return nil
			}
			return take()
		})
		if err != nil {
			if ctx.Err() == nil {
				logTurnFailure(hooks, agent.Name, err)
			}
			return
		}
		sm.BroadcastMessage(agent.Name, result.FullAIResponse, true, result.ToolOutputs, result.ToolCalls, result.AffectSnapshot)
		if runCtx.Err() == nil && sm.IsCurrent() {
			emitVoiceReply(hooks, agent, strings.TrimSpace(result.FullAIResponse), result.AffectSnapshot)
		}
	}
}
