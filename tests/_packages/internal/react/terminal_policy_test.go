package react

import (
	"testing"

	"github.com/rock-lab/fedlite/internal/config"
)

func TestTerminalResumePolicy(t *testing.T) {
	var agent config.AgentConfig
	if allowed, _ := terminalPolicy(agent, ModeSafe, "resume_terminal_command"); allowed {
		t.Fatal("resume allowed in PLAN without allowlisting")
	}
	agent.SetToolPermission("run_terminal_command", config.ToolSafe)
	if allowed, confirm := terminalPolicy(agent, ModeSafe, "resume_terminal_command"); !allowed || !confirm {
		t.Fatal("resume should require confirmation for state changes")
	}
	agent.SetToolPermission("resume_terminal_command", config.ToolDisabled)
	if allowed, _ := terminalPolicy(agent, ModeFullAuto, "resume_terminal_command"); allowed {
		t.Fatal("disabled tool allowed in EXECUTE")
	}
	if got := validateResumeTerminalArgs(map[string]any{"session_id": "term_5", "wait_only": true, "terminate": true}); got == "" {
		t.Fatal("conflicting actions accepted")
	}
}

func TestBackgroundResumePolicyAndWorkerToolAvailability(t *testing.T) {
	var agent config.AgentConfig
	if allowed, _ := terminalPolicy(agent, ModeSafe, backgroundResumeTool); allowed {
		t.Fatal("background resume allowed in PLAN without allowlisting")
	}
	agent.SetToolPermission(backgroundJobTool, config.ToolSafe)
	for _, mode := range []OperatingMode{ModeSafe, ModeSemiAuto, ModeFullAuto} {
		allowed, confirm := terminalPolicy(agent, mode, backgroundResumeTool)
		if !allowed || confirm != (mode != ModeFullAuto) {
			t.Fatalf("unexpected policy in %s: allowed=%t, confirm=%t", mode, allowed, confirm)
		}
	}
	agent.SetToolPermission(backgroundResumeTool, config.ToolDisabled)
	if allowed, _ := terminalPolicy(agent, ModeFullAuto, backgroundResumeTool); allowed {
		t.Fatal("disabled background resume was allowed")
	}
	agent.SetToolPermission(backgroundResumeTool, config.ToolSafe)
	agent.SetToolPermission(backgroundJobTool, config.ToolDisabled)
	if allowed, _ := terminalPolicy(agent, ModeFullAuto, backgroundResumeTool); allowed {
		t.Fatal("disabled background terminal permission allowed resume")
	}

	reg := &ToolRegistry{entries: make(map[string]ToolEntry)}
	for _, entry := range []ToolEntry{
		{Def: backgroundJobDefinition(), BoundToLLM: true},
		{Def: terminalResumeDefinition(backgroundResumeTool, "job_id", ""), BoundToLLM: true},
	} {
		reg.entries[entry.Def.Function.Name] = entry
		reg.llmDefs = append(reg.llmDefs, entry.Def)
	}
	worker := reg.subagentTools()
	for _, name := range []string{backgroundJobTool, backgroundResumeTool} {
		if entry, ok := worker.Tool(name); !ok || !entry.BoundToLLM {
			t.Fatalf("authorized worker tool %s is unavailable", name)
		}
	}
}

func TestBackgroundTerminalActionArguments(t *testing.T) {
	for _, args := range []map[string]any{
		{"job_id": "term_5", "wait_only": true, "timeout_seconds": 20},
		{"job_id": "term_5", "input": "", "append_newline": true},
		{"job_id": "term_5", "ask_user": true, "is_secret": true, "prompt": "Enter credential"},
		{"job_id": "term_5", "send_eof": true},
		{"job_id": "term_5", "terminate": true},
	} {
		if got := validateTerminalResumeArgs(args, "job_id"); got != "" {
			t.Errorf("valid arguments %+v were rejected: %s", args, got)
		}
	}
	for _, args := range []map[string]any{
		{"session_id": "term_5", "wait_only": true},
		{"job_id": "term_5", "wait_only": true, "send_eof": true},
		{"job_id": "term_5", "input": "value", "is_secret": true},
		{"job_id": "term_5", "wait_only": true, "timeout_seconds": 3601},
	} {
		if got := validateTerminalResumeArgs(args, "job_id"); got == "" {
			t.Errorf("invalid arguments %+v were accepted", args)
		}
	}
	if !validateBackgroundJobArgs(map[string]any{"action": "ask_user", "job_id": "term_5", "prompt": "Enter credential", "is_secret": true}) {
		t.Fatal("background ask_user shortcut rejected explicit secret entry")
	}
	if validateBackgroundJobArgs(map[string]any{"action": "input", "job_id": "term_5", "input": "value", "is_secret": true}) {
		t.Fatal("background input shortcut accepted a secret supplied by the agent")
	}
}
