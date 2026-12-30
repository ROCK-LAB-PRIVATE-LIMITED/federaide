package react

import (
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/mcp"
	"github.com/rock-lab/fedlite/internal/session"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRegressionToolWorkflows(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	work, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p := config.NewPaths(work)
	ks := config.NewKeystore(p, false)
	if err = ks.Unlock("password"); err != nil {
		t.Fatal(err)
	}
	am := session.NewAgentManager(p, ks)
	a := config.DefaultAgentConfig("Rita")
	a.LocalSkills = true
	skill := filepath.Join(home, ".agents", "skills", "example")
	if err := os.MkdirAll(skill, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skill, "SKILL.md"), []byte("local guide"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = am.SaveAgent(a); err != nil {
		t.Fatal(err)
	}
	sm := session.NewDetachedSession(p, nil, am, nil)
	mgr := mcp.NewManager(p, ks)
	ctx := t.Context()
	reg := BuildToolRegistry(p, ks, nil, nil, nil, a, ModeFullAuto, mgr, nil, sm, am, nil)
	invoke := func(name string, args map[string]any) string {
		t.Helper()
		entry, ok := reg.Tool(name)
		if !ok {
			t.Fatal("missing", name)
		}
		return entry.Execute(ctx, args)
	}
	for _, tc := range []struct {
		name string
		args map[string]any
		want string
	}{
		{"update_core_memory", map[string]any{"section": "USER", "subject": "work", "content": "new project"}, "saved"},
		{"update_inner_life", map[string]any{"target_type": "desire", "content": "play guitar", "urgency": .6}, "formed"},
		{"update_inner_life", map[string]any{"target_type": "sentiment", "content": "enjoys games", "category": "like"}, "Saved"},
		{"distill_journey", map[string]any{"skill_name": "build", "task_summary": "test", "successful_steps": "compile"}, "Success"},
		{"mark_quagmire", map[string]any{"trap_name": "offline", "what_failed": "download", "avoidance_strategy": "cache"}, "Success"},
		{"save_skill", map[string]any{"skill_name": "notes", "content": "use headings"}, "saved"},
		{"read_skill", map[string]any{"skill_name": "notes"}, "use headings"},
		{"list_skills", nil, "notes"},
		{"list_skills", nil, "local:example"},
		{"read_skill", map[string]any{"skill_name": "local:example"}, "local guide"},
	} {
		if out := invoke(tc.name, tc.args); !strings.Contains(out, tc.want) {
			t.Error(tc.name, out)
		}
	}
	job := config.Schedule{ID: "daily", Agent: "Rita", Prompt: "Prepare report", Workspace: work, Date: "2027-01-01", Time: "09:00", Repeat: "once", Active: true, Tools: []string{"read", "save_file", "edit_file", "renderpdf", "list_skills", "read_skill", "get_user_clarification"}}
	if err = ks.SaveSchedule(p.TeamDir(), "password", job); err != nil {
		t.Fatal(err)
	}
	jobs, err := ks.Schedules(p.TeamDir())
	if err != nil {
		t.Fatal(err)
	}
	r := (&Runner{paths: p, keystore: ks, am: am}).ForSchedule(jobs[job.ID])
	reg, err = r.scheduledRegistry()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := reg.Tool("save_skill"); ok {
		t.Fatal("inherited unapproved tool")
	}
	if got := invoke("read_skill", map[string]any{"skill_name": "local:example"}); got != "local guide" {
		t.Fatal(got)
	}
	if got := invoke("read_skill", map[string]any{"skill_name": "notes"}); !strings.Contains(got, "use headings") {
		t.Fatal(got)
	}
	if got := invoke("list_skills", nil); !strings.Contains(got, "notes") {
		t.Fatal(got)
	}
	for _, name := range []string{"../notes", "missing", "."} {
		if _, err = r.readScheduledSkill(a.Name, name); err == nil {
			t.Fatal("invalid skill", name)
		}
	}
	for _, scheduled := range []bool{true, false} {
		if !scheduled {
			reg = BuildToolRegistry(p, ks, nil, nil, nil, a, ModeFullAuto, mgr, nil, sm, am, nil)
		}
		stem := "daily"
		if !scheduled {
			stem = "manual"
		}
		file := stem + ".txt"
		saved := invoke("save_file", map[string]any{"filepath": file, "content": "one two two"})
		read := func() string { return invoke("read", map[string]any{"path": file}) }
		if got := read(); !strings.Contains(got, "one two two") {
			t.Fatal(saved, got)
		}
		edit := func(search string) string {
			return invoke("edit_file", map[string]any{"filepath": file, "search": search, "replace": "three"})
		}
		if scheduled {
			edit("two")
			if !strings.Contains(read(), "one two two") {
				t.Fatal("ambiguous edit applied")
			}
		}
		if out := edit("one"); !strings.Contains(read(), "three two two") {
			t.Fatal(out, read())
		}
		out := invoke("renderpdf", map[string]any{"markdown": "# Report", "output_path": stem + ".pdf"})
		data, err := os.ReadFile(filepath.Join(work, stem+".pdf"))
		if err != nil || !strings.HasPrefix(string(data), "%PDF-") {
			t.Fatal(err, out)
		}
	}
	reg, err = r.scheduledRegistry()
	if err != nil {
		t.Fatal(err)
	}
	if err = ks.DeleteSchedule(p.TeamDir(), "password", job.ID); err != nil {
		t.Fatal(err)
	}
	out := invoke("save_file", map[string]any{"filepath": "daily.txt", "content": "replaced"})
	if b, err := os.ReadFile(filepath.Join(work, "daily.txt")); err != nil || string(b) != "three two two" || !strings.Contains(out, "changed") {
		t.Fatal("revoked grant", out, err)
	}
}
