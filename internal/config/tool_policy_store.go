package config

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// AgentToolPolicy contains the complete per-agent permission policy.
type AgentToolPolicy struct {
	Enabled  []string `json:"enabled,omitempty"`
	Disabled []string `json:"disabled,omitempty"`
	MCP      []string `json:"mcp,omitempty"`
	DenyAll  bool     `json:"deny_all,omitempty"`
}

func (a AgentConfig) ToolPolicy() AgentToolPolicy {
	return AgentToolPolicy{
		Enabled: slices.Clone(a.EnabledTools), Disabled: slices.Clone(a.DisabledTools),
		MCP: slices.Clone(a.AllowedMCPTools), DenyAll: a.DisableAllTools,
	}
}

func (a *AgentConfig) ApplyToolPolicy(p AgentToolPolicy) {
	a.EnabledTools = slices.Clone(p.Enabled)
	a.DisabledTools = slices.Clone(p.Disabled)
	a.AllowedMCPTools = slices.Clone(p.MCP)
	a.DisableAllTools = p.DenyAll
}

const toolPolicyBackend = "tool-permissions.backend"

func (k *Keystore) toolPolicyNames(teamDir string) (key, marker string) {
	team := ExpandPath(teamDir)
	if real, err := filepath.EvalSymlinks(team); err == nil {
		team = real
	}
	digest := sha256.Sum256([]byte(team))
	key = fmt.Sprintf("agent_tool_permissions_v1_%x", digest)
	marker = filepath.Join(filepath.Dir(k.fallbackPath), key+".migrated")
	return
}

// ReadToolPolicies reports whether local legacy settings still qualify for the
// one-time import. The marker survives an encrypted keyring reset so a Git
// rollback or stale checkout cannot restore grants from an agent JSON file.
func (k *Keystore) ReadToolPolicies(teamDir string) (map[string]AgentToolPolicy, bool, error) {
	key, marker := k.toolPolicyNames(teamDir)
	_, markerErr := os.Stat(marker)
	if markerErr != nil && !errors.Is(markerErr, os.ErrNotExist) {
		return nil, false, markerErr
	}
	backend, err := k.protectedEntryBackend(toolPolicyBackend, false)
	if err != nil {
		return nil, false, err
	}
	if backend == "" {
		if k.NeedsUnlock() {
			return nil, false, ErrKeystoreLocked
		}
		return map[string]AgentToolPolicy{}, os.IsNotExist(markerErr), nil
	}
	raw, err := k.readProtectedEntry(backend, key)
	if errors.Is(err, ErrSecretNotFound) {
		return map[string]AgentToolPolicy{}, os.IsNotExist(markerErr), nil
	}
	if err != nil {
		return nil, false, err
	}
	defer clear(raw)
	var policies map[string]AgentToolPolicy
	if err := json.Unmarshal(raw, &policies); err != nil || policies == nil {
		return nil, false, errors.New("invalid keyring tool policy")
	}
	if os.IsNotExist(markerErr) {
		if err := AtomicWriteFile(marker, []byte("1"), 0o600); err != nil {
			return nil, false, err
		}
	}
	return policies, false, nil
}

func (k *Keystore) WriteToolPolicies(teamDir string, policies map[string]AgentToolPolicy) error {
	backend, err := k.protectedEntryBackend(toolPolicyBackend, true)
	if err != nil {
		return err
	}
	key, marker := k.toolPolicyNames(teamDir)
	raw, err := json.Marshal(policies)
	if err != nil {
		return err
	}
	defer clear(raw)
	if backend == "os" {
		if forceDisableOSKeychain.Load() {
			return ErrKeystoreLocked
		}
		err = k.setOSSecret(key, string(raw))
	} else {
		err = k.updateFallback(key, QuoteSecret(raw), false)
	}
	if err != nil {
		return err
	}
	return AtomicWriteFile(marker, []byte("1"), 0o600)
}

// StripAgentToolPolicy removes legacy grants while preserving other profile fields.
func StripAgentToolPolicy(raw []byte) ([]byte, bool, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, false, err
	}
	changed := false
	for key := range fields {
		switch strings.ToLower(key) {
		case "enabled_tools", "disabled_tools", "allowed_mcp_tools", "disable_all_tools":
			delete(fields, key)
			changed = true
		}
	}
	if !changed {
		return raw, false, nil
	}
	clean, err := json.MarshalIndent(fields, "", "    ")
	return clean, true, err
}
