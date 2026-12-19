package tui

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/rock-lab/fedlite/internal/contractor"
)

func decodeContractorResult(tool, value string) (contractor.Snapshot, bool) {
	var result contractor.Snapshot
	if !strings.HasPrefix(tool, contractor.Prefix) || json.Unmarshal([]byte(value), &result) != nil || result.ID == "" {
		return result, false
	}
	switch result.State {
	case "running", "waiting", "completed", "failed", "cancelled", "timed_out", "permission_unavailable", "rate_limited":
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
	lines := []chatLine{{text: oneLine(contractor.SafeText(header)), style: sty.DialogHint, width: width}}
	if result.UsageLimit != nil {
		if reset := result.UsageLimit.ResetAt; reset != nil {
			lines = append(lines, chatLine{text: fmt.Sprintf(uiText("contractor_rate_limit_resets"), reset.Local().Format("2006-01-02 15:04 MST")), style: sty.DialogHint, width: width})
		}
		if result.UsageLimit.NeedsCredits {
			lines = append(lines, chatLine{text: uiText("contractor_rate_limit_credits"), style: sty.DialogHint, width: width})
		}
	}
	if result.ResumeRef != "" && (expanded || result.State == "rate_limited") {
		lines = append(lines, chatLine{text: oneLine(contractor.SafeText(result.ResumeRef)), style: sty.DialogHint, width: width})
	}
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
	text = strings.TrimSpace(contractor.SafeText(text))
	if !expanded {
		lines := strings.Split(text, "\n")
		start := max(0, len(lines)-limit)
		if start > 0 {
			out = append(out, chatLine{text: sty.DialogHint.Render(uiText("contractor_result_expand"))})
		}
		for _, line := range lines[start:] {
			out = append(out, chatLine{text: strings.ReplaceAll(line, "\t", "    "), style: style, width: width})
		}
		return out
	}
	for raw := range strings.SplitSeq(text, "\n") {
		for line := range contractorDisplayRows(raw, width) {
			out = append(out, chatLine{text: line, style: style, width: width})
		}
	}
	return out
}

// Walk wrapped rows lazily so collapsed previews don't wrap the whole response.
func contractorDisplayRows(text string, width int) func(func(string) bool) {
	return func(yield func(string) bool) {
		text := strings.ReplaceAll(text, "\t", "    ")
		start, cells := 0, 0
		for offset := 0; offset < len(text); {
			cluster, size := ansi.FirstGraphemeCluster(text[offset:], ansi.GraphemeWidth)
			if cells+size > width && offset > start {
				if !yield(text[start:offset]) {
					return
				}
				start, cells = offset, 0
			}
			cells += size
			offset += len(cluster)
		}
		yield(text[start:])
	}
}
