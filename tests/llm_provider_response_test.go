package tests

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/llm"
)

func fixtureProvider(t *testing.T, body string) *llm.Client {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	c := llm.NewClient(config.NewKeystore(config.NewPaths(t.TempDir()), false), nil)
	old := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = old })
	http.DefaultTransport = embeddingTransport(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
	})
	return c
}

func TestStreamSeparatesInterleavedToolArgumentsAndThought(t *testing.T) {
	c := fixtureProvider(t, `: keepalive
data: {"choices":[{"delta":{"reasoning_content":"plan","content":"Hi","tool_calls":[{"index":0,"id":"A","function":{"name":"read","arguments":"{\"path\":"}},{"index":1,"id":"B","function":{"name":"list","arguments":"{\"dir\":"}}]}}]}
data: {"choices":[{"delta":{"tool_calls":[{"index":1,"function":{"arguments":"\"folder\"}"}},{"index":0,"function":{"arguments":"\"file\"}"}}]}}]}
data: {"choices":[{"delta":{"content":"!"},"finish_reason":"length"}]}
data: [DONE]
`)
	req := llm.ChatRequest{Model: "fixture", BaseURL: "https://provider.invalid/v1", APIKey: "fixture", Messages: []llm.Message{{Role: llm.RoleUser, Content: "test"}}}
	var visible, private string
	got, err := c.Stream(t.Context(), req, func(s string) { visible += s }, func(s string) { private += s })
	if err != nil || visible != "Hi!" || got.Content != visible || private != "plan" || got.Thought != private || !got.OutputLimitReached || len(got.ToolCalls) != 2 {
		t.Fatalf("stream %+v, %v", got, err)
	}
	for i, want := range []struct{ id, name, key, val string }{{"A", "read", "path", "file"}, {"B", "list", "dir", "folder"}} {
		call := got.ToolCalls[i]
		args, err := call.ParseArgsStrict()
		if err != nil || call.ID != want.id || call.Function.Name != want.name || len(args) != 1 || args[want.key] != want.val {
			t.Errorf("crossed calls %+v, %v", call, err)
		}
	}
}

func TestGeminiStreamAndInvokeRoundTripToolSignature(t *testing.T) {
	const payload = `{"candidates":[{"finishReason":"MAX_TOKENS","content":{"parts":[{"thought":true,"text":"private"},{"text":"answer"},{"thoughtSignature":"signed-fixture","functionCall":{"id":"abc","name":"read","args":{"path":"report"}}}]}}]}`
	req := llm.ChatRequest{Model: "gemini-2.5-flash", BaseURL: "https://generativelanguage.googleapis.com/v1beta", APIKey: "fixture", Messages: []llm.Message{{Role: llm.RoleUser, Content: "test"}}}
	for _, stream := range []bool{true, false} {
		for _, blocked := range []bool{true, false} {
			body := payload
			if blocked {
				body = `{"promptFeedback":{"blockReason":"SAFETY"}}`
			}
			if stream {
				body = "data: " + body + "\n\n"
			}
			c := fixtureProvider(t, body)
			var got llm.ChatResponse
			var err error
			if stream {
				got, err = c.Stream(t.Context(), req, nil, nil)
			} else {
				got, err = c.Invoke(t.Context(), req)
			}
			if blocked {
				if err == nil || !strings.Contains(err.Error(), "SAFETY") || len(got.ToolCalls) != 0 {
					t.Fatalf("blocked response returned %+v %v", got, err)
				}
				continue
			}
			if err != nil || got.Content != "answer" || got.Thought != "private" || !got.OutputLimitReached || len(got.ToolCalls) != 1 || got.ToolCalls[0].ParsedArgs()["path"] != "report" {
				t.Fatalf("stream=%v: %+v %v", stream, got, err)
			}
			next := req
			next.Messages = append(next.Messages, llm.Message{Role: llm.RoleAssistant, ToolCalls: got.ToolCalls}, llm.Message{Role: llm.RoleTool, Name: "read", ToolCallID: "abc", Content: "report-body"})
			var data []byte
			http.DefaultTransport = embeddingTransport(func(r *http.Request) (*http.Response, error) {
				data, err = io.ReadAll(r.Body)
				if err != nil {
					return nil, err
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(payload))}, nil
			})
			_, err = c.Invoke(t.Context(), next)
			if err != nil || !strings.Contains(string(data), "signed-fixture") || !strings.Contains(string(data), "report-body") {
				t.Fatalf("tool follow-up lost its signature or result: %s", data)
			}
		}
	}
}

