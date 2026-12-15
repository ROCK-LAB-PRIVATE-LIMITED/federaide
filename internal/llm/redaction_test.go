package llm

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/rock-lab/fedlite/internal/config"
)

type redactionTransport func(*http.Request) (*http.Response, error)

func (f redactionTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	return f(request)
}

func TestProviderRequestsRedactManagedSecrets(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	paths := config.NewPaths(t.TempDir())
	ks := config.NewKeystore(paths, false)
	if err := ks.Unlock("test passphrase"); err != nil {
		t.Fatal(err)
	}
	if err := ks.UpdateManagedSecret(paths.TeamDir(), "test_token", []byte("fixture-secret-123")); err != nil {
		t.Fatal(err)
	}
	client := NewClient(ks, nil)
	checked := 0
	client.httpClient.Transport = redactionTransport(func(request *http.Request) (*http.Response, error) {
		body, err := io.ReadAll(request.Body)
		if err != nil {
			return nil, err
		}
		if strings.Contains(string(body), "fixture-secret-123") || !strings.Contains(string(body), "%test_token%") {
			t.Fatal("provider request did not receive redacted content")
		}
		if request.Header.Get("Authorization") != "Bearer transport-key" && request.Header.Get("x-goog-api-key") != "transport-key" {
			t.Fatal("provider authentication was altered")
		}
		checked++
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("{}"))}, nil
	})
	req := ChatRequest{
		Model: "test-model", BaseURL: "https://provider.invalid/v1", APIKey: "transport-key", Stream: true,
		Messages: []Message{
			{Role: RoleSystem, Content: "system fixture-secret-123"},
			{Role: RoleUser, Content: "user fixture-secret-123"},
			{Role: RoleAssistant, ToolCalls: []ToolCall{{ID: "call", Type: "function",
				Function: FunctionCall{Name: "example", Arguments: "{\"token\":\"fixture-secret-123\"}"}}}},
			{Role: RoleTool, ToolCallID: "call", Name: "example", Content: "tool output fixture-secret-123"},
		},
		Tools: []ToolDefinition{{Type: "function", Function: FunctionDefinition{
			Name: "example", Description: "active skill fixture-secret-123",
			Parameters: map[string]any{"type": "object", "properties": map[string]any{"token": map[string]any{"type": "string"}}},
		}}},
	}
	response, err := client.doHTTP(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	req.BaseURL = "https://generativelanguage.googleapis.com/v1beta"
	gemini, err := client.buildGeminiRequest(context.Background(), req, true)
	if err != nil {
		t.Fatal(err)
	}
	response, err = client.httpClient.Do(gemini)
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	if checked != 2 {
		t.Fatal("both provider payloads must be inspected")
	}
	chatWire, _, _, err := client.buildRequestPayload(req)
	var chat map[string]any
	if err != nil || json.Unmarshal(chatWire, &chat) != nil {
		t.Fatal("could not create chat fixture")
	}
	codex, err := buildCodexResponsesBody(chat)
	if err != nil {
		t.Fatal(err)
	}
	codex, err = client.redactPayload(codex)
	if err != nil || strings.Contains(string(codex), "fixture-secret-123") {
		t.Fatal("Codex translation leaked model data")
	}
}
