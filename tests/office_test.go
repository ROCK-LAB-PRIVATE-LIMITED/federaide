package tests

import (
	"strings"
	"testing"

	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/react"
)

func TestOfficeAgentPermissions(t *testing.T) {
	_, o, _ := newChatTestModel(t)
	agent := o.ActiveAgent()
	registry := func(mode react.OperatingMode) *react.ToolRegistry {
		return react.BuildToolRegistry(o.Paths, o.Keystore, o.LLMClient, o.Pacer, o.Memory, agent, mode, o.MCP, o.DB, o.Sessions, o.Agents, o.Hooks)
	}
	for _, kind := range []string{"docx", "xlsx", "pptx"} {
		agent.SetToolPermission(kind, config.ToolDisabled)
		if e, _ := registry(react.ModeFullAuto).Tool(kind); e.BoundToLLM {
			t.Fatal("disabled tool", kind)
		}
		agent.SetToolPermission(kind, config.ToolDefault)
		if e, _ := registry(react.ModeSafe).Tool(kind); e.BoundToLLM {
			t.Fatal("safe default", kind)
		}
		e, ok := registry(react.ModeSemiAuto).Tool(kind)
		if !ok || !e.BoundToLLM || !e.RequiresConfirmation {
			t.Fatal("missing confirmation", kind)
		}
		op := map[string]any{"op": "paragraph", "text": "Test"}
		if kind == "pptx" {
			op["op"] = "slide"
		}
		if kind == "xlsx" {
			op = map[string]any{"op": "write", "cell": "A1", "rows": []any{[]any{"Test"}}}
		}
		path := "agent." + kind
		msg := e.Execute(t.Context(), map[string]any{"action": "create", "path": path, "operations": []any{op}})
		if !strings.HasPrefix(msg, "Successfully") || !strings.Contains(msg, "Test") {
			t.Fatal(msg)
		}
		read, _ := registry(react.ModeFullAuto).Tool("read")
		if got := read.Execute(t.Context(), map[string]any{"path": path}); !strings.Contains(got, "Test") {
			t.Fatal(kind, got)
		}
		restricted := agent
		restricted.SetToolPermission("read", config.ToolDisabled)
		restrictedWriter, _ := react.BuildToolRegistry(o.Paths, o.Keystore, o.LLMClient, o.Pacer, o.Memory, restricted, react.ModeFullAuto, o.MCP, o.DB, o.Sessions, o.Agents, o.Hooks).Tool(kind)
		args := map[string]any{"feedback": true, "action": "create", "path": "private." + kind, "operations": []any{op}}
		if got := restrictedWriter.Execute(t.Context(), args); got != "Successfully saved private."+kind || args["feedback"] != true {
			t.Fatal(got)
		}

	}
}
