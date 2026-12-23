package tests

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/mcp"
	"github.com/rock-lab/fedlite/internal/react"
	"github.com/rock-lab/fedlite/internal/session"
	"github.com/zalando/go-keyring"
)

func TestMCPConfigUsesOSKeyring(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	keyring.MockInit()
	paths := config.NewPaths(home)
	manager := mcp.NewManager(paths, config.NewKeystore(paths, true))

	raw := `{"mcpServers":{"test":{"url":"https://example.test","headers":{"Authorization":"Bearer test-value"},"env":{"TOKEN":"literal-value"}}}}`
	if err := manager.SaveConfigRaw(raw); err != nil {
		t.Fatal(err)
	}
	tag := paths.TeamTag()
	got, err := keyring.Get(config.AppServiceName, "mcp_servers_"+tag)
	if err != nil || got != raw {
		t.Fatalf("MCP config was not stored in the OS keyring: %v", err)
	}
	reopened := mcp.NewManager(paths, config.NewKeystore(paths, true))
	if got, err := reopened.LoadConfigRaw(); err != nil || got != raw {
		t.Fatalf("OS keyring config did not round-trip: %v", err)
	}
	for _, path := range []string{
		filepath.Join(paths.TeamDir(), "mcp_servers.json"),
		filepath.Join(config.SysDir(), "keystore.enc.json"),
	} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("unexpected config file %s: %v", path, err)
		}
	}
}

