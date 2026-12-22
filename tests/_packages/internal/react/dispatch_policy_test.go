package react

import (
	"context"
	"strings"
	"testing"

	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/llm"
)

func TestIncomingDispatchRestrictsBothPublishedAndCallableTools(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	paths := config.NewPaths(dir)
	keys := config.NewKeystore(paths, false)
	if err := keys.Unlock("password"); err != nil {
		t.Fatal(err)
	}
	peer := strings.Repeat("a", 64)
	r := (&Runner{paths: paths, keystore: keys}).ForIncomingDispatch(peer)
	registry := func() *ToolRegistry {
		reg := &ToolRegistry{entries: map[string]ToolEntry{}}
		for _, name := range []string{"read", "search_web", "update_core_memory"} {
			def := llm.ToolDefinition{Function: llm.FunctionDefinition{Name: name}}
			reg.entries[name] = ToolEntry{Def: def, BoundToLLM: true, Execute: func(context.Context, map[string]any) string { return "ran" }}
			reg.llmDefs = append(reg.llmDefs, def)
		}
		return reg
	}
	reg := registry()
	r.restrictIncomingDispatch(reg, r.incomingDispatchToolNames())
	if len(reg.llmDefs) != 0 || len(reg.entries) != 0 {
		t.Fatal("a team without a policy could call tools")
	}
	if err := keys.SaveIncomingDispatchPolicy(paths.TeamDir(), peer, "password", config.IncomingDispatchPolicy{Tools: []string{"read", "update_core_memory"}}); err != nil {
		t.Fatal(err)
	}
	reg = registry()
	allowed := r.incomingDispatchToolNames()
	profile := incomingDispatchAgent(config.AgentConfig{DisableAllTools: true, DisabledTools: []string{"read"}, EnabledTools: []string{"search_web"}}, allowed)
	if profile.ToolPermission("read") != config.ToolSafe || profile.ConfiguredToolPermission("search_web") != config.ToolDefault {
		t.Fatal("the dispatch profile inherited foreground agent settings")
	}
	r.restrictIncomingDispatch(reg, allowed)
	if len(reg.llmDefs) != 2 || len(reg.entries) != 2 {
		t.Fatalf("the dispatch registry did not expose exactly the sender's grants: %v", reg.llmDefs)
	}
	if _, ok := reg.Tool("search_web"); ok {
		t.Fatal("an ungranted tool remained callable by name")
	}
	entry, _ := reg.Tool("read")
	if got := entry.Execute(t.Context(), nil); got != "ran" {
		t.Fatalf("approved dispatch tool did not run: %s", got)
	}
	if err := keys.SaveIncomingDispatchPolicy(paths.TeamDir(), peer, "password", config.IncomingDispatchPolicy{}); err != nil {
		t.Fatal(err)
	}
	if got := entry.Execute(t.Context(), nil); got == "ran" {
		t.Fatal("a live dispatch used a revoked tool grant")
	}
}
