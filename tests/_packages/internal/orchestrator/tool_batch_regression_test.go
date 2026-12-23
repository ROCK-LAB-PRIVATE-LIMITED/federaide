package orchestrator

import (
	"context"
	"encoding/json"
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/react"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type batchProvider struct {
	regConversation
	turn          int
	confirmations int
}

func (h *batchProvider) ConfirmToolExecution(_ context.Context, agent, name string, args map[string]any) (bool, string) {
	h.confirmations++
	if agent != "Rita" || name != "save_file" || args["filepath"] != "notes.txt" {
		h.t.Errorf("unexpected confirmation %s %s %v", agent, name, args)
	}
	return false, "keep existing draft"
}
func (h *batchProvider) RoundTrip(req *http.Request) (*http.Response, error) {
	defer req.Body.Close()
	var payload struct {
		Tools    []json.RawMessage
		Messages []struct {
			Role       string
			ToolCallID string `json:"tool_call_id"`
			Content    any
		}
	}
	if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
		return nil, err
	}
	body := `{"choices":[{"message":{"role":"assistant","content":"draft unchanged"},"finish_reason":"stop"}]}`
	if len(payload.Tools) > 0 {
		h.turn++
		switch h.turn {
		case 1:
			body = `{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[
{"type":"function","id":"bad-json","function":{"name":"save_file","arguments":"{"}},
{"type":"function","id":"denied","function":{"name":"save_file","arguments":"{\"filepath\":\"notes.txt\",\"content\":\"replace\"}"}},
{"type":"function","id":"unknown","function":{"name":"nonexistent_tool","arguments":"{}"}}
]},"finish_reason":"tool_calls"}]}`
		case 2:
			want := map[string]string{"bad-json": "Malformed JSON", "denied": "keep existing draft", "unknown": "not registered"}
			for _, m := range payload.Messages {
				if m.Role == "tool" {
					s, _ := m.Content.(string)
					if part, ok := want[m.ToolCallID]; !ok || !strings.Contains(s, part) {
						h.t.Errorf("wrong result for %q: %.160s", m.ToolCallID, s)
					}
					delete(want, m.ToolCallID)
				}
			}
			if len(want) > 0 {
				h.t.Errorf("missing results %v", want)
			}
		}
	}
	return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
}
func TestRegressionRejectedToolBatch(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	g := config.LoadGlobalSettings()
	g.UseOSKeychain = false
	g.EmbeddingProvider = "disabled"
	g.MaxAPIRetries = 1
	if err := config.SaveGlobalSettings(g); err != nil {
		t.Fatal(err)
	}
	h := &batchProvider{regConversation: regConversation{regObserver: regObserver{t: t}}}
	old := http.DefaultTransport
	http.DefaultTransport = h
	defer func() { http.DefaultTransport = old }()
	o, err := New(t.TempDir(), h)
	if err != nil {
		t.Fatal(err)
	}
	defer o.Close()
	if err = o.Keystore.Unlock("password"); err != nil {
		t.Fatal(err)
	}
	a := config.DefaultAgentConfig("Rita")
	a.BaseURL = "https://provider.invalid/v1"
	a.Model = "fixture"
	off := false
	a.EnableStreaming = &off
	if err = o.Agents.SaveAgent(a); err != nil {
		t.Fatal(err)
	}
	if err = o.Keystore.SetAgentAPIKey(a.Name, false, "fixture"); err != nil {
		t.Fatal(err)
	}
	o.SelectAgent(a.Name)
	file := filepath.Join(o.Paths.WorkspaceDir(), "notes.txt")
	if err = os.WriteFile(file, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	o.Sessions.InitAgentSession(a, []config.AgentConfig{a})
	o.Sessions.BroadcastMessage("User", "edit notes", false, nil, nil, nil)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	res, err := o.Runner.RunWithToolInput(ctx, a, react.ModeSemiAuto, "batch", "edit notes", nil)
	if err != nil || h.turn != 2 || h.confirmations != 1 || len(res.ToolOutputs) != 3 || res.FullAIResponse != "draft unchanged" {
		t.Fatal(err, h.turn, h.confirmations, res.ToolOutputs, res.FullAIResponse)
	}
	if b, e := os.ReadFile(file); e != nil || string(b) != "original" {
		t.Fatal(e, string(b))
	}
}
