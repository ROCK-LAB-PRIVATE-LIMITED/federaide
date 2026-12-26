package tests

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rock-lab/fedlite/internal/teamgit"
	"github.com/rock-lab/fedlite/tests/_fixtures"
)

// The last stage has no downstream serial turn to incidentally publish its results.
func TestIntercomSyncAfterNestedJoin(t *testing.T) {
	base, _ := fixtures.GitService(t)
	o, calls := intercomFixture(t)
	here, peer := o.Paths.TeamDir(), t.TempDir()
	teamgit.InitTeamGitRepo(peer, o.Keystore, nil)
	for _, dir := range []string{here, peer} {
		if err := teamgit.SaveTeamGitRemote(o.Paths, o.Keystore, base+"/team.git", "tester", []byte("fixture-only"), dir); err != nil {
			t.Fatal(err)
		}
	}
	if err := o.SubmitPrompt("Plan a review"); err != nil {
		t.Fatal(err)
	}
	intercomGroup(t, calls, "Rita")["Rita"].reply <- "first-handoff @@Ada @@Ben check"
	pair := intercomGroup(t, calls, "Ada", "Ben")
	pair["Ada"].reply <- "ada-private @@Cal @@Dan investigate"
	pair["Ben"].reply <- "ben-private"
	children := intercomGroup(t, calls, "Cal", "Dan")
	for _, call := range children {
		assertChatMarkers(t, call.Messages, []string{"ada-private"}, []string{"ben-private"})
	}
	children["Cal"].reply <- "cal-result"
	children["Dan"].reply <- "dan-result"
	review := intercomGroup(t, calls, "Ada")["Ada"]
	assertChatMarkers(t, review.Messages, []string{"cal-result", "dan-result"}, []string{"ben-private"})
	file := filepath.Join(peer, "sessions", o.Sessions.CurrentSessionID()+"_Rita.json")
	readPeer := func(marker string) string {
		t.Helper()
		var detail string
		for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); {
			ok, msg := teamgit.SyncTeamRemote(o.Paths, o.Keystore, nil, "hard-reset-remote", peer, nil)
			detail = msg
			if ok {
				raw, err := os.ReadFile(file)
				if err == nil && json.Valid(raw) && strings.Contains(string(raw), marker) {
					return string(raw)
				}
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatalf("peer missing %s: %s", marker, detail)
		return ""
	}
	if raw := readPeer("first-handoff"); strings.Contains(raw, "ben-private") || strings.Contains(raw, "cal-result") {
		t.Fatal("private branch persisted before join")
	}
	review.reply <- "ada-conclusion"
	waitForChatIdle(t, o)
	raw := readPeer("ben-private")
	for _, marker := range []string{"first-handoff", "ada-private", "cal-result", "dan-result", "ada-conclusion", "ben-private"} {
		if strings.Count(raw, marker) != 1 {
			t.Fatalf("expected exactly one %s in synced history", marker)
		}
	}
}
