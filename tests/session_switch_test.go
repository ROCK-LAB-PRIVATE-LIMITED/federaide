package tests

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/llm"
	"github.com/rock-lab/fedlite/internal/orchestrator"
	"github.com/rock-lab/fedlite/internal/react"
	"github.com/rock-lab/fedlite/internal/session"
	"github.com/rock-lab/fedlite/internal/tui"
)

type observedChatHooks struct {
	*tui.Hooks
	ended chan string
}

func (h *observedChatHooks) ForSession(sm *session.SessionManager) react.Hooks {
	return &observedTurnHooks{
		Hooks: h.Hooks.ForSession(sm),
		id:    sm.CurrentSessionID(),
		ended: h.ended,
	}
}

type observedTurnHooks struct {
	react.Hooks
	id    string
	ended chan string
}

func (h *observedTurnHooks) OnTurnEnd(agent string) {
	h.Hooks.OnTurnEnd(agent)
	h.ended <- h.id
}

func receiveChatEvent[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case value := <-ch:
		return value
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for chat event")
		var zero T
		return zero
	}
}

func chatResponse(content string, calls ...llm.ToolCall) (*http.Response, error) {
	raw, err := json.Marshal(map[string]any{"choices": []any{map[string]any{"message": map[string]any{
		"content": content, "tool_calls": calls,
	}}}})
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(string(raw)))}, err
}

func TestChatSwitchIsolatesInFlightTurn(t *testing.T) {
	for _, tc := range []struct {
		name, restore string
		noMemory      bool
		abortFirst    bool
		lateSuccess   bool
		stay          bool
	}{
		{name: "abort without switching", abortFirst: true, stay: true},
		{name: "normal"},
		{name: "no memory", noMemory: true, abortFirst: true},
		{name: "restore another chat", restore: "other", lateSuccess: true},
		{name: "reload the same chat", restore: "same", abortFirst: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hooks := &observedChatHooks{Hooks: tui.NewHooks(), ended: make(chan string, 4)}
			t.Cleanup(hooks.Close)
			o := newChatTestOrchestratorWithHooks(t, hooks)
			if err := o.Keystore.Unlock("test passphrase"); err != nil {
				t.Fatal(err)
			}
			rita := config.DefaultAgentConfig("Rita")
			mira := config.DefaultAgentConfig("Mira")
			stream := false
			rita.EnableStreaming = &stream
			rita.EnableEmotions = false
			rita.BaseURL = "http://127.0.0.1:9234/v1"
			for _, agent := range []config.AgentConfig{rita, mira} {
				if err := o.Agents.SaveAgent(agent); err != nil {
					t.Fatal(err)
				}
			}
			if err := o.Agents.SaveTranslatedBackstories(map[string]session.BackstoryCacheEntry{
				mira.Name: {Original: mira.Backstory, Translated: "Mira is a developer."},
			}); err != nil {
				t.Fatal(err)
			}
			if err := o.Keystore.SetAgentAPIKey(rita.Name, false, "test-key"); err != nil {
				t.Fatal(err)
			}
			o.SelectAgent(rita.Name)
			const (
				saved   = "saved chat content"
				oldText = "old partial response"
				oldTool = "old private file contents"
				next    = "replacement user prompt"
			)
			if err := os.WriteFile(filepath.Join(o.Paths.WorkspaceDir(), "old.txt"), []byte(oldTool), 0600); err != nil {
				t.Fatal(err)
			}
			var restorePath string
			if tc.restore == "other" {
				o.Sessions.SetHistory(rita.Name, []session.HistoryMessage{{Role: "human", Content: saved}})
				restorePath = filepath.Join(o.Paths.SessionsDir(), o.Sessions.CurrentSessionID()+"_Rita.json")
				o.ClearAllContexts(false)
			}
			oldID := o.Sessions.CurrentSessionID()
			if tc.restore == "same" {
				restorePath = filepath.Join(o.Paths.SessionsDir(), oldID+"_Rita.json")
			}

			oldRequest := make(chan []llm.Message, 1)
			newRequest := make(chan []llm.Message, 1)
			release := make(chan struct{})
			released := false
			defer func() {
				if !released {
					close(release)
				}
			}()
			transport := http.DefaultTransport
			t.Cleanup(func() { http.DefaultTransport = transport })
			http.DefaultTransport = embeddingTransport(func(req *http.Request) (*http.Response, error) {
				var body struct{ Messages []llm.Message }
				if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
					return nil, err
				}
				last := body.Messages[len(body.Messages)-1]
				switch {
				case strings.Contains(last.Content, next):
					newRequest <- body.Messages
					return &http.Response{StatusCode: http.StatusUnauthorized, Body: io.NopCloser(strings.NewReader("test request captured"))}, nil
				case last.Role == llm.RoleTool:
					oldRequest <- body.Messages
					<-release
					if tc.lateSuccess {
						return chatResponse("@@Mira Dispatch a late task")
					}
					return nil, req.Context().Err()
				default:
					return chatResponse(oldText, llm.ToolCall{ID: "read-old", Type: "function", Function: llm.FunctionCall{
						Name: "read", Arguments: `{"path":"old.txt"}`,
					}})
				}
			})
			o.SetMode(react.ModeFullAuto)
			if err := o.SubmitPrompt("@Rita @Mira original request"); err != nil {
				t.Fatal(err)
			}
			oldMessages := receiveChatEvent(t, oldRequest)
			assertChatMarkers(t, oldMessages, []string{oldText, oldTool}, nil)
			if _, queued, _, _ := o.AgentTurnStatus(); len(queued) != 1 || queued[0] != mira.Name {
				t.Fatalf("expected a queued handoff, got %v", queued)
			}
			for _, prompt := range []string{"@Mira queued addition from the old turn", "@Rita follow-up from the old turn"} {
				if err := o.SubmitPrompt(prompt); err != nil {
					t.Fatal(err)
				}
			}

			if tc.abortFirst {
				o.Abort()
			}
			switch {
			case tc.stay:
			case tc.restore == "":
				o.ClearAllContexts(tc.noMemory)
				o.Sessions.InitAgentSession(rita, o.Agents.AllAgents())
			default:
				if err := o.LoadChatFile(restorePath); err != nil {
					t.Fatal(err)
				}
			}

			close(release)
			released = true
			if got := receiveChatEvent(t, hooks.ended); got != oldID {
				t.Fatalf("ended chat = %q, want %q", got, oldID)
			}
			if tc.stay {
				assertChatMarkers(t, o.Sessions.GetHistory(rita.Name), []string{oldText, oldTool}, nil)
				return
			}
			if o.Sessions.IsNoMemory() != tc.noMemory {
				t.Fatal("incorrect memory mode after switching")
			}
			if running, queued, paused, busy := o.AgentTurnStatus(); len(running) != 0 || len(queued) != 0 || paused || busy {
				t.Fatalf("old turn state leaked: running %v queued %v paused %v busy %v", running, queued, paused, busy)
			}
			if err := o.SubmitPrompt("@resume"); err == nil {
				t.Fatal("old queue resumed in the replacement chat")
			}
			var want []string
			if tc.restore == "other" {
				want = []string{saved}
			}
			reject := []string{oldText, oldTool, "Dispatch a late task", "read-old", "queued addition from the old turn", "follow-up from the old turn"}
			if tc.restore != "same" {
				reject = append(reject, "original request")
			}
			assertChatMarkers(t, o.Sessions.GetHistory(rita.Name), want, reject)

			if err := o.SubmitPrompt(next); err != nil {
				t.Fatal(err)
			}
			assertChatMarkers(t, receiveChatEvent(t, newRequest), append(want, next), reject)
			receiveChatEvent(t, hooks.ended)
		})
	}
}

