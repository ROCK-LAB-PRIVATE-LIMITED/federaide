package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"time"
)

func scheduleServerFingerprint(config ServerConfig) string {
	raw, _ := json.Marshal(config)
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}

// ScheduledTool returns a connected tool only while its configured server
// still matches the connection that discovered it.
func (m *Manager) ScheduledTool(ctx context.Context, name string) (BoundTool, string, bool) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	tool, ok := m.GetTool(name)
	if !ok || tool.Session == nil || tool.scheduleServer == "" {
		return BoundTool{}, "", false
	}
	raw, err := m.LoadConfigRaw()
	if err != nil {
		return BoundTool{}, "", false
	}
	cfg, err := parseConfig(raw)
	if err != nil {
		return BoundTool{}, "", false
	}
	server, ok := cfg.MCPServers[tool.ServerName]
	if !ok || server.Disabled || scheduleServerFingerprint(server) != tool.scheduleServer {
		return BoundTool{}, "", false
	}
	fresh, err := listServerTools(ctx, tool.Session, tool.ServerName, tool.scheduleServer)
	if err != nil {
		return BoundTool{}, "", false
	}
	for _, candidate := range fresh {
		if candidate.Name == name && candidate.RemoteName == tool.RemoteName {
			data, err := json.Marshal([]any{candidate.ServerName, candidate.RemoteName, candidate.Description, candidate.Parameters, candidate.scheduleServer})
			if err != nil {
				return BoundTool{}, "", false
			}
			return candidate, fmt.Sprintf("%x", sha256.Sum256(data)), true
		}
	}
	return BoundTool{}, "", false
}
