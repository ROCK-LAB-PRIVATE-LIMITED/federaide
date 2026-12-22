package react

import (
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/session"
	"github.com/rock-lab/fedlite/internal/store"
	"path/filepath"
	"strings"
	"testing"
)

func TestRegressionInterruptedResults(t *testing.T) {
	calls := []session.ToolCallRecord{{Name: "read", ID: "one"}, {Name: "read", ID: "two"}}
	outputs := []session.ToolOutputRecord{{Name: "read", ToolCallID: "two", Content: "sensitive second result", CompressedContent: "second summary"}}
	hydrate := func() []string {
		h := session.HistoryMessage{Role: "ai", ToolCalls: calls, ToolOutputs: outputs}
		msgs := hydrateMessages([]session.HistoryMessage{h}, false, nil, "Rita")
		if len(msgs) != 3 {
			t.Fatal(len(msgs))
		}
		return []string{msgs[1].Content, msgs[2].Content}
	}
	if got := hydrate(); !strings.Contains(got[0], "interrupted") || got[1] != "second summary" {
		t.Errorf("wrong result for interrupted call %q", got)
	}
	outputs = append(outputs, session.ToolOutputRecord{Name: "read", Content: "legacy first"})
	if got := hydrate(); got[0] != "legacy first" || got[1] != "second summary" {
		t.Errorf("legacy output mismatched %q", got)
	}
	// Some migrated sessions have result IDs but lack the original call ID.
	calls[0].ID = ""
	outputs[1].ToolCallID = "migrated"
	if got := hydrate(); got[0] != "legacy first" || got[1] != "second summary" {
		t.Errorf("lost migrated output %q", got)
	}
	calls[0].ID = "one"
	if got := hydrate(); !strings.Contains(got[0], "interrupted") {
		t.Errorf("used mismatched ID %q", got)
	}
	outputs[1].ToolCallID = ""
	p, ks := regJobPaths(t)
	am := session.NewAgentManager(p, ks)
	a := config.DefaultAgentConfig("Rita")
	if e := am.SaveAgent(a); e != nil {
		t.Fatal(e)
	}
	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	sm := session.NewDetachedSession(p, db, am, nil)
	sm.InitAgentSession(a, []config.AgentConfig{a})
	r := &Runner{paths: p, sm: sm, am: am}
	calls = append(calls, session.ToolCallRecord{Name: "read"}, session.ToolCallRecord{Name: "read"})
	r.healAndSaveAborted(a, "", calls, &outputs, []config.AgentConfig{a})
	if len(outputs) != 4 || outputs[2].ToolCallID != "one" || outputs[3].ToolCallID != "" || !strings.Contains(outputs[3].Content, "aborted") {
		t.Errorf("incomplete repair %+v", outputs)
	}
}
