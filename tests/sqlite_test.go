package tests

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/rock-lab/fedlite/internal/store"
)

func TestReconnectFailurePreservesCurrentDatabase(t *testing.T) {
	dir := t.TempDir()
	currentPath := filepath.Join(dir, "current.db")
	db, err := store.Open(currentPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.PutCheckpoint("thread", 1, nil); err != nil {
		t.Fatal(err)
	}

	blocked := filepath.Join(dir, "file")
	if err := os.WriteFile(blocked, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	prepareErr := errors.New("prepare failed")
	tests := []struct {
		path    string
		prepare func() error
	}{
		{filepath.Join(blocked, "next.db"), nil},
		{filepath.Join(dir, "next.db"), func() error { return prepareErr }},
	}
	for _, tt := range tests {
		if err := db.Reconnect(tt.path, tt.prepare); err == nil {
			t.Fatal("expected a reconnect error")
		}
		checkpoint, err := db.GetCheckpoint("thread")
		if err != nil || checkpoint == nil || checkpoint.Step != 1 {
			t.Fatalf("previous checkpoint unavailable after reconnect failure: %v, %v", checkpoint, err)
		}
	}
}
