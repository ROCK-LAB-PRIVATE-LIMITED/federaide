/*
 * FEDERaiDE-Lite is a TUI agent harness that runs (almost) everywhere.
 * Copyright (C) 2026-2027  ROCK LAB PRIVATE LIMITED
 *
 * This program is free software: you can redistribute it and/or modify
 * it under the terms of the GNU Affero General Public License as published
 * by the Free Software Foundation, either version 3 of the License, or
 * (at your option) any later version.
 *
 * This program is distributed in the hope that it will be useful,
 * but WITHOUT ANY WARRANTY; without even the implied warranty of
 * MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
 * GNU Affero General Public License for more details.
 *
 * You should have received a copy of the GNU Affero General Public License
 * along with this program.  If not, see <https://www.gnu.org/licenses/>.
 */

package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/rock-lab/fedlite/internal/config"
)

type ServerConfig struct {
	Disabled bool              `json:"disabled,omitempty"`
	Command  string            `json:"command,omitempty"`
	Args     []string          `json:"args,omitempty"`
	Env      map[string]string `json:"env,omitempty"`
	URL      string            `json:"url,omitempty"`
	Headers  map[string]string `json:"headers,omitempty"`
	Type     string            `json:"type,omitempty"`
}

type ServersFile struct {
	MCPServers map[string]ServerConfig `json:"mcpServers"`
}

type BoundTool struct {
	ServerName     string
	Name           string
	RemoteName     string
	Description    string
	Parameters     map[string]any
	Session        *sdkmcp.ClientSession
	scheduleServer string
}

type Manager struct {
	reloadMu sync.Mutex
	configMu sync.Mutex
	mu       sync.RWMutex
	paths    *config.Paths
	keystore *config.Keystore
	sessions map[string]*sdkmcp.ClientSession
	tools    map[string]BoundTool
	order    []string
	teamDir  string
	servers  []string
}

func NewManager(paths *config.Paths, ks *config.Keystore) *Manager {
	return &Manager{
		paths:    paths,
		keystore: ks,
		sessions: map[string]*sdkmcp.ClientSession{},
		tools:    map[string]BoundTool{},
	}
}

const emptyConfig = "{\n  \"mcpServers\": {}\n}"

func (m *Manager) LoadConfigRaw() (string, error) {
	return m.LoadConfigRawForTeam(m.paths.TeamDir())
}

func (m *Manager) LoadConfigRawForTeam(teamDir string) (string, error) {
	m.configMu.Lock()
	defer m.configMu.Unlock()
	return m.loadConfigRawLocked(teamDir)
}

func (m *Manager) loadConfigRawLocked(teamDir string) (string, error) {
	tag := config.TeamTagForDir(teamDir)
	key := "mcp_servers_" + tag
	raw, err := m.keystore.Get(key)
	if errors.Is(err, config.ErrSecretNotFound) {
		raw, err = m.keystore.MigrateLegacySecret(key, "mcp_chunk_count_"+tag, "mcp_chunk_"+tag+"_", "mcp_token_"+tag)
	}
	if errors.Is(err, config.ErrSecretNotFound) || (err == nil && strings.TrimSpace(raw) == "") {
		return emptyConfig, nil
	}
	return raw, err
}

func parseConfig(raw string) (*ServersFile, error) {
	var cfg *ServersFile
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return nil, fmt.Errorf("invalid MCP config JSON: %w", err)
	}
	if cfg == nil {
		return nil, errors.New("MCP config must be a JSON object")
	}
	for name, server := range cfg.MCPServers {
		if strings.TrimSpace(name) == "" {
			return nil, errors.New("MCP server names must be nonempty")
		}
		if strings.TrimSpace(server.URL) == "" && strings.TrimSpace(server.Command) == "" {
			return nil, fmt.Errorf("MCP server %q needs a command or URL", name)
		}
	}
	return cfg, nil
}

func (m *Manager) SaveConfigRaw(rawJSON string) error {
	return m.SaveConfigRawForTeam(m.paths.TeamDir(), rawJSON)
}

func (m *Manager) SaveConfigRawForTeam(teamDir, rawJSON string) error {
	if _, err := parseConfig(rawJSON); err != nil {
		return err
	}
	m.configMu.Lock()
	defer m.configMu.Unlock()
	if m.paths.TeamDir() != teamDir {
		return mcpTeamChanged()
	}
	return m.saveConfigRawLocked(teamDir, rawJSON)
}

