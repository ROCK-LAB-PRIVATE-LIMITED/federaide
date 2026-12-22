package session

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rock-lab/fedlite/internal/config"
)

func TestAgentToolPolicyMigratesOnceAndRejectsRestoredGrants(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	paths := config.NewPaths(t.TempDir())
	keys := config.NewKeystore(paths, false)
	file := filepath.Join(paths.AgentsDir(), "Rita.json")
	legacy := `{"name":"Rita","enabled_tools":["read"],"disabled_tools":["edit_file"],"allowed_mcp_tools":["mcp_notes"],"disable_all_tools":false,"unknown_field":"keep"}`
	if err := os.WriteFile(file, []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	manager := NewAgentManager(paths, keys)
	agent, ok := manager.GetAgent("Rita")
	if !ok || agent.ToolPermission("read") != config.ToolDisabled {
		t.Fatal("a locked keyring trusted the legacy tool grants")
	}
	if got, _ := os.ReadFile(file); string(got) != legacy {
		t.Fatal("the locked load changed a legacy profile")
	}
	if err := keys.Unlock("password"); err != nil {
		t.Fatal(err)
	}
	manager.LoadAgents()
	agent, _ = manager.GetAgent("Rita")
	if agent.ToolPermission("read") != config.ToolSafe || agent.ToolPermission("edit_file") != config.ToolDisabled ||
		agent.ToolPermission("mcp_notes") != config.ToolDefault {
		t.Fatalf("legacy permissions were lost: %+v", agent.ToolPolicy())
	}
	clean, err := os.ReadFile(file)
	if err != nil || strings.Contains(string(clean), "enabled_tools") || strings.Contains(string(clean), "mcp_notes") ||
		!strings.Contains(string(clean), "unknown_field") {
		t.Fatalf("profile was not scrubbed without losing metadata: %s (%v)", clean, err)
	}
	agent.SetToolPermission("read", config.ToolDisabled)
	if err := manager.SaveAgent(agent); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	manager = NewAgentManager(paths, keys)
	agent, _ = manager.GetAgent("Rita")
	if agent.ToolPermission("read") != config.ToolDisabled {
		t.Fatal("restored JSON overrode the local policy")
	}
	if err := keys.ResetFallbackKeystore("new-password"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	manager.LoadAgents()
	agent, _ = manager.GetAgent("Rita")
	if !agent.DisableAllTools {
		t.Fatal("reset keyring re-imported legacy grants")
	}
}

func TestAgentToolPoliciesAreScopedAndRemovedOnDelete(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	paths := config.NewPaths(t.TempDir())
	keys := config.NewKeystore(paths, false)
	if err := keys.Unlock("password"); err != nil {
		t.Fatal(err)
	}
	team := paths.TeamDir()
	manager := NewAgentManager(paths, keys)
	agent := config.DefaultAgentConfig("Rita")
	agent.SetToolPermission("read", config.ToolSafe)
	if err := manager.AddAgent(agent, nil); err != nil {
		t.Fatal(err)
	}
	other := t.TempDir()
	paths.SetTeamDir(other)
	manager.LoadAgents()
	agent.SetToolPermission("read", config.ToolDisabled)
	if err := manager.AddAgent(agent, nil); err != nil {
		t.Fatal(err)
	}
	if err := manager.DeleteAgent(agent.Name); err != nil {
		t.Fatal(err)
	}
	policies, importLegacy, err := keys.ReadToolPolicies(other)
	if err != nil || importLegacy || len(policies) != 0 {
		t.Fatalf("deleted agent's policy was retained: %v, %v", policies, err)
	}
	paths.SetTeamDir(team)
	manager.LoadAgents()
	agent, ok := manager.GetAgent("Rita")
	if !ok || agent.ToolPermission("read") != config.ToolSafe {
		t.Fatal("other team's policy update affected the default team")
	}
}

func TestAgentWithoutLegacyPermissionsStartsWithToolsDisabled(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	paths := config.NewPaths(t.TempDir())
	keys := config.NewKeystore(paths, false)
	if err := keys.Unlock("password"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(paths.AgentsDir(), "Rita.json"), []byte(`{"name":"Rita"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	agent, ok := NewAgentManager(paths, keys).GetAgent("Rita")
	if !ok || !agent.DisableAllTools {
		t.Fatal("a synced profile without a tool policy enabled tools")
	}
}
