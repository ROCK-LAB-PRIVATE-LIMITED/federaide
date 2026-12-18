package config

import (
	"slices"
	"strings"

	"github.com/rock-lab/fedlite/internal/contractor"
)

const MCPToolPrefix = "mcp_"

type ToolPermission uint8

const (
	ToolDefault ToolPermission = iota
	ToolSafe
	ToolDisabled
)

func (a AgentConfig) ConfiguredToolPermission(name string) ToolPermission {
	if slices.Contains(a.DisabledTools, name) {
		return ToolDisabled
	}
	if slices.Contains(a.EnabledTools, name) {
		return ToolSafe
	}
	if strings.HasPrefix(name, MCPToolPrefix) && !slices.Contains(a.AllowedMCPTools, name) {
		return ToolDisabled
	}
	if strings.HasPrefix(name, contractor.Prefix) {
		return ToolDisabled
	}
	return ToolDefault
}

func (a AgentConfig) ToolPermission(name string) ToolPermission {
	if a.DisableAllTools {
		return ToolDisabled
	}
	return a.ConfiguredToolPermission(name)
}

func (a *AgentConfig) SetToolPermission(name string, permission ToolPermission) {
	without := func(tools []string) []string {
		return slices.DeleteFunc(slices.Clone(tools), func(tool string) bool { return tool == name })
	}
	a.DisabledTools = without(a.DisabledTools)
	a.EnabledTools = without(a.EnabledTools)
	a.AllowedMCPTools = without(a.AllowedMCPTools)
	switch permission {
	case ToolDisabled:
		a.DisabledTools = append(a.DisabledTools, name)
	case ToolSafe:
		a.EnabledTools = append(a.EnabledTools, name)
	case ToolDefault:
		if strings.HasPrefix(name, MCPToolPrefix) {
			a.AllowedMCPTools = append(a.AllowedMCPTools, name)
		}
	}
}
