package mcp

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/rock-lab/fedlite/internal/config"
)

func TestMCPImportAcceptsVendorSnippets(t *testing.T) {
	for _, sample := range []string{
		`{"mcpServers":{"docs":{"url":"https://example.test/mcp"}}}`,
		`{"servers":{"docs":{"url":"https://example.test/mcp","type":"http"}}}`,
		`{"docs":{"url":"https://example.test/mcp"}}`,
		"```json\n{\"docs\":{\"url\":\"https://example.test/mcp\"}}\n```",
	} {
		got, err := PrepareImport(sample)
		if err != nil || !strings.Contains(got, "https://example.test/mcp") {
			t.Fatalf("could not import %s: %v", sample, err)
		}
	}
}

func TestMCPImportRejectsAmbiguousAndInvalidSnippets(t *testing.T) {
	for _, sample := range []string{
		`{"mcpServers":null}`, `{"mcpServers":{}}`, `{}` + ` {}`,
		`{"docs":{"url":"https://example.test","url":"http://elsewhere.test"}}`,
		`{"docs":{"command":"npm","url":"https://example.test"}}`,
		`{"docs":{"command":"npm","disabled":"true"}}`,
		`{"docs":{"command":"npm","type":"sse"}}`,
		`{"docs":{"url":"file:///tmp/socket"}}`,
		`{"docs":{"url":"https://user:pass@example.test"}}`,
	} {
		if _, err := PrepareImport(sample); err == nil {
			t.Fatalf("accepted invalid input %s", sample)
		}
	}
}

func TestMCPImportMergesLatestAndRejectsOverwrite(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	paths := config.NewPaths(home)
	team := t.TempDir()
	paths.SetTeamDir(team)
	keys := config.NewKeystore(paths, false)
	if err := keys.Unlock("test-password"); err != nil {
		t.Fatal(err)
	}
	manager := NewManager(paths, keys)
	if err := manager.SaveConfigRaw(`{"metadata":{"keep":true},"mcpServers":{"old":{"command":"existing","env":{"TOKEN":"test-secret"},"unknown":2}}}`); err != nil {
		t.Fatal(err)
	}
	raw, err := manager.AddServers(t.Context(), team, `{"new":{"url":"https://example.test/mcp"}}`)
	if err != nil {
		t.Fatal(err)
	}
	var merged struct {
		Metadata map[string]bool
		Servers  map[string]json.RawMessage `json:"mcpServers"`
	}
	if err := json.Unmarshal([]byte(raw), &merged); err != nil || !merged.Metadata["keep"] || len(merged.Servers) != 2 ||
		!strings.Contains(string(merged.Servers["old"]), "test-secret") || !strings.Contains(string(merged.Servers["old"]), "unknown") {
		t.Fatal("existing configuration was not preserved")
	}
	if _, err := manager.AddServers(t.Context(), team, `{"OLD":{"command":"replacement"}}`); err == nil {
		t.Fatal("accepted a duplicate existing server")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := manager.AddServers(ctx, team, `{"cancelled":{"command":"unused"}}`); err == nil {
		t.Fatal("saved after cancellation")
	}
	paths.SetTeamDir(t.TempDir())
	if _, err := manager.AddServers(t.Context(), team, `{"stale":{"command":"unused"}}`); err == nil {
		t.Fatal("saved a stale setup after switching teams")
	}
	if saved, err := manager.LoadConfigRawForTeam(team); err != nil || saved != raw {
		t.Fatal("a rejected operation changed the saved configuration")
	}
}

func TestMCPImportRefreshDiscoversExistingAndNewTools(t *testing.T) {
	if os.Getenv("FEDLITE_MCP_IMPORT_FIXTURE") == "1" {
		server := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "setup-test", Version: "1"}, nil)
		server.AddTool(&sdkmcp.Tool{Name: "fixture", InputSchema: map[string]any{"type": "object"}},
			func(context.Context, *sdkmcp.CallToolRequest) (*sdkmcp.CallToolResult, error) {
				return &sdkmcp.CallToolResult{}, nil
			})
		if err := server.Run(context.Background(), &sdkmcp.StdioTransport{}); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}

	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	paths := config.NewPaths(home)
	keys := config.NewKeystore(paths, false)
	if err := keys.Unlock("test-password"); err != nil {
		t.Fatal(err)
	}
	manager := NewManager(paths, keys)
	t.Cleanup(manager.CloseAll)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	entry := ServerConfig{Command: exe, Args: []string{"-test.run=^TestMCPImportRefreshDiscoversExistingAndNewTools$"},
		Env: map[string]string{"FEDLITE_MCP_IMPORT_FIXTURE": "1"}}
	configured, err := formatImportJSON(ServersFile{MCPServers: map[string]ServerConfig{"existing": entry}})
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.SaveConfigRaw(configured); err != nil {
		t.Fatal(err)
	}
	addition, err := formatImportJSON(ServersFile{MCPServers: map[string]ServerConfig{"new": entry}})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	if _, err := manager.AddServers(ctx, paths.TeamDir(), addition); err != nil {
		t.Fatal(err)
	}
	if len(manager.AllTools()) != 0 {
		t.Fatal("saving the configuration started a connection before refresh")
	}
	tools, err := manager.LoadToolsForTeam(ctx, paths.TeamDir(), true)
	if err != nil {
		t.Fatal(err)
	}
	if len(tools) != 2 || tools[0].ServerName != "existing" || tools[1].ServerName != "new" || tools[0].Name == tools[1].Name {
		t.Fatalf("refresh did not discover both scoped tools: %+v", tools)
	}
}
