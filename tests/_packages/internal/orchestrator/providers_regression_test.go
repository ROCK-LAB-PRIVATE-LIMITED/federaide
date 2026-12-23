package orchestrator

import (
	"context"
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/react"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

type regFailover struct {
	t               *testing.T
	primary, backup int
	failBoth        bool
}

func (f *regFailover) RoundTrip(r *http.Request) (*http.Response, error) {
	defer r.Body.Close()
	data, _ := io.ReadAll(r.Body)
	status := 200
	body := `{"choices":[{"message":{"role":"assistant","content":"recovered response"},"finish_reason":"stop"}]}`
	if strings.Contains(string(data), `"tools":`) {
		switch r.URL.Host {
		case "first.invalid":
			f.primary++
			status = 503
		case "second.invalid":
			if r.Header.Get("Authorization") != "Bearer second-fixture" || !strings.Contains(string(data), "backup-model") {
				f.t.Error("wrong fallback credentials")
			}
			f.backup++
			if f.failBoth {
				status = 503
			}
		default:
			f.t.Error("unexpected host")
		}
	}
	if status == 503 {
		body = `{"error":{"message":"service unavailable"}}`
	}
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
}
func TestRegressionProviderBoundaries(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	g := config.LoadGlobalSettings()
	g.UseOSKeychain = false
	g.EmbeddingProvider = "disabled"
	g.APIRetryDelay = 0.005
	g.MaxAPIRetries = 1
	if err := config.SaveGlobalSettings(g); err != nil {
		t.Fatal(err)
	}
	old := http.DefaultTransport
	f := &regFailover{t: t}
	http.DefaultTransport = f
	defer func() { http.DefaultTransport = old }()
	o, err := New(t.TempDir(), &regObserver{t: t})
	if err != nil {
		t.Fatal(err)
	}
	defer o.Close()
	ks := o.Keystore
	if err = ks.Unlock("password"); err != nil {
		t.Fatal(err)
	}
	a := config.DefaultAgentConfig("Rita")
	a.BaseURL = "https://first.invalid/v1"
	a.Model = "main-model"
	a.BackupBaseURL = "https://second.invalid/v1"
	a.BackupModel = "backup-model"
	off := false
	a.EnableStreaming = &off
	if err = o.Agents.SaveAgent(a); err != nil {
		t.Fatal(err)
	}
	o.SelectAgent(a.Name)
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	o.ForceUpdateAllBackstories(ctx)
	if err = ks.SetAgentAPIKey(a.Name, false, "first-fixture"); err != nil {
		t.Fatal(err)
	}
	o.ForceUpdateAllBackstories(ctx)
	cache := o.Agents.LoadTranslatedBackstories()
	if cache[a.Name].Translated != "recovered response" || cache[a.Name].Original != a.Backstory {
		t.Fatal("missing translation")
	}
	o.Sessions.InitAgentSession(a, []config.AgentConfig{a})
	o.Sessions.BroadcastMessage("User", "hello", false, nil, nil, nil)
	run := func(id string) (react.RunResult, error) {
		return o.Runner.RunWithToolInput(ctx, a, react.ModeFullAuto, id, "hello", nil)
	}
	if _, e := run("isolated"); e == nil || !strings.Contains(e.Error(), "backup API key") || f.backup != 0 {
		t.Fatal("cross-provider credential reuse", e, f.primary, f.backup)
	}
	if err = ks.SetAgentAPIKey(a.Name, true, "second-fixture"); err != nil {
		t.Fatal(err)
	}
	r, e := run("recovery")
	if e != nil || r.FullAIResponse != "recovered response" || f.backup != 1 || f.primary != 10 {
		t.Fatal(r, e, f.primary, f.backup)
	}
	saved, _ := o.Agents.GetAgent(a.Name)
	if !saved.UseBackup {
		t.Fatal("provider switch not persisted")
	}
	f.failBoth = true
	if _, e := run("both"); e == nil || !strings.Contains(e.Error(), "both providers failed") || f.backup != 6 {
		t.Fatal(e, f.backup)
	}
}
