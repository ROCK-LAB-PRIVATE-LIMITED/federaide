package react

import (
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/mcp"
	"github.com/rock-lab/fedlite/internal/session"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestRegressionSkillTools(t *testing.T) {
	for _, cmd := range []string{"git", "sh"} {
		if _, err := exec.LookPath(cmd); err != nil {
			t.Skip(cmd)
		}
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	dir := t.TempDir()
	p := config.NewPaths(dir)
	ks := config.NewKeystore(p, false)
	if err := ks.Unlock("password"); err != nil {
		t.Fatal(err)
	}
	if err := ks.UpdateManagedSecret(p.TeamDir(), "sample", []byte("private-example")); err != nil {
		t.Fatal(err)
	}
	am := session.NewAgentManager(p, ks)
	a := config.DefaultAgentConfig("Rita")
	sm := session.NewDetachedSession(p, nil, am, nil)
	mgr := mcp.NewManager(p, ks)
	registry := func(mode OperatingMode) *ToolRegistry {
		return BuildToolRegistry(p, ks, nil, nil, nil, a, mode, mgr, nil, sm, am, nil)
	}
	reg := registry(ModeFullAuto)
	call := func(name string, args map[string]any) string {
		t.Helper()
		entry, ok := reg.Tool(name)
		if !ok {
			t.Fatal("missing", name)
		}
		out := entry.Execute(t.Context(), args)
		if strings.Contains(out, "private-example") {
			t.Fatal("secret exposed")
		}
		return out
	}
	write := func(text string) {
		if err := os.WriteFile(filepath.Join(dir, "report.sh"), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("#!/bin/sh\nprintf '%s\\n' \"$@\"\n")
	name := "build_report"
	args := map[string]any{"tool_name": name, "entry_point": "report.sh", "source_paths": []any{"report.sh"}, "test_input": map[string]any{"label": "ready"}, "arg_order": []any{"label"}}
	if out := call(prepareActiveSkillTool, args); !strings.Contains(out, "ready") {
		t.Fatal(out)
	}
	if _, ok := registry(ModeFullAuto).Tool(name); ok {
		t.Fatal("staged skill visible")
	}
	args["tool_description"] = "Report flags"
	args["usage_guide"] = "Supply label"
	out := call(finalizeActiveSkillTool, args)
	reg = registry(ModeFullAuto)
	if tool, ok := reg.Tool(name); !ok || tool.Def.Function.Description != "Report flags" {
		t.Fatal("finalize", out)
	}
	if got := call(name, map[string]any{"label": "two words", "verbose": true, "skip": false, "array": []any{"a", 2.0}, "complex": []any{map[string]any{"nested": "ok"}}, "count": 3.0}); got != "two words\n--array\na\n2\n--complex\n[{\"nested\":\"ok\"}]\n--count\n3\n--verbose" {
		t.Fatal(got)
	}
	if got := call(name, map[string]any{"label": "%sample%"}); !strings.Contains(got, "%sample%") {
		t.Fatal(got)
	}
	reg = registry(ModeSafe)
	if _, ok := reg.Tool(name); ok {
		t.Fatal("safe mode exposed executable")
	}
	fix := map[string]any{"tool_name": name, "file_path": "report.sh", "action": "read"}
	if out := call(fixActiveSkillTool, fix); !strings.Contains(out, "printf") {
		t.Fatal(out)
	}
	write("#!/bin/sh\necho updated\n")
	fix["action"] = "replace"
	fix["source_path"] = "report.sh"
	if out := call(fixActiveSkillTool, fix); !strings.Contains(out, "SEMI") {
		t.Fatal("safe mode allowed mutation", out)
	}
	reg = registry(ModeFullAuto)
	call(fixActiveSkillTool, fix)
	if out := call(name, nil); out == "updated" {
		t.Fatal("untested replacement ran")
	}
	fix["action"] = "test"
	delete(fix, "source_path")
	if out := call(fixActiveSkillTool, fix); out != "updated" {
		t.Fatal(out)
	}
	if out := call(name, nil); out != "updated" {
		t.Fatal(out)
	}
	if out := call(manageActiveSkillTool, map[string]any{"tool_name": name, "action": "rename", "new_name": "renamed_report"}); !strings.Contains(out, "completed") {
		t.Fatal(out)
	}
	reg = registry(ModeFullAuto)
	if _, ok := reg.Tool(name); ok {
		t.Fatal("old name still visible")
	}
	if out := call("renamed_report", nil); out != "updated" {
		t.Fatal(out)
	}
	call(manageActiveSkillTool, map[string]any{"tool_name": "renamed_report", "action": "remove"})
	if _, ok := registry(ModeFullAuto).Tool("renamed_report"); ok {
		t.Fatal("removed skill still active")
	}
}
