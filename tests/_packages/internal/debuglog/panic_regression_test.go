package debuglog

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRegressionPanicDiagnostics(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "trace.log")
	if err := os.WriteFile(target, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	path, e := Init(target)
	if e != nil {
		t.Fatal(e)
	}
	defer Close()
	if b, err := os.ReadFile(target + ".prev"); err != nil || string(b) != "old" {
		t.Fatal("rotation failed", err)
	}
	if current, err := Init(filepath.Join(dir, "other")); err != nil || current != path {
		t.Fatal("double init", err)
	}
	SetPhase("test-phase")
	sentinel := errors.New("example failure")
	func() {
		defer func() {
			if recover() != sentinel {
				t.Fatal("panic changed")
			}
		}()
		defer Recover("main-test")
		panic(sentinel)
	}()
	notified := 0
	func() { defer RecoverWorker("worker-test", func() { notified++ }); panic(sentinel) }()
	if notified != 1 {
		t.Fatal("worker cleanup count", notified)
	}
	b, e := os.ReadFile(path)
	if e != nil {
		t.Fatal(e)
	}
	for _, s := range []string{"[test-phase] [PANIC] thread=main-test", "[WORKER PANIC] thread=worker-test", "reason=panic:main-test", "reason=worker_panic:worker-test", "END GOROUTINE DUMP"} {
		if !strings.Contains(string(b), s) {
			t.Fatal(s)
		}
	}
	if CompactErr(nil) != "" || CompactErr(errors.New("one \n two")) != "one two" || CompactErr(errors.New(strings.Repeat("x", 181))) != strings.Repeat("x", 177)+"..." {
		t.Fatal("summary formatting")
	}
}