func (m *Manager) saveConfigRawLocked(teamDir, rawJSON string) error {
	tag := config.TeamTagForDir(teamDir)
	if err := m.keystore.Set("mcp_servers_"+tag, rawJSON); err != nil {
		return err
	}
	_ = m.keystore.RemoveLegacySecret("mcp_chunk_count_"+tag, "mcp_chunk_"+tag+"_", "mcp_token_"+tag)
	return nil
}

func closeSessions(sessions map[string]*sdkmcp.ClientSession) {
	for _, session := range sessions {
		_ = session.Close()
	}
}

func (m *Manager) clearTools() {
	m.mu.Lock()
	sessions := m.sessions
	m.sessions = nil
	m.tools = nil
	m.order = nil
	m.servers = nil
	m.teamDir = ""
	m.mu.Unlock()
	closeSessions(sessions)
}

func (m *Manager) CloseAll() {
	m.reloadMu.Lock()
	defer m.reloadMu.Unlock()
	m.clearTools()
}

func (m *Manager) LoadTools(ctx context.Context, forceReload bool) ([]BoundTool, error) {
	return m.LoadToolsForTeam(ctx, m.paths.TeamDir(), forceReload)
}

func (m *Manager) LoadToolsForTeam(ctx context.Context, teamDir string, forceReload bool) ([]BoundTool, error) {
	m.reloadMu.Lock()
	defer m.reloadMu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if teamDir != m.paths.TeamDir() {
		return nil, errors.New("active team changed before MCP refresh")
	}
	if !forceReload {
		if out := m.AllTools(); len(out) > 0 {
			return out, nil
		}
	}

	raw, err := m.LoadConfigRawForTeam(teamDir)
	if err != nil {
		return nil, err
	}
	cfg, err := parseConfig(raw)
	if err != nil {
		return nil, err
	}

	m.mu.RLock()
	needsReset := forceReload || m.teamDir != teamDir
	sessions := m.sessions
	m.mu.RUnlock()
	if needsReset {
		m.clearTools()
		sessions = make(map[string]*sdkmcp.ClientSession)
	}

	client := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "fed-lite", Version: "1.0.0"}, nil)
	newTools := map[string]BoundTool{}
	var newOrder []string
	var failures []error
	servers := make([]string, 0, len(cfg.MCPServers))
	for name, server := range cfg.MCPServers {
		if !server.Disabled {
			servers = append(servers, name)
		}
	}
	slices.Sort(servers)
	for _, serverName := range servers {
		if ctx.Err() != nil || teamDir != m.paths.TeamDir() {
			break
		}
		bound, err := m.discoverServer(ctx, client, serverName, cfg.MCPServers[serverName], sessions)
		if err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", serverName, err))
		}
		for _, tool := range bound {
			if _, dup := newTools[tool.Name]; !dup {
				newOrder = append(newOrder, tool.Name)
			}
			newTools[tool.Name] = tool
		}
	}
	if teamDir != m.paths.TeamDir() {
		closeSessions(sessions)
		return nil, errors.New("active team changed during MCP refresh")
	}
	m.mu.Lock()
	m.sessions, m.tools, m.order, m.servers, m.teamDir = sessions, newTools, newOrder, servers, teamDir
	m.mu.Unlock()
	failures = append(failures, ctx.Err())
	return m.AllTools(), errors.Join(failures...)
}

func (m *Manager) discoverServer(ctx context.Context, client *sdkmcp.Client, name string, cfg ServerConfig, sessions map[string]*sdkmcp.ClientSession) ([]BoundTool, error) {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	sess := sessions[name]
	serverHash := scheduleServerFingerprint(cfg)
	if sess != nil {
		m.mu.RLock()
		matched := false
		for _, tool := range m.tools {
			if tool.ServerName == name && tool.Session == sess && tool.scheduleServer == serverHash {
				matched = true
				break
			}
		}
		m.mu.RUnlock()
		if !matched {
			_ = sess.Close()
			sess = nil
			delete(sessions, name)
		}
	}
	if sess == nil {
		transport, err := m.buildTransport(cfg)
		if err != nil {
			return nil, err
		}
		sess, err = client.Connect(ctx, transport, nil)
		if err != nil {
			return nil, err
		}
		sessions[name] = sess
	}
	return listServerTools(ctx, sess, name, serverHash)
}

