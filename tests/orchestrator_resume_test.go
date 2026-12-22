package tests

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/orchestrator"
	"github.com/rock-lab/fedlite/internal/session"
	"github.com/rock-lab/fedlite/internal/store"
)

func TestResumeGroupsPeersAndInvalidatesOldTurns(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	p := config.NewPaths(t.TempDir())
	db, err := store.Open(p.DBPath())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	am := session.NewAgentManager(p, config.NewKeystore(p, false))
	sm := session.NewDetachedSession(p, db, am, nil)
	o := &orchestrator.Orchestrator{Paths: p, DB: db, Agents: am, Sessions: sm}
	write := func(dir, file, text string, stamp int64) {
		t.Helper()
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, file+".json")
		if err := os.WriteFile(path, []byte(`[{"role":"human","content":"`+text+`"}]`), 0600); err != nil {
			t.Fatal(err)
		}
		when := time.Unix(stamp, 0)
		if err := os.Chtimes(path, when, when); err != nil {
			t.Fatal(err)
		}
	}
	write(p.SessionsDir(), "sess_1_Ada_Lovelace", "old peer", 100)
	write(p.SessionsDir(), "sess_1_Bob", "latest", 300)
	write(p.NoMemSessionsDir(), "sess_nomem_2_Bob", "private", 200)
	old := sm.Scope()
	if err := o.ResumeLast(3); err == nil || !old.IsCurrent() {
		t.Fatal("invalid offset switched chats or counted peers separately")
	}
	if err := o.ResumeLast(1); err != nil {
		t.Fatal(err)
	}
	if old.IsCurrent() || sm.CurrentSessionID() != "sess_1" || sm.IsNoMemory() {
		t.Fatal("wrong active session")
	}
	old.AppendTargetedUserMessage("Bob", "stale")
	for agent, want := range map[string]string{"Ada Lovelace": "old peer", "Bob": "latest"} {
		if h := sm.GetHistory(agent); len(h) != 1 || h[0].Content != want {
			t.Errorf("%s history %+v", agent, h)
		}
	}
	if err := o.ResumeLast(1); err != nil {
		t.Fatal(err)
	}
	if h := sm.GetHistory("Bob"); !sm.IsNoMemory() || !sm.AffectDisabled() || len(h) != 1 || h[0].Content != "private" || len(sm.GetHistory("Ada Lovelace")) != 0 {
		t.Fatalf("no-memory restore leaked peer history or state: %+v", h)
	}
}
