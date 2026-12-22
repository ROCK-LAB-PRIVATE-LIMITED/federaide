/*
 * FEDERaiDE-Lite is a TUI agent harness that runs (almost) everywhere.
 * Copyright (C) 2026-2027  ROCK LAB PRIVATE LIMITED
 *
 * This program is free software: you can redistribute it and/or modify
 * it under the terms of the GNU Affero General Public License as published
 * by the Free Software Foundation, either version 3 of the License, or
 * (at your option) any later version.
 *
 * This program is distributed in the hope that it will be useful,
 * but WITHOUT ANY WARRANTY; without even the implied warranty of
 * MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
 * GNU Affero General Public License for more details.
 *
 * You should have received a copy of the GNU Affero General Public License
 * along with this program.  If not, see <https://www.gnu.org/licenses/>.
 */

package tui

import (
	"context"
	"sync"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/rock-lab/fedlite/internal/debuglog"
	"github.com/rock-lab/fedlite/internal/memory"
	"github.com/rock-lab/fedlite/internal/react"
	"github.com/rock-lab/fedlite/internal/session"
)

// --- Bubble Tea Messages & Orchestrator Hooks ---

type logMsg struct {
	agent string
	text  string
}

type turnStartMsg struct {
	agent string
	at    time.Time
}

type turnEndMsg struct {
	agent string
}

type aiStartMsg struct {
	agent string
	color string
}

type aiDeltaMsg struct {
	agent    string
	fullText string
}

type aiEndMsg struct {
	agent string
}

type thoughtMsg struct {
	agent string
	text  string
}

type toolCallMsg struct {
	agent    string
	color    string
	toolName string
	args     map[string]any
}

type terminalFileChangesMsg struct {
	agent, tool, changes string
}

type toolResultMsg struct {
	agent    string
	color    string
	toolName string
	summary  string
}

type toolErrorMsg struct {
	agent    string
	color    string
	toolName string
	errMsg   string
}

type confirmReply struct {
	approved     bool
	comment      string
	modeResolved bool
}

type confirmReqMsg struct {
	detailsShown bool
	agent        string
	toolName     string
	args         map[string]any
	policy       func() (allowed, required bool)
	replyCh      chan confirmReply
}

type clarifyReqMsg struct {
	question string
	agent    string
	options  []string
	replyCh  chan string
}

type termInputReply struct {
	action string
	input  string
}

type termInputReqMsg struct {
	agent     string
	command   string
	sessionID string
	prompt    string
	isSecret  bool
	replyCh   chan termInputReply
}

type dispatchReqMsg struct {
	sender      string
	instruction string
	attachments []string
	replyCh     chan bool
}

type embeddingDownloadMsg memory.EmbeddingDownload

// Hooks implements react.Hooks by forwarding events to Bubble Tea via a non-blocking FIFO queue.
type Hooks struct {
	*hookQueue
	session    *session.SessionManager
	background bool
}

type sessionHookMsg struct {
	session    *session.SessionManager
	msg        tea.Msg
	background bool
}

type hookQueue struct {
	mu     sync.Mutex
	cond   *sync.Cond
	p      *tea.Program
	queue  []tea.Msg
	closed bool
}

func NewHooks() *Hooks {
	h := &Hooks{hookQueue: &hookQueue{}}
	h.cond = sync.NewCond(&h.mu)
	return h
}

func (h *Hooks) ForSession(sm *session.SessionManager) react.Hooks {
	return &Hooks{hookQueue: h.hookQueue, session: sm, background: h.background}
}

func (h *Hooks) wrap(msg tea.Msg) tea.Msg {
	if h.session == nil {
		return msg
	}
	return sessionHookMsg{session: h.session, msg: msg, background: h.background}
}

func (h *Hooks) SetProgram(p *tea.Program) {
	h.mu.Lock()
	h.p = p
	h.mu.Unlock()
	go h.dispatchLoop()
}

func (h *Hooks) Close() {
	h.mu.Lock()
	h.closed = true
	h.mu.Unlock()
	h.cond.Broadcast()
}

func (h *Hooks) Pending() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.queue)
}

func (h *Hooks) dispatchLoop() {
	defer debuglog.Recover("hooks.dispatchLoop")
	debuglog.Log("thread started: hooks.dispatchLoop")
	defer debuglog.Log("thread stopped: hooks.dispatchLoop")
	for {
		h.mu.Lock()
		for len(h.queue) == 0 && !h.closed {
			h.cond.Wait()
		}
		if h.closed && len(h.queue) == 0 {
			h.mu.Unlock()
			return
		}
		msg := h.queue[0]
		h.queue = h.queue[1:]
		p := h.p
		h.mu.Unlock()

		if p != nil {
			p.Send(msg)
		}
	}
}

func (h *Hooks) send(msg tea.Msg) bool {
	if h.session != nil && !h.session.IsCurrent() {
		return false
	}
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return false
	}
	h.queue = append(h.queue, h.wrap(msg))
	h.mu.Unlock()
	h.cond.Signal()
	return true
}

func (h *Hooks) OnTurnStart(agentName string) {
	h.send(turnStartMsg{agent: agentName, at: time.Now()})
}

