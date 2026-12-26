package orchestrator

import (
	"context"

	"github.com/rock-lab/fedlite/internal/contractor"
	"github.com/rock-lab/fedlite/internal/i18n"
	"github.com/rock-lab/fedlite/internal/react"
	"github.com/rock-lab/fedlite/internal/session"
	"github.com/rock-lab/fedlite/internal/tools"
	"github.com/rock-lab/fedlite/internal/worker"
)

type jobFollowUp struct {
	chat   *session.SessionManager
	agent  string
	prompt string
}

func (o *Orchestrator) enqueueJobFollowUp(chat *session.SessionManager, agent string, epoch uint64, event tools.BackgroundJobEvent) {
	prompt := i18n.Tf("background_job_event_exit", "Background job %s exited. Check its status or logs and report the outcome.", event.ID)
	if event.Failed {
		prompt = i18n.Tf("background_job_event_failure", "Background job %s exited unsuccessfully. Check its status or logs and report the outcome.", event.ID)
	}
	if event.NeedsInput {
		prompt = i18n.Tf("background_job_event_input", "Background job %s may need input. Check its logs and respond appropriately.", event.ID)
	}
	if o.enqueueToolFollowUp(chat, agent, epoch, prompt) {
		o.dispatchJobFollowUps()
	}
}

func contractorFollowUp(tool string, event contractor.Event) string {
	return i18n.Tf("contractor_event", "Contractor job %s reported %s. Use %s with the job ID to check status, collect its result, or handle a pending input or approval request.", event.ID, event.State, tool)
}

func (o *Orchestrator) enqueueToolFollowUp(chat *session.SessionManager, agent string, epoch uint64, prompt string) bool {
	o.turnLock.Lock()
	if epoch != o.jobEventEpoch || !chat.IsCurrent() {
		o.turnLock.Unlock()
		return false
	}
	o.jobFollowUps = append(o.jobFollowUps, jobFollowUp{chat, agent, prompt})
	o.turnLock.Unlock()
	return true
}

func (o *Orchestrator) dispatchJobFollowUps() {
	defer worker.Recover(nil)
	o.chatLock.Lock()
	defer o.chatLock.Unlock()
	o.turnLock.Lock()
	if len(o.jobFollowUps) == 0 || len(o.runningAgents) > 0 || o.isCompressing || o.flow != nil {
		o.turnLock.Unlock()
		return
	}
	var next jobFollowUp
	for len(o.jobFollowUps) > 0 {
		next = o.jobFollowUps[0]
		o.jobFollowUps[0] = jobFollowUp{}
		o.jobFollowUps = o.jobFollowUps[1:]
		if next.chat.IsCurrent() {
			break
		}
		next = jobFollowUp{}
	}
	if next.chat == nil {
		o.turnLock.Unlock()
		return
	}
	agent, ok := o.Agents.GetAgent(next.agent)
	if !ok {
		o.turnLock.Unlock()
		go o.dispatchJobFollowUps()
		return
	}
	if o.batchCancel != nil {
		o.batchCancel()
	}
	ctx, cancel := context.WithCancel(context.Background())
	o.batchCancel = cancel
	o.currentBatchID++
	batch := o.currentBatchID
	o.runningAgents[agent.Name] = true
	o.flow = &workflow{stages: []*stage{{members: []*assignment{{name: agent.Name, follow: turnPrompt{text: next.prompt}}}}}}
	o.turnLock.Unlock()
	o.startFlow(ctx, next.chat, react.ScopeHooks(o.Hooks, next.chat), batch, "")
}
