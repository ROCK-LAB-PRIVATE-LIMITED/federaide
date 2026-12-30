package orchestrator

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/teamgit"
	"github.com/rock-lab/fedlite/tests/_fixtures"
)

func TestTeamPullWaitsForUnlock(t *testing.T) {
	base, _ := fixtures.GitService(t)
	g := config.LoadGlobalSettings()
	g.UseOSKeychain = false
	g.EmbeddingProvider = "disabled"
	if err := config.SaveGlobalSettings(g); err != nil {
		t.Fatal(err)
	}
	workspace := t.TempDir()
	paths := config.NewPaths(workspace)
	ks := config.NewKeystore(paths, false)
	if err := ks.Unlock("password"); err != nil {
		t.Fatal(err)
	}
	here, peer := paths.TeamDir(), t.TempDir()
	for _, dir := range []string{here, peer} {
		teamgit.InitTeamGitRepo(dir, ks, nil)
		if err := teamgit.SaveTeamGitRemote(paths, ks, base+"/team.git", "tester", []byte("fixture-only"), dir); err != nil {
			t.Fatal(err)
		}
	}
	syncRepo := func(dir, action string) {
		t.Helper()
		if ok, detail := teamgit.SyncTeamRemote(paths, ks, nil, action, dir, nil); !ok {
			t.Fatal(action, detail)
		}
	}
	syncRepo(here, "push")
	syncRepo(peer, "hard-reset-remote")
	if err := os.MkdirAll(filepath.Join(peer, "agents"), 0700); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(config.DefaultAgentConfig("OtherDevice"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(peer, "agents", "OtherDevice.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	syncRepo(peer, "push")
	// Diverging local edits should survive a clean merge.
	if err := os.WriteFile(filepath.Join(here, "README.md"), []byte("local identity"), 0600); err != nil {
		t.Fatal(err)
	}
	o, err := New(workspace, &regObserver{t: t})
	if err != nil {
		t.Fatal(err)
	}
	defer o.Close()
	done := make(chan struct{})
	go func() { o.teamGitWorkers.Wait(); close(done) }()
	if err := o.Keystore.Unlock("wrong"); err == nil {
		t.Fatal("accepted incorrect password")
	}
	select {
	case <-done:
		t.Fatal("startup sync exited while locked")
	case <-time.After(100 * time.Millisecond):
	}
	if err := o.Keystore.Unlock("password"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("startup sync did not finish")
	}
	if _, ok := o.Agents.GetAgent("OtherDevice"); !ok {
		t.Fatal("remote agent missing after unlock")
	}
	if got, err := os.ReadFile(filepath.Join(here, "README.md")); err != nil || string(got) != "local identity" {
		t.Fatal("local change missing after pull", err)
	}

	// A pull may still be indexing messages when the user switches teams.
	started, release := make(chan struct{}, 1), make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case started <- struct{}{}:
		default:
		}
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer server.Close()
	defer close(release)
	g = config.LoadGlobalSettings()
	g.EmbeddingProvider = "openai"
	g.EmbeddingBaseURL = server.URL + "/v1"
	if err := config.SaveGlobalSettings(g); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(paths.SessionsDir(), "sess_123_Maya.json"), []byte(`[{"role":"user","content":"A message to index."}]`), 0600); err != nil {
		t.Fatal(err)
	}
	pulled := make(chan string, 1)
	go func() { _, detail, _ := o.TeamGitAction(here, "pull", nil); pulled <- detail }()
	select {
	case <-started:
	case msg := <-pulled:
		t.Fatal("pull finished without indexing", msg)
	case <-time.After(10 * time.Second):
		t.Fatal("indexing never started")
	}
	bravo := t.TempDir()
	switched := make(chan error, 1)
	go func() { switched <- o.SwitchTeam(bravo, "Bravo") }()
	select {
	case err := <-switched:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Error("switch blocked by post-pull indexing")
		return
	}
	if o.Paths.TeamDir() != bravo {
		t.Fatal("did not activate Bravo")
	}
}
