//go:build !windows

package activeskill

import (
	"context"
	"github.com/rock-lab/fedlite/internal/config"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestRegressionSkillStaging(t *testing.T) {
	if _, e := exec.LookPath("git"); e != nil {
		t.Skip("git required")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	l := Library{Team: filepath.Join(home, "team"), Workspace: t.TempDir(), Agent: "Rita", Keys: config.NewKeystore(nil, false)}
	if e := l.Keys.Unlock("password"); e != nil {
		t.Fatal(e)
	}
	const sensitive = "sensitive_fixture"
	if e := l.Keys.UpdateManagedSecret(l.Team, "key", []byte(sensitive)); e != nil {
		t.Fatal(e)
	}
	put := func(path, data string) {
		t.Helper()
		path = filepath.Join(l.Workspace, path)
		if e := os.MkdirAll(filepath.Dir(path), 0700); e != nil {
			t.Fatal(e)
		}
		if e := os.WriteFile(path, []byte(data), 0600); e != nil {
			t.Fatal(e)
		}
	}
	put("src/.git/internal", "ignore")
	put("src/__pycache__/tmp", "ignore")
	put("src/report.sh", "echo failure; exit 1")
	put("src/nested/notes", "notes")
	m := Manifest{Name: "example", EntryPoint: "src/report.sh"}
	ctx := t.Context()
	prepare := func(src string, m Manifest) error { _, e := l.Prepare(ctx, []string{src}, m); return e }
	if prepare("src", m) == nil || l.Finalize(ctx, m.Name, "Example", "Manual", nil) == nil {
		t.Fatal("failed skill published")
	}
	put("src/report.sh", "cat src/nested/notes")
	if e := prepare("src", m); e != nil {
		t.Fatal(e)
	}
	for _, order := range [][]string{{"invalid key"}, {sensitive}} {
		if l.Finalize(ctx, m.Name, "Example", "Manual", order) == nil {
			t.Fatal("invalid argument definition")
		}
	}
	if e := l.Finalize(ctx, m.Name, "Example", "Manual", []string{"item"}); e != nil {
		t.Fatal(e)
	}
	if out, e := l.Execute(ctx, m.Name, nil); e != nil || strings.TrimSpace(out) != "notes" {
		t.Fatal(out, e)
	}
	if list, e := l.Revise(ctx, m.Name, Revision{Action: "list"}); e != nil || strings.Contains(list, "internal") || strings.Contains(list, "__pycache__") || !strings.Contains(list, "notes") {
		t.Fatal(list, e)
	}
	if e := l.Manage(m.Name, "rename", sensitive); e == nil {
		t.Fatal("secret in name")
	}
	for _, bad := range []Manifest{{Name: sensitive, EntryPoint: m.EntryPoint}, {Name: m.Name, EntryPoint: "../bad"}, {Name: m.Name, EntryPoint: "absent.sh"}, {Name: m.Name, EntryPoint: m.EntryPoint, Before: []string{"exit 2"}}, {Name: m.Name, EntryPoint: m.EntryPoint, LocalDeps: []string{"../outside"}}} {
		if prepare("src", bad) == nil {
			t.Fatal("bad draft accepted", bad.Name)
		}
	}
	if prepare("../src", m) == nil || prepare("missing", m) == nil {
		t.Fatal("missing source accepted")
	}
	put("bad/data", sensitive+"\xff")
	if prepare("bad", m) == nil {
		t.Fatal("binary with secret staged")
	}
	root, e := os.OpenRoot(l.Workspace)
	if e != nil {
		t.Fatal(e)
	}
	defer root.Close()
	filter, e := l.Keys.ManagedSecretFilter(l.Team)
	if e != nil {
		t.Fatal(e)
	}
	path, e := l.dir(false, m.Name)
	if e != nil {
		t.Fatal(e)
	}
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = path
		cmd.Env = cleanEnvironment()
		b, e := cmd.CombinedOutput()
		if e != nil {
			t.Fatal(e, string(b))
		}
		return strings.TrimSpace(string(b))
	}
	if e = os.WriteFile(filepath.Join(path, "other.txt"), []byte("private draft"), 0600); e != nil {
		t.Fatal(e)
	}
	git("add", "other.txt")
	manual := filepath.Join(path, "manual.md")
	if e = os.WriteFile(manual, []byte("new manual "+sensitive), 0600); e != nil {
		t.Fatal(e)
	}
	if e = commit(ctx, path, filter, "update "+sensitive); e != nil {
		t.Fatal(e)
	}
	if got := git("show", "HEAD:manual.md"); !strings.Contains(got, "new manual") || strings.Contains(got, sensitive) {
		t.Fatal("redacted commit incorrect")
	}
	if git("diff", "--cached", "--name-only") != "other.txt" || strings.Contains(git("log", "-1", "--format=%s"), sensitive) {
		t.Fatal("unrelated staged changes or unredacted message")
	}
	if b, e := os.ReadFile(manual); e != nil || !strings.Contains(string(b), sensitive) {
		t.Fatal("live file changed")
	}
	head := git("rev-parse", "HEAD")
	if e = commit(ctx, path, filter, "unchanged"); e != nil || git("rev-parse", "HEAD") != head {
		t.Fatal("empty commit", e)
	}
	budget := int64(1)
	if e := l.copyTree(ctx, root, "src", t.TempDir(), filter, &budget); e == nil {
		t.Fatal("copy exceeded budget")
	}
	child, cancel := context.WithCancel(ctx)
	cancel()
	if e := l.copyTree(child, root, "src", t.TempDir(), filter, &budget); e != context.Canceled {
		t.Fatal(e)
	}
	if out, e := l.Execute(ctx, m.Name, nil); e != nil || strings.TrimSpace(out) != "notes" {
		t.Fatal("failed draft replaced live skill", out, e)
	}
}
