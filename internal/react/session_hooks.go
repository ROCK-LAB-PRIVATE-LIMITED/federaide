package react

import (
	"context"

	"github.com/rock-lab/fedlite/internal/affect"
	"github.com/rock-lab/fedlite/internal/config"

	"github.com/rock-lab/fedlite/internal/session"
)

// ScopeHooks allows asynchronous consumers to validate events when they are
// received as well as when they are sent.
func ScopeHooks(hooks Hooks, sm *session.SessionManager) Hooks {
	if hooks == nil {
		return nil
	}
	if sink, ok := hooks.(interface {
		ForSession(*session.SessionManager) Hooks
	}); ok {
		return sink.ForSession(sm)
	}
	return &sessionHooks{Hooks: hooks, sm: sm}
}

type sessionHooks struct {
	Hooks
	sm *session.SessionManager
}

func (h *sessionHooks) OnTurnStart(agent string) {
	if h.sm.IsCurrent() {
		h.Hooks.OnTurnStart(agent)
	}
}

func (h *sessionHooks) OnTurnEnd(agent string) {
	if h.sm.IsCurrent() {
		h.Hooks.OnTurnEnd(agent)
	}
}

func (h *sessionHooks) OnLog(agent, msg string) {
	if h.sm.IsCurrent() {
		h.Hooks.OnLog(agent, msg)
	}
}

func (h *sessionHooks) OnAIMessageStart(agent, color string) {
	if h.sm.IsCurrent() {
		h.Hooks.OnAIMessageStart(agent, color)
	}
}

func (h *sessionHooks) OnAIMessageDelta(agent, text string) {
	if h.sm.IsCurrent() {
		h.Hooks.OnAIMessageDelta(agent, text)
	}
}

func (h *sessionHooks) OnAIMessageEnd(agent string) {
	if h.sm.IsCurrent() {
		h.Hooks.OnAIMessageEnd(agent)
	}
}

func (h *sessionHooks) OnThought(agent, thought string) {
	if h.sm.IsCurrent() {
		h.Hooks.OnThought(agent, thought)
	}
}

func (h *sessionHooks) OnToolCall(agent, color, tool string, args map[string]any) {
	if h.sm.IsCurrent() {
		h.Hooks.OnToolCall(agent, color, tool, args)
	}
}

func (h *sessionHooks) OnToolResult(agent, color, tool, summary string) {
	if h.sm.IsCurrent() {
		h.Hooks.OnToolResult(agent, color, tool, summary)
	}
}

func (h *sessionHooks) OnToolError(agent, color, tool, msg string) {
	if h.sm.IsCurrent() {
		h.Hooks.OnToolError(agent, color, tool, msg)
	}
}

func (h *sessionHooks) ConfirmToolExecution(ctx context.Context, agent, tool string, args map[string]any) (bool, string) {
	if !h.sm.IsCurrent() {
		return false, ""
	}
	return h.Hooks.ConfirmToolExecution(ctx, agent, tool, args)
}

func (h *sessionHooks) RequestClarification(ctx context.Context, agent, question string, options []string) string {
	if !h.sm.IsCurrent() {
		return ""
	}
	return h.Hooks.RequestClarification(ctx, agent, question, options)
}

func (h *sessionHooks) RequestTerminalInput(ctx context.Context, agent, command, id, prompt string, secret bool) (string, string) {
	if !h.sm.IsCurrent() {
		return "abort", ""
	}
	return h.Hooks.RequestTerminalInput(ctx, agent, command, id, prompt, secret)
}

func (h *sessionHooks) ConfirmTeamDispatch(ctx context.Context, sender, instruction string, attachments []string) bool {
	if !h.sm.IsCurrent() {
		return false
	}
	return h.Hooks.ConfirmTeamDispatch(ctx, sender, instruction, attachments)
}

func (h *sessionHooks) OnTerminalFileChanges(agent, tool, changes string) {
	if sink, ok := h.Hooks.(interface{ OnTerminalFileChanges(string, string, string) }); ok && h.sm.IsCurrent() {
		sink.OnTerminalFileChanges(agent, tool, changes)
	}
}

func (h *sessionHooks) OnSubagentProgress(event SubagentProgress) {
	if sink, ok := h.Hooks.(subagentProgressSink); ok && h.sm.IsCurrent() {
		sink.OnSubagentProgress(event)
	}
}

func (h *sessionHooks) OnVoiceReply(agent config.AgentConfig, text string, snapshot *affect.AffectSnapshot) {
	if sink, ok := h.Hooks.(interface {
		OnVoiceReply(config.AgentConfig, string, *affect.AffectSnapshot)
	}); ok && h.sm.IsCurrent() {
		sink.OnVoiceReply(agent, text, snapshot)
	}
}

func (h *sessionHooks) OnToolPreview(agent, tool, text string) {
	if h.sm.IsCurrent() {
		emitToolPreview(h.Hooks, agent, tool, text)
	}
}
