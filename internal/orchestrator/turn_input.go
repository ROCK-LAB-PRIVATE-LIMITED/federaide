package orchestrator

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/rock-lab/fedlite/internal/react"
	"github.com/rock-lab/fedlite/internal/session"
	"github.com/rock-lab/fedlite/internal/tools"
	"github.com/rock-lab/fedlite/internal/video"
)

type turnPrompt struct {
	text      string
	onDisplay func(string)
	request   *steeringRequest
}

// turnInput is owned by turnLock and belongs to the current chat and batch.
type turnInput struct {
	started, handlingTool bool
	beforeTurn            []turnPrompt
	followUps             []turnPrompt
}

func (o *Orchestrator) inputForLocked(name string) *turnInput {
	if o.turnInputs == nil {
		o.turnInputs = make(map[string]*turnInput)
	}
	if o.turnInputs[name] == nil {
		o.turnInputs[name] = &turnInput{}
	}
	return o.turnInputs[name]
}

// A request can fan out across several turns. Only the coordinator that
// owns the current batch may acknowledge a recipient. Protected by turnLock.
type steeringRequest struct {
	original   string
	display    func(string)
	waiting    map[string]bool
	registered chan time.Time
	implicit   bool
	partial    bool
	sending    bool
}

func (o *Orchestrator) queuePromptLocked(destinations []string, plan []session.MentionStage, prompt turnPrompt) bool {
	if len(destinations) == 0 || o.flow == nil || o.flow.paused || o.flow.stopping {
		return false
	}
	req := prompt.request
	req.waiting = make(map[string]bool)
	o.steering = append(o.steering, req)
	// A new recipient gets a turn at the end, never a cancellation of
	// somebody else's in-flight work. Keep the submitted stage order.
	extra := map[string]bool{}
	for _, name := range destinations {
		if req.waiting[name] {
			continue
		}
		req.waiting[name] = true
		if !o.runningAgents[name] && !o.queuedLocked(name) {
			extra[name] = true
			continue
		}
		input := o.inputForLocked(name)
		if !o.runningAgents[name] || !input.started {
			input.beforeTurn = append(input.beforeTurn, prompt)
		} else {
			input.followUps = append(input.followUps, prompt)
		}
	}
	if len(extra) > 0 {
		if len(plan) == 0 {
			plan = []session.MentionStage{{Names: destinations, Parallel: len(destinations) > 1}}
		}
		for _, part := range plan {
			s := &stage{parallel: part.Parallel}
			for _, name := range part.Names {
				if extra[name] {
					s.members = append(s.members, &assignment{name: name, follow: prompt})
					delete(extra, name)
				}
			}
			if len(s.members) > 0 {
				o.flow.stages = append(o.flow.stages, s)
			}
		}
	}
	return true
}

func (o *Orchestrator) registered(batch int64, name string, p turnPrompt) {
	r := p.request
	if r == nil {
		return
	}
	o.turnLock.Lock()
	defer o.turnLock.Unlock()
	if batch != o.currentBatchID || !r.waiting[name] {
		return
	}
	delete(r.waiting, name)
	r.partial = true
	if len(r.waiting) == 0 {
		if r.registered != nil {
			r.registered <- time.Now()
		}
		o.steering = slices.DeleteFunc(o.steering, func(x *steeringRequest) bool { return x == r })
	}
}

func (o *Orchestrator) cancelSteeringLocked() {
	for _, r := range o.steering {
		clear(r.waiting)
		if r.registered != nil {
			close(r.registered)
		}
	}
	o.steering = nil
	clear(o.turnInputs)
}

func (o *Orchestrator) expandTurnInput(ctx context.Context, hooks react.Hooks, prompt turnPrompt) string {
	logFiles := func(msg string) { logTo(hooks, "Files", msg) }
	workspace := o.Paths.WorkspaceDir()
	if prompt.onDisplay == nil {
		return o.RedactChatText(tools.ExpandAmpersandRefsContext(ctx, workspace, prompt.text, logFiles))
	}
	expanded, display := tools.ExpandPromptWithDisplay(ctx, workspace, prompt.text, logFiles)
	if display != "" && ctx.Err() == nil {
		prompt.onDisplay(o.RedactChatText(display))
	}
	return o.RedactChatText(expanded)
}

func (o *Orchestrator) RedactChatText(text string) string {
	if !o.Keystore.ManagedSecretsConfigured() {
		return text
	}
	filter, err := o.Keystore.ManagedSecretFilter(o.Paths.TeamDir())
	if err != nil {
		return err.Error()
	}
	return filter.Redact(text)
}

