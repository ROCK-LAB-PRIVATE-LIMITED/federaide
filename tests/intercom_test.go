package tests

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/llm"
	"github.com/rock-lab/fedlite/internal/react"
	"github.com/rock-lab/fedlite/internal/session"
)

func TestIntercomSystemPromptRefreshesExistingCheckpoint(t *testing.T) {
	_, orch, _ := newChatTestModel(t)
	agent := orch.ActiveAgent()
	agent.BaseURL = "http://127.0.0.1:9234/v1"
	stream := false
	agent.EnableStreaming = &stream
	peer := config.DefaultAgentConfig("Mira")
	if err := orch.Agents.SaveAgent(peer); err != nil {
		t.Fatal(err)
	}
	if err := orch.Keystore.SetAgentAPIKey(agent.Name, false, "test-key"); err != nil {
		t.Fatal(err)
	}

	const oldSystem = "Old intercom rules"
	const priorTurn = "Earlier checkpoint message"
	const userPrompt = "Ask Mira which dependency failed."
	orch.Sessions.SetHistory(agent.Name, []session.HistoryMessage{
		{Role: "system", Content: oldSystem},
		{Role: "human", Content: userPrompt},
	})
	const thread = "intercom-refresh-test"
	if err := orch.DB.PutCheckpoint(thread, 1, []llm.Message{
		{Role: llm.RoleSystem, Content: oldSystem},
		{Role: llm.RoleAssistant, Content: priorTurn},
	}); err != nil {
		t.Fatal(err)
	}
	orch.Sessions.UpdateSystemPrompt(agent.Name, session.BuildFullSystemPrompt(
		orch.Paths, agent, orch.Agents.AllAgents(), nil, true))

	var request struct {
		Messages []llm.Message `json:"messages"`
	}
	transport := http.DefaultTransport
	http.DefaultTransport = embeddingTransport(func(req *http.Request) (*http.Response, error) {
		if err := json.NewDecoder(req.Body).Decode(&request); err != nil {
			return nil, err
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(`{"choices":[{"message":{"content":"@Mira Which dependency failed?"}}]}`)),
		}, nil
	})
	t.Cleanup(func() { http.DefaultTransport = transport })

	if _, err := orch.Runner.RunWithToolInput(t.Context(), agent, react.ModeSafe, thread, userPrompt, nil); err != nil {
		t.Fatal(err)
	}
	messages := request.Messages
	if len(messages) != 3 || messages[0].Role != llm.RoleSystem ||
		!strings.Contains(messages[0].Content, "- Mira:") || messages[1].Content != priorTurn ||
		!strings.Contains(messages[2].Content, userPrompt) {
		t.Fatalf("expected refreshed intercom rules and preserved conversation, got %d messages", len(messages))
	}
	for _, rule := range []string{
		"If a colleague can contribute, involve them in the current turn.",
		"The @mention is the dispatch action.",
		"Mix @ and @@ in the order you want the work done.",
		"Mentions can appear naturally inline or across lines.",
		"Call send_team_dispatch only for a different team listed under PEER TEAMS IN FLEET",
		"Dispatch proactively when another team owns the work",
		"When the user explicitly requests subagents, call dispatch_subagent in the current turn.",
		"make one tool call with a tasks array",
	} {
		if !strings.Contains(messages[0].Content, rule) {
			t.Errorf("refreshed system prompt is missing %q", rule)
		}
	}
}
