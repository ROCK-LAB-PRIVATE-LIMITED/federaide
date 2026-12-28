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

func TestPersistentTurnAcrossToolRetryAndReload(t *testing.T) {
	_, o, _ := newChatTestModel(t)
	a := o.ActiveAgent()
	a.AffectHistory = "persistent"
	a.AffectPosition = "suffix"
	a.EnableEmotions = true
	stream := false
	a.EnableStreaming = &stream
	a.BaseURL = "http://127.0.0.1:9234/v1"
	if err := o.Keystore.SetAgentAPIKey(a.Name, false, "fixture"); err != nil {
		t.Fatal(err)
	}
	document := strings.Repeat("abc ", 17500)
	o.Sessions.SetHistory(a.Name, []session.HistoryMessage{{Role: "system", Content: "unchanged"}, {Role: "human", Content: document}})
	old := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = old })
	var requests [][]llm.Message
	http.DefaultTransport = embeddingTransport(func(req *http.Request) (*http.Response, error) {
		var body struct{ Messages []llm.Message }
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
			return nil, err
		}
		requests = append(requests, body.Messages)
		switch len(requests) {
		case 1:
			return chatResponse("Checking.", llm.ToolCall{ID: "lookup", Type: "function", Function: llm.FunctionCall{Name: "list_skills", Arguments: "{}"}})
		case 2:
			return chatResponse("")
		default:
			return chatResponse("Done.")
		}
	})
	res, err := o.Runner.WithAssignment("First stage").RunWithToolInput(t.Context(), a, react.ModeSafe, "test-turn", "hello", nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Turn == nil || !strings.Contains(res.Turn.InnerState, `<INNER_STATE timestamp="`) || res.SentAt == "" || len(requests) != 3 {
		t.Fatal("missing turn metadata or retry")
	}
	o.Sessions.BroadcastTurn(a.Name, true, res.HistoryMessage())
	o.Sessions.AppendTargetedUserMessage(a.Name, "continue")
	a.AffectPosition = "prefix"
	for _, thread := range []string{"test-turn", "after-reload"} {
		if _, err := o.Runner.RunWithToolInput(t.Context(), a, react.ModeSafe, thread, "continue", nil); err != nil {
			t.Fatal(err)
		}
	}
	first := requests[0][1].Content
	if !strings.HasPrefix(first, document) || !strings.Contains(first, "First stage") || !strings.HasSuffix(first, res.Turn.InnerState) {
		t.Fatal("misplaced context")
	}
	for i, req := range requests {
		if req[0].Content != "unchanged" || req[1].Content != first {
			t.Fatalf("prefix changed at %d", i)
		}
		count := 0
		for _, m := range req {
			count += strings.Count(m.Content, "<INNER_STATE ")
		}
		if i < 3 && count != 1 || i >= 3 && count != 2 {
			t.Errorf("request %d contains %d readouts", i, count)
		}
		if i >= 3 && !strings.HasPrefix(req[len(req)-1].Content, "<INNER_STATE ") {
			t.Error("new position ignored")
		}
	}
	a.EnableEmotions = false
	if _, err := o.Runner.RunWithToolInput(t.Context(), a, react.ModeSafe, "disabled", "continue", nil); err != nil {
		t.Fatal(err)
	}
	for _, m := range requests[len(requests)-1] {
		if strings.Contains(m.Content, "<INNER_STATE ") {
			t.Error("disabled emotions replayed state")
		}
	}
}

func TestPrivateTurnSurvivesNestedJoin(t *testing.T) {
	_, o, _ := newChatTestModel(t)
	owner := o.ActiveAgent()
	peer := config.DefaultAgentConfig("Mira")
	peer.EnableEmotions = false
	if err := o.Agents.SaveAgent(peer); err != nil {
		t.Fatal(err)
	}
	o.Sessions.SetCurrentSession("sess_12345", map[string][]session.HistoryMessage{
		owner.Name: {{Role: "system", Content: "owner"}}, peer.Name: {{Role: "system", Content: "peer"}},
	})
	branch := o.Sessions.Fork(owner.Name)
	child := branch.Fork(owner.Name)
	child.AppendTargetedUserMessage(owner.Name, "private input")
	target := child.GetHistory(owner.Name)[1]
	const stamp = "2026-12-28T23:58:00+05:30"
	child.BroadcastTurn(owner.Name, true, session.HistoryMessage{Content: "answer", SentAt: stamp, Turn: &llm.TurnContext{ID: "unique", Assignment: "assignment", InnerState: "private feelings"}})
	if err := child.JoinBranch(); err != nil {
		t.Fatal(err)
	}
	if err := branch.JoinBranch(); err != nil {
		t.Fatal(err)
	}
	saved := o.Sessions.GetHistory(owner.Name)
	if len(saved) != 3 || saved[1].PromptID != target.PromptID || saved[1].Content != target.Content || saved[2].SentAt != stamp || saved[2].Turn == nil || saved[2].Turn.InnerState != "private feelings" {
		t.Fatal("changed private context on join")
	}
	other := o.Sessions.GetHistory(peer.Name)
	if len(other) != 2 || other[1].SentAt != stamp || other[1].Turn != nil || !strings.Contains(other[1].Content, "answer") || strings.Contains(other[1].Content, "private") {
		t.Fatal("incorrect peer history")
	}
}
