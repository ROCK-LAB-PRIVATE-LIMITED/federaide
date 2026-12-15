package teamgit

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rock-lab/fedlite/internal/config"
)

func TestTeamCheckpointAndRollbackIncludeWorkspace(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	paths := config.NewPaths("")
	team := paths.TeamDir()
	workspace := paths.WorkspaceDir()
	if workspace != config.TeamWorkspaceDir(team) {
		t.Fatalf("wrong workspace: %s", workspace)
	}
	git := teamTestGit(t, team)
	saveTeamTestFile(t, team, "README.md", "first state")
	saveTeamTestFile(t, team, "workspace/docs/guide.md", "first guide")
	saveTeamTestFile(t, team, "workspace/main.go", "package sample")
	saveTeamTestFile(t, team, "workspace/guide.pdf", "local export")
	saveTeamTestFile(t, team, "workspace/.env", "local env")
	saveTeamTestFile(t, team, "workspace/node_modules/dependency.js", "dependency")
	saveTeamTestFile(t, team, "workspace/build/generated.go", "generated")
	if err := os.Symlink("guide.pdf", filepath.Join(workspace, "link.md")); err != nil {
		t.Fatal(err)
	}
	InitTeamGitRepo(team, nil, nil)
	initial := git("ls-tree", "-r", "--name-only", "HEAD")
	if want := ".gitignore\nREADME.md\nworkspace/docs/guide.md\nworkspace/main.go"; initial != want {
		t.Fatalf("baseline tracks %q, want %q", initial, want)
	}
	if err := os.Remove(filepath.Join(workspace, "main.go")); err != nil {
		t.Fatal(err)
	}
	saveTeamTestFile(t, team, "README.md", "second state")
	saveTeamTestFile(t, team, "workspace/docs/guide.md", "second guide")
	saveTeamTestFile(t, team, "workspace/helper.py", "pass")
	AutoCommitState(context.Background(), paths, nil, nil, team, "Updated team and workspace", func(alert string) { t.Error(alert) })
	if git("rev-list", "--count", "HEAD") != "2" || git("show", "HEAD:workspace/docs/guide.md") != "second guide" {
		t.Fatal("expected one combined checkpoint")
	}
	if _, err := Rollback(paths, nil, nil, "1", nil); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{
		"README.md": "first state", "workspace/docs/guide.md": "first guide",
		"workspace/guide.pdf": "local export", "workspace/main.go": "package sample",
	} {
		data, err := os.ReadFile(filepath.Join(team, name))
		if err != nil || string(data) != want {
			t.Fatalf("%s after rollback: %q, %v", name, data, err)
		}
	}
	if _, err := os.Stat(filepath.Join(workspace, "helper.py")); !os.IsNotExist(err) {
		t.Fatalf("added source file survived rollback: %v", err)
	}
}

func TestTeamCheckpointFiltersExistingRepository(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	team := t.TempDir()
	git := teamTestGit(t, team)
	git("init")
	saveTeamTestFile(t, team, ".gitignore", "# keep my settings\n*.db\n")
	saveTeamTestFile(t, team, "workspace/saved.pdf", "previously tracked")
	git("add", ".")
	git("-c", "user.name=Tester", "-c", "user.email=test@local", "commit", "-m", "Old commit")
	saveTeamTestFile(t, team, "workspace/saved.pdf", "local change")
	saveTeamTestFile(t, team, "workspace/notes.md", "tracked notes")
	if committed, err := checkpoint(team, nil, nil, "Tester", "Add notes"); err != nil || !committed {
		t.Fatalf("checkpoint: %t %v", committed, err)
	}
	if git("show", "HEAD:workspace/saved.pdf") != "previously tracked" {
		t.Fatal("checkpoint recorded an excluded file")
	}
	if rules := git("show", "HEAD:.gitignore"); !strings.HasPrefix(rules, "# keep my settings\n*.db\n") {
		t.Fatal("custom ignore rules were replaced")
	}
	git("add", "-f", "workspace/saved.pdf")
	if committed, err := checkpoint(team, nil, nil, "Tester", "Invalid checkpoint"); err == nil || committed {
		t.Fatalf("excluded index entry was accepted: %t %v", committed, err)
	}
}

