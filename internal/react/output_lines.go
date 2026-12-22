package react

import (
	"fmt"
	"strings"
	"sync"

	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/i18n"
	"github.com/rock-lab/fedlite/internal/tools"
)

func outputLinesPerEnd() int { return config.LoadGlobalSettings().ToolOutputContextLines }

func splitOutputLines(value string) []string {
	if value == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(value, "\n"), "\n")
}

func excerptOutputLines(value string, n int) string {
	lines := splitOutputLines(value)
	if len(lines) <= n || len(lines)-n <= n {
		return value
	}
	omitted := i18n.Tf("tool_output_lines_omitted", "… %d lines omitted. Retrieve more from either end.", len(lines)-n-n)
	return strings.Join(lines[:n], "\n") + "\n" + omitted + "\n" + strings.Join(lines[len(lines)-n:], "\n")
}

func outputLinePage(value, from string, offset, n int) (string, int, int) {
	lines := splitOutputLines(value)
	offset = min(offset, len(lines))
	size := min(n, len(lines)-offset)
	next := offset + size
	start, end := offset, next
	if from == "tail" {
		start, end = len(lines)-next, len(lines)-offset
	}
	if next == len(lines) {
		next = 0
	}
	return strings.Join(lines[start:end], "\n"), offset, next
}

func outputOffset(args map[string]any) (int, bool) {
	value, exists := args["offset"]
	if !exists {
		return 0, true
	}
	switch n := value.(type) {
	case float64:
		if n >= 0 && n < float64(int(^uint(0)>>1)) && n == float64(int(n)) {
			return int(n), true
		}
	case int:
		if n >= 0 {
			return n, true
		}
	}
	return 0, false
}

func validOutputDirection(args map[string]any) bool {
	value, exists := args["from"]
	direction, ok := value.(string)
	return !exists || (ok && (direction == "head" || direction == "tail"))
}

func outputDirection(args map[string]any) string {
	if args["from"] == "tail" {
		return "tail"
	}
	return "head"
}

type retainedTerminalOutput struct {
	owner      tools.TerminalOwner
	tool, text string
}

var terminalOutputs struct {
	sync.Mutex
	next  uint64
	items map[string]retainedTerminalOutput
	order []string
}

func isTerminalOutputTool(tool string) bool {
	switch tool {
	case "run_terminal_command", foregroundResumeTool, backgroundJobTool, backgroundResumeTool:
		return true
	}
	return false
}

func boundTerminalLineWidth(text string) string {
	const half = 1024
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		if len(line) > 2*half {
			lines[i] = strings.ToValidUTF8(line[:half], "") + i18n.T("read_line_middle_omitted", " … [line shortened] … ") +
				strings.ToValidUTF8(line[len(line)-half:], "")
		}
	}
	return strings.Join(lines, "\n")
}

func terminalModelOutput(tool, raw string, args map[string]any, owner tools.TerminalOwner) string {
	if _, paging := args["output_id"]; paging {
		return raw
	}
	n := outputLinesPerEnd()
	preview := boundTerminalLineWidth(excerptOutputLines(raw, n))
	if preview == raw {
		return raw
	}
	terminalOutputs.Lock()
	defer terminalOutputs.Unlock()
	if terminalOutputs.items == nil {
		terminalOutputs.items = make(map[string]retainedTerminalOutput)
	}
	if len(terminalOutputs.order) == 64 {
		delete(terminalOutputs.items, terminalOutputs.order[0])
		terminalOutputs.order = terminalOutputs.order[1:]
	}
	terminalOutputs.next++
	id := fmt.Sprintf("terminal-output-%d", terminalOutputs.next)
	terminalOutputs.items[id] = retainedTerminalOutput{owner: owner, tool: tool, text: raw}
	terminalOutputs.order = append(terminalOutputs.order, id)
	return preview + "\n\n" + i18n.Tf("terminal_output_more", "Read more via %s with output_id=%q, from=head or tail, and offset set to the number of lines to return from that end (for example, offset=%d).", tool, id, 2*n)
}

func readTerminalOutput(tool string, args map[string]any, owner tools.TerminalOwner) string {
	id, _ := args["output_id"].(string)
	count, ok := outputOffset(args)
	if _, provided := args["offset"]; !provided {
		count = outputLinesPerEnd()
	}
	invalid := i18n.T("terminal_output_invalid", "Provide a terminal output ID, head or tail, and a positive number of lines in offset.")
	for key := range args {
		if key != "output_id" && key != "from" && key != "offset" {
			return invalid
		}
	}
	if id == "" || !ok || count < 1 || !validOutputDirection(args) {
		return invalid
	}
	terminalOutputs.Lock()
	result, ok := terminalOutputs.items[id]
	terminalOutputs.Unlock()
	if !ok || result.owner != owner || result.tool != tool {
		return i18n.T("terminal_output_missing", "Terminal output is unavailable in this conversation.")
	}
	lines := splitOutputLines(result.text)
	if count >= len(lines) {
		return result.text
	}
	if outputDirection(args) == "tail" {
		return strings.Join(lines[len(lines)-count:], "\n")
	}
	return strings.Join(lines[:count], "\n")
}

type toolPreviewHook interface {
	OnToolPreview(agent, tool, text string)
}

func emitToolPreview(hooks Hooks, agent, tool, text string) {
	if sink, ok := hooks.(toolPreviewHook); ok && tool != "search_web" {
		sink.OnToolPreview(agent, tool, text)
	}
}

func previewTail(text string, lines int) string {
	text = strings.TrimRight(text, "\r\n")
	start := len(text)
	for range lines {
		index := strings.LastIndexByte(text[:start], '\n')
		if index < 0 {
			return text
		}
		start = index
	}
	return text[start+1:]
}

func terminalPreviewBody(text string) string {
	if strings.HasPrefix(text, "[TERMINAL PAUSED") {
		_, text, _ = strings.Cut(text, "\nIntermediate Output:\n")
		text, _, _ = strings.Cut(text, "\n\nCall ")
	}
	text = strings.TrimPrefix(text, "OUTPUT:\n")
	text = strings.TrimRight(text, "\r\n")
	if index := strings.LastIndexByte(text, '\n'); index >= 0 && strings.HasPrefix(text[index+1:], "EXIT_ERROR:") {
		text = text[:index]
	}
	return text
}
