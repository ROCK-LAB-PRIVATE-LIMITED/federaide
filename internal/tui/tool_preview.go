package tui

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

func terminalLastLine(summary string) string {
	text := strings.TrimPrefix(safeChatText(summary), "OUTPUT:\n")
	if text == "OUTPUT:" {
		return ""
	}
	if strings.HasPrefix(text, "[TERMINAL PAUSED") {
		_, text, _ = strings.Cut(text, "\nIntermediate Output:\n")
		text, _, _ = strings.Cut(text, "\n\nCall ")
		text, _, _ = strings.Cut(text, "\n\nAvailable Actions:")
	}
	text = strings.TrimRight(text, "\n\r")
	return strings.ReplaceAll(text[strings.LastIndexByte(text, '\n')+1:], "\t", "    ")
}

func (t *ToolCallItem) searchOutcome() string {
	if t.searchCount > 1 {
		return fmt.Sprintf(uiText("search_attempts_summary"), t.searchCount, t.searchOK)
	}
	if t.Status == ToolStatusSuccess {
		return uiText("search_successful")
	}
	return uiText("search_failed")
}

// Combine adjacent completed searches by the same agent without retaining
// their result bodies in the displayed group.
func chatDisplayItem(items []ChatItem, index int) (ChatItem, int) {
	first, ok := items[index].(*ToolCallItem)
	if !ok || first.ToolName != "search_web" || !isChatItemFinalized(first) {
		return items[index], index + 1
	}
	end, successes := index, 0
	for end < len(items) {
		next, ok := items[end].(*ToolCallItem)
		if !ok || next.ToolName != "search_web" || next.AgentName != first.AgentName || !isChatItemFinalized(next) {
			break
		}
		if next.Status == ToolStatusSuccess {
			successes++
		}
		end++
	}
	if end == index+1 {
		return first, end
	}
	group := *first
	group.searchCount, group.searchOK = end-index, successes
	group.Status = ToolStatusSuccess
	if successes < group.searchCount {
		group.Status = ToolStatusError
	}
	group.FinishedAt = items[end-1].(*ToolCallItem).FinishedAt
	group.Summary, group.preview, group.cachedFinalOut, group.overflow = "", "", "", nil
	return &group, end
}

func (m *Model) searchGroupPending(items []ChatItem, current ChatItem, end int) bool {
	tool, ok := current.(*ToolCallItem)
	if !ok || tool.ToolName != "search_web" {
		return false
	}
	if end == len(items) {
		if chat := m.iphoneBackgroundView().chat; chat != nil {
			return !chat.done
		}
		return m.agentTurns[tool.AgentName] != nil
	}
	next, ok := items[end].(*ToolCallItem)
	return ok && next.ToolName == tool.ToolName && next.AgentName == tool.AgentName
}

// Terminal logs already arrive as complete lines. Keep the same live buffer
// for expanded views and select the last line when rendering a compact card.
func (t *ToolCallItem) addTerminalLog(text string) bool {
	if !isTerminalStreamTool(t.ToolName) || t.Status != ToolStatusRunning {
		return false
	}
	if value, ok := strings.CutPrefix(text, "[TERM_WAIT] "); ok {
		if secs, err := strconv.Atoi(strings.TrimSpace(value)); err == nil && secs > 0 {
			t.WaitLabel = uiText("timeout_in")
			t.WaitUntil = time.Now().Add(time.Duration(secs) * time.Second)
		}
		return true
	}
	for _, prefix := range []string{"Running command: ", "Resuming ", "Waiting on ", "Sending EOF "} {
		if strings.HasPrefix(text, prefix) {
			return false
		}
	}
	combined := text
	if t.Summary != "" {
		combined = t.Summary + "\n" + text
	}
	lines := strings.Split(combined, "\n")
	t.Summary = strings.Join(lines[max(0, len(lines)-10):], "\n")
	return true
}
