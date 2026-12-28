package orchestrator

import (
	"context"
	"fmt"
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/mesh"
	"github.com/rock-lab/fedlite/internal/react"
	"github.com/rock-lab/fedlite/internal/session"
	"github.com/rock-lab/fedlite/tests/_fixtures"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type regDispatchObserver struct {
	regObserver
	approvals chan string
}

func (h *regDispatchObserver) OpenBackgroundChat(sm *session.SessionManager, title, prompt, agent string, queued bool, send func(string) bool) react.Hooks {
	return h
}
func (h *regDispatchObserver) ConfirmTeamDispatch(ctx context.Context, sender, prompt string, files []string) bool {
	if sender != "Source" || len(files) != 1 {
		h.t.Error(sender, prompt, files)
	}
	h.approvals <- prompt
	return prompt == "accepted"
}
func TestRegressionDispatchApproval(t *testing.T) {
	base, _ := fixtures.GitService(t)
	g := config.LoadGlobalSettings()
	g.UseOSKeychain = false
	g.EmbeddingProvider = "disabled"
	g.ActiveTeamDir = filepath.Join(os.Getenv("HOME"), "Review")
	if e := config.SaveGlobalSettings(g); e != nil {
		t.Fatal(e)
	}
	old := http.DefaultTransport
	http.DefaultTransport = &regProvider{}
	defer func() { http.DefaultTransport = old }()
	h := &regDispatchObserver{regObserver: regObserver{t: t, sessions: make(chan *session.SessionManager, 4)}, approvals: make(chan string, 4)}
	o, e := New(t.TempDir(), h)
	if e != nil {
		t.Fatal(e)
	}
	defer o.Close()
	setup := func(p *config.Paths, ks *config.Keystore) {
		if e := ks.Unlock("password"); e != nil {
			t.Fatal(e)
		}
		if e := mesh.SetSeed(p, ks, "test local channel", ""); e != nil {
			t.Fatal(e)
		}
		if e := mesh.SaveRelayRemote(p, ks, base+"/relay.git", "tester", []byte("fixture"), ""); e != nil {
			t.Fatal(e)
		}
		if !mesh.PublishTeamManifest(p, ks, p.TeamName(), "fixture", "", "", nil) {
			t.Fatal("publish", p.TeamName())
		}
	}
	setup(o.Paths, o.Keystore)
	a := config.DefaultAgentConfig("Rita")
	a.BaseURL = "https://provider.invalid/v1"
	a.Model = "fixture"
	off := false
	a.EnableStreaming = &off
	if e = o.Agents.SaveAgent(a); e != nil {
		t.Fatal(e)
	}
	o.SelectAgent(a.Name)
	if e = o.Keystore.SetAgentAPIKey(a.Name, false, "fixture"); e != nil {
		t.Fatal(e)
	}
	source := config.NewPaths(t.TempDir())
	source.SetTeamDir(filepath.Join(os.Getenv("HOME"), "Source"))
	ks := config.NewKeystore(source, false)
	setup(source, ks)
	if e = os.WriteFile(filepath.Join(source.WorkspaceDir(), "sample.txt"), []byte("notes"), 0600); e != nil {
		t.Fatal(e)
	}
	for _, prompt := range []string{"rejected", "accepted"} {
		out := mesh.SendDispatch(source, ks, o.Paths.TeamName(), prompt, []string{"sample.txt"}, "", nil)
		if !strings.Contains(out, "stored") {
			t.Fatal(out)
		}
		o.CheckMeshInbox()
		o.backgroundWorkers.Wait()
		if len(h.sessions) != 1 || len(h.approvals) != 1 || <-h.approvals != prompt {
			t.Fatal("missing approval", prompt)
		}
		sm := <-h.sessions
		if sm.IsNoMemory() || !sm.AffectDisabled() {
			t.Fatal("dispatch should default to persistent memory with affect off")
		}
		history := fmt.Sprint(sm.GetHistory("Rita"))
		if strings.Contains(history, "fixture reply") != (prompt == "accepted") {
			t.Fatal(prompt, history)
		}
	}
	if strings.Contains(fmt.Sprint(o.Sessions.GetHistory("Rita")), "fixture reply") {
		t.Fatal("dispatch leaked into foreground")
	}
}
