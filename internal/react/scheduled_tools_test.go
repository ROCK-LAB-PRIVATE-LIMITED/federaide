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

func TestScheduledSubagentBorrowsScopedAndFixedGrants(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	workspace, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	paths := config.NewPaths(workspace)
	keys := config.NewKeystore(paths, false)
	if err := keys.Unlock("password"); err != nil {
		t.Fatal(err)
	}
	agents := session.NewAgentManager(paths, keys)
	agent := config.AgentConfig{Name: "Rita", EnabledTools: []string{"run_terminal_command", "search_web"}}
	if err := agents.SaveAgent(agent); err != nil {
		t.Fatal(err)
	}
	notes := filepath.Join(workspace, "notes.txt")
	if err := os.WriteFile(notes, []byte("assignment notes"), 0o600); err != nil {
		t.Fatal(err)
	}
	grant, err := ScheduledGrant(t.Context(), paths, nil, agent.Name, "fetch_url", `{"url":"https://example.org"}`)
	if err != nil {
		t.Fatal(err)
	}
	job := config.Schedule{ID: "workers", Agent: agent.Name, Prompt: "Read notes", Workspace: workspace,
		Date: "2026-12-18", Time: "09:00", Repeat: "once", Active: true,
		Tools: []string{subagentToolName, "read", "fetch_url", "list_skills"}, ExternalTools: map[string]config.ScheduleToolGrant{"fetch_url": grant}}
	if err := keys.SaveSchedule(paths.TeamDir(), "password", job); err != nil {
		t.Fatal(err)
	}
	reg, err := (&Runner{paths: paths, keystore: keys, am: agents}).ForSchedule(job).scheduledRegistry()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := reg.Tool(subagentToolName); !ok {
		t.Fatal("the scheduled job could not dispatch a worker")
	}
	worker := reg.subagentTools()
	for _, name := range []string{subagentToolName, "run_terminal_command", "search_web"} {
		if _, ok := worker.Tool(name); ok {
			t.Fatalf("worker received an unapproved or recursive tool: %s", name)
		}
	}
	if _, ok := worker.Tool("list_skills"); !ok {
		t.Fatal("worker did not receive a tool explicitly granted to its job")
	}
	read, ok := worker.Tool("read")
	if !ok || read.Execute(t.Context(), map[string]any{"path": "notes.txt"}) != "assignment notes" ||
		read.Execute(t.Context(), map[string]any{"path": notes}) == "assignment notes" {
		t.Fatal("worker file reads did not use the job's relative path restriction")
	}
	if fetch, ok := worker.Tool("fetch_url"); !ok || !strings.Contains(fetch.Execute(t.Context(), map[string]any{"url": "https://example.com"}), "approved arguments") {
		t.Fatal("worker could replace a fixed URL grant")
	}
	job.Tools = []string{subagentToolName}
	job.ExternalTools = nil
	if err := keys.SaveSchedule(paths.TeamDir(), "password", job); err != nil {
		t.Fatal(err)
	}
	if got := read.Execute(t.Context(), map[string]any{"path": "notes.txt"}); !strings.Contains(got, "permissions changed") {
		t.Fatalf("worker retained a revoked read grant: %s", got)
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
