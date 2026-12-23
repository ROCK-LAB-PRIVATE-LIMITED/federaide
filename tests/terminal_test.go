package tests

import (
	"context"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/react"
	"github.com/rock-lab/fedlite/internal/tools"
)

func TestTerminalPasswordEchoIsRedacted(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a POSIX shell")
	}
	t.Setenv("SHELL", "/bin/sh")
	t.Cleanup(tools.CloseAllTerminalSessions)
	dir := t.TempDir()
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()

	const password = "test-fixture-password"
	var logs []string
	logLine := func(line string) {
		logs = append(logs, line)
	}
	out := tools.RunTerminalCommandWithTimeout(ctx, dir, dir,
		`printf 'Password: '; IFS= read -r value; printf 'echoed %s\n' "$value"`, 3*time.Second, logLine)
	_, sessionPart, found := strings.Cut(out, "\nSession ID: ")
	if !found || !strings.Contains(out, "This looks like a password/secret prompt") {
		t.Fatalf("terminal did not pause for a password: %s", out)
	}
	sessionID, _, _ := strings.Cut(sessionPart, "\n")
	out = tools.ResumeForegroundTerminal(ctx, sessionID, tools.TerminalResumeOptions{Input: password, AppendNewline: true, Timeout: time.Second}, logLine, nil)
	if !strings.Contains(out, "requires masked entry") || strings.Contains(out, password) {
		t.Fatalf("foreground accepted direct input for a recognized password prompt: %s", out)
	}
	out = tools.ResumeForegroundTerminal(ctx, sessionID, tools.TerminalResumeOptions{WaitOnly: true, Timeout: 200 * time.Millisecond}, logLine, nil)
	if !strings.Contains(out, "password/secret prompt") {
		t.Fatalf("waiting lost the masked-entry requirement: %s", out)
	}
	var secretPrompt bool
	out = tools.ResumeForegroundTerminal(ctx, sessionID, tools.TerminalResumeOptions{AppendNewline: true, AskUser: true, Prompt: "Enter the requested value", Timeout: 3 * time.Second}, logLine, func(_, _, _ string, isSecret bool) (string, string) {
		secretPrompt = isSecret
		return "send", password
	})

	if !secretPrompt {
		t.Fatal("password was requested as visible input")
	}
	streamed := strings.Join(logs, "\n")
	if strings.Contains(out, password) || strings.Contains(streamed, password) {
		t.Fatal("password was exposed in terminal output")
	}
	if !strings.Contains(out, "echoed [REDACTED]") || !strings.Contains(streamed, "echoed [REDACTED]") {
		t.Fatalf("expected redaction in terminal result and streamed output: %q, %q", out, streamed)
	}
}

type backgroundTerminalHooks struct {
	react.Hooks
	approvals []string
	prompt    func(string, string, bool) (string, string)
}

func (h *backgroundTerminalHooks) ConfirmToolExecution(_ context.Context, _, tool string, _ map[string]any) (bool, string) {
	h.approvals = append(h.approvals, tool)
	return true, ""
}

func (h *backgroundTerminalHooks) RequestTerminalInput(_ context.Context, _, _, id, prompt string, secret bool) (string, string) {
	return h.prompt(id, prompt, secret)
}

func TestBackgroundResumeThroughToolRegistry(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a POSIX shell")
	}
	_, orch, baseHooks := newChatTestModel(t)
	agent := orch.ActiveAgent()
	agent.SetToolPermission("background_terminal_job", config.ToolSafe)
	if err := orch.Agents.SaveAgent(agent); err != nil {
		t.Fatal(err)
	}
	orch.SetMode(react.ModeSafe)
	hooks := &backgroundTerminalHooks{Hooks: baseHooks}
	reg := react.BuildToolRegistry(orch.Paths, orch.Keystore, orch.LLMClient, orch.Pacer, orch.Memory, agent,
		react.ModeSafe, orch.MCP, orch.DB, orch.Sessions, orch.Agents, hooks,
		react.TerminalRuntime{Mode: orch.Mode, Notify: func(tools.BackgroundJobEvent) {}})
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	call := func(name string, args map[string]any) string {
		t.Helper()
		entry, ok := reg.Tool(name)
		if !ok || !entry.BoundToLLM {
			t.Fatalf("%s is unavailable in Safe mode", name)
		}
		return entry.Execute(ctx, args)
	}
	out := call("background_terminal_job", map[string]any{"action": "start", "command": `printf 'Enter value: '; read value; printf 'received:%s\n' "$value"`})
	const prefix = "Background job "
	id, _, ok := strings.Cut(strings.TrimPrefix(out, prefix), " ")
	if !ok || !strings.HasPrefix(id, "term_") {
		t.Fatalf("start returned no job ID: %s", out)
	}
	out = call("resume_background_terminal", map[string]any{"job_id": id, "wait_only": true, "timeout_seconds": 1})
	if !strings.Contains(out, "PAUSED") || len(hooks.approvals) != 1 {
		t.Fatalf("wait unexpectedly required approval or failed: %v / %s", hooks.approvals, out)
	}
	hooks.prompt = func(gotID, prompt string, masked bool) (string, string) {
		if gotID != id || prompt != "Enter a hidden value" || !masked {
			t.Fatalf("unexpected interactive UI request: %q, %q, %t", gotID, prompt, masked)
		}
		return "send", "test-fixture-secret"
	}
	out = call("resume_background_terminal", map[string]any{"job_id": id, "ask_user": true, "is_secret": true, "prompt": "Enter a hidden value", "timeout_seconds": 1})
	if !strings.Contains(out, "received:[REDACTED]") || strings.Contains(out, "test-fixture-secret") {
		t.Fatalf("resume did not use masked entry: %s", out)
	}
	if len(hooks.approvals) != 2 || hooks.approvals[1] != "resume_background_terminal" {
		t.Fatalf("state-changing resume did not require approval: %v", hooks.approvals)
	}
}
