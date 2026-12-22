package orchestrator

import (
	"context"
	"fmt"
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/react"
	"github.com/rock-lab/fedlite/internal/session"
	"net/http"
	"strings"
	"testing"
	"time"
)

type regScheduledHook struct {
	regObserver
	asked chan string
}

func (h *regScheduledHook) OpenBackgroundChat(sm *session.SessionManager, title, prompt, agent string, queued bool, send func(string) bool) react.Hooks {
	return h
}
func (h *regScheduledHook) ConfirmToolExecution(ctx context.Context, agent, name string, args map[string]any) (bool, string) {
	if name != "scheduled_run" || agent != "Rita" {
		h.t.Errorf("unexpected confirmation %s %s", name, agent)
		return false, ""
	}
	s := fmt.Sprint(args["prompt"])
	h.asked <- s
	if s == "later" {
		return false, "snooze"
	}
	return false, "skip"
}
func TestRegressionScheduleOccurrences(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	g := config.LoadGlobalSettings()
	g.UseOSKeychain = false
	g.EmbeddingProvider = "disabled"
	if err := config.SaveGlobalSettings(g); err != nil {
		t.Fatal(err)
	}
	old := http.DefaultTransport
	provider := &regProvider{}
	http.DefaultTransport = provider
	defer func() { http.DefaultTransport = old }()
	h := &regScheduledHook{regObserver: regObserver{t: t, sessions: make(chan *session.SessionManager, 8)}, asked: make(chan string, 8)}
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
	if err = ks.SetAgentAPIKey(a.Name, false, "fixture"); err != nil {
		t.Fatal(err)
	}
	team := o.Paths.TeamDir()
	now := time.Now()
	at := now.Add(-2 * time.Minute)
	for _, id := range []string{"later", "skip", "automatic", "absent"} {
		j := config.Schedule{ID: id, Tools: []string{"read"}, Agent: "Rita", Prompt: id, Workspace: workspace, Date: at.Format("2006-01-02"), Time: at.Format("15:04"), Repeat: "once", Active: true, Automatic: id == "automatic"}
		if id == "absent" {
			j.Agent = "unregistered"
		}
		if err := ks.SaveSchedule(team, "password", j); err != nil {
			t.Fatal(err)
		}
	}
	o.checkSchedules(now)
	o.checkSchedules(now)
	done := make(chan struct{})
	go func() { o.backgroundWorkers.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(12 * time.Second):
		t.Fatal("schedule did not settle")
	}
	if len(h.sessions) != 3 || len(h.asked) != 2 {
		t.Fatal("duplicate or missing occurrence", len(h.sessions), len(h.asked))
	}
	replied := 0
	for len(h.sessions) > 0 {
		if strings.Contains(fmt.Sprint((<-h.sessions).GetHistory("Rita")), "fixture reply") {
			replied++
		}
	}
	if replied != 1 {
		t.Fatal("unexpected replies", replied)
	}
	for _, delta := range []time.Duration{0, 16 * time.Minute} {
		due, e := ks.DueSchedules(team, time.Now().Add(delta))
		if e != nil {
			t.Fatal(e)
		}
		ids := map[string]bool{}
		for _, d := range due {
			ids[d.Schedule.ID] = true
		}
		if !ids["absent"] || ids["skip"] || ids["automatic"] || ids["later"] != (delta > 0) {
			t.Fatal(delta, ids)
		}
	}
}
