package react

import (
	"context"
	"testing"

	"github.com/rock-lab/fedlite/internal/llm"
)

type confirmationPolicyHooks struct {
	Hooks
	confirm func(context.Context) bool
}

func (h confirmationPolicyHooks) ConfirmToolExecution(ctx context.Context, _, _ string, _ map[string]any) (bool, string) {
	return h.confirm(ctx), ""
}

func TestModeDependentConfirmationRechecksLivePolicy(t *testing.T) {
	allowed, required := true, true
	entry := ToolEntry{Def: llm.ToolDefinition{Function: llm.FunctionDefinition{Name: "save_file"}},
		livePermission: func() (bool, bool) { return allowed, required }}
	hooks := confirmationPolicyHooks{confirm: func(ctx context.Context) bool {
		policy := ToolConfirmationPolicy(ctx)
		if policy == nil {
			t.Fatal("foreground tool confirmation had no live policy")
		}
		required = false
		ok, ask := policy()
		if !ok || ask {
			t.Fatal("confirmation did not become optional after mode change")
		}
		allowed = false
		return true
	}}
	if reason := entry.confirm(t.Context(), hooks, "Rita", nil, t.TempDir()); reason == "" {
		t.Fatal("a disabled tool was allowed after its prompt opened")
	}
	allowed = true
	if reason := entry.confirm(t.Context(), nil, "Rita", nil, t.TempDir()); reason != "" {
		t.Fatalf("the live mode still required a modal: %s", reason)
	}
}

func TestMandatoryConfirmationHasNoModeOverride(t *testing.T) {
	entry := ToolEntry{Def: llm.ToolDefinition{Function: llm.FunctionDefinition{Name: "scheduled_run"}}, RequiresConfirmation: true}
	hooks := confirmationPolicyHooks{confirm: func(ctx context.Context) bool {
		if ToolConfirmationPolicy(ctx) != nil {
			t.Fatal("mandatory confirmation exposed a mode override")
		}
		return false
	}}
	if reason := entry.confirm(t.Context(), hooks, "Rita", nil, t.TempDir()); reason == "" {
		t.Fatal("mandatory confirmation proceeded after denial")
	}
}

func TestLiveConfirmationDistinguishesAutomaticPermission(t *testing.T) {
	for _, ask := range []bool{false, true} {
		entry := ToolEntry{livePermission: func() (bool, bool) { return true, ask }}
		hooks := confirmationPolicyHooks{confirm: func(context.Context) bool { return true }}
		if reason, approved := entry.confirmResult(t.Context(), hooks, "Rita", nil, t.TempDir()); reason != "" || approved != ask {
			t.Fatal(reason, approved, ask)
		}
	}
}
