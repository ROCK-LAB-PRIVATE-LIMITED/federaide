package mcp

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/rock-lab/fedlite/internal/config"
)

func TestMCPProposalAuthorizationAndInactiveDiscovery(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	paths := config.NewPaths(home)
	paths.SetTeamDir(t.TempDir())
	keys := config.NewKeystore(paths, false)
	manager := NewManager(paths, keys)
	team := paths.TeamDir()
	draft, err := PrepareAddition("example", `{"example":{"command":"fedlite-proposal-unavailable-test-executable"}}`)
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.ApplyProposal(t.Context(), team, draft); !errors.Is(err, config.ErrKeystoreLocked) {
		t.Fatalf("locked apply = %v", err)
	}
	if err := keys.Unlock("fixture-password"); err != nil {
		t.Fatal(err)
	}
	if err := manager.SaveConfigRaw(`{"metadata":true,"mcpServers":{"old":{"command":"unavailable","disabled":true,"env":{"TOKEN":"fixture-sensitive-value"}}}}`); err != nil {
		t.Fatal(err)
	}
	if err := manager.ApplyProposal(t.Context(), team, draft); err != nil {
		t.Fatal(err)
	}
	raw, err := manager.LoadConfigRaw()
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := parseConfig(raw)
	if err != nil || !cfg.MCPServers["example"].Disabled || !strings.Contains(raw, "fixture-sensitive-value") {
		t.Fatalf("expected disabled addition and original config, error %v", err)
	}
	if tools, err := manager.LoadTools(t.Context(), true); err != nil || len(tools) != 0 {
		t.Fatalf("discovery started a disabled server: %v", err)
	}

	remove, err := manager.PrepareDeletion(team, "old")
	if err != nil || remove.Draft() != "" {
		t.Fatal("deletion should expose no existing settings")
	}
	replaced := strings.Replace(raw, "fixture-sensitive-value", "replacement", 1)
	if err := manager.SaveConfigRaw(replaced); err != nil {
		t.Fatal(err)
	}
	if err := manager.ApplyProposal(t.Context(), team, remove); err == nil {
		t.Fatal("stale proposal removed a changed entry")
	}
	remove, err = manager.PrepareDeletion(team, "old")
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.ApplyProposal(t.Context(), team, remove); err != nil {
		t.Fatal(err)
	}
	raw, err = manager.LoadConfigRaw()
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &doc); err != nil || string(doc["metadata"]) != "true" || strings.Contains(raw, "replacement") {
		t.Fatal("deletion failed to preserve the rest of the document")
	}
}
