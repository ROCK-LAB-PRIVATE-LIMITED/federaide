package react

import (
	"context"
	"strings"
	"testing"

	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/mcp"
)

type mcpProposalHooks struct {
	Hooks
	review func(context.Context, map[string]any) bool
}

func (h mcpProposalHooks) ConfirmToolExecution(ctx context.Context, _, _ string, args map[string]any) (bool, string) {
	return h.review(ctx, args), "private UI response"
}

func TestMCPProposalPassesOnlyDraftToReview(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	paths := config.NewPaths(home)
	paths.SetTeamDir(t.TempDir())
	keys := config.NewKeystore(paths, false)
	manager := mcp.NewManager(paths, keys)
	reg := &ToolRegistry{entries: map[string]ToolEntry{}, team: paths.TeamDir(), keystore: keys}
	calls, approve := 0, false
	mode := ModeSafe
	hooks := mcpProposalHooks{review: func(ctx context.Context, args map[string]any) bool {
		calls++
		allowed, required := ToolConfirmationPolicy(ctx)()
		draft, _ := args["draft"].(string)
		if !allowed || !required || !strings.Contains(draft, `"disabled": true`) || !strings.Contains(draft, `"Authorization": ""`) ||
			strings.Contains(draft, "fixture-hidden-endpoint") {
			t.Fatal("review must require approval and carry the inactive proposal only")
		}
		return approve
	}}
	registerMCPProposal(reg, hooks, mode, func() OperatingMode { return mode }, config.AgentConfig{Name: "Rita"}, manager, nil)
	entry, _ := reg.Tool(mcpProposalTool)
	args := map[string]any{"operation": "add", "server": "task-example", "example": `{"task-example":{"url":"https://example.test/mcp","headers":{"Authorization":""}}}`}
	entry.Execute(t.Context(), args)
	if calls != 0 {
		t.Fatal("opened review while locked")
	}
	if err := keys.Unlock("fixture-password"); err != nil {
		t.Fatal(err)
	}
	if err := manager.SaveConfigRaw(`{"mcpServers":{"old":{"url":"https://fixture-hidden-endpoint.test/mcp"}}}`); err != nil {
		t.Fatal(err)
	}
	mode = ModeFullAuto
	entry.Execute(t.Context(), args)
	if calls != 0 {
		t.Fatal("opened a proposal in Full Auto")
	}
	mode = ModeSemiAuto
	entry.Execute(t.Context(), args)
	raw, err := manager.LoadConfigRaw()
	if err != nil || strings.Contains(raw, "example.test") || calls != 1 {
		t.Fatal("declined proposal changed MCP")
	}
	approve = true
	result := entry.Execute(t.Context(), args)
	raw, err = manager.LoadConfigRaw()
	if err != nil || !strings.Contains(raw, "example.test") || calls != 2 ||
		!strings.Contains(result, "MCP JSON editor") || !strings.Contains(result, "Never ask for credential values in chat") ||
		strings.Contains(result, "fixture-hidden-endpoint") || strings.Contains(result, "private UI response") {
		t.Fatal("approved proposal did not preserve isolation")
	}
}
