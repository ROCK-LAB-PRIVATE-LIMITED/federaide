package orchestrator

import (
	"context"
	"fmt"
	"slices"
	"sync"

	"github.com/rock-lab/fedlite/internal/i18n"
	"github.com/rock-lab/fedlite/internal/react"
	"github.com/rock-lab/fedlite/internal/session"
	"github.com/rock-lab/fedlite/internal/worker"
)

// One coordinator walks the tree in declaration order. Workers can only
// extend their own node. The UI reads the same nodes under turnLock.
// On resume, completed nodes and existing private views are reused.
type workflow struct {
	stages           []*stage
	stopping, paused bool
	asker            *assignment
	prompt, lead     string
}
type stage struct {
	parallel, joined bool
	members          []*assignment
}
type assignment struct {
	name, origin          string
	index                 int
	review, running, done bool
	view                  *session.SessionManager
	children              []*stage
	follow                turnPrompt
}

func stagesFor(plan []session.MentionStage, origin string) []*stage {
	var stages []*stage
	for i, p := range plan {
		s := &stage{parallel: p.Parallel}
		for _, name := range p.Names {
			s.members = append(s.members, &assignment{name: name, origin: origin, index: i + 1})
		}
		stages = append(stages, s)
	}
	return stages
}

// QueueStep is a pending stage. Path identifies the enclosing delegates.
type QueueStep struct {
	Path, Names      []string
	Parallel, Review bool
}

func pending(stages []*stage, path []string, steps *[]QueueStep) {
	for _, s := range stages {
		if s.joined {
			continue
		}
		q := QueueStep{Path: path, Parallel: s.parallel}
		for _, a := range s.members {
			if !a.running && !a.done {
				q.Names = append(q.Names, a.name)
				q.Review = a.review
			}
		}
		if len(q.Names) > 0 {
			*steps = append(*steps, q)
		}
		for _, a := range s.members {
			if len(a.children) > 0 {
				pending(a.children, append(slices.Clone(path), a.name), steps)
			}
		}
	}
}

func (o *Orchestrator) busyLocked() bool {
	return len(o.runningAgents) > 0 || o.isCompressing || o.flow != nil && !o.flow.paused
}

func (o *Orchestrator) queueLocked() (steps []QueueStep) {
	if o.flow != nil {
		pending(o.flow.stages, nil, &steps)
	}
	return
}

func (o *Orchestrator) QueueStatus() (running []string, queued []QueueStep, paused, busy bool) {
	o.turnLock.Lock()
	defer o.turnLock.Unlock()
	for name := range o.runningAgents {
		running = append(running, name)
	}
	return running, o.queueLocked(), o.flow != nil && o.flow.paused, o.busyLocked()
}

func (o *Orchestrator) AgentTurnStatus() (running, queued []string, paused, busy bool) {
	running, steps, paused, busy := o.QueueStatus()
	for _, q := range steps {
		queued = append(queued, q.Names...)
	}
	return
}

func (o *Orchestrator) queuedLocked(name string) bool {
	if o.flow == nil || o.flow.paused || o.flow.stopping {
		return false
	}
	for _, q := range o.queueLocked() {
		if slices.Contains(q.Names, name) {
			return true
		}
	}
	return false
}

type coordinator struct {
	*Orchestrator
	*workflow
	ctx   context.Context
	hooks react.Hooks
	batch int64
}

func (o *Orchestrator) startFlow(ctx context.Context, sm *session.SessionManager, hooks react.Hooks, batch int64, prompt string) {
	o.turnLock.Lock()
	defer o.turnLock.Unlock()
	if batch != o.currentBatchID || ctx.Err() != nil || o.flow == nil {
		return
	}
	f := o.flow
	f.prompt = prompt
	if f.lead == "" && len(f.stages) > 0 && len(f.stages[0].members) > 0 {
		f.lead = f.stages[0].members[0].name
	}
	c := &coordinator{o, f, ctx, hooks, batch}
	go c.run(sm)
}