func (h *Hooks) OnTurnEnd(agentName string) {
	h.send(turnEndMsg{agent: agentName})
}

func (h *Hooks) OnSubagentProgress(event react.SubagentProgress) {
	h.send(event)
}

func (h *Hooks) OnEmbeddingDownload(progress memory.EmbeddingDownload) {
	h.send(embeddingDownloadMsg(progress))
}

func (h *Hooks) OnLog(agentName, msg string) {
	h.send(logMsg{agent: agentName, text: msg})
}

func (h *Hooks) OnAIMessageStart(agentName, color string) {
	h.send(aiStartMsg{agent: agentName, color: color})
}

func (h *Hooks) OnAIMessageDelta(agentName, fullText string) {
	if h.session != nil && !h.session.IsCurrent() {
		return
	}
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return
	}
queuedDeltas:
	for i := len(h.queue) - 1; i >= 0; i-- {
		queued := h.queue[i]
		if scoped, ok := queued.(sessionHookMsg); ok {
			if scoped.session != h.session {
				break
			}
			queued = scoped.msg
		}
		if d, ok := queued.(aiDeltaMsg); ok && d.agent == agentName {
			h.queue[i] = h.wrap(aiDeltaMsg{agent: agentName, fullText: fullText})
			h.mu.Unlock()
			return
		}
		if _, ok := queued.(aiStartMsg); ok {
			break
		}
		switch queued.(type) {
		case aiEndMsg, toolCallMsg, toolResultMsg, toolErrorMsg:
			break queuedDeltas
		}
	}
	h.queue = append(h.queue, h.wrap(aiDeltaMsg{agent: agentName, fullText: fullText}))
	h.mu.Unlock()
	h.cond.Signal()
}

func (h *Hooks) OnAIMessageEnd(agentName string) {
	h.send(aiEndMsg{agent: agentName})
}

func (h *Hooks) OnThought(agentName, thought string) {
	h.send(thoughtMsg{agent: agentName, text: thought})
}

func (h *Hooks) OnToolCall(agentName, color, toolName string, args map[string]any) {
	h.send(toolCallMsg{agent: agentName, color: color, toolName: toolName, args: args})
}

func (h *Hooks) OnTerminalFileChanges(agent, tool, changes string) {
	h.send(terminalFileChangesMsg{agent, tool, changes})
}

func (h *Hooks) OnToolResult(agentName, color, toolName, summary string) {
	h.send(toolResultMsg{agent: agentName, color: color, toolName: toolName, summary: summary})
}

func (h *Hooks) OnToolError(agentName, color, toolName, errMsg string) {
	h.send(toolErrorMsg{agent: agentName, color: color, toolName: toolName, errMsg: errMsg})
}

func (h *Hooks) ConfirmToolExecution(ctx context.Context, agentName, toolName string, args map[string]any) (bool, string) {
	var policy func() (bool, bool)
	if !h.background {
		policy = react.ToolConfirmationPolicy(ctx)
	}
	for {
		if ctx.Err() != nil {
			return false, ""
		}
		if policy != nil {
			allowed, required := policy()
			if !allowed || !required {
				return allowed, ""
			}
		}
		ch := make(chan confirmReply, 1)
		if !h.send(confirmReqMsg{agent: agentName, toolName: toolName, args: args, policy: policy, replyCh: ch}) {
			return false, ""
		}
		select {
		case <-ctx.Done():
			return false, ""
		case reply := <-ch:
			if policy == nil || !reply.modeResolved {
				return reply.approved, reply.comment
			}
			// Recheck in case the mode changed again before the tool resumed.
		}
	}
}

func (h *Hooks) ConfirmTeamDispatch(ctx context.Context, senderTeam, instruction string, attachments []string) bool {
	ch := make(chan bool, 1)
	h.send(dispatchReqMsg{
		sender:      senderTeam,
		instruction: instruction,
		attachments: attachments,
		replyCh:     ch,
	})
	select {
	case <-ctx.Done():
		return true
	case ans := <-ch:
		return ans
	}
}

func (h *Hooks) RequestClarification(ctx context.Context, agentName, question string, options []string) string {
	ch := make(chan string, 1)
	h.send(clarifyReqMsg{
		question: question,
		agent:    agentName,
		options:  options,
		replyCh:  ch,
	})
	select {
	case <-ctx.Done():
		return ""
	case ans := <-ch:
		return ans
	}
}

func (h *Hooks) RequestTerminalInput(ctx context.Context, agentName, command, sessionID, promptText string, isSecret bool) (string, string) {
	ch := make(chan termInputReply, 1)
	h.send(termInputReqMsg{
		agent:     agentName,
		command:   command,
		sessionID: sessionID,
		prompt:    promptText,
		isSecret:  isSecret,
		replyCh:   ch,
	})
	select {
	case <-ctx.Done():
		return "abort", ""
	case rep := <-ch:
		return rep.action, rep.input
	}
}

type toolPreviewMsg struct {
	agent, tool, text string
}

func (h *Hooks) OnToolPreview(agent, tool, text string) {
	h.send(toolPreviewMsg{agent: agent, tool: tool, text: text})
}
