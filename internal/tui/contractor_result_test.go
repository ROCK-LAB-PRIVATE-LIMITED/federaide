package tui

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/rock-lab/fedlite/internal/contractor"
)

func TestContractorResultUsesCompactStatusAndExpandableOutput(t *testing.T) {
	output := strings.Repeat("report line\n", 30) + "last line"
	age := int64(120)
	wire, _ := json.Marshal(contractor.Snapshot{ID: "contractor-7", State: "completed", Contractor: "research", Harness: "hermes", Output: output, UpdatedSecondsAgo: &age})
	sty := LoadTheme("kitt")
	item := NewToolCallItem(sty, "Rita", "", "contractor_codex", nil, false)
	item.Summary, item.Status = string(wire), ToolStatusSuccess
	compact := item.Render(sty, 100, false)
	expanded := item.Render(sty, 100, true)
	if strings.Contains(compact, "job_id") || !strings.Contains(compact, "last line") || !strings.Contains(compact, "contractor-7") {
		t.Fatalf("unexpected compact output %q", compact)
	}
	if !strings.Contains(expanded, "last line") || strings.Contains(expanded, "job_id") {
		t.Fatalf("unexpected expanded output %q", expanded)
	}
	if !strings.Contains(compact, "Updated 2m ago") || !strings.Contains(compact, "research · Hermes") {
		t.Fatalf("compact report omitted the harness or update age: %q", compact)
	}
}

func TestContractorThreadListShowsKnownAndUnknownActivity(t *testing.T) {
	sty := LoadTheme("kitt")
	item := NewToolCallItem(sty, "Rita", "", "contractor_codex", nil, false)
	item.Status = ToolStatusSuccess
	item.Summary = `[{"resume_ref":"thread-1","folder":"/work","contractor":"research","harness":"claude","updated_seconds_ago":0,"updated_source":"file_mtime"},{"resume_ref":"thread-2","folder":"/old","contractor":"retired"}]`
	result := item.Render(sty, 100, false)
	if !strings.Contains(result, "Updated just now") || !strings.Contains(result, "Estimated from file time") ||
		!strings.Contains(result, "research · Claude Code") || !strings.Contains(result, "retired · Unknown harness") ||
		!strings.Contains(result, "Last update unknown") || strings.Contains(result, "resume_ref") {
		t.Fatalf("unexpected thread list %q", result)
	}
}

func TestInitialContractorApprovalShowsActionFolderAndTaskPreview(t *testing.T) {
	req := confirmReqMsg{agent: "Rita", toolName: "contractor_codex", args: map[string]any{
		"action": "background", "folder": "/work/docs", "prompt": "Write a Markdown report\n" + strings.Repeat("body\n", 20),
	}}
	card := renderConfirmCard(LoadTheme("kitt"), req, 80)
	if strings.Contains(card, "\"prompt\"") || strings.Contains(card, "body\nbody\nbody\nbody") ||
		!strings.Contains(card, "Start contractor in the background") || !strings.Contains(card, "/work/docs") ||
		!strings.Contains(card, "Ctrl+E") {
		t.Fatalf("wrong contractor launch card: %q", card)
	}
	detail := contractorApprovalDetails(req)
	if !strings.Contains(detail, strings.Repeat("body\n", 20)) {
		t.Fatal("full task missing from expanded details")
	}
}

func TestContractorOutputAndApprovalRenderAsPlainText(t *testing.T) {
	sty := LoadTheme("kitt")
	wire, _ := json.Marshal(contractor.Snapshot{ID: "contractor-9", State: "waiting",
		Output: "\x1b[37mreport\x1b[0m", Diagnostic: "\u009d0;old title\u009cdiagnostic",
		Request: &contractor.Request{ID: "prompt", Kind: "input", Prompt: "\x1b[36mWhich report?\x1b[0m"},
	})
	item := NewToolCallItem(sty, "Rita", "", "contractor_codex", nil, false)
	item.Summary, item.Status = string(wire), ToolStatusSuccess
	approval := confirmReqMsg{agent: "Rita", toolName: "contractor_codex", args: map[string]any{
		"job_id": "contractor-9", "request": "\x1b[36mWhich report?\x1b[0m",
	}}
	for _, rendered := range []string{item.Render(sty, 100, true), renderConfirmCard(sty, approval, 100), contractorApprovalDetails(approval)} {
		if strings.Contains(rendered, "\x1b[36m") || strings.Contains(rendered, "old title") ||
			strings.Contains(rendered, "\u009d") || !strings.Contains(rendered, "Which report?") {
			t.Fatalf("unexpected contractor render: %q", rendered)
		}
	}
}

func TestContractorCompactPreviewTruncatesWideLinesWithoutWrapping(t *testing.T) {
	sty := LoadTheme("kitt")
	rows := appendContractorPreview(nil, sty, strings.Repeat("a", 1<<20)+"tail", 20, 3, false)
	if len(rows) != 1 || rows[0].width != 20 || strings.Contains(rows[0].preview(), "tail") {
		t.Fatalf("unexpected compact rows: %d", len(rows))
	}
}