func assertChatMarkers(t *testing.T, messages any, want, reject []string) {
	t.Helper()
	data, err := json.Marshal(messages)
	if err != nil {
		t.Fatal(err)
	}
	for _, marker := range want {
		if !strings.Contains(string(data), marker) {
			t.Errorf("chat is missing %q", marker)
		}
	}
	for _, marker := range reject {
		if strings.Contains(string(data), marker) {
			t.Errorf("chat contains stale marker %q", marker)
		}
	}
}

func TestSwitchDiscardsPausedHandoff(t *testing.T) {
	_, o, _ := newChatTestModel(t)
	rita := o.ActiveAgent()
	mira := config.DefaultAgentConfig("Mira")
	stream := false
	rita.EnableStreaming = &stream
	rita.EnableEmotions = false
	rita.BaseURL = "http://127.0.0.1:9234/v1"
	for _, agent := range []config.AgentConfig{rita, mira} {
		if err := o.Agents.SaveAgent(agent); err != nil {
			t.Fatal(err)
		}
	}
	if err := o.Agents.SaveTranslatedBackstories(map[string]session.BackstoryCacheEntry{
		mira.Name: {Original: mira.Backstory, Translated: "Mira is a developer."},
	}); err != nil {
		t.Fatal(err)
	}
	if err := o.Keystore.SetAgentAPIKey(rita.Name, false, "test-key"); err != nil {
		t.Fatal(err)
	}
	if err := o.Sessions.SaveSessionNameMap(map[string]string{o.Sessions.CurrentSessionID(): "Paused chat"}); err != nil {
		t.Fatal(err)
	}
	transport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = transport })
	http.DefaultTransport = embeddingTransport(func(req *http.Request) (*http.Response, error) {
		var body struct{ Messages []llm.Message }
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
			return nil, err
		}
		if len(body.Messages) == 1 {
			return chatResponse("Paused chat")
		}
		return chatResponse("@askuser Please confirm before proceeding.")
	})
	if err := o.SubmitPrompt("@Rita @Mira pause this queue"); err != nil {
		t.Fatal(err)
	}
	waitForChatIdle(t, o)
	if _, queued, paused, _ := o.AgentTurnStatus(); !paused || len(queued) != 2 || queued[0] != "Rita" || queued[1] != mira.Name {
		t.Fatalf("expected paused Mira handoff, got %v (paused %v)", queued, paused)
	}
	o.Abort()
	o.ClearAllContexts(false)
	if err := o.SubmitPrompt("@resume"); err == nil {
		t.Fatal("paused handoff survived the chat switch")
	}
	if _, queued, paused, _ := o.AgentTurnStatus(); paused || len(queued) != 0 {
		t.Fatalf("old paused queue remains: %v", queued)
	}
}

func waitForChatIdle(t *testing.T, o *orchestrator.Orchestrator) {
	t.Helper()
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	timeout := time.NewTimer(10 * time.Second)
	defer timeout.Stop()
	for o.IsBusy() {
		select {
		case <-ticker.C:
		case <-timeout.C:
			t.Fatal("chat did not become idle")
		}
	}
}
