package tui

import "testing"

func TestTerminalStatusLikeOutput(t *testing.T) {
	tool := ToolCallItem{ToolName: "run_terminal_command", Status: ToolStatusRunning}
	output := "Running command: failed to open file"
	if !tool.addTerminalLog(output) || tool.Summary != output {
		t.Fatal("actual terminal output should remain visible")
	}
}