func (c *coordinator) run(sm *session.SessionManager) {
	defer func() {
		c.turnLock.Lock()
		paused := false
		if c.flow == c.workflow && c.currentBatchID == c.batch {
			clear(c.runningAgents)
			if c.stopping {
				c.paused = true
				paused = true
			} else {
				c.flow = nil
			}
		}
		c.turnLock.Unlock()
		if paused {
			logTo(c.hooks, i18n.T("system", "System"), i18n.T("log_queue_paused_askuser", "Queue paused. Use @resume with your answer to continue."))
		}
		go c.dispatchJobFollowUps()
	}()
	defer worker.Recover(func() {
		logTurnFailure(c.hooks, "System", i18n.T("error_turn_worker_stopped", "The turn stopped unexpectedly."))
	})
	if !c.walk(sm, c.stages, nil) && c.ctx.Err() != nil {
		visitOpenBranches(c.stages, func(a *assignment) { a.view.DiscardBranch() })
	}
}

func (c *coordinator) walk(parent *session.SessionManager, stages []*stage, blocked []string) bool {
	for _, s := range stages {
		if s.joined {
			continue
		}
		if c.ctx.Err() != nil || !parent.IsCurrent() {
			return false
		}
		var launch []*assignment
		reserved := slices.Clone(blocked)
		for _, a := range s.members {
			if s.parallel {
				reserved = append(reserved, a.name)
			}
			if a.done {
				continue
			}
			if a.view == nil {
				if cfg, ok := c.Agents.GetAgent(a.name); ok {
					source := a.origin
					if source == "" {
						source = c.lead
					}
					parent.JoinConversation(source, cfg, c.Agents.AllAgents())
				}
			}
			launch = append(launch, a)
		}
		// Freeze every view before any worker can write to one.
		for _, a := range launch {
			if a.view == nil {
				a.view = parent
				if s.parallel {
					a.view = parent.Fork(a.name)
				}
			}
		}
		c.turnLock.Lock()
		if c.ctx.Err() != nil || c.flow != c.workflow || c.stopping {
			c.turnLock.Unlock()
			return false
		}
		for _, a := range launch {
			a.running = true
			c.runningAgents[a.name] = true
		}
		c.turnLock.Unlock()
		// Only the current stage has live workers. A brake cancels all
		// siblings immediately while allowing the question itself to finish.
		contexts := make([]context.Context, len(launch))
		cancels := make([]context.CancelFunc, len(launch))
		for i := range launch {
			contexts[i], cancels[i] = context.WithCancel(c.ctx)
		}
		var wg sync.WaitGroup
		for i, a := range launch {
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer cancels[i]()
				stop := func() {
					c.turnLock.Lock()
					defer c.turnLock.Unlock()
					if c.flow != c.workflow || c.stopping {
						return
					}
					c.stopping = true
					c.asker = a
					for j, cancel := range cancels {
						if i != j {
							cancel()
						}
					}
				}
				c.execute(contexts[i], a, s.parallel, reserved, stop)
			}()
		}
		wg.Wait()
		if c.stopping || c.ctx.Err() != nil {
			return false
		}
		// Even when a sibling finishes early, only this loop may descend.
		for _, a := range s.members {
			if !a.done || !c.walk(a.view, a.children, reserved) {
				return false
			}
		}
		if s.parallel {
			for _, a := range s.members {
				if err := a.view.JoinBranch(); err != nil {
					logTurnFailure(c.hooks, a.name, err)
				}
			}
		}
		c.turnLock.Lock()
		s.joined = true
		s.members = nil
		c.turnLock.Unlock()
	}
	return true
}

