package tui

import (
	"bytes"
	"context"
	"io"
	"strings"
	"sync"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/voxfederaide"
)

type voiceParagraphQueue struct {
	mu     sync.Mutex
	items  []string
	wake   chan struct{}
	closed bool
}

func newVoiceParagraphQueue() *voiceParagraphQueue {
	return &voiceParagraphQueue{wake: make(chan struct{}, 1)}
}

func (q *voiceParagraphQueue) push(parts []string, final bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed {
		return
	}
	q.items = append(q.items, parts...)
	q.closed = final
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

func (q *voiceParagraphQueue) next(ctx context.Context) (string, bool) {
	for ctx.Err() == nil {
		q.mu.Lock()
		if len(q.items) != 0 {
			text := q.items[0]
			q.items[0] = ""
			q.items = q.items[1:]
			q.mu.Unlock()
			return text, true
		}
		closed := q.closed
		q.mu.Unlock()
		if closed {
			break
		}
		select {
		case <-ctx.Done():
		case <-q.wake:
		}
	}
	return "", false
}

func (m *Model) queueStreamParagraphs(reply *AIMsgItem, final bool) tea.Cmd {
	if reply == nil || m.orch == nil || iphoneMode.Load() {
		return nil
	}
	q := reply.speechParagraphs
	if !final {
		seen := min(reply.speechScanned, len(reply.pendingContent))
		reply.speechScanned = len(reply.pendingContent)
		if !strings.ContainsAny(reply.pendingContent[seen:], "\r\n") {
			return nil
		}
	}
	agent, ok := m.orch.Agents.GetAgent(reply.AgentName)
	if !ok || !agent.VoiceTTSSentences || !agentVoiceEnabled(agent, config.LoadGlobalSettings()) ||
		m.micTest || m.voicePreview || m.mic.phase == "hold" || m.mic.phase == "transcribing" {
		if final && q != nil {
			q.push(nil, true)
		}
		return nil
	}
	parts := voxfederaide.SpeechParagraphs(reply.pendingContent, final)
	if len(parts) <= reply.speechLines {
		if final && q != nil {
			q.push(nil, true)
		}
		return nil
	}
	pending := parts[reply.speechLines:]
	reply.speechLines = len(parts)
	if q != nil {
		q.push(pending, final)
		return nil
	}
	q = newVoiceParagraphQueue()
	q.push(pending, final)
	reply.speechParagraphs = q
	id := agent.VoxFederaide
	if id == "" {
		id = "shared/" + voxfederaide.AgentVoiceID(agent.Name)
	}
	scope := m.orch.Sessions.Scope()
	m.voice.queue = append(m.voice.queue, voiceItem{id: id, agent: agent.Name, reply: reply, paragraphs: q,
		text: pending[0], vocalize: &agent, session: scope, team: scope.TeamDir()})
	return m.nextVoicePlayback()
}

func playVoiceParagraphs(ctx context.Context, queue *voiceParagraphQueue,
	synthesize func(context.Context, string) ([]byte, error), play func(io.Reader) error, waiting func(bool)) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	type clip struct {
		audio []byte
		err   error
	}
	audio := make(chan clip, 1)
	go func() {
		defer close(audio)
		for {
			text, ok := queue.next(ctx)
			if !ok {
				return
			}
			data, err := synthesize(ctx, text)
			select {
			case audio <- clip{data, err}:
			case <-ctx.Done():
				return
			}
			if err != nil {
				return
			}
		}
	}()
	for {
		waiting(true)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case next, ok := <-audio:
			if !ok {
				return nil
			}
			if next.err != nil {
				return next.err
			}
			waiting(false)
			if err := play(bytes.NewReader(next.audio)); err != nil {
				return err
			}
		}
	}
}
