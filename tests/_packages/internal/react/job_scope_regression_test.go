package react

import (
	"context"
	"encoding/json"
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/contractor"
	"github.com/rock-lab/fedlite/internal/session"
	"github.com/rock-lab/fedlite/internal/tools"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func regJobPaths(t *testing.T) (*config.Paths, *config.Keystore) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	root, e := filepath.EvalSymlinks(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	p := config.NewPaths(root)
	p.SetWorkspaceDir(root)
	ks := config.NewKeystore(p, false)
	if e = ks.Unlock("password"); e != nil {
		t.Fatal(e)
	}
	return p, ks
}
func TestRegressionContractorOwnership(t *testing.T) {
	p, ks := regJobPaths(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	profile := contractor.Profile{Name: "sample", Executable: exe, Arguments: []string{"-test.run=^TestScheduledContractorChild$", "--", "{prompt}"}, Format: "text"}
	owner := tools.TerminalOwner{Team: p.TeamDir(), Agent: "Rita", Conversation: "current"}
	permit := true
	id := ""
	call := func(action string) string {
		return runContractor(t.Context(), profile, owner, p.WorkspaceDir(), ks, nil, map[string]any{"action": action, "prompt": "line one\nline two", "job_id": id}, func(context.Context) bool { return permit }, nil, func() bool { return false })
	}
	if s := call("background"); !strings.Contains(s, "unavailable") {
		t.Fatal(s)
	}
	if s := call("threads"); s != "[]" {
		t.Fatal(s)
	}
	var snap contractor.Snapshot
	raw := call("start")
	if json.Unmarshal([]byte(raw), &snap) != nil || snap.State != "completed" || !strings.Contains(snap.Output, "line two") {
		t.Fatal(raw)
	}
	id = snap.ID
	for _, a := range []string{"status", "output"} {
		if s := call(a); !strings.Contains(s, "line one") {
			t.Fatal(a, s)
		}
	}
	if s := call("approve"); !strings.Contains(s, "requires") {
		t.Fatal(s)
	}
	owner.Conversation = "other"
	if s := call("status"); strings.Contains(s, "line one") || !strings.Contains(s, "No contractor job") {
		t.Fatal(s)
	}
	owner.Conversation = "current"
	permit = false
	if s := call("output"); !strings.Contains(s, "permission changed") {
		t.Fatal(s)
	}
}
func TestRegressionScheduledEdits(t *testing.T) {
	p, ks := regJobPaths(t)
	am := session.NewAgentManager(p, ks)
	if e := am.SaveAgent(config.DefaultAgentConfig("Rita")); e != nil {
		t.Fatal(e)
	}
	job := config.Schedule{ID: "notes", Agent: "Rita", Prompt: "update", Workspace: p.WorkspaceDir(), Date: "2027-01-01", Time: "09:00", Repeat: "once", Active: true, Tools: []string{"save_file", "edit_file", "read", "get_user_clarification", "list_skills", "read_skill"}}
	save := func() {
		if e := ks.SaveSchedule(p.TeamDir(), "password", job); e != nil {
			t.Fatal(e)
		}
	}
	save()
	jobs, e := ks.Schedules(p.TeamDir())
	if e != nil {
		t.Fatal(e)
	}
	r := (&Runner{paths: p, keystore: ks, am: am}).ForSchedule(jobs[job.ID])
	reg, e := r.scheduledRegistry()
	if e != nil {
		t.Fatal(e)
	}
	call := func(name string, m map[string]any) string {
		entry, ok := reg.Tool(name)
		if !ok {
			t.Fatal(name)
		}
		return entry.Execute(t.Context(), m)
	}
	read := func() string { return call("read", map[string]any{"path": "notes.txt"}) }
	write := func(v any) string { return call("save_file", map[string]any{"filepath": "notes.txt", "content": v}) }
	edit := func(s string) string {
		return call("edit_file", map[string]any{"filepath": "notes.txt", "search": s, "replace": "done"})
	}
	if s := write("a a task"); read() != "a a task" {
		t.Fatal(s, read())
	}
	for _, s := range []string{"", "a", "missing"} {
		if out := edit(s); !strings.Contains(out, "exactly one") || read() != "a a task" {
			t.Fatal(out)
		}
	}
	if s := edit("task"); read() != "a a done" {
		t.Fatal(s, read())
	}
	if s := write(42); read() != "a a done" {
		t.Fatal(s)
	}
	if s := call("get_user_clarification", map[string]any{"question": "hi"}); !strings.Contains(s, "failed") {
		t.Fatal(s)
	}
	job.Tools = []string{"read"}
	save()
	if s := write("late"); !strings.Contains(s, "changed") {
		t.Fatal(s)
	}
	if b, e := os.ReadFile(filepath.Join(p.WorkspaceDir(), "notes.txt")); e != nil || string(b) != "a a done" {
		t.Fatal(e, string(b))
	}
}
