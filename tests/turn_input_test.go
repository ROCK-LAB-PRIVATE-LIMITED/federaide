package tests

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/llm"
	"github.com/rock-lab/fedlite/internal/orchestrator"
	"github.com/rock-lab/fedlite/internal/react"
	"github.com/rock-lab/fedlite/internal/session"
	"github.com/rock-lab/fedlite/internal/tui"
)

func promptQueueTestOrchestrator(t *testing.T, hooks react.Hooks) *orchestrator.Orchestrator {
	t.Helper()
	o := newChatTestOrchestratorWithHooks(t, hooks)
	if err := o.Keystore.Unlock("test passphrase"); err != nil {
		t.Fatal(err)
	}
	cache := map[string]session.BackstoryCacheEntry{}
	for _, name := range []string{"Rita", "Mira"} {
		agent := config.DefaultAgentConfig(name)
		stream := false
		agent.EnableStreaming = &stream
		agent.EnableEmotions = false
		agent.Model = name
		agent.BaseURL = "http://127.0.0.1:9234/v1"
		if err := o.Agents.SaveAgent(agent); err != nil {
			t.Fatal(err)
		}
		if err := o.Keystore.SetAgentAPIKey(name, false, "test-key"); err != nil {
			t.Fatal(err)
		}
		cache[name] = session.BackstoryCacheEntry{Original: agent.Backstory, Translated: agent.Backstory}
	}
	if err := o.Agents.SaveTranslatedBackstories(cache); err != nil {
		t.Fatal(err)
	}
	o.SelectAgent("Rita")
	if err := o.Sessions.SaveSessionNameMap(map[string]string{o.Sessions.CurrentSessionID(): "Prompt queue test"}); err != nil {
		t.Fatal(err)
	}
	return o
}

func TestPromptQueueFollowsToolThenResponseThenQueuedAgent(t *testing.T) {
	hooks := tui.NewHooks()
	t.Cleanup(hooks.Close)
	o := promptQueueTestOrchestrator(t, hooks)
	o.SetMode(react.ModeFullAuto)

	const duringTool = "remark while the tool is active"
	const duringReply = "follow up while the answer is generated"
	const forQueued = "extra instructions for the queued agent"
	toolStarted := make(chan struct{}, 1)
	finishTool := make(chan struct{})
	finalRequest := make(chan []llm.Message, 1)
	followUp := make(chan []llm.Message, 2)
	queued := make(chan []llm.Message, 1)
	release := make(chan struct{})
	transport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = transport })
	t.Cleanup(o.Abort)
	http.DefaultTransport = embeddingTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host == "turn-input-fixture.invalid" {
			toolStarted <- struct{}{}
			select {
			case <-finishTool:
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("tool fixture content"))}, nil
			case <-req.Context().Done():
				return nil, req.Context().Err()
			}
		}
		var body struct {
			Model    string
			Messages []llm.Message
		}
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
			return nil, err
		}
		last := body.Messages[len(body.Messages)-1]
		switch {
		case body.Model == "Mira":
			queued <- body.Messages
			return chatResponse("Mira completed queued work.")
		case last.Role == llm.RoleTool:
			finalRequest <- body.Messages
			select {
			case <-release:
				return chatResponse("Rita completed the first reply.")
			case <-req.Context().Done():
				return nil, req.Context().Err()
			}
		case strings.Contains(last.Content, duringReply):
			followUp <- body.Messages
			return chatResponse("Rita completed a follow-up.")
		default:
			return chatResponse("", llm.ToolCall{ID: "fetch-queued-input", Type: "function", Function: llm.FunctionCall{
				Name: "fetch_url", Arguments: `{"url":"https://turn-input-fixture.invalid/notes"}`,
			}})
		}
	})
	send := func(text string) {
		t.Helper()
		if err := o.SubmitPrompt(text); err != nil {
			t.Fatal(err)
		}
	}
	send("@Rita @Mira initial task")
	receiveChatEvent(t, toolStarted)
	send("@Rita " + duringTool)
	send("@Mira " + forQueued)
	close(finishTool)
	messages := receiveChatEvent(t, finalRequest)
	last := messages[len(messages)-1]
	if last.Role != llm.RoleTool || !strings.Contains(last.Content, "tool fixture content") ||
		!strings.HasSuffix(last.Content, "\nDuring this, the user remarked: @Rita "+duringTool) {
		t.Fatalf("queued remark did not appear at the end of the tool result: %+v", last)
	}
	send(duringReply)
	send(duringReply)
	if _, pending, _, _ := o.AgentTurnStatus(); len(pending) != 1 || pending[0] != "Mira" {
		t.Fatalf("the queued turn was replaced: %v", pending)
	}
	close(release)
	for index := range 2 {
		messages = receiveChatEvent(t, followUp)
		count := 0
		for _, msg := range messages {
			if msg.Role == llm.RoleUser && strings.Contains(msg.Content, duringReply) {
				count++
			}
		}
		if count != index+1 {
			t.Fatalf("follow-up %d was not delivered exactly once: got %d matching messages", index+1, count)
		}
		assertChatMarkers(t, messages, []string{"Rita completed the first reply.", duringTool}, []string{forQueued})
	}
	assertChatMarkers(t, receiveChatEvent(t, queued), []string{"initial task", "The user also mentioned: @Mira " + forQueued}, []string{duringTool, duringReply})
	waitForChatIdle(t, o)
}

func TestPromptToIdleAgentStillInterrupts(t *testing.T) {
	hooks := tui.NewHooks()
	t.Cleanup(hooks.Close)
	o := promptQueueTestOrchestrator(t, hooks)
	ritaStarted := make(chan struct{}, 1)
	ritaCancelled := make(chan struct{}, 1)
	mira := make(chan []llm.Message, 1)
	transport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = transport })
	t.Cleanup(o.Abort)
	http.DefaultTransport = embeddingTransport(func(req *http.Request) (*http.Response, error) {
		var body struct {
			Model    string
			Messages []llm.Message
		}
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
			return nil, err
		}
		switch body.Model {
		case "Rita":
			ritaStarted <- struct{}{}
			<-req.Context().Done()
			ritaCancelled <- struct{}{}
			return nil, req.Context().Err()
		case "Mira":
			mira <- body.Messages
			return chatResponse("Mira answered the interruption.")
		default:
			return nil, fmt.Errorf("unexpected agent model %q", body.Model)
		}
	})
	if err := o.SubmitPrompt("original task for Rita"); err != nil {
		t.Fatal(err)
	}
	receiveChatEvent(t, ritaStarted)
	if err := o.SubmitPrompt("@Mira handle the new task"); err != nil {
		t.Fatal(err)
	}
	receiveChatEvent(t, ritaCancelled)
	assertChatMarkers(t, receiveChatEvent(t, mira), []string{"the User interrupted to say this: @Mira handle the new task"}, nil)
	waitForChatIdle(t, o)
}
