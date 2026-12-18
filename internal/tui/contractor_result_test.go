package tui

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/rock-lab/fedlite/internal/contractor"
)

func TestContractorResultUsesCompactStatusAndExpandableOutput(t *testing.T) {
	output := strings.Repeat("report line\n", 30) + "last line"
	wire, _ := json.Marshal(contractor.Snapshot{ID: "contractor-7", State: "completed", Output: output})
	sty := LoadTheme("kitt")
	item := NewToolCallItem(sty, "Rita", "", "contractor_codex", nil, false)
	item.Summary, item.Status = string(wire), ToolStatusSuccess
	compact := item.Render(sty, 100, false)
	expanded := item.Render(sty, 100, true)
	if strings.Contains(compact, "job_id") || strings.Contains(compact, "last line") || !strings.Contains(compact, "contractor-7") {
		t.Fatalf("unexpected compact output %q", compact)
	}
	if !strings.Contains(expanded, "last line") || strings.Contains(expanded, "job_id") {
		t.Fatalf("unexpected expanded output %q", expanded)
	}
}
