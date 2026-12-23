package tui

import (
	"context"
	"fmt"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/rock-lab/fedlite/internal/config"
	"os"
	"strings"
	"testing"
)

func TestMCPFixtureProcess(t *testing.T) {
	if len(os.Args) == 0 || os.Args[len(os.Args)-1] != "stdio-fixture" {
		return
	}
	s := sdk.NewServer(&sdk.Implementation{Name: "fixture", Version: "1"}, nil)
	s.AddTool(&sdk.Tool{Name: "echo", Description: "Repeat a fixture", InputSchema: map[string]any{"type": "object", "properties": map[string]any{"text": map[string]any{"type": "string"}}}}, func(ctx context.Context, req *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		raw := string(req.Params.Arguments)
		if strings.Contains(raw, "structured") {
			return &sdk.CallToolResult{StructuredContent: map[string]any{"total": 3}}, nil
		}
		if strings.Contains(raw, "media") {
			return &sdk.CallToolResult{Content: []sdk.Content{
				&sdk.TextContent{Text: "preview"},
				&sdk.ImageContent{MIMEType: "image/png", Data: []byte("abc")},
				&sdk.EmbeddedResource{Resource: &sdk.ResourceContents{URI: "example://text", Text: "description"}},
				&sdk.EmbeddedResource{Resource: &sdk.ResourceContents{URI: "example://picture", MIMEType: "image/jpeg", Blob: []byte("def")}},
				&sdk.EmbeddedResource{Resource: &sdk.ResourceContents{URI: "example://binary", Blob: []byte("ghi")}},
			}}, nil
		}
		return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: raw}}, IsError: strings.Contains(raw, "fail")}, nil
	})
	if err := s.Run(t.Context(), &sdk.StdioTransport{}); err != nil {
		t.Fatal(err)
	}
}
func TestRegressionMCPStdio(t *testing.T) {
	m := regModel(t)
	mgr := m.orch.MCP
	defer mgr.CloseAll()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range []string{"add", "del", "enable", "enable echo", "invalid"} {
		m.toastText = ""
		m.handleMCPCmd(strings.Fields(args))
		if m.toastType != toastWarn || m.toastText == "" {
			t.Fatal(args, m.toastText)
		}
	}
	out := m.handleMCPCmd([]string{"add", "sample", exe, "-test.run=^TestMCPFixtureProcess$", "--", "stdio-fixture"})().(cmdOutputMsg)
	tools := mgr.AllTools()
	if len(tools) != 1 || tools[0].RemoteName != "echo" {
		t.Fatal("discovery", out)
	}
	name := tools[0].Name
	m.handleMCPCmd([]string{"list"})
	if !strings.Contains(m.items[len(m.items)-1].(*SystemLogItem).Text, name) {
		t.Fatal("missing scoped name")
	}
	for _, tc := range []struct {
		cmd        string
		permission config.ToolPermission
	}{{"disable", config.ToolDisabled}, {"enable", config.ToolDefault}, {"safe_allow", config.ToolSafe}, {"safe_remove", config.ToolDefault}, {"disable", config.ToolDisabled}} {
		m.toastText = ""
		m.handleMCPCmd([]string{tc.cmd, name})
		if p := m.orch.ActiveAgent().ConfiguredToolPermission(name); p != tc.permission {
			t.Fatal(tc.cmd, p, m.toastText)
		}
	}
	bound, ok := mgr.GetTool(name)
	if !ok {
		t.Fatal("missing bound tool", name)
	}
	if got := bound.Call(t.Context(), map[string]any{"text": "sample", "optional": nil}); got != `{"text":"sample"}` {
		t.Fatal(got)
	}
	if got := bound.Call(t.Context(), map[string]any{"text": "fail"}); !strings.Contains(got, "MCP Error") {
		t.Fatal(got)
	}
	for input, want := range map[string]string{"structured": `{"total":3}`, "media": "preview\n[ImageBase64: data:image/png;base64,YWJj]\ndescription\n[ImageBase64: data:image/jpeg;base64,ZGVm]\n[Attached Resource: example://binary]"} {
		if got := bound.Call(t.Context(), map[string]any{"text": input}); got != want {
			t.Error(input, got)
		}
	}
	out = m.handleMCPCmd([]string{"reload"})().(cmdOutputMsg)
	if out.text != fmt.Sprintf(uiText("reloaded_d_tools"), 1) {
		t.Fatal(out)
	}
	out = m.handleMCPCmd([]string{"del", "sample"})().(cmdOutputMsg)
	if len(mgr.AllTools()) != 0 || len(mgr.ServerNames()) != 0 {
		t.Fatal(out)
	}
}
