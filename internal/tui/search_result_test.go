package tui

import (
	"strings"
	"testing"
)

func TestSearchToolRendersOnlyTheOutcomeAtEveryDetailLevel(t *testing.T) {
	previous := iphoneMode.Load()
	t.Cleanup(func() { iphoneMode.Store(previous) })
	sty := LoadTheme("kitt")
	for _, iphone := range []bool{false, true} {
		iphoneMode.Store(iphone)
		for _, tc := range []struct {
			output string
			label  string
		}{
			{"Found results:\nprivate-result-marker", "search_results_sent_to_agent"},
			{"Search failed: private-provider-error", "search_failed"},
		} {
			item := NewToolCallItem(sty, "Rita", "", "search_web", nil, false)
			item.Summary = tc.output
			item.Status = replayToolStatus(item.ToolName, tc.output)
			for _, expanded := range []bool{false, true} {
				view := item.Render(sty, 100, expanded)
				if !strings.Contains(view, uiText(tc.label)) || strings.Contains(view, "private-") {
					t.Fatalf("unexpected search output (iPhone=%v, expanded=%v): %q", iphone, expanded, view)
				}
			}
		}
	}
}
