package tests

import (
	"bytes"
	"context"
	"github.com/rock-lab/fedlite/internal/gitauth"
	"github.com/rock-lab/fedlite/internal/gitrepo"
	"github.com/rock-lab/fedlite/tests/_fixtures"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/teamgit"
)

func TestLocalTeamHistoryAndCredentialIsolation(t *testing.T) {
	fixtures.PrivateGit(t)
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("requires git")
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	p := config.NewPaths(t.TempDir())
	ks := config.NewKeystore(p, false)
	if err := ks.Unlock("test-only"); err != nil {
		t.Fatal(err)
	}
	dir := p.TeamDir()
	if err := os.MkdirAll(p.AgentsDir(), 0700); err != nil {
		t.Fatal(err)
	}
	if teamgit.InitTeamGitRepo(dir, ks, nil) || !teamgit.InitTeamGitRepo(dir, ks, nil) {
		t.Fatal("incorrect new/existing repository state")
	}
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		raw, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %s %v", args, raw, err)
		}
		return strings.TrimSpace(string(raw))
	}
	write := func(file, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, file), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("README.md", "initial")
	write("agents/.hidden.json", "private")
	write("scratch.db", "private")
	write("untracked.json", "private")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	teamgit.AutoCommitState(ctx, p, ks, nil, dir, "first", nil)
	tracked := git("ls-files")
	if !strings.Contains(tracked, "README.md") || strings.Contains(tracked, ".hidden") || strings.Contains(tracked, "scratch.db") || strings.Contains(tracked, "untracked.json") {
		t.Fatalf("wrong team contents %s", tracked)
	}
	write("README.md", "second")
	teamgit.AutoCommitState(ctx, p, ks, nil, dir, "second", nil)
	if git("show", "HEAD:README.md") != "second" {
		t.Fatal("shutdown lost local changes")
	}
	if _, err := teamgit.Rollback(p, ks, nil, "1", nil); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "README.md")); err != nil || string(b) != "initial" {
		t.Fatalf("rollback %q %v", b, err)
	}
	for _, url := range []string{"https://example.test/one.git", "https://example.test/two.git"} {
		token := []byte("test-only-credential")
		if err := teamgit.SaveTeamGitRemote(p, ks, url, "operator", token, ""); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(token, make([]byte, len(token))) {
			t.Error("token buffer retained")
		}
		if remote, user := teamgit.TeamGitRemote(p, ks, ""); remote != url || user != "operator" || git("remote", "get-url", "origin") != url {
			t.Fatalf("remote %q user %q", remote, user)
		}
		for _, file := range []string{"team_settings.json", ".git/config"} {
			b, err := os.ReadFile(filepath.Join(dir, file))
			if err != nil || bytes.Contains(b, []byte("test-only-credential")) {
				t.Errorf("unsafe settings %s: %v", file, err)
			}
		}
	}
	if ok, _ := teamgit.SyncTeamRemoteContext(ctx, p, ks, nil, "push", "", nil); ok {
		t.Fatal("cancelled remote sync reported success")
	}
}

func TestPublicTeamRejectedBeforeSaveAndAfterVisibilityChange(t *testing.T) {
	base, root := fixtures.GitService(t)
	p := config.NewPaths(t.TempDir())
	ks := config.NewKeystore(p, false)
	if err := ks.Unlock("test"); err != nil {
		t.Fatal(err)
	}
	dir := p.TeamDir()
	teamgit.InitTeamGitRepo(dir, ks, nil)
	if err := teamgit.SaveTeamGitRemote(p, ks, base+"/team.git", "test", []byte("test-only"), dir); err != nil {
		t.Fatal(err)
	}
	old := http.DefaultTransport
	defer func() { http.DefaultTransport = old }()
	count := 0
	http.DefaultTransport = embeddingTransport(func(r *http.Request) (*http.Response, error) {
		count++
		if r.URL.User != nil || r.Header.Get("Authorization") != "" {
			t.Error("visibility probe included credentials")
		}
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/x-git-upload-pack-advertisement"}}, Body: http.NoBody}, nil
	})
	token := []byte("rejected")
	if err := teamgit.SaveTeamGitRemote(p, ks, base+"/public.git", "other", token, dir); err != gitauth.PublicTeam || !bytes.Equal(token, make([]byte, len(token))) {
		t.Fatal("accepted public team or retained PAT", err)
	}
	if url, user := teamgit.TeamGitRemote(p, ks, dir); url != base+"/team.git" || user != "test" {
		t.Fatal("changed previous settings")
	}
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("private team"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"sync", "push", "force-push", "pull", "hard-reset-remote"} {
		before := count
		if ok, detail := teamgit.SyncTeamRemote(p, ks, nil, action, dir, nil); ok || detail != gitauth.PublicTeam.Error() || count != before+1 {
			t.Errorf("%s: %v %s (%d probes)", action, ok, detail, count-before)
		}
	}
	if err := (gitrepo.Repository{Root: dir}).SaveRemote(t.Context(), ks, base+"/public.git", "test", nil, false); err != gitauth.PublicTeam {
		t.Fatal("IDE bypass", err)
	}
	if out, err := exec.Command("git", "-C", filepath.Join(root, "team.git"), "rev-parse", "--verify", "HEAD").Output(); err == nil || len(out) > 0 {
		t.Fatal("unexpected published data")
	}
	before := count
	if err := gitrepo.SetupWorkspaceRemote(t.Context(), p, ks, dir, base+"/workspace.git", "", nil); err != nil || count != before {
		t.Fatal("workspace checked", err)
	}
}

func TestTeamGitInitFailureAndRetry(t *testing.T) {
	base, _ := fixtures.GitService(t)
	p := config.NewPaths(t.TempDir())
	ks := config.NewKeystore(p, false)
	if err := ks.Unlock("fixture"); err != nil {
		t.Fatal(err)
	}
	dir := p.TeamDir()
	url := base + "/team.git"
	save := func() error { return teamgit.SaveTeamGitRemote(p, ks, url, "tester", []byte("fixture-only"), dir) }
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte("#!/bin/sh\necho 'fatal: fixture permission denied' >&2\nexit 128\n"), 0755); err != nil {
		t.Fatal(err)
	}
	path := os.Getenv("PATH")
	t.Setenv("PATH", bin)
	check := func(detail string) {
		t.Helper()
		if !strings.Contains(detail, "git init") || !strings.Contains(detail, "fixture permission denied") || strings.Contains(detail, url) || strings.Contains(detail, "fixture-only") {
			t.Fatalf("incorrect diagnostic %q", detail)
		}
	}
	if err := save(); err == nil {
		t.Fatal("claimed to save after failed init")
	} else {
		check(err.Error())
	}
	ts := p.LoadTeamSettingsAt(dir)
	if ts.RemoteURL != "" {
		t.Fatal("saved remote after failed init")
	}
	// Older releases could store the remote despite a failed git init.
	ts.RemoteURL = url
	if err := p.SaveTeamSettingsAt(dir, ts); err != nil {
		t.Fatal(err)
	}
	_, detail := teamgit.SyncTeamRemote(p, ks, nil, "sync", dir, nil)
	check(detail)
	t.Setenv("PATH", path)
	if err := save(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, ".git", "HEAD")); err != nil {
		t.Fatal(err)
	}
}
