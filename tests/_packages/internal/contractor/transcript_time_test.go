package contractor

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLocalTranscriptTimesMatchSessionFiles(t *testing.T) {
	const sessionID = "12345678-1234-1234-1234-123456789abc"
	const otherID = "abcdef12-1234-1234-1234-123456789abc"
	home := t.TempDir()
	t.Setenv("CODEX_HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", home)
	old := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	newer := old.Add(time.Hour)
	thread := Thread{SessionID: sessionID}
	other := Thread{SessionID: otherID}
	file := func(name string, modified time.Time) string {
		t.Helper()
		path := filepath.Join(home, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		// Invalid transcript contents still yield a timestamp through stat.
		if err := os.WriteFile(path, []byte("contents are irrelevant"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, modified, modified); err != nil {
			t.Fatal(err)
		}
		return path
	}
	file("sessions/2026/01/02/rollout-2026-01-02T03-04-05-"+sessionID+".jsonl", old)
	file("archived_sessions/rollout-2026-01-02T04-04-05-"+sessionID+"_"+otherID+".jsonl.zst", newer)
	file("sessions/notes-"+otherID+".jsonl", newer)
	claudePath := file("projects/project/"+sessionID+".jsonl", old)
	// A symlink and an exact-looking filename outside Claude's store must not count.
	_ = os.Symlink(claudePath, filepath.Join(filepath.Dir(claudePath), otherID+".jsonl"))
	file("workspace/"+otherID+".jsonl", newer)
	for _, test := range []struct {
		format string
		want   time.Time
	}{
		{"codex-app-server", newer},
		{"claude-cli", old},
		{"text", time.Time{}},
	} {
		result := LocalTranscriptTimes(t.Context(), test.format, []Thread{thread, other, {SessionID: "../" + sessionID}})
		if !result[thread].Equal(test.want) || len(result) > 1 || !result[other].IsZero() {
			t.Errorf("%s returned the wrong transcript metadata: %v", test.format, result)
		}
	}
}