func TestMCPConfigAndRefresh(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	paths := config.NewPaths(home)
	ks := config.NewKeystore(paths, false)
	if err := ks.Unlock("test password"); err != nil {
		t.Fatal(err)
	}
	manager := mcp.NewManager(paths, ks)
	t.Cleanup(manager.CloseAll)

	legacyPath := filepath.Join(paths.TeamDir(), "mcp_servers.json")
	if err := os.WriteFile(legacyPath, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if raw, err := manager.LoadConfigRaw(); err != nil || raw != "{\n  \"mcpServers\": {}\n}" {
		t.Fatalf("expected an empty config with only a legacy plaintext file present: %q, %v", raw, err)
	}

	marker := filepath.Join(home, "started")
	release := filepath.Join(home, "release")
	const firstServerReply = "%LITERAL%"
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	doc := map[string]any{
		"notes": strings.Repeat("日本語", 70),
		"mcpServers": map[string]mcp.ServerConfig{
			"working-one": {
				Command: exe,
				Args:    []string{"-test.run=^TestMCPStdioHelper$"},
				Env:     map[string]string{"FEDLITE_MCP_TEST_MARKER": marker, "FEDLITE_MCP_TEST_RELEASE": release, "FEDLITE_MCP_TEST_NAME": firstServerReply},
			},
			"working_one": {
				Command: exe,
				Args:    []string{"-test.run=^TestMCPStdioHelper$"},
				Env:     map[string]string{"FEDLITE_MCP_TEST_MARKER": marker + "-two", "FEDLITE_MCP_TEST_RELEASE": release, "FEDLITE_MCP_TEST_NAME": "second"},
			},
			"broken": {Command: filepath.Join(home, "missing-server")},
		},
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.SaveConfigRaw(string(raw)); err != nil {
		t.Fatal(err)
	}
	lockedManager := mcp.NewManager(paths, config.NewKeystore(paths, false))
	if _, err := lockedManager.LoadConfigRaw(); !errors.Is(err, config.ErrKeystoreLocked) {
		t.Fatalf("expected locked keystore error on load: %v", err)
	}
	if err := lockedManager.SaveConfigRaw("{}"); !errors.Is(err, config.ErrKeystoreLocked) {
		t.Fatalf("expected locked keystore error on save: %v", err)
	}
	if err := manager.SaveConfigRaw("{"); err == nil {
		t.Fatal("invalid JSON was accepted")
	}
	reopened := config.NewKeystore(paths, false)
	if err := reopened.Unlock("test password"); err != nil {
		t.Fatal(err)
	}
	if got, err := mcp.NewManager(paths, reopened).LoadConfigRaw(); err != nil || got != string(raw) {
		t.Fatalf("saved JSON did not round-trip: %v", err)
	}
	if disk, err := os.ReadFile(legacyPath); err != nil || string(disk) != "{}" {
		t.Fatalf("unexpected modification of legacy config: %v", err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	result := make(chan error, 1)
	go func() {
		_, err := manager.LoadTools(ctx, true)
		result <- err
	}()
	for {
		if _, err := os.Stat(marker); err == nil {
			break
		}
		select {
		case err := <-result:
			t.Fatalf("server did not start: %v", err)
		case <-ctx.Done():
			t.Fatal("timed out waiting for server to start")
		case <-time.After(10 * time.Millisecond):
		}
	}
	read := make(chan struct{})
	go func() {
		manager.AllTools()
		close(read)
	}()
	select {
	case <-read:
	case <-ctx.Done():
		t.Fatal("reading tools blocked on a server connection")
	}
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := <-result; err == nil || !strings.Contains(err.Error(), "broken") {
		t.Fatalf("expected the failed server to be reported, got %v", err)
	}
	tools := manager.AllTools()
	if len(tools) != 2 || tools[0].ServerName != "working-one" || tools[1].ServerName != "working_one" {
		t.Fatalf("unexpected tools: %v", tools)
	}
	validName := regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)
	for _, tool := range tools {
		if tool.RemoteName != "read" || tool.Name == "read" || !validName.MatchString(tool.Name) {
			t.Fatalf("invalid scoped tool: %s (%s)", tool.Name, tool.RemoteName)
		}
	}
	if tools[0].Name == tools[1].Name {
		t.Fatal("duplicate server tool names mapped to the same ID")
	}
	for index, expected := range []string{firstServerReply, "second"} {
		bound, ok := manager.GetTool(tools[index].Name)
		if !ok {
			t.Fatal("missing bound tool", tools[index].Name)
		}
		if got := bound.Call(ctx, nil); got != expected {
			t.Fatalf("tool %s returned %q, want %q", tools[index].Name, got, expected)
		}
	}

	agent := config.DefaultAgentConfig("test")
	agent.EnabledTools = []string{"read"} // Legacy bare permission belongs to the built-in.
	sessions := session.NewSessionManager(paths, nil, nil, nil)
	registry := func(mode react.OperatingMode) *react.ToolRegistry {
		return react.BuildToolRegistry(paths, ks, nil, nil, nil, agent, mode, manager, nil, sessions, nil, nil)
	}
	check := func(reg *react.ToolRegistry, name string, bound, confirm bool) {
		t.Helper()
		entry, ok := reg.Tool(name)
		if bound && !ok || entry.BoundToLLM != bound || entry.RequiresConfirmation != confirm {
			t.Fatalf("unexpected registry status for %s: bound=%v confirmation=%v", name, entry.BoundToLLM, entry.RequiresConfirmation)
		}
	}
	check(registry(react.ModeFullAuto), tools[0].Name, false, false)
	check(registry(react.ModeFullAuto), tools[1].Name, false, false)
	agent.SetToolPermission(tools[0].Name, config.ToolSafe)
	safe := registry(react.ModeSafe)
	check(safe, "read", true, true)
	check(safe, tools[0].Name, true, true)
	check(safe, tools[1].Name, false, false)
	entry, _ := safe.Tool(tools[0].Name)
	if got := entry.Execute(ctx, nil); got != firstServerReply {
		t.Fatalf("registered tool called the wrong server: %q", got)
	}

	agent.SetToolPermission(tools[0].Name, config.ToolDefault)
	check(registry(react.ModeSafe), tools[0].Name, false, false)
	check(registry(react.ModeSemiAuto), tools[0].Name, true, true)
	agent.DisableAllTools = true
	locked := registry(react.ModeFullAuto)
	check(locked, "read", false, false)
	check(locked, tools[0].Name, false, false)
}

func TestMCPStdioHelper(t *testing.T) {
	marker := os.Getenv("FEDLITE_MCP_TEST_MARKER")
	if marker == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := os.WriteFile(marker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	release := os.Getenv("FEDLITE_MCP_TEST_RELEASE")
	for {
		if _, err := os.Stat(release); err == nil {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("parent did not release the server")
		case <-time.After(10 * time.Millisecond):
		}
	}
	server := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "test-server", Version: "1.0"}, nil)
	sdkmcp.AddTool(server, &sdkmcp.Tool{Name: "read", Description: "Test tool with a name shared by both servers and a built-in"},
		func(context.Context, *sdkmcp.CallToolRequest, struct{}) (*sdkmcp.CallToolResult, struct{}, error) {
			return &sdkmcp.CallToolResult{Content: []sdkmcp.Content{&sdkmcp.TextContent{Text: os.Getenv("FEDLITE_MCP_TEST_NAME")}}}, struct{}{}, nil
		})
	if err := server.Run(ctx, &sdkmcp.StdioTransport{}); err != nil {
		t.Fatal(err)
	}
}
