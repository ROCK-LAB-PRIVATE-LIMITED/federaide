package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWindowsAgentTerminalRunsAndResumes(t *testing.T) {
	dir := t.TempDir()
	t.Cleanup(CloseAllTerminalSessions)
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()

	if err := os.WriteFile(filepath.Join(dir, "hello world.txt"), []byte("quoted path worked\r\n"), 0600); err != nil {
		t.Fatal(err)
	}
	out := RunTerminalCommandWithTimeout(ctx, dir, dir, `type "hello world.txt" && echo command completed`, 3*time.Second, nil)
	if !strings.Contains(out, "quoted path worked") || !strings.Contains(out, "command completed") || strings.Contains(out, "EXIT_ERROR") {
		t.Fatalf("command did not execute in the workspace: %s", out)
	}

	script := "@echo off\r\nset /p answer=Enter a value: \r\necho received-%answer%\r\n"
	if err := os.WriteFile(filepath.Join(dir, "read answer.cmd"), []byte(script), 0600); err != nil {
		t.Fatal(err)
	}
	out = RunTerminalCommandWithTimeout(ctx, dir, dir, `"read answer.cmd"`, 3*time.Second, nil)
	_, session, found := strings.Cut(out, "\nSession ID: ")
	if !found || !strings.Contains(out, "Enter a value") {
		t.Fatalf("command did not pause at its prompt: %s", out)
	}
	id, _, _ := strings.Cut(session, "\n")
	out = ResumeForegroundTerminal(ctx, id, TerminalResumeOptions{Input: "test response", AppendNewline: true, Timeout: 3 * time.Second}, nil, nil)
	if !strings.Contains(out, "received-test response") || strings.Contains(out, "EXIT_ERROR") {
		t.Fatalf("command did not receive the reply: %s", out)
	}
}
