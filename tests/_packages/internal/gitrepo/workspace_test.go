package gitrepo

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rock-lab/fedlite/internal/config"
)

func TestTeamWorkspaceGitIsOptInAndSeparate(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("FEDLITE_WORKSPACES_DIR", "")
	paths := config.NewPaths("")
	team, workspace := paths.TeamDir(), paths.WorkspaceDir()
	if filepath.Base(workspace) != "FederaideDefaultWorkspace" || within(team, workspace) {
		t.Fatalf("workspace inside team or named incorrectly: %s", workspace)
	}
	if err := Init(t.Context(), team); err != nil {
		t.Fatal(err)
	}
	putGitFixture(t, team, "team_settings.json", `{"remote_url":"https://example.test/team.git"}`)
	if repo, err := Open(t.Context(), workspace, true); err != nil || repo.Root != "" {
		t.Fatalf("fresh workspace inherited a repository: %v %v", repo, err)
	}
	keys := config.NewKeystore(paths, false)
	if err := keys.Unlock("workspace fixture"); err != nil {
		t.Fatal(err)
	}
	if err := WorkspaceOperation(t.Context(), paths, keys, team, "checkpoint", "Idle", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(workspace, ".git")); !os.IsNotExist(err) {
		t.Fatalf("checkpoint initialized an unconfigured repo: %v", err)
	}
	for _, remote := range []string{"https://example.test/team", "https://example.test/project"} {
		if err := SaveWorkspaceRemote(t.Context(), paths, keys, team, remote, "", nil); err == nil {
			t.Fatal("Git allowed an uncredentialed or shared remote")
		}
	}
	if err := SaveWorkspaceRemote(t.Context(), paths, keys, team, "https://example.test/project.git", "workspace-user", []byte("workspace-pat")); err != nil {
		t.Fatal(err)
	}
	repo, err := workspaceRepo(t.Context(), team)
	if err != nil {
		t.Fatal(err)
	}
	secret := "workspace-fixture-secret"
	if err := keys.UpdateManagedSecret(team, "password", []byte(secret)); err != nil {
		t.Fatal(err)
	}
	putGitFixture(t, workspace, "doc.md", "notes "+secret)
	putGitFixture(t, workspace, "notes.txt", "local notes")
	putGitFixture(t, workspace, "report.pdf", "local export")
	if err := WorkspaceOperation(t.Context(), paths, keys, team, "checkpoint", "First turn", nil); err != nil {
		t.Fatal(err)
	}
	if names, err := repo.read(t.Context(), "ls-tree", "--name-only", "HEAD"); err != nil || strings.TrimSpace(names) != "doc.md" {
		t.Fatalf("unexpected tracked files: %q %v", names, err)
	}
	if got, err := repo.read(t.Context(), "show", "HEAD:doc.md"); err != nil || strings.TrimSpace(got) != "notes %password%" {
		t.Fatalf("snapshot was not redacted: %q %v", got, err)
	}
	if raw, err := os.ReadFile(filepath.Join(workspace, "doc.md")); err != nil || string(raw) != "notes "+secret {
		t.Fatalf("working file changed: %v", err)
	}
	if err := SetWorkspaceAllowlist(paths, team, []string{".md", ".txt"}); err != nil {
		t.Fatal(err)
	}
	if err := WorkspaceOperation(t.Context(), paths, keys, team, "checkpoint", "Second turn", nil); err != nil {
		t.Fatal(err)
	}
	if names, err := repo.read(t.Context(), "ls-tree", "--name-only", "HEAD"); err != nil || strings.TrimSpace(names) != "doc.md\nnotes.txt" {
		t.Fatalf("custom whitelist was ignored: %q %v", names, err)
	}
	if err := CheckPush(t.Context(), repo.Root, "HEAD", keys); err != nil {
		t.Fatal(err)
	}
	// A commit made by terminal Git bypasses app redaction, so the push
	// guard must still detect that commit even if the latest tree is clean.
	if err := repo.Do(t.Context(), "add", "doc.md"); err != nil {
		t.Fatal(err)
	}
	if err := repo.Do(t.Context(), "-c", "user.name=Fixture", "-c", "user.email=fixture@local", "commit", "-m", "Terminal commit"); err != nil {
		t.Fatal(err)
	}
	if err := WorkspaceOperation(t.Context(), paths, keys, team, "checkpoint", "Redact next revision", nil); err != nil {
		t.Fatal(err)
	}
	if err := CheckPush(t.Context(), repo.Root, "HEAD", keys); err == nil {
		t.Fatal("push guard missed the secret in old history")
	}
	teamRepo, err := Open(t.Context(), team, true)
	if err != nil {
		t.Fatal(err)
	}
	status, err := teamRepo.read(t.Context(), "status", "--porcelain")
	if err != nil || strings.Contains(status, "doc.md") || strings.Contains(status, "notes.txt") {
		t.Fatalf("workspace files appeared in team Git: %s %v", status, err)
	}
	bravo := filepath.Join(config.SysDir(), "teams", "bravo")
	paths.SetTeamDir(bravo)
	if filepath.Base(paths.WorkspaceDir()) != "FederaideBravoWorkspace" {
		t.Fatalf("team switch kept the old workspace: %s", paths.WorkspaceDir())
	}
	if _, err := os.Stat(filepath.Join(paths.WorkspaceDir(), ".git")); !os.IsNotExist(err) {
		t.Fatalf("another team inherited Git: %v", err)
	}
}

func TestTeamCheckpointOmitsLegacyToolPermissions(t *testing.T) {
	repo := fixtureGit(t)
	if err := os.Mkdir(filepath.Join(repo.Root, "agents"), 0o700); err != nil {
		t.Fatal(err)
	}
	const legacy = `{"name":"Rita","enabled_tools":["read"],"disable_all_tools":false}`
	putGitFixture(t, repo.Root, "agents/Rita.json", legacy)
	if err := repo.Do(t.Context(), "add", "agents/Rita.json"); err != nil {
		t.Fatal(err)
	}
	if err := CommitTeamState(t.Context(), repo.Root, nil, "Fixture", "Snapshot"); err != nil {
		t.Fatal(err)
	}
	blob, err := repo.read(t.Context(), "show", "HEAD:agents/Rita.json")
	if err != nil || strings.Contains(blob, "enabled_tools") || strings.Contains(blob, "disable_all_tools") || !strings.Contains(blob, "Rita") {
		t.Fatalf("checkpoint did not remove the tool policy: %s %v", blob, err)
	}
	raw, err := os.ReadFile(filepath.Join(repo.Root, "agents", "Rita.json"))
	if err != nil || string(raw) != legacy {
		t.Fatalf("checkpoint changed the live file before import: %v", err)
	}
}

func TestManagedRemoteRequiresExactRepositoryRoot(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("FEDLITE_WORKSPACES_DIR", "")
	team := config.DefaultTeamDir()
	work := config.WorkspaceForTeam(team)
	for _, dir := range []string{team, work, config.RelayDirForTeam(team), filepath.Join(work, "other"), t.TempDir()} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		repo := Repository{Root: dir}
		if repo.ManagedRemote() != (dir == team || dir == work || dir == config.RelayDirForTeam(team)) || repo.isTeamRoot() != (dir == team) {
			t.Fatalf("wrong repository classification for %s", dir)
		}
	}
}
