package mesh

import (
	"archive/zip"
	"bytes"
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
	// A newly published identity must not inherit the old peer's grant.
	if err := ak.SaveIncomingDispatchPolicy(a.TeamDir(), pin, "fixture password", config.IncomingDispatchPolicy{Tools: []string{"read"}}); err != nil {
		t.Fatal(err)
	}
	if err := SetSeed(b, bk, "rotated channel fixture", ""); err != nil {
		t.Fatal(err)
	}
	if !PublishTeamManifest(b, bk, "Review", "About Review", "", "", nil) || !SyncRelayRepo(a, ak, "", nil) {
		t.Fatal("identity refresh")
	}
	rotated, err := ScheduledDispatchFingerprint(a, "Review")
	if err != nil || rotated == pin {
		t.Fatal("rotation did not change peer", err)
	}
	if policy, err := ak.IncomingDispatchPolicy(a.TeamDir(), rotated); err != nil || len(policy.Tools) != 0 {
		t.Fatal("new key inherited prior grant", err)
	}
	if old, err := ak.IncomingDispatchPolicy(a.TeamDir(), pin); err != nil || len(old.Tools) != 1 {
		t.Fatal("original policy changed", err)
	}
	if !UnpublishTeam(b, bk, "Review", "", nil) || !SyncRelayRepo(a, ak, "", nil) {
		t.Fatal("unpublish")
	}
	if _, err := ScheduledDispatchFingerprint(a, "Review"); err == nil {
		t.Fatal("removed peer selectable")
	}
}

func TestDispatchBoundaries(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	for _, s := range []string{"..", ".", "../x", "x/y", "x\\y", ""} {
		if dispatchSegment(s) {
			t.Fatal(s)
		}
	}
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	if _, err := z.Create("../outside"); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := extractDispatch(t.TempDir(), "msg", b.Bytes()); err == nil {
		t.Fatal("accepted unsafe entry")
	}
	m := BundleManifest{FromTeam: "A", TargetTeam: "B", MsgID: "msg_1"}
	if err := recordDispatch(home, m); err != nil {
		t.Fatal(err)
	}
	if err := recordDispatch(home, m); !os.IsExist(err) {
		t.Fatal("repeated dispatch", err)
	}
	m.FromTeam = "C"
	if err := recordDispatch(home, m); err != nil {
		t.Fatal(err)
	}
}

func TestRelayTwoEarlyClones(t *testing.T) {
	base, root := fixtures.GitService(t)
	newTeam := func(name string) (*config.Paths, *config.Keystore) {
		p := config.NewPaths(t.TempDir())
		p.SetTeamDir(filepath.Join(os.Getenv("HOME"), name))
		ks := config.NewKeystore(p, false)
		if err := ks.Unlock("fixture"); err != nil {
			t.Fatal(err)
		}
		if err := SaveRelayRemote(p, ks, base+"/relay.git", "tester", []byte("fixture-only"), ""); err != nil {
			t.Fatal(err)
		}
		if !SyncRelayRepo(p, ks, "", nil) {
			t.Fatal("initial sync", name)
		}
		return p, ks
	}
	t.Setenv("GIT_COMMITTER_DATE", "2026-01-01T00:01:00Z")
	a, ak := newTeam("Terminal")
	t.Setenv("GIT_COMMITTER_DATE", "2026-01-02T00:01:00Z")
	b, bk := newTeam("Mobile")
	if !PublishTeamManifest(a, ak, "Terminal", "Terminal identity", "", "", nil) {
		t.Fatal("first publish")
	}
	if !SyncRelayRepo(b, bk, "", nil) || strings.Join(PeerTeamNames(b, ""), ",") != "Terminal" {
		t.Fatal("missing terminal peer", PeerTeamNames(b, ""))
	}
	if !PublishTeamManifest(b, bk, "Mobile", "Mobile identity", "", "", nil) {
		t.Fatal("second publish")
	}
	if !SyncRelayRepo(a, ak, "", nil) || strings.Join(PeerTeamNames(a, ""), ",") != "Mobile" {
		t.Fatal("missing mobile peer")
	}
	if err := os.Rename(filepath.Join(root, "relay.git"), filepath.Join(root, "offline.git")); err != nil {
		t.Fatal(err)
	}
	if SyncRelayRepo(b, bk, "", nil) {
		t.Fatal("reported success after failed fetch")
	}
}
