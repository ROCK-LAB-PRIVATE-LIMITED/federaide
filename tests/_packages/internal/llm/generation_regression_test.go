package llm

import (
	"context"
	"errors"
	"github.com/rock-lab/fedlite/internal/config"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func regLLM(t *testing.T) *Client {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	keys := config.NewKeystore(config.NewPaths(t.TempDir()), false)
	if err := keys.Unlock("fixture password"); err != nil {
		t.Fatal(err)
	}
	return NewClient(keys, NewOAuthTokenStore(keys))
}
func TestRegressionGeminiRoundTrip(t *testing.T) {
	c := regLLM(t)
	ctx := t.Context()
	req := ChatRequest{Model: "gemini-2.5-pro", BaseURL: "https://generativelanguage.googleapis.com/v1beta", APIKey: "fixture", ReasoningEffort: "high", MaxOutputTokens: 256,
		Messages: []Message{{Role: RoleSystem, Content: "be precise"}, {Role: RoleUser, Parts: []ContentPart{{Type: "text", Text: "inspect"}, {Type: "image_url", ImageURL: &ImageURL{URL: "data:image/png;base64,YQ=="}}}}, {Role: RoleAssistant, ToolCalls: []ToolCall{{ID: "one", Function: FunctionCall{Name: "read", Arguments: `{"path":"hello"}`}, ExtraContent: map[string]any{"google": map[string]any{"thought_signature": "fixture-signature"}}}}}, {Role: RoleTool, ToolCallID: "one", Name: "read", Content: "completed"}, {Role: RoleUser, Content: "continue"}},
		Tools:    []ToolDefinition{{Type: "function", Function: FunctionDefinition{Name: "read", Description: "read a file", Parameters: map[string]any{"type": "object", "properties": map[string]any{"path": map[string]any{"type": "string"}}}}}}}
	reply := `{"candidates":[{"finishReason":"MAX_TOKENS","content":{"parts":[{"text":"analysis","thought":true},{"text":"answer"},{"thoughtSignature":"next-signature","functionCall":{"name":"read","args":{"path":"next"}}}]}}]}`
	c.httpClient.Transport = regHTTP(func(r *http.Request) (*http.Response, error) {
		b, _ := io.ReadAll(r.Body)
		r.Body.Close()
		for _, s := range []string{"be precise", "inspect", "YQ==", "fixture-signature", "functionResponse", "completed", "functionDeclarations", "maxOutputTokens"} {
			if !strings.Contains(string(b), s) {
				t.Errorf("request missing %s", s)
			}
		}
		body := reply
		if r.URL.Query().Get("alt") == "sse" {
			body = ": ping\n\ndata: " + reply + "\n\ndata: [DONE]\n"
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	for _, stream := range []bool{false, true} {
		var res ChatResponse
		var err error
		var text, thought strings.Builder
		if stream {
			res, err = c.Stream(ctx, req, func(s string) { text.WriteString(s) }, func(s string) { thought.WriteString(s) })
			if text.String() != "answer" || thought.String() != "analysis" {
				t.Fatal("mixed deltas", err)
			}
		} else {
			res, err = c.Invoke(ctx, req)
		}
		if err != nil || res.Content != "answer" || !res.OutputLimitReached || len(res.ToolCalls) != 1 || res.ToolCalls[0].ParsedArgs()["path"] != "next" || res.ToolCalls[0].ID == "" || res.ToolCalls[0].ExtraContent == nil {
			t.Fatal(res, err)
		}
	}
	reply = `{"promptFeedback":{"blockReason":"SAFETY"}}`
	if _, err := c.Stream(ctx, req, nil, nil); err == nil {
		t.Fatal("blocked response accepted")
	}
	for _, model := range []string{"gemini-2.5-flash", "gemini-3-pro"} {
		for _, effort := range []string{"minimal", "low", "high"} {
			req.Model = model
			req.ReasoningEffort = effort
			r, err := c.buildGeminiRequest(ctx, req, false)
			if err != nil {
				t.Fatal(err)
			}
			b, _ := io.ReadAll(r.Body)
			r.Body.Close()
			if !strings.Contains(string(b), "thinkingConfig") {
				t.Error(model, effort)
			}
		}
	}
}
func TestRegressionProviderRetries(t *testing.T) {
	c := regLLM(t)
	req := ChatRequest{Model: "fixture", BaseURL: "http://localhost:9000/v1", APIKey: "fixture", Messages: []Message{{Role: RoleUser, Content: "hello"}}}
	for _, status := range []int{200, 400, 429, 503} {
		calls := 0
		c.httpClient.Transport = regHTTP(func(r *http.Request) (*http.Response, error) {
			calls++
			r.Body.Close()
			return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(`{"choices":[{"message":{"content":"ok"}}]}`))}, nil
		})
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		result, err := ResilientInvoke(ctx, c, NewPacer(), req, func(s string) {
			if status == 503 {
				cancel()
			}
		})
		cancel()
		if calls != 1 || status == 200 && (err != nil || result.Content != "ok") || status == 429 && !IsRateLimitError(err) || status == 400 && !IsFatalAPIError(err) || status == 503 && !errors.Is(err, context.Canceled) {
			t.Fatal(status, calls, result, err)
		}
	}
}