func TestCodexRefreshAndToolCallRoundTrip(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	keys := config.NewKeystore(config.NewPaths(t.TempDir()), false)
	if err := keys.Unlock("test-only"); err != nil {
		t.Fatal(err)
	}
	tokens := llm.NewOAuthTokenStore(keys)
	if err := tokens.SaveToken(llm.ChatGPTToken{AccountID: "fixture", RefreshToken: "fixture-refresh", AccessToken: "expired"}); err != nil {
		t.Fatal(err)
	}
	client := llm.NewClient(keys, tokens)
	old := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = old })
	refreshes, requests := 0, 0
	http.DefaultTransport = embeddingTransport(func(r *http.Request) (*http.Response, error) {
		var body string
		switch r.URL.String() {
		case llm.ChatGPTTokenURL:
			refreshes++
			if refreshes > 1 {
				return &http.Response{StatusCode: http.StatusUnauthorized, Body: io.NopCloser(strings.NewReader("expired"))}, nil
			}
			if r.FormValue("grant_type") != "refresh_token" || r.FormValue("refresh_token") != "fixture-refresh" {
				t.Error("incorrect refresh request")
			}
			body = `{"access_token":"refreshed","expires_in":3600}`
		case llm.ChatGPTCodexResponsesURL:
			requests++
			if r.Header.Get("Authorization") != "Bearer refreshed" || r.Header.Get("chatgpt-account-id") != "fixture" {
				t.Error("lost refreshed authorization or account")
			}
			raw, err := io.ReadAll(r.Body)
			if err != nil || !strings.Contains(string(raw), "prior-result") || !strings.Contains(string(raw), "function_call_output") || strings.Contains(string(raw), "fixture-refresh") {
				t.Error("lost tool result or exposed refresh credential")
			}
			body = `data: {"type":"response.output_text.delta","delta":"reading"}
data: {"type":"response.output_item.added","output_index":1,"item":{"id":"item1","call_id":"call1","type":"function_call","name":"read","arguments":""}}
data: {"type":"response.function_call_arguments.delta","item_id":"item1","output_index":1,"delta":"{\"path\":"}
data: {"type":"response.function_call_arguments.delta","item_id":"item1","output_index":1,"delta":"\"notes\"}"}
data: {"type":"response.function_call_arguments.done","item_id":"item1","output_index":1,"arguments":"{\"path\":\"notes\"}"}
data: {"type":"response.output_item.done","output_index":1,"item":{"id":"item1","call_id":"call1","type":"function_call","name":"read","arguments":"{\"path\":\"notes\"}"}}
data: [DONE]
`
		default:
			t.Fatalf("unexpected URL %s", r.URL)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	req := llm.ChatRequest{Model: "fixture", BaseURL: llm.ChatGPTCodexBaseURL, ReasoningEffort: "medium", Messages: []llm.Message{
		{Role: llm.RoleSystem, Content: "instructions"},
		{Role: llm.RoleUser, Content: "question"},
		{Role: llm.RoleAssistant, ToolCalls: []llm.ToolCall{{ID: "previous", Type: "function", Function: llm.FunctionCall{Name: "read", Arguments: "{}"}}}},
		{Role: llm.RoleTool, ToolCallID: "previous", Content: "prior-result"},
	}, Tools: []llm.ToolDefinition{{Type: "function", Function: llm.FunctionDefinition{Name: "read", Parameters: map[string]any{"type": "object"}}}}}
	for _, stream := range []bool{false, true} {
		var reply llm.ChatResponse
		var err error
		if stream {
			reply, err = client.Stream(t.Context(), req, nil, nil)
		} else {
			reply, err = client.Invoke(t.Context(), req)
		}
		if err != nil || reply.Content != "reading" || len(reply.ToolCalls) != 1 {
			t.Fatalf("stream %v: %+v %v", stream, reply, err)
		}
		call := reply.ToolCalls[0]
		args, err := call.ParseArgsStrict()
		if err != nil || call.ID != "call1" || call.Function.Name != "read" || args["path"] != "notes" {
			t.Fatalf("duplicated or lost argument fragments: %+v %v", call, err)
		}
	}
	saved, err := llm.NewOAuthTokenStore(keys).GetToken(t.Context())
	if err != nil || refreshes != 1 || requests != 2 || saved.RefreshToken != "fixture-refresh" || saved.IsExpired() {
		t.Fatalf("token not reused: refreshes %d requests %d error %v", refreshes, requests, err)
	}
	// An expired token rejected by the provider must be cleared, even across clients.
	saved.ExpiresAt = time.Time{}
	if err := tokens.SaveToken(saved); err != nil {
		t.Fatal(err)
	}
	if _, err := tokens.GetToken(t.Context()); err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatal("expected failed refresh", err)
	}
	if llm.NewOAuthTokenStore(keys).HasValidToken(t.Context()) || refreshes != 2 {
		t.Fatal("revoked token was retained or retried", refreshes)
	}
}
