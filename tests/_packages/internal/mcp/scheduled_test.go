package mcp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/zalando/go-keyring"
)

func TestScheduledToolChecksLiveDefinitionAndConfiguredConnection(t *testing.T) {
	keyring.MockInit()
	paths := &config.Paths{}
	manager := NewManager(paths, config.NewKeystore(paths, true))
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	transport1, transport2 := sdkmcp.NewInMemoryTransports()
	server := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "fixture", Version: "1"}, nil)
	type input struct {
		Value string `json:"value"`
	}
	add := func(description string) {
		sdkmcp.AddTool(server, &sdkmcp.Tool{Name: "echo", Description: description},
			func(_ context.Context, _ *sdkmcp.CallToolRequest, args input) (*sdkmcp.CallToolResult, any, error) {
				return &sdkmcp.CallToolResult{Content: []sdkmcp.Content{&sdkmcp.TextContent{Text: args.Value}}}, nil, nil
			})
	}
	add("Original tool")
	serverSession, err := server.Connect(ctx, transport1, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer serverSession.Close()
	client := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "test", Version: "1"}, nil)
	clientSession, err := client.Connect(ctx, transport2, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer clientSession.Close()
	cfg := ServerConfig{URL: "https://fixture.test/mcp"}
	save := func(config ServerConfig) {
		t.Helper()
		raw, err := json.Marshal(ServersFile{MCPServers: map[string]ServerConfig{"fixture": config}})
		if err != nil {
			t.Fatal(err)
		}
		if err := manager.SaveConfigRaw(string(raw)); err != nil {
			t.Fatal(err)
		}
	}
	save(cfg)
	discovered, err := listServerTools(ctx, clientSession, "fixture", scheduleServerFingerprint(cfg))
	if err != nil || len(discovered) != 1 {
		t.Fatalf("discovery: %v", err)
	}
	name := discovered[0].Name
	manager.teamDir = paths.TeamDir()
	manager.tools[name] = discovered[0]
	tool, pin, ok := manager.ScheduledTool(ctx, name)
	if !ok || len(pin) != 64 || !strings.Contains(tool.Call(ctx, map[string]any{"value": "approved input"}), "approved input") {
		t.Fatal("approved MCP tool did not execute")
	}
	server.RemoveTools("echo")
	add("Updated tool")
	if _, updated, ok := manager.ScheduledTool(ctx, name); !ok || updated == pin {
		t.Fatal("changing the live tool failed to invalidate the old fingerprint")
	}
	cfg.URL = "https://other-fixture.test/mcp"
	save(cfg)
	if _, _, ok := manager.ScheduledTool(ctx, name); ok {
		t.Fatal("accepted a stale connection after the configured server changed")
	}
}