func listServerTools(ctx context.Context, sess *sdkmcp.ClientSession, name, serverHash string) ([]BoundTool, error) {
	var tools []BoundTool
	var cursor string
	seen := make(map[string]bool)
	for {
		res, err := sess.ListTools(ctx, &sdkmcp.ListToolsParams{Cursor: cursor})
		if err != nil {
			return tools, err
		}
		for _, tool := range res.Tools {
			schema := map[string]any{"type": "object", "properties": map[string]any{}}
			if rawSchema, err := json.Marshal(tool.InputSchema); err == nil && tool.InputSchema != nil {
				_ = json.Unmarshal(rawSchema, &schema)
			}
			desc := tool.Description
			if desc == "" {
				desc = tool.Name
			}
			tools = append(tools, BoundTool{
				ServerName: name, Name: scopedToolName(name, tool.Name), RemoteName: tool.Name,
				Description: formatToolDescription(name, desc, schema),
				Parameters:  schema, Session: sess, scheduleServer: serverHash,
			})
		}
		cursor = res.NextCursor
		if cursor == "" {
			return tools, nil
		}
		if seen[cursor] {
			return tools, errors.New("server repeated a tool list cursor")
		}
		seen[cursor] = true
	}
}

func (m *Manager) buildTransport(srv ServerConfig) (sdkmcp.Transport, error) {
	if strings.TrimSpace(srv.URL) != "" {
		httpClient := &http.Client{Timeout: 120 * time.Second}
		if len(srv.Headers) > 0 {
			httpClient.Transport = &headerRoundTripper{
				base:    http.DefaultTransport,
				headers: srv.Headers,
			}
		}
		if strings.EqualFold(srv.Type, "sse") {
			return &sdkmcp.SSEClientTransport{
				Endpoint:   srv.URL,
				HTTPClient: httpClient,
			}, nil
		}
		return &sdkmcp.StreamableClientTransport{
			Endpoint:   srv.URL,
			HTTPClient: httpClient,
		}, nil
	}

	cmdName := srv.Command
	if runtime.GOOS == "windows" {
		switch cmdName {
		case "npx":
			cmdName = "npx.cmd"
		case "uvx":
			cmdName = "uvx.exe"
		case "npm":
			cmdName = "npm.cmd"
		}
	}
	cmd := exec.Command(cmdName, srv.Args...)
	env := os.Environ()
	for k, v := range srv.Env {
		env = append(env, k+"="+v)
	}
	cmd.Env = env
	return &sdkmcp.CommandTransport{Command: cmd}, nil
}

type headerRoundTripper struct {
	base    http.RoundTripper
	headers map[string]string
}

func (h *headerRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	for k, v := range h.headers {
		clone.Header.Set(k, v)
	}
	return h.base.RoundTrip(clone)
}

func formatToolDescription(serverName, toolDesc string, schema map[string]any) string {
	props, _ := schema["properties"].(map[string]any)
	reqList, _ := schema["required"].([]any)
	reqSet := map[string]bool{}
	for _, r := range reqList {
		if s, ok := r.(string); ok {
			reqSet[s] = true
		}
	}
	var docLines []string
	for propName, rawDetails := range props {
		details, _ := rawDetails.(map[string]any)
		rawType, _ := details["type"].(string)
		if rawType == "" {
			rawType = "any"
		}
		desc, _ := details["description"].(string)
		if desc == "" {
			desc, _ = details["title"].(string)
		}
		reqMarker := "optional"
		if reqSet[propName] {
			reqMarker = "required"
		}
		docLines = append(docLines, fmt.Sprintf("  - `%s` (%s, %s): %s", propName, rawType, reqMarker, desc))
	}
	if len(docLines) > 0 {
		return fmt.Sprintf("[%s MCP] %s\n\nParameters:\n%s\n(Note: Omit optional parameters completely if not needed. Do not pass null.)",
			serverName, toolDesc, strings.Join(docLines, "\n"))
	}
	return fmt.Sprintf("[%s MCP] %s", serverName, toolDesc)
}

