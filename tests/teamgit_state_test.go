package tests

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/teamgit"
)

func TestLocalTeamHistoryAndCredentialIsolation(t *testing.T) {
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
