package react

import (
	"fmt"
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/session"
	"github.com/rock-lab/fedlite/internal/store"
	"path/filepath"
	"strings"
	"testing"
)

func TestRegressionToolResultIsolation(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	p := config.NewPaths(t.TempDir())
	ks := config.NewKeystore(p, false)
	db, err := store.Open(filepath.Join(home, "tool.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	sm := session.NewDetachedSession(p, db, session.NewAgentManager(p, ks), nil)
	const output = "cost $15 and literal $HOME"
	id, err := db.InsertToolResult(sm.CurrentSessionID(), "Rita", "read", "{}", output, "2026-03-04", false)
	if err != nil {
		t.Fatal(err)
	}
	other, err := db.InsertToolResult("elsewhere", "Rita", "read", "{}", "different session", "2026-03-04", false)
	if err != nil {
		t.Fatal(err)
	}
	original := fmt.Sprintf(`before <AGENT_INTERCOM_TOOL_RESPONSE agent="Rita" tool="read" id="%d">hidden</AGENT_INTERCOM_TOOL_RESPONSE> after`, id)
	sm.SetHistory("Ada", []session.HistoryMessage{{Role: "human", Content: original}})
	toggle := func(who string, value any) string { return execSetToolResult(db, sm, who, map[string]any{"id": value}) }
	for _, bad := range []any{0, "bad", other} {
		if !strings.Contains(toggle("Rita", bad), "Error") {
			t.Fatal("unexpected update", bad)
		}
	}
	if !strings.Contains(toggle("Ada", id), "cannot") || sm.GetHistory("Ada")[0].Content != original {
		t.Fatal("unauthorized change")
	}
	for _, ids := range []any{int(id), float64(id), []any{int(id), id, float64(other)}} {
		out := execGetToolResult(db, sm, map[string]any{"ids": ids})
		if !strings.Contains(out, output) || strings.Contains(out, "different session") {
			t.Fatal(out)
		}
	}
	if out := toggle("Rita", float64(id)); !strings.Contains(out, "PUBLIC") {
		t.Fatal(out)
	}
	if got := sm.GetHistory("Ada")[0].Content; !strings.Contains(got, output) || !strings.HasSuffix(got, " after") {
		t.Fatal("output changed", got)
	}
	if out := toggle("Rita", int(id)); !strings.Contains(out, "PRIVATE") {
		t.Fatal(out)
	}
	if got := sm.GetHistory("Ada")[0].Content; strings.Contains(got, output) || !strings.Contains(got, "Tool Output Hidden") {
		t.Fatal(got)
	}
}
func TestRegressionContractorArguments(t *testing.T) {
	for _, args := range []map[string]any{
		{"action": "threads"}, {"action": "forget", "resume_ref": "ref"}, {"action": "background", "prompt": "research"}, {"action": "start", "prompt": "research", "timeout_seconds": 300},
		{"action": "resume", "resume_ref": "ref"}, {"action": "interject", "job_id": "id", "prompt": "pause"}, {"action": "output", "job_id": "id", "from": "tail", "offset": 2, "stream": "diagnostic"},
		{"action": "approve", "job_id": "id", "request_id": "one"}, {"action": "input", "job_id": "id", "input": ""}, {"action": "ask_user", "job_id": "id", "prompt": "text", "secret": true}} {
		if err := validateContractorArgs(args); err != "" {
			t.Error(args, err)
		}
		args["unknown"] = "extra"
		if validateContractorArgs(args) == "" {
			t.Fatal("unexpected field", args)
		}
	}
	for _, args := range []map[string]any{
		{"action": "forget"}, {"action": "start", "prompt": " "}, {"action": "start", "prompt": "x", "timeout_seconds": 301}, {"action": "background", "prompt": "x", "timeout_seconds": 2}, {"action": "resume", "resume_ref": "ref", "job_id": "id"}, {"action": "resume", "job_id": "x", "prompt": " "}, {"action": "interject", "job_id": "x"}, {"action": "input", "job_id": "x", "input": true}, {"action": "ask_user", "job_id": "x", "prompt": "a", "secret": "invalid"}, {"action": "ask_user", "job_id": "x"}, {"action": "output", "job_id": "id", "from": "middle"}, {"action": "output", "job_id": "id", "stream": "all"}, {"action": "threads", "job_id": "id"}} {
		if validateContractorArgs(args) == "" {
			t.Error("invalid contractor args accepted", args)
		}
	}
}
