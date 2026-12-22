package session

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/store"
	"os"
	"path/filepath"
	"testing"
)

func TestRegressionRestoredPolicy(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	p := config.NewPaths(t.TempDir())
	ks := config.NewKeystore(p, false)
	if err := ks.Unlock("fixture"); err != nil {
		t.Fatal(err)
	}
	am := NewAgentManager(p, ks)
	a := config.DefaultAgentConfig("Rita")
	a.BackupModel = "alternate"
	a.SetToolPermission("save_file", config.ToolDisabled)
	if err := am.SaveAgent(a); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := am.SetBackupProvider(ctx, a.Name, true); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	am.LoadAgents()
	if got, _ := am.GetAgent(a.Name); got.UseBackup {
		t.Fatal("cancelled switch persisted")
	}
	if err := am.SetBackupProvider(t.Context(), a.Name, true); err != nil {
		t.Fatal(err)
	}
	am.LoadAgents()
	if got, _ := am.GetAgent(a.Name); !got.UseBackup || got.ConfiguredToolPermission("save_file") != config.ToolDisabled {
		t.Fatal("provider switch lost policy")
	}
	if err := am.SaveTranslatedBackstories(map[string]BackstoryCacheEntry{"Rita": {}, "Ada": {}}); err != nil {
		t.Fatal(err)
	}
	if err := am.DeleteAgent("Rita"); err != nil {
		t.Fatal(err)
	}
	if err := am.SetBackupProvider(t.Context(), "Rita", false); err == nil {
		t.Fatal("deleted agent revived")
	}
	if cache := am.LoadTranslatedBackstories(); len(cache) != 1 {
		t.Fatal(cache)
	} else if _, ok := cache["Ada"]; !ok {
		t.Fatal("wrong backstory deleted")
	}
	db, err := store.Open(filepath.Join(home, "results.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	sm := NewDetachedSession(p, db, am, nil)
	for _, tc := range []struct {
		dir, id string
		result  int64
	}{{p.SessionsDir(), "sess_001", 14}, {p.NoMemSessionsDir(), "sess_nomem_002", 17}} {
		if err = os.MkdirAll(tc.dir, 0700); err != nil {
			t.Fatal(err)
		}
		records := []HistoryMessage{{Role: "system", ToolOutputs: []ToolOutputRecord{{GlobalID: 12}}}, {Role: "ai", ToolOutputs: []ToolOutputRecord{{GlobalID: tc.result, Name: "read", Content: "fixture text"}}}}
		b, err := json.Marshal(records)
		if err != nil {
			t.Fatal(err)
		}
		for name, body := range map[string][]byte{"invalid.json": nil, "sess_123_bad.json": []byte("{"), tc.id + "_Ada_Smith.json": b} {
			if err = os.WriteFile(filepath.Join(tc.dir, name), body, 0600); err != nil {
				t.Fatal(err)
			}
		}
		sm.SyncAllSessions()
		sm.SyncAllSessions()
		rec, found, err := db.GetToolResult(tc.result, tc.id)
		if err != nil || !found || rec.AgentName != "Ada_Smith" || rec.Output != "fixture text" {
			t.Fatal(rec, found, err)
		}
		if _, found, err = db.GetToolResult(12, tc.id); found || err != nil {
			t.Fatal("system output stored", err)
		}
	}
}
