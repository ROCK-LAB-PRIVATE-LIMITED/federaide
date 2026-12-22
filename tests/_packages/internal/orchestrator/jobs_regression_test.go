package orchestrator

import (
	"context"
	"fmt"
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/react"
	"github.com/rock-lab/fedlite/internal/session"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type regObserver struct {
	react.Hooks
	t        *testing.T
	sessions chan *session.SessionManager
	send     chan func(string) bool
}

func (h *regObserver) OpenBackgroundChat(sm *session.SessionManager, title, prompt, agent string, queued bool, send func(string) bool) react.Hooks {
	h.send <- send
	return h
}
func (h *regObserver) StartBackgroundChat(sm *session.SessionManager)    {}
func (h *regObserver) CloseBackgroundChat(sm *session.SessionManager)    { h.sessions <- sm }
func (h *regObserver) OnTurnStart(string)                                {}
func (h *regObserver) OnTurnEnd(string)                                  {}
func (h *regObserver) OnLog(agent, msg string)                           { h.t.Log(agent, msg) }
func (h *regObserver) OnAIMessageStart(string, string)                   {}
func (h *regObserver) OnAIMessageDelta(string, string)                   {}
func (h *regObserver) OnAIMessageEnd(string)                             {}
func (h *regObserver) OnThought(string, string)                          {}
func (h *regObserver) OnToolCall(string, string, string, map[string]any) {}
func (h *regObserver) OnToolResult(string, string, string, string)       {}
func (h *regObserver) OnToolError(string, string, string, string)        {}

type regProvider struct{ calls atomic.Int32 }

func (f *regProvider) RoundTrip(r *http.Request) (*http.Response, error) {
	defer r.Body.Close()
	data, err := io.ReadAll(r.Body)
	if err != nil {
		return nil, err
	}
	if r.URL.Host != "provider.invalid" || !strings.Contains(string(data), "messages") {
		return nil, fmt.Errorf("unexpected request %s", r.URL.Path)
	}
	f.calls.Add(1)
	body := `{"choices":[{"message":{"role":"assistant","content":"fixture reply"},"finish_reason":"stop"}]}`
	return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
}
func TestRegressionScheduledConversation(t *testing.T) {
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
	old := http.DefaultTransport
	provider := &regProvider{}
	http.DefaultTransport = provider
	defer func() { http.DefaultTransport = old }()
	h := &regObserver{t: t, sessions: make(chan *session.SessionManager, 4), send: make(chan func(string) bool, 4)}
	workspace := t.TempDir()
	o, err := New(workspace, h)
	if err != nil {
		t.Fatal(err)
	}
	defer o.Close()
	ks := o.Keystore
	if err = ks.Unlock("password"); err != nil {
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
	o.SelectAgent(a.Name)
	if err = ks.SetAgentAPIKey(a.Name, false, "example-only"); err != nil {
		t.Fatal(err)
	}
	team := o.Paths.TeamDir()
	job := config.Schedule{ID: "daily", Agent: a.Name, Prompt: "compile report", Workspace: workspace, Date: "2027-01-01", Time: "09:00", Repeat: "once", Active: true, Tools: []string{"read"}}
	if err = ks.SaveSchedule(team, "password", job); err != nil {
		t.Fatal(err)
	}
	jobs, err := ks.Schedules(team)
	if err != nil {
		t.Fatal(err)
	}
	job = jobs[job.ID]
	gate := make(chan struct{})
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	start := func(allow bool) func(string) bool {
		ok := o.startBackgroundChat(team, "report", job.Prompt, backgroundChatKey{jobID: job.ID}, &job, "", func(c context.Context, _ react.Hooks) bool {
			select {
			case <-gate:
				return allow
			case <-c.Done():
				return false
			}
		}, nil)
		if !ok {
			t.Fatal("job rejected")
		}
		select {
		case send := <-h.send:
			return send
		case <-ctx.Done():
			t.Fatal("no observer")
			return nil
		}
	}
	first := start(true)
	second := start(false)
	if second("premature") || !first("add a summary") {
		t.Fatal("wrong queue accepted input")
	}
	close(gate)
	for i := 0; i < 2; i++ {
		select {
		case sm := <-h.sessions:
			history := fmt.Sprint(sm.GetHistory(a.Name))
			if i == 0 {
				if !strings.Contains(history, "fixture reply") || !strings.Contains(history, "add a summary") || first("late") {
					t.Fatalf("missing follow-up or reply, calls %d", provider.calls.Load())
				}
			} else if strings.Contains(history, "compile report") {
				t.Fatal("rejected job wrote history")
			}
		case <-ctx.Done():
			t.Fatal("scheduled chat stalled")
		}
	}
	o.backgroundWorkers.Wait()
	if strings.Contains(fmt.Sprint(o.Sessions.GetHistory(a.Name)), "fixture reply") {
		t.Fatal("background leaked to foreground")
	}
	if err = o.SubmitPrompt("foreground question"); err != nil {
		t.Fatal(err)
	}
	for o.IsBusy() {
		select {
		case <-ctx.Done():
			t.Fatal("foreground stalled")
		case <-time.After(time.Millisecond * 10):
		}
	}
	if !strings.Contains(fmt.Sprint(o.Sessions.GetHistory(a.Name)), "fixture reply") {
		t.Fatal("missing foreground answer")
	}
	if err = o.CompressActiveAgent(ctx); err != nil {
		t.Fatal(err)
	}
}
