package tests

import (
	"strings"
	"testing"

	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/session"
	"github.com/rock-lab/fedlite/internal/store"
)

func TestLiveAndJoiningPeersRespectToolVisibility(t *testing.T) {
	for _, visibility := range []string{"public", "private"} {
		t.Run(visibility, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			gs := config.LoadGlobalSettings()
			gs.ToolResultVisibility = visibility
			if err := config.SaveGlobalSettings(gs); err != nil {
				t.Fatal(err)
			}
			p := config.NewPaths(t.TempDir())
			db, err := store.Open(p.DBPath())
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			am := session.NewAgentManager(p, config.NewKeystore(p, false))
			sm := session.NewDetachedSession(p, db, am, nil)
			sm.SetCurrentSession("sess_nomem_123", map[string][]session.HistoryMessage{"Rita": nil, "Bob": nil})
			sm.AppendTargetedUserMessage("Rita", "targeted-only")
			sm.BroadcastMessage("Rita", "shared-reply", true, []session.ToolOutputRecord{
				{Name: "read_skill", Content: "internal-only"},
				{Name: "read", Content: "report-result", ToolCallID: "read2"},
			}, []session.ToolCallRecord{
				{ID: "read1", Name: "read", Args: map[string]any{"path": "wrong-path"}},
				{ID: "read2", Name: "read", Args: map[string]any{"path": "correct-path"}},
			}, nil)
			owner := sm.GetHistory("Rita")
			if len(owner) != 2 || len(owner[1].ToolOutputs) != 1 {
				t.Fatalf("unexpected sender history: %+v", owner)
			}
			out := owner[1].ToolOutputs[0]
			if out.GlobalID == 0 || !strings.Contains(out.Args, "correct-path") || out.Content != "report-result" {
				t.Fatalf("bad tool correlation %+v", out)
			}
			peer := config.DefaultAgentConfig("Mira")
			sm.JoinConversation("Rita", peer, nil)
			sm.JoinConversation("Rita", peer, nil)
			for _, name := range []string{"Bob", "Mira"} {
				var content string
				for _, msg := range sm.GetHistory(name) {
					if msg.Role != "system" {
						content += msg.Content
					}
				}
				if strings.Count(content, "shared-reply") != 1 || strings.Contains(content, "targeted-only") || strings.Contains(content, "internal-only") || strings.Contains(content, "wrong-path") {
					t.Fatalf("leak or duplicate to %s: %s", name, content)
				}
				if strings.Contains(content, "report-result") != (visibility == "public") || strings.Contains(content, "get_toolresult") != (visibility == "private") {
					t.Errorf("%s has wrong tool visibility: %s", name, content)
				}
			}
		})
	}
}