// Keep provider-facing names readable and within the 64-character tool-name limit.
// The hash uses the original names so trimming or replacing characters cannot merge tools.
func scopedToolName(server, tool string) string {
	slug := func(name string, limit int) string {
		s := strings.Map(func(r rune) rune {
			if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
				return r
			}
			return '_'
		}, name)
		s = strings.Trim(s[:min(len(s), limit)], "_")
		if s == "" {
			return "tool"
		}
		return s
	}
	hash := sha256.Sum256([]byte(strconv.Itoa(len(server)) + ":" + server + tool))
	return fmt.Sprintf("%s%s_%s_%x", config.MCPToolPrefix, slug(server, 14), slug(tool, 18), hash[:12])
}

func (m *Manager) GetTool(name string) (BoundTool, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.teamDir != m.paths.TeamDir() {
		return BoundTool{}, false
	}
	t, ok := m.tools[name]
	return t, ok
}

func (m *Manager) AllTools() []BoundTool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.teamDir != m.paths.TeamDir() {
		return nil
	}
	out := make([]BoundTool, 0, len(m.order))
	for _, n := range m.order {
		out = append(out, m.tools[n])
	}
	return out
}

func (m *Manager) ServerNames() []string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.teamDir != m.paths.TeamDir() {
		return nil
	}
	return slices.Clone(m.servers)
}

func (m *Manager) CallTool(ctx context.Context, name string, args map[string]any) string {
	bt, ok := m.GetTool(name)
	if !ok {
		return fmt.Sprintf("MCP Tool Execution Failed: unknown MCP tool '%s'", name)
	}
	return bt.Call(ctx, args)
}

func (bt BoundTool) Call(ctx context.Context, args map[string]any) string {
	if bt.Session == nil {
		return fmt.Sprintf("MCP Tool Execution Failed: tool '%s' has no session", bt.Name)
	}
	// Strip nil values so Zod/MCP servers never receive unexpected nulls.
	cleanArgs := map[string]any{}
	for k, v := range args {
		if v != nil {
			cleanArgs[k] = v
		}
	}
	res, err := bt.Session.CallTool(ctx, &sdkmcp.CallToolParams{
		Name:      bt.RemoteName,
		Arguments: cleanArgs,
	})
	if err != nil {
		return fmt.Sprintf("MCP Tool Execution Failed: %v", err)
	}
	if len(res.Content) == 0 {
		msg := "Tool executed successfully."
		if res.StructuredContent != nil {
			if b, err := json.Marshal(res.StructuredContent); err == nil {
				msg = string(b)
			}
		}
		if res.IsError {
			return "MCP Error: " + msg
		}
		return msg
	}

	var outputs []string
	for _, c := range res.Content {
		switch v := c.(type) {
		case *sdkmcp.TextContent:
			outputs = append(outputs, v.Text)
		case *sdkmcp.ImageContent:
			mimeType := v.MIMEType
			if mimeType == "" {
				mimeType = "image/png"
			}
			b64 := base64.StdEncoding.EncodeToString(v.Data)
			outputs = append(outputs, fmt.Sprintf("[ImageBase64: data:%s;base64,%s]", mimeType, b64))
		case *sdkmcp.EmbeddedResource:
			if v.Resource != nil {
				if v.Resource.Text != "" {
					outputs = append(outputs, v.Resource.Text)
				} else if len(v.Resource.Blob) > 0 {
					mimeType := v.Resource.MIMEType
					if mimeType == "" {
						mimeType = "application/octet-stream"
					}
					if strings.HasPrefix(mimeType, "image/") {
						b64 := base64.StdEncoding.EncodeToString(v.Resource.Blob)
						outputs = append(outputs, fmt.Sprintf("[ImageBase64: data:%s;base64,%s]", mimeType, b64))
					} else {
						outputs = append(outputs, fmt.Sprintf("[Attached Resource: %s]", v.Resource.URI))
					}
				}
			}
		default:
			if b, err := json.Marshal(c); err == nil {
				outputs = append(outputs, string(b))
			}
		}
	}
	finalMsg := "Tool executed successfully."
	if len(outputs) > 0 {
		finalMsg = strings.Join(outputs, "\n")
	}
	if res.IsError {
		return "MCP Error: " + finalMsg
	}
	return finalMsg
}
