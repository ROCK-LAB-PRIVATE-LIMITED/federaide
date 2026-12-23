package tools

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestBackgroundStopKillsChildAndSuppressesExitEvent(t *testing.T) {
	t.Cleanup(CloseAllTerminalSessions)
	dir := t.TempDir()
	ctx := t.Context()
	// The child ignores a PTY hangup and exits only when the job's process group is stopped.
	s, err := startTerminalSession(ctx, dir, dir, `trap '' HUP; sleep 30 </dev/null >/dev/null 2>&1 & printf 'child=%s\n' "$!"; wait`, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	events := make(chan BackgroundJobEvent, 4)
	go func() {
		defer close(done)
		s.watchBackgroundJob(func(e BackgroundJobEvent) { events <- e })
	}()
	var pid int
	childID := regexp.MustCompile(`child=(\d+)`)
	for end := time.Now().Add(3 * time.Second); pid == 0 && time.Now().Before(end); {
		out := ControlBackgroundJobWithOptions(ctx, s.id, "logs", TerminalResumeOptions{}, nil)
		if match := childID.FindStringSubmatch(out); len(match) > 0 {
			pid, _ = strconv.Atoi(match[1])
		} else {
			time.Sleep(10 * time.Millisecond)
		}
	}
	if pid <= 0 {
		t.Fatal("background fixture did not start a child")
	}
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })

	got := ResumeBackgroundTerminal(ctx, s.id, TerminalResumeOptions{Terminate: true}, nil, nil)
	if !strings.Contains(got, "stopped") || strings.Contains(got, "EXIT_ERROR") {
		t.Fatalf("explicit terminate did not report a stop: %s", got)
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("watcher did not finish after the stop")
	}
	select {
	case event := <-events:
		t.Fatalf("intentional stop emitted a follow-up: %+v", event)
	default:
	}
	childStat := fmt.Sprintf("/proc/%d/stat", pid)
	for end := time.Now().Add(time.Second); time.Now().Before(end); {
		data, err := os.ReadFile(childStat)
		if errors.Is(err, os.ErrNotExist) || strings.Contains(string(data), ") Z ") {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("terminal reported stopped while its child was still running")
}
