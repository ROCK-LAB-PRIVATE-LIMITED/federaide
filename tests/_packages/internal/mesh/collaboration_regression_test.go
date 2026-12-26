package mesh

import (
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/gitrepo"
	"github.com/rock-lab/fedlite/internal/teamgit"
	"os"
	"path/filepath"
	"testing"
)

func TestRegressionFirstPullAndConflict(t *testing.T) {
	base, _ := regGitService(t)
	ctx := t.Context()
	p := config.NewPaths(t.TempDir())
	ks := config.NewKeystore(p, false)
	if e := ks.Unlock("fixture password"); e != nil {
		t.Fatal(e)
	}
	first, second := t.TempDir(), t.TempDir()
	configure := func(team string) {
		p.SetTeamDir(team)
		if e := os.MkdirAll(p.AgentsDir(), 0700); e != nil {
			t.Fatal(e)
		}
		teamgit.InitTeamGitRepo(team, ks, nil)
		if e := teamgit.SaveTeamGitRemote(p, ks, base+"/team.git", "tester", []byte("fixture-only"), team); e != nil {
			t.Fatal(e)
		}
		if e := gitrepo.SaveWorkspaceRemote(ctx, p, ks, team, base+"/workspace.git", "tester", []byte("fixture-only")); e != nil {
			t.Fatal(e)
		}
		if e := gitrepo.SetWorkspaceAllowlist(p, team, []string{".md"}); e != nil {
			t.Fatal(e)
		}
	}
	write := func(folder, txt string) {
		if e := os.WriteFile(filepath.Join(folder, "README.md"), []byte(txt), 0600); e != nil {
			t.Fatal(e)
		}
	}
	verify := func(folder, txt string) {
		if b, e := os.ReadFile(filepath.Join(folder, "README.md")); e != nil || string(b) != txt {
			t.Fatal(folder, string(b), e)
		}
	}
	syncTeam := func(team, action string, want bool) {
		t.Helper()
		p.SetTeamDir(team)
		ok, detail := teamgit.SyncTeamRemote(p, ks, nil, action, team, nil)
		if ok != want || !ok && detail != "CONFLICT" {
			t.Fatal(action, detail)
		}
	}
	configure(first)
	write(first, "initial")
	syncTeam(first, "push", true)
	write(config.WorkspaceForTeam(first), "workspace")
	if e := gitrepo.WorkspaceOperation(ctx, p, ks, first, "push", "seed", nil); e != nil {
		t.Fatal(e)
	}
	configure(second)
	if e := gitrepo.WorkspaceOperation(ctx, p, ks, second, "pull", "", nil); e != nil {
		t.Fatal(e)
	}
	verify(config.WorkspaceForTeam(second), "workspace")
	syncTeam(second, "hard-reset-remote", true)
	verify(second, "initial")
	// Real divergence on separate files should merge without intervention.
	if err := os.WriteFile(filepath.Join(first, "session_names.json"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	syncTeam(first, "push", true)
	write(second, "clean local")
	syncTeam(second, "push", true)
	verify(second, "clean local")
	if _, err := os.Stat(filepath.Join(second, "session_names.json")); err != nil {
		t.Fatal(err)
	}
	syncTeam(first, "pull", true)
	verify(first, "clean local")
	write(first, "remote")
	syncTeam(first, "push", true)
	write(second, "local")
	for _, action := range []string{"push", "pull", "sync"} {
		syncTeam(second, action, false)
		verify(second, "local")
	}
	syncTeam(second, "hard-reset-remote", true)
	verify(second, "remote")
}