func TestTeamCheckpointRedactsRegisteredSecretsWithoutChangingWorktree(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	paths := config.NewPaths("")
	team := paths.TeamDir()
	git := teamTestGit(t, team)
	ks := config.NewKeystore(paths, false)
	if err := ks.Unlock("fixture passphrase"); err != nil {
		t.Fatal(err)
	}
	secret := "fixture-private-value"
	if err := ks.UpdateManagedSecret(team, "PRIVATE_VALUE", []byte(secret)); err != nil {
		t.Fatal(err)
	}
	InitTeamGitRepo(team, ks, nil)
	local := strings.Repeat("x", 32765) + secret
	saveTeamTestFile(t, team, "workspace/secret.md", local)
	saveTeamTestFile(t, team, "sessions/Rita/chat.json", `{"content":"`+secret+`"}`)
	if committed, err := checkpoint(team, ks, nil, "Tester", "Protect "+secret); err != nil || !committed {
		t.Fatalf("checkpoint failed: %t %v", committed, err)
	}
	for _, path := range []string{"workspace/secret.md", "sessions/Rita/chat.json"} {
		if blob := git("show", "HEAD:"+path); strings.Contains(blob, secret) || !strings.Contains(blob, "%private_value%") {
			t.Fatalf("blob %s was not redacted", path)
		}
	}
	if subject := git("show", "-s", "--format=%s", "HEAD"); subject != "Protect %private_value%" {
		t.Fatalf("wrong sanitized subject: %q", subject)
	}
	if data, err := os.ReadFile(filepath.Join(team, "workspace/secret.md")); err != nil || string(data) != local {
		t.Fatalf("source modified: %v", err)
	}
	if committed, err := checkpoint(team, ks, nil, "Tester", "Second turn"); err != nil || committed {
		t.Fatalf("unchanged sanitized state produced a checkpoint: %t %v", committed, err)
	}
	if err := CheckPushHistory(context.Background(), team, git("rev-parse", "HEAD"), ks); err != nil {
		t.Fatalf("clean history was blocked: %v", err)
	}
	// A manual commit made outside Fedlite could already contain the value.
	git("add", "workspace/secret.md")
	git("commit", "-m", "Manual commit")
	if err := CheckPushHistory(context.Background(), team, git("rev-parse", "HEAD"), ks); err == nil || strings.Contains(err.Error(), secret) {
		t.Fatalf("expected safe history error, got %v", err)
	}
}

func TestTeamWorkspaceFollowsTeamSwitch(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	paths := config.NewPaths("")
	team := paths.TeamDir()
	other := t.TempDir()
	paths.SetTeamDir(other)
	if paths.WorkspaceDir() != config.TeamWorkspaceDir(other) {
		t.Fatal("switch did not select the new team's workspace")
	}
	if prefix, ok := paths.TeamRepository(other); !ok || prefix != "workspace" {
		t.Fatalf("wrong IDE repository boundary: %q %t", prefix, ok)
	}
	paths.SetTeamDir(team)
	if paths.WorkspaceDir() != config.TeamWorkspaceDir(team) {
		t.Fatal("switch did not restore the original team's workspace")
	}
	explicit := t.TempDir()
	paths = config.NewPaths(explicit)
	paths.SetTeamDir(other)
	if paths.WorkspaceDir() != explicit {
		t.Fatal("an explicit workspace path was replaced")
	}
}

func teamTestGit(t *testing.T, team string) func(...string) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("Git unavailable")
	}
	return func(args ...string) string {
		t.Helper()
		out, err := checkpointGit(context.Background(), team, args...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %s: %v", args, out, err)
		}
		return strings.TrimSpace(string(out))
	}
}

func saveTeamTestFile(t *testing.T, team, name, content string) {
	t.Helper()
	file := filepath.Join(team, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
