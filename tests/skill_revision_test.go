//go:build !windows

package tests

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rock-lab/fedlite/internal/activeskill"
	"github.com/rock-lab/fedlite/internal/config"
)

func TestSkillRevisionsInvalidateScheduledApproval(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("requires git")
	}
	t.Setenv("HOME", t.TempDir())
	p := config.NewPaths(t.TempDir())
	lib := activeskill.Library{Team: p.TeamDir(), Workspace: p.WorkspaceDir(), Agent: "Ada", Keys: config.NewKeystore(p, false)}
	if err := lib.Keys.Unlock("test-only"); err != nil {
		t.Fatal(err)
	}
	const name = "report_status"
	const script = "report.sh"
	if err := os.WriteFile(filepath.Join(lib.Workspace, script), []byte("#!/bin/sh\necho first\necho final\n"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if _, err := lib.Prepare(ctx, []string{script}, activeskill.Manifest{Name: name, EntryPoint: script, TestInput: map[string]any{}}); err != nil {
		t.Fatal(err)
	}
	if err := lib.Finalize(ctx, name, "Report status", "Usage", nil); err != nil {
		t.Fatal(err)
	}
	pin, err := lib.ScheduledFingerprint(ctx, name)
	if err != nil {
		t.Fatal(err)
	}
	revise := func(r activeskill.Revision) string {
		t.Helper()
		out, err := lib.Revise(ctx, name, r)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	if files := revise(activeskill.Revision{Action: "list"}); !strings.Contains(files, script) {
		t.Fatal(files)
	}
	for _, r := range []activeskill.Revision{{Action: "edit", File: script, StartLine: 10, EndLine: 11}, {Action: "read", File: "../manual.md"}} {
		if _, err := lib.Revise(ctx, name, r); err == nil {
			t.Fatalf("invalid revision accepted: %+v", r)
		}
	}
	if out := revise(activeskill.Revision{Action: "test"}); out != "first\nfinal" {
		t.Fatalf("failed edit changed script: %q", out)
	}
	revise(activeskill.Revision{Action: "edit", File: script, StartLine: 2, EndLine: 2, Content: "echo second", Description: "Updated report", Documentation: "Updated instructions"})
	if _, err := lib.Execute(ctx, name, nil); err == nil {
		t.Fatal("untested edit was runnable")
	}
	if text := revise(activeskill.Revision{Action: "read", File: "manual"}); !strings.Contains(text, "Updated instructions") {
		t.Fatal(text)
	}
	if out, err := lib.ExecuteScheduled(ctx, name, pin, nil, func() bool { return true }); err == nil {
		t.Fatalf("obsolete approval ran: %s", out)
	}
	if out := revise(activeskill.Revision{Action: "test"}); out != "second\nfinal" {
		t.Fatalf("range edit changed adjacent line: %q", out)
	}
	if err := lib.Manage(name, "rename", "latest_report"); err != nil {
		t.Fatal(err)
	}
	if _, ok := lib.Describe(name); ok {
		t.Error("old name still registered")
	}
	if text, ok := lib.Describe("latest_report"); !ok || !strings.Contains(text, "Updated report") {
		t.Fatalf("revision lost after rename: %s", text)
	}
	if err := lib.Manage("latest_report", "remove", ""); err != nil || len(lib.List()) != 0 {
		t.Fatalf("removal failed: %v", err)
	}
}