func (c *coordinator) execute(ctx context.Context, a *assignment, parallel bool, blocked []string, stop func()) {
	defer func() {
		c.turnLock.Lock()
		defer c.turnLock.Unlock()
		if c.flow != c.workflow || a.done {
			return
		}
		delete(c.runningAgents, a.name)
		a.running = false
		if !c.stopping {
			a.done = true
			delete(c.turnInputs, a.name)
		}
	}()
	defer worker.Recover(func() {
		logTurnFailure(c.hooks, a.name, i18n.T("error_turn_worker_stopped", "The turn stopped unexpectedly."))
	})
	agent, ok := c.Agents.GetAgent(a.name)
	if !ok {
		return
	}
	if a.origin != "" {
		if parallel {
			logTo(c.hooks, a.name, i18n.Tf("log_parallel_handoff", ">> Parallel hand-off to %s...", a.name))
		} else {
			logTo(c.hooks, a.name, i18n.Tf("log_sequential_handoff", ">> Sequential hand-off to %s...", a.name))
		}
	}
	hint := ""
	if a.index > 0 && a.origin == "" && len(c.stages) > 1 {
		hint = fmt.Sprintf("Your current assignment is stage %d of the user’s original dispatch.", a.index)
	}
	if a.review {
		hint = "Your delegates have finished or exhausted retries. Review the available results and complete your assignment."
	} else if a.origin != "" {
		hint = fmt.Sprintf("Your current assignment is stage %d of the dispatch from %s. Follow that assignment even if a later message contains other dispatches.", a.index, a.origin)
	}
	for {
		response := c.runAgentTask(ctx, a.view, agent, a.follow, hint, stop)

		plan := c.Agents.MentionStages(response, a.name)
		var accepted []session.MentionStage
		for _, p := range plan {
			p.Names = slices.DeleteFunc(p.Names, func(name string) bool {
				if name == a.name {
					return parallel || a.review || len(accepted) == 0
				}
				if slices.Contains(blocked, name) {
					logTo(c.hooks, a.name, i18n.Tf("intercom_blocked", "Cannot dispatch %s inside their open parallel group.", name))
					return true
				}
				return false
			})
			if len(p.Names) > 0 {
				accepted = append(accepted, p)
			}
		}
		children := stagesFor(accepted, a.name)
		c.turnLock.Lock()
		if c.flow != c.workflow {
			c.turnLock.Unlock()
			return
		}
		if c.stopping && response == "" {
			a.follow = turnPrompt{}
			c.turnLock.Unlock()
			return
		}
		a.children = append(a.children, children...)
		input := c.inputForLocked(a.name)
		input.started = false
		input.handlingTool = false
		if c.stopping && c.asker == a {
			c.turnLock.Unlock()
			return
		}
		if len(input.followUps) > 0 && !c.stopping {
			a.follow = input.followUps[0]
			input.followUps = input.followUps[1:]
			c.turnLock.Unlock()
			continue
		}
		if (parallel || a.review) && len(a.children) > 0 {
			a.children = append(a.children, &stage{members: []*assignment{{name: a.name, origin: a.name, review: true}}})
		}
		a.done = true
		delete(c.turnInputs, a.name)
		delete(c.runningAgents, a.name)
		a.running = false
		c.turnLock.Unlock()
		return
	}
}

// A paused coordinator has drained its workers. When a fresh prompt replaces
// it, publish the completed branch journals without advancing another turn.
// Caller holds chatLock. Never hold turnLock across journal or disk writes.
func (o *Orchestrator) finishPaused() {
	o.turnLock.Lock()
	f := o.flow
	if f == nil || !f.paused {
		o.turnLock.Unlock()
		return
	}
	o.flow = nil
	if o.batchCancel != nil {
		o.batchCancel()
		o.batchCancel = nil
	}
	o.turnLock.Unlock()
	visitOpenBranches(f.stages, func(a *assignment) {
		if err := a.view.JoinBranch(); err != nil {
			logTurnFailure(o.Hooks, a.name, err)
		}
	})
}

func visitOpenBranches(stages []*stage, visit func(*assignment)) {
	for _, s := range stages {
		for _, a := range s.members {
			visitOpenBranches(a.children, visit)
			if s.parallel && a.view != nil && a.view.IsBranch() {
				visit(a)
			}
		}
	}
}
