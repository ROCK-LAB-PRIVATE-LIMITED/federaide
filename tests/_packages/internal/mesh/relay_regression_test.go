package mesh

import (
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/tests/_fixtures"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func regGitService(t *testing.T) (string, string) { return fixtures.GitService(t) }
func TestRegressionLocalRelay(t *testing.T) {
	base, _ := regGitService(t)
	home := os.Getenv("HOME")
	url := base + "/relay.git"
	team := func(name string) (*config.Paths, *config.Keystore) {
		p := config.NewPaths(t.TempDir())
		p.SetTeamDir(filepath.Join(home, name))
		ks := config.NewKeystore(p, false)
		if err := ks.Unlock("fixture password"); err != nil {
			t.Fatal(err)
		}
		if err := SetSeed(p, ks, "local channel fixture", ""); err != nil {
			t.Fatal(err)
		}
		if err := SaveRelayRemote(p, ks, url, "tester", []byte("fixture-only"), ""); err != nil {
			t.Fatal(err)
		}
		if !PublishTeamManifest(p, ks, name, "About "+name, "", "", nil) {
			t.Fatal("publish", name, p.TeamName())
		}
		return p, ks
	}
	a, ak := team("Source")
	b, bk := team("Review")
	if !SyncRelayRepo(a, ak, "", nil) {
		t.Fatal("sync failed")
	}
	if peers := DiscoverPeerTeams(a, ""); !strings.Contains(peers["Review"], "About Review") {
		t.Fatal(peers)
	}
	pin, err := ScheduledDispatchFingerprint(a, "Review")
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{"Source", "Unknown"} {
		if out := SendDispatch(a, ak, target, "hello", nil, "", nil); !strings.Contains(out, "Error") {
			t.Fatal(out)
		}
	}
	if out := SendScheduledDispatch(a, ak, "Review", "draft", pin, func() bool { return false }); strings.Contains(out, "stored") {
		t.Fatal("revoked grant used")
	}
	if out := SendScheduledDispatch(a, ak, "Review", "approved", pin, func() bool { return true }); !strings.Contains(out, "stored") {
		t.Fatal(out)
	}
	msg, err := PollInbox(b, bk, "", nil)
	if err != nil || msg == nil || msg.Instruction != "approved" || msg.SenderTeam != "Source" || msg.Remaining != 0 {
		t.Fatal(msg, err)
	}
	if again, err := PollInbox(b, bk, "", nil); err != nil || again != nil {
		t.Fatal("duplicate delivery", again, err)
	}
	if _, err := PollInbox(a, ak, "", nil); err != nil {
		t.Fatal(err)
	}
	if !UnpublishTeam(b, bk, "Review", "", nil) || !SyncRelayRepo(a, ak, "", nil) {
		t.Fatal("unpublish")
	}
	if _, err := ScheduledDispatchFingerprint(a, "Review"); err == nil {
		t.Fatal("removed peer selectable")
	}
}
