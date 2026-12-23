package worker

import "testing"

func TestRecover(t *testing.T) {
	calls := 0
	cleanup := func() { calls++ }
	func() { defer Recover(cleanup) }()
	if calls != 0 {
		t.Fatal("cleanup on normal return")
	}
	func() { defer Recover(nil); panic("background task") }()
	func() { defer Recover(cleanup); panic("failed turn") }()
	if calls != 1 {
		t.Fatal("cleanup count", calls)
	}
}
