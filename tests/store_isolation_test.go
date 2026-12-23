package tests

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/rock-lab/fedlite/internal/llm"
	"github.com/rock-lab/fedlite/internal/sqlitedriver"
	"github.com/rock-lab/fedlite/internal/store"
)

func TestSessionRestoreOnlyClearsItsOwnCheckpoints(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.db")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	reader, err := sql.Open(sqlitedriver.Name, path)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	ids := []string{"s_1_Rita", "s_1_Bob", "s_10_Rita", "sx1_Rita"}
	for i, id := range ids {
		if err := db.PutCheckpoint(id, i+1, []llm.Message{{Role: llm.RoleUser, Content: id}}); err != nil {
			t.Fatal(err)
		}
		// Seed legacy write rows to verify session-scoped cleanup.
		if _, err := reader.Exec(`INSERT INTO writes (thread_id, checkpoint_id, task_id, idx, channel, value) VALUES (?, 'checkpoint', 'task', 0, 'messages', ?)`, id, `"`+id+`"`); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.DeleteSessionCheckpoints("s_1"); err != nil {
		t.Fatal(err)
	}
	for i, id := range ids {
		cp, err := db.GetCheckpoint(id)
		if err != nil {
			t.Fatal(err)
		}
		var count int
		if err := reader.QueryRow("SELECT count(*) FROM writes WHERE thread_id=?", id).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if i < 2 {
			if cp != nil || count != 0 {
				t.Errorf("stale state for %s", id)
			}
		} else if cp == nil || cp.Step != i+1 || len(cp.Messages) != 1 || cp.Messages[0].Content != id || count != 1 {
			t.Errorf("damaged neighboring session %s: %+v, writes %d", id, cp, count)
		}
	}
}

func TestToolResultVisibilityCannotCrossSessions(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "history.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	id, err := db.InsertToolResult("owner", "Rita", "read", "args", "original", "now", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.InsertToolResultIgnore(id, "other", "Bob", "read", "", "overwrite", ""); err != nil {
		t.Fatal(err)
	}
	for _, public := range []bool{true, false} {
		if r, found, err := db.ToggleToolResultVisibility(id, "other"); err != nil || found || r.Output != "" {
			t.Fatalf("foreign toggle: %+v %v", r, err)
		}
		r, found, err := db.ToggleToolResultVisibility(id, "owner")
		if err != nil || !found || r.IsPublic != public || r.Output != "original" {
			t.Fatalf("toggle: %+v %v", r, err)
		}
		if got, ok, err := db.GetToolResult(id, "owner"); err != nil || !ok || got != r {
			t.Fatalf("readback %+v %v", got, err)
		}
		if got, ok, err := db.GetToolResult(id, "other"); err != nil || ok || got.Output != "" {
			t.Fatalf("foreign read %+v %v", got, err)
		}
		if visible, ts, args, ok := db.GetToolResultMeta(id); !ok || visible != public || ts != "now" || args != "args" {
			t.Error("stale visibility metadata")
		}
	}
}

func TestTeamSwitchFailureKeepsOriginalState(t *testing.T) {
	dir := t.TempDir()
	first, second := filepath.Join(dir, "one.db"), filepath.Join(dir, "two.db")
	db, err := store.Open(first)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	const thread = "chat_Rita"
	if err := db.PutCheckpoint(thread, 4, []llm.Message{{Role: llm.RoleUser, Content: "team-one"}}); err != nil {
		t.Fatal(err)
	}
	check := func(want bool) {
		t.Helper()
		got, err := db.GetCheckpoint(thread)
		if err != nil || (got != nil) != want || want && (got.Step != 4 || len(got.Messages) != 1 || got.Messages[0].Content != "team-one") {
			t.Fatalf("wrong team checkpoint: %+v %v", got, err)
		}
	}
	if err := db.Reconnect(second, func() error { return context.Canceled }); !errors.Is(err, context.Canceled) {
		t.Fatalf("lost failure: %v", err)
	}
	check(true)
	if err := db.Reconnect(second, nil); err != nil {
		t.Fatal(err)
	}
	check(false)
	if err := db.PutCheckpoint(thread, 1, nil); err != nil {
		t.Fatal(err)
	}
	if err := db.PurgeCheckpoints(); err != nil {
		t.Fatal(err)
	}
	check(false)
	if err := db.Reconnect(first, nil); err != nil {
		t.Fatal(err)
	}
	check(true)
}

func TestInvalidDatabaseCannotDisplaceWorkingConnection(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "active.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.PutCheckpoint("thread", 2, nil); err != nil {
		t.Fatal(err)
	}
	invalid := filepath.Join(dir, "not-a-database")
	if err := os.WriteFile(invalid, []byte("invalid database"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{invalid, filepath.Join(invalid, "child.db")} {
		if err := db.Reconnect(bad, func() error { t.Fatal("prepared invalid team"); return nil }); err == nil {
			t.Error("switched to invalid team")
		}
		if cp, err := db.GetCheckpoint("thread"); err != nil || cp == nil || cp.Step != 2 {
			t.Errorf("lost checkpoint: %+v %v", cp, err)
		}
	}
}
