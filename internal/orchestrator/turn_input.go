package orchestrator

import (
	"context"
	"slices"

	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/react"
	"github.com/rock-lab/fedlite/internal/tools"
	"github.com/rock-lab/fedlite/internal/video"
)

type turnPrompt struct {
	text      string
	onDisplay func(string)
}

// turnInput is owned by turnLock and belongs to the current chat and batch.
type turnInput struct {
	started, handlingTool bool
	beforeTurn            []turnPrompt
	toolRemarks           []turnPrompt
	followUps             []turnPrompt
}

func hasQueuedAgent(queue []config.AgentConfig, name string) bool {
	return slices.ContainsFunc(queue, func(agent config.AgentConfig) bool { return agent.Name == name })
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

func (o *Orchestrator) queuePromptLocked(destinations []string, prompt turnPrompt) bool {
	if len(destinations) == 0 {
		return false
	}
	seen := make(map[string]bool, len(destinations))
	for _, name := range destinations {
		if !o.runningAgents[name] && !hasQueuedAgent(o.turnQueue, name) && !hasQueuedAgent(o.pausedQueue, name) {
			return false
		}
		seen[name] = true
	}
	for name := range seen {
		input := o.inputForLocked(name)
		switch {
		case !o.runningAgents[name] || !input.started:
			input.beforeTurn = append(input.beforeTurn, prompt)
		case input.handlingTool:
			input.toolRemarks = append(input.toolRemarks, prompt)
		default:
			input.followUps = append(input.followUps, prompt)
		}
	}
	return true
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

func (o *Orchestrator) toolInput(ctx context.Context, batchID int64, name string, hooks react.Hooks) func(bool) []string {
	return func(active bool) []string {
		o.turnLock.Lock()
		if ctx.Err() != nil || batchID != o.currentBatchID || !o.runningAgents[name] {
			o.turnLock.Unlock()
			return nil
		}
		input := o.inputForLocked(name)
		input.handlingTool = active
		var remarks []turnPrompt
		if !active {
			remarks, input.toolRemarks = input.toolRemarks, nil
		}
		o.turnLock.Unlock()
		var expanded []string
		for _, remark := range remarks {
			expanded = append(expanded, o.expandTurnInput(o.videoContext(ctx, name), hooks, remark))
		}
		return expanded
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
