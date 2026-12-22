package tui

import (
	"fmt"
	"strings"
	"testing"
)

func TestToolRenderShowsTailAndKeepsExpandedOrder(t *testing.T) {
	sty := LoadTheme("kitt")
	var lines []string
	for i := 1; i <= 24; i++ {
		lines = append(lines, fmt.Sprintf("line %02d", i))
	}
	for _, tool := range []string{"read", "run_terminal_command", "resume_terminal_command", "resume_background_terminal", "background_terminal_job"} {
		item := NewToolCallItem(sty, "Rita", "", tool, nil, false)
		item.Summary = strings.Join(lines, "\n")
		compact := item.Render(sty, 100, false)
		if strings.Contains(compact, "line 01") || !strings.Contains(compact, "line 24") {
			t.Fatalf("wrong active tail for %s: %q", tool, compact)
		}
		if tool != "read" && strings.Contains(compact, "line 23") {
			t.Fatalf("terminal displayed multiple lines: %q", compact)
		}
		item.Status = ToolStatusSuccess
		full := item.Render(sty, 100, true)
		if first, last := strings.Index(full, "line 01"), strings.Index(full, "line 24"); first < 0 || last <= first {
			t.Fatalf("expanded %s changed the result: %q", tool, full)
		}
	}
}

func TestSearchGroupOnlyDisplaysCountsAtEitherLevel(t *testing.T) {
	sty := LoadTheme("kitt")
	var items []ChatItem
	for i := range 4 {
		tool := NewToolCallItem(sty, "Rita", "", "search_web", map[string]any{"query": "private query"}, false)
		tool.Summary, tool.Status = "private result snippet and URL", ToolStatusSuccess
		if i == 1 {
			tool.Status = ToolStatusError
		}
		items = append(items, tool)
	}
	item, end := chatDisplayItem(items, 0)
	if end != 4 {
		t.Fatalf("group consumed %d searches", end)
	}
	for _, expanded := range []bool{false, true} {
		rendered := item.Render(sty, 100, expanded)
		if !strings.Contains(rendered, "4 searches attempted, 3 succeeded") || strings.Contains(rendered, "private") {
			t.Fatalf("wrong search display: %q", rendered)
		}
	}
}

func TestTerminalLastLineIgnoresPauseInstructions(t *testing.T) {
	got := terminalLastLine("[TERMINAL PAUSED — WAITING FOR INPUT OR CONTINUATION]\nIntermediate Output:\nfirst\nlast\n\nCall resume_terminal_command")
	if got != "last" {
		t.Fatalf("last line = %q", got)
	}
}
