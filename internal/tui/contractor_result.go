package tui

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/rock-lab/fedlite/internal/contractor"
)

func decodeContractorResult(tool, value string) (contractor.Snapshot, bool) {
	var result contractor.Snapshot
	if !strings.HasPrefix(tool, contractor.Prefix) || json.Unmarshal([]byte(value), &result) != nil || result.ID == "" {
		return result, false
	}
	switch result.State {
	case "running", "waiting", "completed", "failed", "cancelled", "timed_out", "permission_unavailable":
		return result, true
	}
	return result, false
}

func contractorResultLines(sty Styles, result contractor.Snapshot, width int, expanded bool) []chatLine {
	label := uiText("contractor_state_" + result.State)
	header := fmt.Sprintf("%s · %s", label, result.ID)
	if result.Request != nil {
		header += " · " + fmt.Sprintf(uiText("contractor_result_request"), result.Request.ID)
	}
	lines := []chatLine{{text: safeChatText(header), style: sty.DialogHint, width: width}}
	if result.Diagnostic != "" && (expanded || result.State != "completed" || result.Page != nil) {
		lines = appendContractorPreview(lines, sty, result.Diagnostic, width, 2, expanded)
	}
	if result.Output != "" {
		lines = appendContractorPreview(lines, sty, result.Output, width, 3, expanded)
	}
	if result.Request != nil && result.Request.Prompt != "" {
		lines = appendContractorPreview(lines, sty, result.Request.Prompt, width, 3, expanded)
	}
	return lines
}

func appendContractorPreview(out []chatLine, sty Styles, text string, width, limit int, expanded bool) []chatLine {
	width = max(1, width)
	style := lipgloss.NewStyle().Foreground(lipgloss.Color(sty.Palette.FgSubtle))
	shown := 0
	for raw := range strings.SplitSeq(strings.TrimSpace(safeChatText(text)), "\n") {
		for _, line := range wrapPlainLine(raw, width) {
			if !expanded && shown >= limit {
				return append(out, chatLine{text: sty.DialogHint.Render(uiText("contractor_result_expand"))})
			}
			out = append(out, chatLine{text: line, style: style, width: width})
			shown++
		}
	}
	return out
}