func (o *Orchestrator) toolInput(ctx context.Context, batchID int64, name string, hooks react.Hooks) react.ToolInput {
	return func(active bool) ([]string, func()) {
		o.turnLock.Lock()
		if ctx.Err() != nil || batchID != o.currentBatchID || !o.runningAgents[name] {
			o.turnLock.Unlock()
			return nil, nil
		}
		input := o.inputForLocked(name)
		input.handlingTool = active && len(input.followUps) == 0
		remarks := input.followUps
		input.followUps = nil
		o.turnLock.Unlock()
		if len(remarks) == 0 {
			return nil, nil
		}
		var expanded []string
		for _, remark := range remarks {
			text := o.expandTurnInput(o.videoContext(ctx, name), hooks, remark)
			if ctx.Err() != nil {
				return nil, nil
			}
			expanded = append(expanded, session.StampUserPrompt(text, time.Now()))
		}
		return expanded, func() {
			for _, remark := range remarks {
				o.registered(batchID, name, remark)
			}
		}
	}
}

// SetVideoDictation routes media audio to the client’s configured dictation.
func (o *Orchestrator) SetVideoDictation(resolve func(team, agent string) video.Transcriber) {
	o.turnLock.Lock()
	defer o.turnLock.Unlock()
	o.videoDictation = resolve
}

func (o *Orchestrator) videoContext(ctx context.Context, agent string) context.Context {
	o.turnLock.Lock()
	resolve := o.videoDictation
	o.turnLock.Unlock()
	var transcribe video.Transcriber
	if resolve != nil {
		transcribe = resolve(o.Paths.TeamDir(), agent)
	}
	return tools.WithVideoInput(ctx, transcribe)
}

// SteeringStatus counts submissions once, even when addressed to a group.
func (o *Orchestrator) SteeringStatus() (count int, tool bool, scheduled string) {
	o.turnLock.Lock()
	defer o.turnLock.Unlock()
	for _, r := range o.steering {
		if r.sending {
			continue
		}
		count++
		for name := range r.waiting {
			in := o.turnInputs[name]
			if !o.runningAgents[name] || in == nil || !in.started {
				if scheduled == "" || name < scheduled {
					scheduled = name
				}
			} else if in.handlingTool {
				tool = true
			}
		}
	}
	return count, tool, scheduled
}

func (o *Orchestrator) PendingSteering() (int, bool) {
	n, tool, _ := o.SteeringStatus()
	return n, tool
}

// Take all undelivered recipients atomically before cancelling the workflow.
func (o *Orchestrator) SendSteeringNow() bool {
	o.chatLock.Lock()
	defer o.chatLock.Unlock()
	o.turnLock.Lock()
	var requests []*steeringRequest
	for _, r := range o.steering {
		if !r.sending {
			requests = append(requests, r)
		}
	}
	if len(requests) == 0 {
		o.turnLock.Unlock()
		return false
	}
	o.steering = slices.DeleteFunc(o.steering, func(r *steeringRequest) bool { return !r.sending })
	o.currentBatchID++
	o.turnLock.Unlock()
	o.abort(false, true)
	// A single untouched submission follows the regular composer path,
	// including the original serial/parallel plan and attachment handling.
	if r := requests[0]; len(requests) == 1 && !r.partial && (!r.implicit || r.waiting[o.ActiveAgent().Name]) {
		if err := o.submitLocked(r.original, nil, r.display, nil, r.registered); err != nil {
			if r.registered != nil {
				close(r.registered)
			}
			go logTurnFailure(o.Hooks, "System", err)
			return false
		}
		return true
	}
	// Preserve separate recipients for multiple or partially delivered
	// messages. Never replay a copy an agent already registered.
	pending := map[string][]turnPrompt{}
	for _, r := range requests {
		r.sending = true
		for name := range r.waiting {
			pending[name] = append(pending[name], turnPrompt{text: r.original, onDisplay: r.display, request: r})
		}
	}

	sm := o.Sessions.Scope()
	hooks := react.ScopeHooks(o.Hooks, sm)
	ctx, cancel := context.WithCancel(context.Background())
	o.turnLock.Lock()
	o.batchCancel = cancel
	batchID := o.currentBatchID

	o.steering = requests
	s := &stage{parallel: len(pending) > 1}
	for name, messages := range pending {
		if agent, ok := o.Agents.GetAgent(name); ok {
			s.members = append(s.members, &assignment{name: agent.Name, follow: messages[0]})
			o.runningAgents[name] = true
			o.inputForLocked(name).beforeTurn = messages[1:]
		}
	}
	slices.SortFunc(s.members, func(a, b *assignment) int { return strings.Compare(a.name, b.name) })
	o.flow = &workflow{stages: []*stage{s}}
	o.turnLock.Unlock()
	o.startFlow(ctx, sm, hooks, batchID, "")
	return true
}
