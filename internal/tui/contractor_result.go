package tui

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/contractor"
)

type contractorThreadResult struct {
	config.SavedContractorThread
	Contractor        string `json:"contractor,omitempty"`
	UpdatedSecondsAgo *int64 `json:"updated_seconds_ago,omitempty"`
	UpdatedSource     string `json:"updated_source,omitempty"`
}

func contractorIdentity(name, harness string) string {
	if name == "" && harness == "" {
		return ""
	}
	switch harness {
	case "codex", "claude", "hermes", "acp", "custom":
	default:
		harness = "unknown"
	}
	label := uiText("contractor_harness_" + harness)
	if name == "" || strings.EqualFold(name, label) {
		return label
	}
	return oneLine(contractor.SafeText(name)) + " · " + label
}

func decodeContractorThreads(tool, value string) ([]contractorThreadResult, bool) {
	if !strings.HasPrefix(tool, contractor.Prefix) || !strings.HasPrefix(strings.TrimSpace(value), "[") {
		return nil, false
	}
	var threads []contractorThreadResult
	if json.Unmarshal([]byte(value), &threads) != nil {
		return nil, false
	}
	for _, thread := range threads {
		if thread.Reference == "" || thread.Folder == "" {
			return nil, false
		}
	}
	return threads, true
}

func contractorUpdateLabel(seconds *int64) string {
	if seconds == nil {
		return uiText("contractor_updated_unknown")
	}
	if *seconds <= 0 {
		return uiText("contractor_updated_now")
	}
	age := time.Duration(min(*seconds, int64((1<<63-1)/time.Second))) * time.Second
	label := age.String()
	if age >= time.Minute {
		label = strings.TrimSuffix(age.Truncate(time.Minute).String(), "0s")
		if age.Truncate(time.Minute)%time.Hour == 0 {
			label = strings.TrimSuffix(label, "0m")
		}
	}
	return fmt.Sprintf(uiText("contractor_updated_ago"), label)
}

func contractorThreadLines(sty Styles, threads []contractorThreadResult, width int, expanded bool) []chatLine {
	if len(threads) == 0 {
		return []chatLine{{text: uiText("contractor_no_saved_threads"), style: sty.DialogHint, width: width}}
	}
	var lines []chatLine
	if !expanded && len(threads) > 3 {
		threads = threads[:3]
		lines = append(lines, chatLine{text: uiText("contractor_result_expand"), style: sty.DialogHint, width: width})
	}
	for _, thread := range threads {
		heading := contractorUpdateLabel(thread.UpdatedSecondsAgo)
		if identity := contractorIdentity(thread.Contractor, thread.Harness); identity != "" {
			heading = identity + " · " + heading
		}
		if thread.UpdatedSource == "file_mtime" {
			heading += " · " + uiText("contractor_updated_file_time")
		}
		lines = append(lines, chatLine{text: heading, style: sty.DialogHint, width: width})
		lines = append(lines, chatLine{text: oneLine(contractor.SafeText(thread.Reference)), style: sty.DialogHint, width: width})
		lines = appendContractorPreview(lines, sty, thread.Folder, width, 1, expanded)
	}
	return lines
}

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
	if identity := contractorIdentity(result.Contractor, result.Harness); identity != "" {
		header = identity + " · " + header
	}
	if result.Request != nil {
		header += " · " + fmt.Sprintf(uiText("contractor_result_request"), result.Request.ID)
	}
	if result.UpdatedSecondsAgo != nil {
		header += " · " + contractorUpdateLabel(result.UpdatedSecondsAgo)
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
