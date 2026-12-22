package mesh

import (
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/gitrepo"
	"github.com/rock-lab/fedlite/internal/teamgit"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestRegressionSeparateRemotes(t *testing.T) {
	base, root := regGitService(t)
	p := config.NewPaths(t.TempDir())
	ks := config.NewKeystore(p, false)
	if err := ks.Unlock("fixture password"); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	team := p.TeamDir()
	if err := os.MkdirAll(p.AgentsDir(), 0700); err != nil {
		t.Fatal(err)
	}
	teamgit.InitTeamGitRepo(team, ks, nil)
	teamURL := base + "/team.git"
	workspaceURL := base + "/workspace.git"
	if err := teamgit.SaveTeamGitRemote(p, ks, teamURL, "tester", []byte("fixture-only"), team); err != nil {
		t.Fatal(err)
	}
	if err := gitrepo.SaveWorkspaceRemote(ctx, p, ks, team, teamURL, "tester", []byte("fixture-only")); err == nil {
		t.Fatal("shared team and workspace remote")
	}
	write := func(dir, name, text string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(team, "README.md", "team notes")
	teamgit.AutoCommitState(ctx, p, ks, nil, team, "publish team", nil)
	for _, action := range []string{"push", "pull", "sync"} {
		if ok, detail := teamgit.SyncTeamRemote(p, ks, nil, action, team, nil); !ok {
			t.Fatal(action, detail)
		}
	}
	if err := gitrepo.SaveWorkspaceRemote(ctx, p, ks, team, workspaceURL, "tester", []byte("fixture-only")); err != nil {
		t.Fatal(err)
	}
	if err := gitrepo.SetWorkspaceAllowlist(p, team, []string{".md", "Makefile"}); err != nil {
		t.Fatal(err)
	}
	ws := config.WorkspaceForTeam(team)
	write(ws, "README.md", "project notes")
	write(ws, "private.tmp", "excluded")
	write(ws, "Makefile", "all:")
	settings := gitrepo.WorkspaceRemoteSettings(ctx, p, ks, team)
	if !settings.HasPAT || settings.URL != workspaceURL || settings.Username != "tester" {
		t.Fatal(settings)
	}
	for _, action := range []string{"checkpoint", "push", "pull", "sync"} {
		if err := gitrepo.WorkspaceOperation(ctx, p, ks, team, action, "workspace changes", nil); err != nil {
			t.Fatal(action, err)
		}
	}
	for repo, want := range map[string]string{"team.git": "team notes", "workspace.git": "project notes"} {
		remote := filepath.Join(root, repo)
		run := func(args ...string) string {
			cmd := exec.Command("git", args...)
			cmd.Dir = remote
			b, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatal(err, string(b))
			}
			return string(b)
		}
		branch := strings.TrimSpace(run("for-each-ref", "--format=%(refname)", "refs/heads"))
		if content := run("show", branch+":README.md"); content != want {
			t.Fatal("wrong remote", repo, content)
		}
		files := run("ls-tree", "-r", "--name-only", branch)
		if strings.Contains(files, "private.tmp") || strings.Contains(files, "Makefile") != (repo == "workspace.git") {
			t.Fatal("unexpected file set", files)
		}
	}
	git := func(dir string, args ...string) string {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		out, e := cmd.CombinedOutput()
		if e != nil {
			t.Fatal(args, e, string(out))
		}
		return strings.TrimSpace(string(out))
	}
	checkpoint := func() error {
		return gitrepo.WorkspaceOperation(ctx, p, ks, team, "checkpoint", "update workspace", nil)
	}
	head := git(ws, "rev-parse", "HEAD")
	git(ws, "add", "-f", "private.tmp")
	if checkpoint() == nil || git(ws, "rev-parse", "HEAD") != head || git(ws, "diff", "--cached", "--name-only") != "private.tmp" {
		t.Fatal("checkpoint changed excluded staged work")
	}
	git(ws, "reset", "--", "private.tmp")
	if err := os.Remove(filepath.Join(ws, "Makefile")); err != nil {
		t.Fatal(err)
	}
	write(ws, "build.md", "executable")
	if err := os.Chmod(filepath.Join(ws, "build.md"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("private.tmp", filepath.Join(ws, "linked.md")); err != nil {
		t.Fatal(err)
	}
	if err := checkpoint(); err != nil {
		t.Fatal(err)
	}
	tree := git(ws, "ls-tree", "HEAD")
	if strings.Contains(tree, "Makefile") || strings.Contains(tree, "linked.md") || !strings.HasPrefix(git(ws, "ls-tree", "HEAD", "build.md"), "100755") {
		t.Fatal(tree)
	}
	git(ws, "add", "-f", "linked.md")
	if checkpoint() == nil {
		t.Fatal("accepted staged symlink")
	}
	git(ws, "reset", "--", "linked.md")
	syncTeam := func(action string, want bool) {
		t.Helper()
		if ok, msg := teamgit.SyncTeamRemote(p, ks, nil, action, "", nil); ok != want || msg == "" {
			t.Fatal(action, msg)
		}
	}
	syncTeam("invalid", false)
	write(team, "README.md", "temporary change")
	syncTeam("hard-reset-remote", true)
	if got := git(team, "show", "HEAD:README.md"); got != "team notes" {
		t.Fatal(got)
	}
	syncTeam("force-push", true)
	branch := git(team, "branch", "--show-current")
	peer := t.TempDir()
	git(peer, "clone", "-b", branch, filepath.Join(root, "team.git"), ".")
	publish := func(name, content string) {
		write(peer, name, content)
		git(peer, "add", "-f", name)
		git(peer, "-c", "user.name=Peer", "-c", "user.email=peer@example.invalid", "commit", "-m", "peer change")
		git(peer, "push", "origin", branch)
	}
	publish("other.md", "peer notes")
	write(team, "README.md", "local notes")
	syncTeam("sync", true)
	if git(team, "show", "HEAD:other.md") != "peer notes" || git(team, "show", "HEAD:README.md") != "local notes" {
		t.Fatal("sync lost local or peer changes")
	}
	git(peer, "pull", "--ff-only", "origin", branch)
	write(team, "README.md", "concurrent notes")
	publish("README.md", "remote edit")
	syncTeam("pull", false)
	if git(team, "status", "--porcelain") != "" || git(team, "show", "HEAD:README.md") != "concurrent notes" {
		t.Fatal("failed merge left partial changes")
	}
	syncTeam("hard-reset-remote", true)
	if git(team, "show", "HEAD:README.md") != "remote edit" {
		t.Fatal("reset missed remote edit")
	}
	if err := gitrepo.SaveWorkspaceRemote(ctx, p, ks, team, "", "", nil); err != nil {
		t.Fatal(err)
	}
	if err := gitrepo.WorkspaceOperation(ctx, p, ks, team, "push", "", nil); err == nil {
		t.Fatal("disconnected workspace could push")
	}
}
