package store

import (
	"path/filepath"
	"sync"
	"testing"
)

func TestClaimScheduleRunAcrossConnections(t *testing.T) {
	path := filepath.Join(t.TempDir(), "team.db")
	first, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	second, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	var workers sync.WaitGroup
	claims := make(chan bool, 2)
	for _, db := range []*DB{first, second} {
		workers.Go(func() {
			claim, err := db.ClaimScheduleRun("weekly", 100)
			if err != nil {
				t.Error(err)
			}
			claims <- claim
		})
	}
	workers.Wait()
	if a, b := <-claims, <-claims; a == b {
		t.Fatalf("one claim must succeed: got %v and %v", a, b)
	}
	if claim, err := first.ClaimScheduleRun("weekly", 200); !claim || err != nil {
		t.Fatalf("next occurrence was blocked: %v", err)
	}
	if claim, err := second.ClaimScheduleRun("weekly", 100); claim || err != nil {
		t.Fatalf("stale occurrence was accepted: %v", err)
	}
}
