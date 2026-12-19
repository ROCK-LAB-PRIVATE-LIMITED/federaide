package react

import (
	"strings"
	"testing"

	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/session"
	"github.com/rock-lab/fedlite/internal/tools"
)

func TestTerminalOutputVariantsShareLineSettingAndScope(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	settings := config.LoadGlobalSettings()
	if settings.ToolOutputContextLines != 20 {
		t.Fatal("incorrect default line count")
	}
	settings.ToolOutputContextLines = 2
	if err := config.SaveGlobalSettings(settings); err != nil {
		t.Fatal(err)
	}
	owner := tools.TerminalOwner{Team: home, Conversation: "current", Agent: "agent", Worker: "worker"}
	other := owner
	other.Worker = "other"
	longLine := strings.Repeat("界", 40000)
	raw := strings.Join([]string{"start", longLine, "third", "middle", "fifth", "sixth", "last"}, "\n")
	for _, tool := range []string{"run_terminal_command", foregroundResumeTool, backgroundJobTool, backgroundResumeTool} {
		t.Run(tool, func(t *testing.T) {
			if !isTerminalOutputTool(tool) {
				t.Fatal("terminal variant is missing from output paging")
			}
			preview := terminalModelOutput(tool, raw, nil, owner)
			if !strings.HasPrefix(preview, "start\n界") || !strings.Contains(preview, "[line shortened]") ||
				len(preview) >= len(longLine) || !strings.Contains(preview, "\nsixth\nlast\n") || strings.Contains(preview, "middle") {
				t.Fatal("wrong initial excerpt")
			}
			_, hint, ok := strings.Cut(preview, "output_id=\"")
			id, _, _ := strings.Cut(hint, "\"")
			if !ok || id == "" {
				t.Fatal("missing output ID")
			}
			args := map[string]any{"output_id": id, "from": "head", "offset": 4}
			if got := readTerminalOutput(tool, args, owner); got != "start\n"+longLine+"\nthird\nmiddle" {
				t.Fatal("head should return the first four lines")
			}
			args["from"] = "tail"
			if got := readTerminalOutput(tool, args, owner); got != "middle\nfifth\nsixth\nlast" {
				t.Fatal("tail should return the last four lines in order")
			}
			if got := readTerminalOutput(tool, args, other); strings.Contains(got, "middle") {
				t.Fatal("terminal output leaked to another worker")
			}
			delete(args, "offset")
			if got := readTerminalOutput(tool, args, owner); got != "sixth\nlast" {
				t.Fatal("omitting the count should use the configured preview size")
			}
			args["offset"] = 80
			if got := readTerminalOutput(tool, args, owner); got != raw {
				t.Fatal("requesting more lines than exist should return the full result")
			}
			for _, invalid := range []any{0, -1, 1.5} {
				args["offset"] = invalid
				if got := readTerminalOutput(tool, args, owner); !strings.Contains(got, "positive number") {
					t.Fatalf("accepted an invalid line count: %v", invalid)
				}
			}
		})
	}
}

func TestHydrateMessagesPreservesRequestedTerminalLines(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	output := strings.Repeat("requested line\n", 80)
	history := []session.HistoryMessage{{
		Role: "ai",
		ToolCalls: []session.ToolCallRecord{{
			ID: "read-output", Name: "run_terminal_command",
			Args: map[string]any{"output_id": "terminal-output-1", "offset": 80},
		}},
		ToolOutputs: []session.ToolOutputRecord{{
			ToolCallID: "read-output", Name: "run_terminal_command", Content: output,
		}},
	}}
	messages := hydrateMessages(history, false, nil, "")
	if len(messages) != 2 || messages[1].Content != output {
		t.Fatal("chat replay did not preserve the explicitly requested terminal output")
	}
}
