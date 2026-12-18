package react

import (
	"context"
	"strings"

	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/contractor"
	"github.com/rock-lab/fedlite/internal/i18n"
	"github.com/rock-lab/fedlite/internal/llm"
	"github.com/rock-lab/fedlite/internal/tools"
)

const (
	backgroundJobTool    = "background_terminal_job"
	backgroundResumeTool = "resume_background_terminal"
	foregroundResumeTool = "resume_terminal_command"
)

// TerminalRuntime lets the registry check live mode and enqueue job events
// without retaining the dispatching turn's context.
type TerminalRuntime struct {
	ContractorNotify func(string, contractor.Event)
	Mode             func() OperatingMode
	Notify           func(tools.BackgroundJobEvent)
	AuthorizeTool    func(string) bool
}

func terminalPolicy(agent config.AgentConfig, mode OperatingMode, tool string) (allowed, confirm bool) {
	permission := agent.ToolPermission(tool)
	var launchTool string
	switch tool {
	case foregroundResumeTool:
		launchTool = "run_terminal_command"
	case backgroundResumeTool:
		launchTool = backgroundJobTool
	}
	if launchTool != "" {
		launch := agent.ToolPermission(launchTool)
		if launch == config.ToolDisabled {
			return false, false
		}
		if launch == config.ToolSafe && permission != config.ToolDisabled {
			permission = config.ToolSafe
		}
	}
	if permission == config.ToolDisabled || (mode == ModeSafe && permission != config.ToolSafe) {
		return false, false
	}
	return true, mode != ModeFullAuto
}

func terminalResumeDefinition(name, idField, description string) llm.ToolDefinition {
	return llm.ToolDefinition{Type: "function", Function: llm.FunctionDefinition{
		Name: name, Description: description,
		Parameters: map[string]any{"type": "object", "required": []string{idField}, "additionalProperties": false, "properties": map[string]any{
			idField:           map[string]any{"type": "string", "description": "Exact terminal ID, for example term_1."},
			"input":           map[string]any{"type": "string", "description": "Text to send to the terminal."},
			"append_newline":  map[string]any{"type": "boolean", "description": "Append a newline to text input (default true)."},
			"send_eof":        map[string]any{"type": "boolean", "description": "Send Ctrl+D (EOF)."},
			"wait_only":       map[string]any{"type": "boolean", "description": "Wait without sending input."},
			"timeout_seconds": map[string]any{"type": "integer", "description": "Quiet timeout before returning control (default 600, range 1–3600)."},
			"ask_user":        map[string]any{"type": "boolean", "description": "Open an input dialog for the user. Use for credentials and personal choices."},
			"prompt":          map[string]any{"type": "string", "description": "Optional dialog text when ask_user=true. Defaults to terminal output."},
			"is_secret":       map[string]any{"type": "boolean", "description": "Mask user input and redact echoes. Automatically enabled for recognized password prompts."},
			"terminate":       map[string]any{"type": "boolean", "description": "Stop the terminal."},
		}},
	}}
}

func terminalResumeOptions(args map[string]any) tools.TerminalResumeOptions {
	opts := tools.TerminalResumeOptions{}
	opts.Input, _ = args["input"].(string)
	opts.Prompt, _ = args["prompt"].(string)
	opts.AppendNewline, _ = strictArgBool(args, "append_newline", true)
	opts.SendEOF, _ = strictArgBool(args, "send_eof", false)
	opts.WaitOnly, _ = strictArgBool(args, "wait_only", false)
	opts.AskUser, _ = strictArgBool(args, "ask_user", false)
	opts.IsSecret, _ = strictArgBool(args, "is_secret", false)
	opts.Terminate, _ = strictArgBool(args, "terminate", false)
	opts.Timeout, _ = parseArgTimeout(args, "timeout_seconds", tools.DefaultTerminalTimeoutSeconds)
	return opts
}

func backgroundJobDefinition() llm.ToolDefinition {
	return llm.ToolDefinition{Type: "function", Function: llm.FunctionDefinition{Name: backgroundJobTool,
		Description: "Manage a terminal job that outlives this turn. Start returns a job ID. Use it for status, logs, input, ask_user, or stop. Natural exit and recognized prompts can schedule a follow-up turn. Use resume_background_terminal to interactively resume or wait on the job.",
		Parameters: map[string]any{"type": "object", "required": []string{"action"}, "additionalProperties": false, "properties": map[string]any{
			"action":  map[string]any{"type": "string", "enum": []string{"start", "status", "logs", "input", "ask_user", "stop"}},
			"command": map[string]any{"type": "string"}, "job_id": map[string]any{"type": "string"}, "input": map[string]any{"type": "string"},
			"append_newline": map[string]any{"type": "boolean", "description": "For input or ask_user. Defaults to true."},
			"prompt":         map[string]any{"type": "string", "description": "Optional dialog text for ask_user."},
			"is_secret":      map[string]any{"type": "boolean", "description": "Request masked entry for ask_user."},
		}}}}
}

func validateBackgroundJobArgs(args map[string]any) bool {
	action, _ := args["action"].(string)
	key := "job_id"
	switch action {
	case "start":
		key = "command"
	case "status", "logs", "input", "ask_user", "stop":
	default:
		return false
	}
	value, ok := args[key].(string)
	if !ok || strings.TrimSpace(value) == "" || (key == "job_id" && !validTermSessionIDRe.MatchString(value)) {
		return false
	}
	if action == "input" {
		if _, ok := args["input"].(string); !ok {
			return false
		}
	}
	for k := range args {
		switch {
		case k == "action" || k == key, action == "input" && k == "input":
		case (action == "input" || action == "ask_user") && k == "append_newline", action == "ask_user" && k == "is_secret":
			if _, ok := args[k].(bool); !ok {
				return false
			}
		case action == "ask_user" && k == "prompt":
			if _, ok := args[k].(string); !ok {
				return false
			}
		default:
			return false
		}
	}
	return true
}

func terminalPermissionError() string {
	return i18n.T("terminal_permission_changed", "Error: Terminal permission changed or the action was cancelled.")
}

func terminalContext(ctx context.Context, owner tools.TerminalOwner) context.Context {
	owner.Worker = tools.TerminalOwnerFrom(ctx).Worker
	return tools.WithTerminalOwner(ctx, owner)
}
