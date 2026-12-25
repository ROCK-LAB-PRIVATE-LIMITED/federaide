package orchestrator

import (
	"context"
	"sync/atomic"

	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/react"
	"github.com/rock-lab/fedlite/internal/session"
)

// A peer that finishes early may stream its answer to the user, but must
// not broadcast it into another member's history before that member reads it.
type stageStart struct {
	remaining atomic.Int32
	started   chan struct{}
}

func (s *stageStart) arrive() {
	if s.remaining.Add(-1) == 0 {
		close(s.started)
	}
}

func (o *Orchestrator) launchStage(ctx context.Context, sm *session.SessionManager, hooks react.Hooks, agents []config.AgentConfig, prompt string, batchID int64) {
	var start *stageStart
	if len(agents) > 1 {
		start = &stageStart{started: make(chan struct{})}
		start.remaining.Store(int32(len(agents)))
	}
	for _, a := range agents {
		go o.runStageMember(ctx, sm, hooks, a, prompt, batchID, turnPrompt{}, start)
	}
}

// The caller owns turnLock. Skip recipients removed since the plan was
// queued, including whole stages that no longer have participants.
func (o *Orchestrator) popStageLocked() ([]config.AgentConfig, bool) {
	for len(o.turnQueue) > 0 {
		stage := o.turnQueue[0]
		o.turnQueue = o.turnQueue[1:]
		agents := make([]config.AgentConfig, 0, len(stage.Names))
		for _, name := range stage.Names {
			if a, ok := o.Agents.GetAgent(name); ok {
				agents = append(agents, a)
			} else {
				delete(o.turnInputs, name)
			}
		}
		if len(agents) > 0 {
			return agents, stage.Parallel
		}
	}
	return nil, false
}

// Preserve existing assignments when peers request the same handoff.
// Deduplicate against the previous queue only, never against earlier
// stages in the same plan (e.g. @A @@B @@C @A).
func (o *Orchestrator) enqueueHandoffsLocked(plan []session.MentionStage) {
	if len(plan) == 0 {
		return
	}
	pending := o.turnQueue
	for _, stage := range plan {
		names := stage.Names[:0]
		for _, name := range stage.Names {
			if !hasQueuedAgent(pending, name) {
				names = append(names, name)
			}
		}
		if len(names) > 0 {
			stage.Names = names
			o.turnQueue = append(o.turnQueue, stage)
		}
	}
}
