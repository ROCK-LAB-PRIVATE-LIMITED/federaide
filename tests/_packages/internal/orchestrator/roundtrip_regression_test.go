package orchestrator

import (
	"context"
	"fmt"
	"github.com/rock-lab/fedlite/internal/config"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type regConversation struct {
	regObserver
	requests  atomic.Int32
	questions atomic.Int32
}

func (h *regConversation) RequestClarification(ctx context.Context, name, q string, opts []string) string {
	if name != "Rita" || q != "Which colour?" || strings.Join(opts, "/") != "red/blue" {
		h.t.Errorf("unexpected clarification %s %q %v", name, q, opts)
	}
	h.questions.Add(1)
	return "blue-fixture"
}
func (h *regConversation) ConfirmToolExecution(context.Context, string, string, map[string]any) (bool, string) {
	return false, "user declined"
}
func (h *regConversation) RoundTrip(r *http.Request) (*http.Response, error) {
	defer r.Body.Close()
	raw, err := io.ReadAll(r.Body)
	if err != nil || r.URL.Host != "provider.invalid" {
		return nil, fmt.Errorf("unexpected provider request")
	}
	var n int32
	if strings.Contains(string(raw), `"tools":`) {
		n = h.requests.Add(1)
	}
	body := `{"choices":[{"message":{"role":"assistant","content":"confirmed fixture"},"finish_reason":"stop"}]}`
	switch n {
	case 1:
		body = `{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"type":"function","id":"choice-1","function":{"name":"get_user_clarification","arguments":"{\"question\":\" Which colour? \",\"options\":[\"red\",42,\"blue\"]}"}}]},"finish_reason":"tool_calls"}]}`
	case 2:
		if !strings.Contains(string(raw), "blue-fixture") || !strings.Contains(string(raw), "choice-1") {
			h.t.Error("answer not linked to tool call")
		}
	}
	return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
}
func TestRegressionMultiAgentRouting(t *testing.T) {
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
	h := &regConversation{regObserver: regObserver{t: t}}
	old := http.DefaultTransport
	http.DefaultTransport = h
	defer func() { http.DefaultTransport = old }()
	o, e := New(t.TempDir(), h)
	if e != nil {
		t.Fatal(e)
	}
	defer o.Close()
	if e = o.Keystore.Unlock("password"); e != nil {
		t.Fatal(e)
	}
	if o.SubmitPrompt(" ") != nil || o.SubmitPrompt("missing agent") == nil {
		t.Fatal("agent validation")
	}
	for _, name := range []string{"Rita", "Zed"} {
		a := config.DefaultAgentConfig(name)
		a.BaseURL = "https://provider.invalid/v1"
		a.Model = "fixture"
		off := false
		a.EnableStreaming = &off
		if e = o.Agents.SaveAgent(a); e != nil {
			t.Fatal(e)
		}
		if e = o.Keystore.SetAgentAPIKey(name, false, "fixture"); e != nil {
			t.Fatal(e)
		}
	}
	o.SelectAgent("Rita")
	for _, s := range []string{"@room", "@team", "@resume"} {
		if o.SubmitPrompt(s) == nil {
			t.Fatal("invalid prompt accepted", s)
		}
	}
	for _, tc := range []struct {
		prompt string
		calls  int32
	}{{"ask me", 2}, {"@team discuss", 2}, {"@room follow up", 2}, {"@@Rita @@Zed compare", 2}, {"@Zed @Rita review", 2}, {"@@Zed @Rita summarize", 2}} {
		before := h.requests.Load()
		if e = o.SubmitPromptWithDisplay(tc.prompt, func(string) {}); e != nil {
			t.Fatal(tc.prompt, e)
		}
		until := time.Now().Add(10 * time.Second)
		for o.IsBusy() && time.Now().Before(until) {
			time.Sleep(5 * time.Millisecond)
		}
		if o.IsBusy() || h.requests.Load()-before != tc.calls || h.questions.Load() != 1 {
			t.Fatal(tc.prompt, h.requests.Load()-before, h.questions.Load())
		}
	}
	for _, agent := range []string{"Rita", "Zed"} {
		if !strings.Contains(fmt.Sprint(o.Sessions.GetHistory(agent)), "confirmed fixture") {
			t.Fatal("reply missing", agent)
		}
	}
}
