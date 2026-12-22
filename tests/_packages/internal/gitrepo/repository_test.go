package gitrepo

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/rock-lab/fedlite/internal/config"
)

func fixtureGit(t *testing.T) Repository {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("Git unavailable")
	}
	dir := t.TempDir()
	if err := Init(t.Context(), dir); err != nil {
		t.Fatal(err)
	}
	repo, err := Open(t.Context(), dir, true)
	if err != nil || repo.Root == "" {
		t.Fatalf("Open: %v, %v", repo, err)
	}
	for _, args := range [][]string{{"config", "user.name", "IDE Git test"}, {"config", "user.email", "ide@example.test"}, {"config", "commit.gpgsign", "false"}} {
		if err := repo.Do(t.Context(), args...); err != nil {
			t.Fatal(err)
		}
	}
	return repo
}

func putGitFixture(t *testing.T, root, file, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(root, file), []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestRepositoryHistoryDiffAndIndex(t *testing.T) {
	repo := fixtureGit(t)
	ctx := t.Context()
	empty, err := repo.Snapshot(ctx, 0)
	if err != nil || empty.Head != "" || empty.Branch == "" {
		t.Fatalf("unborn repository: %+v, %v", empty, err)
	}
	putGitFixture(t, repo.Root, "alpha.txt", "alpha at root\n")
	putGitFixture(t, repo.Root, "beta.txt", "beta at root\n")
	files := []File{{Path: "alpha.txt"}, {Path: "beta.txt"}}
	if err := repo.Stage(ctx, files); err != nil {
		t.Fatal(err)
	}
	if err := repo.Unstage(ctx, empty.Head, files[1:]); err != nil {
		t.Fatal(err)
	}
	snap, err := repo.Snapshot(ctx, 0)
	if err != nil || !slices.Equal(snap.Files, []File{
		{Path: "alpha.txt", Status: 'A', Staged: true}, {Path: "beta.txt", Status: '?'},
	}) {
		t.Fatalf("unborn staging: %+v, %v", snap.Files, err)
	}
	diff, err := repo.Diff(ctx, "", false, &snap.Files[1])
	if err != nil || !strings.Contains(diff.Text, "+beta at root") {
		t.Fatalf("untracked preview: %s %v", diff.Text, err)
	}
	if err := repo.Stage(ctx, files[1:]); err != nil {
		t.Fatal(err)
	}
	if err := repo.Do(ctx, "commit", "-m", "Root commit"); err != nil {
		t.Fatal(err)
	}
	if err := repo.Do(ctx, "tag", "-a", "v1.0", "-m", "First version"); err != nil {
		t.Fatal(err)
	}
	putGitFixture(t, repo.Root, "alpha.txt", "alpha newer\n")
	if err := repo.Do(ctx, "mv", "beta.txt", "new name.txt"); err != nil {
		t.Fatal(err)
	}
	if err := repo.Stage(ctx, files[:1]); err != nil {
		t.Fatal(err)
	}
	if err := repo.Do(ctx, "commit", "-m", "Rename and edit"); err != nil {
		t.Fatal(err)
	}

	sub := filepath.Join(repo.Root, "sub")
	if err := os.Mkdir(sub, 0700); err != nil {
		t.Fatal(err)
	}
	opened, err := Open(ctx, sub, true)
	if err != nil || opened.Root != repo.Root || opened.CommonDir != repo.CommonDir {
		t.Fatalf("discover repository from selected folder: %+v, %v", opened, err)
	}
	snap, err = opened.Snapshot(ctx, 0)
	if err != nil || len(snap.Commits) != 2 || !strings.Contains(snap.Commits[1].Tags, "v1.0") ||
		snap.Commits[0].Subject != "Rename and edit" {
		t.Fatalf("tagged history: %+v, %v", snap.Commits, err)
	}
	affected, _, err := opened.CommitFiles(ctx, snap.Commits[0].ID)
	if err != nil || !slices.Equal(affected, []File{{Path: "alpha.txt", Status: 'M'}, {Path: "new name.txt", OldPath: "beta.txt", Status: 'R'}}) {
		t.Fatalf("affected files: %+v, %v", affected, err)
	}
	all, err := opened.Diff(ctx, snap.Commits[0].ID, false, nil)
	if err != nil || !strings.Contains(all.Text, "rename to new name.txt") || !strings.Contains(all.Text, "+alpha newer") {
		t.Fatalf("full commit diff: %s %v", all.Text, err)
	}
	one, err := opened.Diff(ctx, snap.Commits[0].ID, false, &affected[1])
	if err != nil || !strings.Contains(one.Text, "rename to new name.txt") || strings.Contains(one.Text, "alpha.txt") {
		t.Fatalf("file diff: %s %v", one.Text, err)
	}
	root, err := opened.Diff(ctx, snap.Commits[1].ID, false, nil)
	if err != nil || !strings.Contains(root.Text, "+alpha at root") || !strings.Contains(root.Text, "+beta at root") {
		t.Fatalf("root diff: %s %v", root.Text, err)
	}
}

func TestRepositoryRemoteKeepsTokenInKeystore(t *testing.T) {
	repo := fixtureGit(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	ks := config.NewKeystore(config.NewPaths(repo.Root), false)
	if err := ks.Unlock("Test passphrase"); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	const target = "https://example.test/org/one.git"
	const token = "unique-token-value"
	if err := repo.SaveRemote(ctx, ks, target, "pat-user", []byte(token), false); err != nil {
		t.Fatal(err)
	}
	settings, err := repo.RemoteSettings(ctx, ks)
	if err != nil || settings != (RemoteSettings{target, "pat-user", true}) {
		t.Fatalf("remote settings: %+v, %v", settings, err)
	}
	raw, err := os.ReadFile(filepath.Join(repo.CommonDir, "config"))
	if err != nil || strings.Contains(string(raw), token) || !strings.Contains(string(raw), target) {
		t.Fatalf("unexpected git config: %v", err)
	}
	if err := repo.SaveRemote(ctx, ks, target, "pat-user", nil, false); err != nil {
		t.Fatal(err)
	}
	auth, err := repo.readCredentials(ks)
	if err != nil || string(auth.PAT) != token {
		t.Fatal("blank PAT field did not preserve the saved token")
	}
	if err := repo.SaveRemote(ctx, ks, "https://example.test/org/two.git", "", nil, false); err != nil {
		t.Fatal(err)
	}
	settings, err = repo.RemoteSettings(ctx, ks)
	if err != nil || settings.HasPAT {
		t.Fatal("PAT was reused for a different repository URL")
	}
}

func TestOpenWithoutGit(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	_, err := Open(t.Context(), t.TempDir(), true)
	if err == nil || !strings.Contains(err.Error(), "Git is unavailable") {
		t.Fatalf("missing Git: %v", err)
	}
}
