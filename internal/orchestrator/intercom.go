package orchestrator

import (
	"context"
	"fmt"
	"slices"
	"strings"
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
	originalStages   int
	cursor           int // Next root stage, retained across @resume.
}
type stage struct {
	// Root stages run iteratively. Keep their open serial callers for the
	// timeline and for protection when a handoff starts a parallel group.
	callers          []string
	parallel, joined bool
	members          []*assignment
}
type assignment struct {
	name, origin          string
	index                 int
	review, running, done bool
	returnDue             bool
	view                  *session.SessionManager
	children              []*stage
	rounds                [][]*stage // Completed delegations preceding each review.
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

// QueueStep describes a live or pending stage. Path identifies the enclosing delegates.
type QueueStep struct {
	Path, Names              []string
	Parallel, Review, Active bool
}

func collectSteps(stages []*stage, parentPath []string, steps *[]QueueStep, showActive bool) {
	for _, s := range stages {
		path := parentPath
		if s.callers != nil {
			path = s.callers
		}
		if s.joined {
			continue
		}
		q := QueueStep{Path: path, Parallel: s.parallel}
		for _, a := range s.members {
			if !a.review && !a.done && (!a.running || showActive) {
				q.Active = a.running
				q.Names = append(q.Names, a.name)
			}
		}
		if len(q.Names) > 0 {
			*steps = append(*steps, q)
		}
		for _, a := range s.members {
			if len(a.children) > 0 || a.returnDue || a.review {
				branch := append(slices.Clone(path), a.name)
				if a.review && !a.done && (!a.running || showActive) {
					*steps = append(*steps, QueueStep{Path: branch, Names: []string{a.name}, Review: true, Active: a.running})
				}
				collectSteps(a.children, branch, steps, showActive)
				if a.returnDue {
					*steps = append(*steps, QueueStep{Path: branch, Names: []string{a.name}, Review: true})
				}
			}
		}
	}
}

func (o *Orchestrator) busyLocked() bool {
	return len(o.runningAgents) > 0 || o.isCompressing || o.flow != nil && !o.flow.paused
}

func (o *Orchestrator) queueLocked(showActive bool) (steps []QueueStep) {
	if o.flow != nil {
		collectSteps(o.flow.stages, nil, &steps, showActive)
	}
	return
}

func (o *Orchestrator) QueueStatus() (running []string, queued []QueueStep, paused, busy bool) {
	return o.queueStatus(false)
}

// QueueDisplay includes the executing stage in the same snapshot as the
// pending tree. A single ordinary chat turn needs only its spinner.
func (o *Orchestrator) QueueDisplay() (running []string, queued []QueueStep, paused, busy bool) {
	return o.queueStatus(true)
}

func (o *Orchestrator) queueStatus(display bool) (running []string, queued []QueueStep, paused, busy bool) {
	o.turnLock.Lock()
	defer o.turnLock.Unlock()
	for name := range o.runningAgents {
		running = append(running, name)
	}
	queued = o.queueLocked(display)
	if display && len(queued) == 1 && queued[0].Active && !queued[0].Parallel && len(queued[0].Path) == 0 && len(o.flow.stages) == 1 {
		queued = nil
	}
	return running, queued, o.flow != nil && o.flow.paused, o.busyLocked()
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
	for _, q := range o.queueLocked(false) {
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
	if f.originalStages == 0 {
		f.originalStages = len(f.stages)
	}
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
				c.cancelSteeringLocked()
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
	// Read one root stage at a time. Serial handoffs splice new work directly
	// after the current stage; concurrent submissions can still append at the end.
	for {
		c.turnLock.Lock()
		if c.flow != c.workflow || c.currentBatchID != c.batch {
			c.turnLock.Unlock()
			return
		}
		if c.cursor == len(c.stages) {
			c.cancelSteeringLocked()
			c.flow = nil
			c.turnLock.Unlock()
			return
		}
		current := c.stages[c.cursor]
		c.turnLock.Unlock()
		if !c.walk(sm, []*stage{current}, current.callers) {
			if c.ctx.Err() != nil {
				visitOpenBranches([]*stage{current}, func(a *assignment) { a.view.DiscardBranch() })
			}
			return
		}
		c.turnLock.Lock()
		c.cursor++
		c.turnLock.Unlock()
	}
}

// A serial reply returns to any earlier speaker without opening another
// recursive frame. Each pending sibling retains its own original caller path.
// Called under turnLock only for a completed serial turn outside any fork.
func (c *coordinator) enqueueSerialLocked(a *assignment) {
	if len(a.children) == 0 {
		return
	}
	next := c.cursor + 1
	path := c.stages[c.cursor].callers
	extended := append(path[:len(path):len(path)], a.name)
	children := a.children
	a.children = nil
	for i, s := range children {
		s.callers = extended
		if s.parallel {
			continue
		}
		name := s.members[0].name
		if at := slices.Index(extended, name); at >= 0 {
			s.callers = extended[:at:at]
			// Reuse only an adjacent, already scheduled return. Leave explicit
			// repeats, parallel stages and any intervening work in declaration order.
			if i == len(children)-1 && name != a.name && next < len(c.stages) {
				pending := c.stages[next]
				if !pending.parallel && pending.members[0].name == name {
					children = children[:i]
				}
			}
		}
	}
	c.stages = slices.Insert(c.stages, next, children...)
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
			// Root callers are already captured on the stage. Inside a fork
			// every dispatcher stays protected, even along a serial chain.
			if parent.IsBranch() && a.origin != "" && a.origin != a.name && !slices.Contains(reserved, a.origin) {
				reserved = append(reserved, a.origin)
			}
			if a.done || a.review {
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
		if !c.launch(launch, s.parallel, reserved) {
			return false
		}
		// Even when a sibling finishes early, only this loop may descend.
		for _, a := range s.members {
			// Resume the original participant in place. A review may
			// delegate again without creating another level of ancestry.
			for {
				if !a.done && (!a.review || !c.launch([]*assignment{a}, false, reserved)) {
					return false
				}
				if !c.walk(a.view, a.children, reserved) {
					return false
				}
				if !a.returnDue {
					break
				}
				c.turnLock.Lock()
				a.rounds = append(a.rounds, a.children)
				a.children = nil
				a.follow = turnPrompt{}
				a.done = false
				a.review = true
				a.returnDue = false
				c.turnLock.Unlock()
			}
		}
		if s.parallel {
			for _, a := range s.members {
				if err := a.view.JoinBranch(); err != nil {
					logTurnFailure(c.hooks, a.name, err)
				}
			}
			if !parent.IsBranch() {
				c.syncPublishedTurn("Completed parallel response turns")
			}
		}
		c.turnLock.Lock()
		s.joined = true
		// Keep turn positions for the timeline, releasing sessions and prompts.
		for _, a := range s.members {
			a.view = nil
			a.follow = turnPrompt{}
		}
		c.turnLock.Unlock()
	}
	return true
}

func (c *coordinator) launch(launch []*assignment, parallel bool, reserved []string) bool {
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
			c.execute(contexts[i], a, parallel, reserved, stop)
		}()
	}
	wg.Wait()
	if c.stopping || c.ctx.Err() != nil {
		return false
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
	if a.index > 0 && a.origin == "" && c.originalStages > 1 {
		hint = fmt.Sprintf("Your current assignment is stage %d of the user’s original dispatch.", a.index)
		if a.index > 1 {
			hint += " The user called you directly. Earlier agents’ replies are shared context. Address the user unless the assignment calls for another audience."
		}
	}
	if a.review {
		hint = "Your delegates have finished or exhausted retries. Review the available results and complete your original assignment. Report normally without mentioning the dispatcher. Delegate again only if further work is needed."
	} else if a.origin != "" {
		hint = fmt.Sprintf("Your current assignment is stage %d of the dispatch from %s. Follow that assignment even if a later message contains other dispatches.", a.index, a.origin)
	}
	if parallel || a.review {
		hint += "\nThis parallel branch is isolated. Return your findings in plain text. The harness runs the remaining stages."
	}
	if a.view.IsBranch() && len(blocked) > 0 {
		hint += "\nResults are delivered automatically. These agents are unavailable for nested dispatch in this branch: " + strings.Join(blocked, ", ") + "."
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
				if (a.view.IsBranch() || p.Parallel) && slices.Contains(blocked, name) {
					logTo(c.hooks, a.name, i18n.Tf("intercom_blocked", "Cannot dispatch %s again inside their own delegation or parallel group.", name))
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
		if !a.view.IsBranch() {
			c.enqueueSerialLocked(a)
		} else if (parallel || a.review) && len(a.children) > 0 {
			a.returnDue = true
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
		if s.joined {
			continue
		}
		for _, a := range s.members {
			visitOpenBranches(a.children, visit)
			if s.parallel && a.view != nil && a.view.IsBranch() {
				visit(a)
			}
		}
	}
}

// TimelineStep includes finished turns. Activity belongs to a specific
// occurrence, since the same agent may also have a later assignment.
type TimelineStep struct {
	Path             []string
	Members          []TimelineMember
	Parallel, Review bool
}
type TimelineMember struct {
	Name   string
	Active bool
}

// QueueTimeline snapshots the entire current workflow for the terminal.
func (o *Orchestrator) QueueTimeline() (running []string, steps []TimelineStep, paused, busy bool) {
	o.turnLock.Lock()
	defer o.turnLock.Unlock()
	for name := range o.runningAgents {
		running = append(running, name)
	}
	if o.flow != nil {
		paused = o.flow.paused
		steps = appendTimeline(nil, o.flow.stages, nil)
		if len(steps) == 1 && !steps[0].Parallel && !paused {
			steps = nil
		}
	}
	return running, steps, paused, o.busyLocked()
}

func appendTimeline(out []TimelineStep, stages []*stage, parentPath []string) []TimelineStep {
	for _, s := range stages {
		path := parentPath
		if s.callers != nil {
			path = s.callers
		}
		group := TimelineStep{Path: path, Parallel: s.parallel}
		for _, a := range s.members {
			group.Members = append(group.Members, TimelineMember{a.name, a.running && !a.review})
		}
		out = append(out, group)
		for _, a := range s.members {
			if len(a.rounds) == 0 && len(a.children) == 0 && !a.returnDue {
				continue
			}
			branch := append(path[:len(path):len(path)], a.name)
			for i, round := range a.rounds {
				out = appendTimeline(out, round, branch)
				active := i == len(a.rounds)-1 && a.running && a.review
				out = append(out, TimelineStep{Path: path, Review: true, Members: []TimelineMember{{a.name, active}}})
			}
			out = appendTimeline(out, a.children, branch)
			if a.returnDue {
				out = append(out, TimelineStep{Path: path, Review: true, Members: []TimelineMember{{a.name, false}}})
			}
		}
	}
	return out
}
