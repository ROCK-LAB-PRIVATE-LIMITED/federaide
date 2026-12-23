package tests

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/rock-lab/fedlite/internal/llm"
	"github.com/rock-lab/fedlite/internal/react"
	"github.com/rock-lab/fedlite/internal/session"
)

func TestEmptyFinalReplyAfterToolWork(t *testing.T) {
	_, o, _ := newChatTestModel(t)
	agent := o.ActiveAgent()
	stream := false
	agent.EnableStreaming = &stream
	agent.EnableEmotions = false
	agent.BaseURL = "http://127.0.0.1:9234/v1"
	if err := o.Keystore.SetAgentAPIKey(agent.Name, false, "test-key"); err != nil {
		t.Fatal(err)
	}
	const prompt = "Check the library."
	o.Sessions.SetHistory(agent.Name, []session.HistoryMessage{{Role: "system", Content: "Test"}, {Role: "human", Content: prompt}})
	previous := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = previous })
	calls := 0
	http.DefaultTransport = embeddingTransport(func(req *http.Request) (*http.Response, error) {
		var body struct{ Messages []llm.Message }
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
			return nil, err
		}
		calls++
		switch calls {
		case 1:
			return chatResponse("Checking the library.", llm.ToolCall{
				ID: "tool-1", Type: "function", Function: llm.FunctionCall{Name: "list_skills", Arguments: "{}"},
			})
		case 2:
			return chatResponse("")
		case 3:
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("{\"choices\":[]}"))}, nil
		case 4:
			guardrails := 0
			for _, m := range body.Messages {
				if m.Role == llm.RoleAssistant && len(m.ToolCalls) == 0 && strings.TrimSpace(m.Content) == "" {
					t.Fatal("retry request carried a blank assistant message")
				}
				if m.Role == llm.RoleUser && strings.Contains(m.Content, "System Guardrail:") {
					guardrails++
				}
			}
			if guardrails != 2 {
				t.Fatalf("expected two retry instructions, got %d", guardrails)
			}
			return chatResponse("The library is empty.")
		default:
			t.Fatalf("unexpected provider call %d", calls)
			return nil, nil
		}
	})

	result, err := o.Runner.RunWithToolInput(t.Context(), agent, react.ModeSafe, "", prompt, nil)
	if err != nil || calls != 4 || !strings.Contains(result.FullAIResponse, "The library is empty.") {
		t.Fatalf("calls=%d reply=%q error=%v", calls, result.FullAIResponse, err)
	}
}

func TestEmptyFinalReplyStopsAfterFiveAttempts(t *testing.T) {
	_, o, _ := newChatTestModel(t)
	agent := o.ActiveAgent()
	stream := false
	agent.EnableStreaming = &stream
	agent.EnableEmotions = true
	agent.BaseURL = "http://127.0.0.1:9234/v1"
	if err := o.Keystore.SetAgentAPIKey(agent.Name, false, "test-key"); err != nil {
		t.Fatal(err)
	}
	o.Sessions.SetHistory(agent.Name, []session.HistoryMessage{{Role: "system", Content: "Test"}, {Role: "human", Content: "Say hello."}})
	previous := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = previous })
	calls := 0
	http.DefaultTransport = embeddingTransport(func(req *http.Request) (*http.Response, error) {
		calls++
		if calls > 5 {
			t.Fatal("empty replies exceeded the retry limit")
		}
		return chatResponse("<AFFECT_UPDATE></AFFECT_UPDATE>")
	})
	_, err := o.Runner.RunWithToolInput(t.Context(), agent, react.ModeSafe, "", "Say hello.", nil)
	if err == nil || calls != 5 || !strings.Contains(err.Error(), "no final reply") {
		t.Fatalf("calls=%d error=%v", calls, err)
	}
}

func TestRoomPromptWithNoRecipientsReturnsError(t *testing.T) {
	_, o, _ := newChatTestModel(t)
	if err := o.SubmitPrompt("@room Hello"); err == nil {
		t.Fatal("empty room silently accepted the prompt")
	}
	if o.IsBusy() {
		t.Fatal("empty room left work reserved")
	}
}

func TestGeminiPromptBlockIsReported(t *testing.T) {
	const rejection = "{\"promptFeedback\":{\"blockReason\":\"SAFETY\"}}"
	previous := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = previous })
	http.DefaultTransport = embeddingTransport(func(req *http.Request) (*http.Response, error) {
		body := rejection
		if strings.Contains(req.URL.Path, "streamGenerateContent") {
			body = "data: " + rejection + "\n\n"
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
	})

	client := llm.NewClient(nil, nil)
	req := llm.ChatRequest{BaseURL: "https://generativelanguage.googleapis.com/v1beta", APIKey: "test-key"}
	_, once := client.Invoke(t.Context(), req)
	_, stream := client.Stream(t.Context(), req, nil, nil)
	for _, err := range []error{once, stream} {
		if err == nil || !strings.Contains(err.Error(), "Gemini blocked the prompt (SAFETY)") {
			t.Fatalf("unexpected prompt block result: %v", err)
		}
	}
}
