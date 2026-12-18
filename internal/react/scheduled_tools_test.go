package react

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/session"
)

func TestScheduledToolNameAndFixedNumbers(t *testing.T) {
	prefix := scheduledSkillPrefix + strings.Repeat("a", 63)
	if a, b := scheduledToolModelName(prefix+"b"), scheduledToolModelName(prefix+"c"); a == b || len(a) > 64 || len(b) > 64 {
		t.Fatalf("long tool names collided or exceeded the provider limit: %s, %s", a, b)
	}
	args, err := decodeScheduledArguments(`{"account_id":9007199254740993}`)
	value, ok := args["account_id"].(json.Number)
	if err != nil || !ok || value.String() != "9007199254740993" {
		t.Fatalf("fixed arguments lost number precision: %v, %v", args, err)
	}
	for _, invalid := range []string{`{}` + `{}`, `null`, `[]`} {
		if _, err := decodeScheduledArguments(invalid); err == nil {
			t.Errorf("accepted invalid fixed arguments %s", invalid)
		}
	}
}

func TestScheduleRunsOnlyItsOwnGrantsRegardlessOfAgentPermissions(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	paths := config.NewPaths(dir)
	keys := config.NewKeystore(paths, false)
	if err := keys.Unlock("password"); err != nil {
		t.Fatal(err)
	}
	agents := session.NewAgentManager(paths, keys)
	agent := config.AgentConfig{Name: "Rita", DisableAllTools: true, EnabledTools: []string{"search_web"}}
	if err := agents.SaveAgent(agent); err != nil {
		t.Fatal(err)
	}
	job := config.Schedule{ID: "job", Agent: agent.Name, Prompt: "Read notes", Workspace: dir,
		Date: "2026-12-18", Time: "09:00", Repeat: "once", Active: true, Tools: []string{"read"}}
	if err := keys.SaveSchedule(paths.TeamDir(), "password", job); err != nil {
		t.Fatal(err)
	}
	stored, err := keys.Schedules(paths.TeamDir())
	if err != nil {
		t.Fatal(err)
	}
	r := (&Runner{paths: paths, keystore: keys, am: agents}).ForSchedule(stored[job.ID])
	reg, err := r.scheduledRegistry()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := reg.Tool("read"); !ok || !r.permitsScheduledTool(t.Context(), "read") {
		t.Fatal("the agent's foreground restrictions blocked an explicit job grant")
	}
	if _, ok := reg.Tool("search_web"); ok || r.permitsScheduledTool(t.Context(), "search_web") {
		t.Fatal("a foreground permission was inherited by the job")
	}
	job.Tools = []string{}
	if err := keys.SaveSchedule(paths.TeamDir(), "password", job); err != nil {
		t.Fatal(err)
	}
	if r.permitsScheduledTool(t.Context(), "read") {
		t.Fatal("a changed job kept its former tool permission")
	}
}

func TestScheduledPDFRendersAndPublishesOnlyWithGrant(t *testing.T) {
	folder, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	paths := &config.Paths{}
	paths.SetWorkspaceDir(folder)
	args := map[string]any{"markdown": "# A scheduled report\n\nEverything passed.", "output_path": "report.pdf"}
	if _, err := renderScheduledPDF(t.Context(), paths, args, func() bool { return true }); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(folder, "report.pdf"))
	if err != nil || !bytes.HasPrefix(got, []byte("%PDF-")) {
		t.Fatalf("scheduled renderer did not publish a PDF: %v", err)
	}
	args["output_path"] = "denied.pdf"
	if _, err := renderScheduledPDF(t.Context(), paths, args, func() bool { return false }); err == nil {
		t.Fatal("revoked grant still published a PDF")
	}
	if _, err := os.Stat(filepath.Join(folder, "denied.pdf")); !os.IsNotExist(err) {
		t.Fatalf("revoked grant changed the workspace: %v", err)
	}
}
