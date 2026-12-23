package contractor

import (
	"bufio"
	"strings"
	"testing"
	"time"
)

func TestSafeTextKeepsPlainTextAndStripsWholeSequences(t *testing.T) {
	for _, tc := range []struct{ input, want string }{
		{"\x1b[31mred\x1b[0m\r\nবাংলা\t👩‍💻", "red\nবাংলা\t👩‍💻"},
		{"\u009b34mblue\u009b0m\u009d0;title\u009c!", "blue!"},
		{"before\x1b]0;title\x07after", "beforeafter"},
		{"before\x1bPdata\x1b\\after", "beforeafter"},
		{"before\x1b]0;incomplete", "before"},
		{"\x00x\x08y\x0bz\x7f\u202e\u2069\r", "xyz\n"},
		{"a\xff\x1b[0mb", "ab"},
		{"\x9b32mgreen\x9b0m", "green"},
	} {
		if got := SafeText(tc.input); got != tc.want {
			t.Errorf("SafeText(%q) = %q, want %q", tc.input, got, tc.want)
		} else if SafeText(got) != got {
			t.Errorf("SafeText is not idempotent for %q", got)
		}
	}
}

func TestCodexDisplayTextIsSanitizedBeforeItLeavesTheJob(t *testing.T) {
	var manager Manager
	job, err := manager.Start(t.Context(), helperProfile(t, "codex-display", "codex-app-server"), Owner{}, t.TempDir(), "task", false, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer job.Stop()

	waiting := job.Wait(t.Context(), 5*time.Second)
	if waiting.Request == nil || !strings.Contains(waiting.Request.Prompt, "Which report?") || strings.ContainsAny(waiting.Request.Prompt, "\x1b\x07") ||
		strings.Contains(waiting.Request.Prompt, "[36m") {
		t.Fatalf("unexpected user request: %+v", waiting)
	}
	if err := job.Reply(waiting.Request.ID, "The second report", false, true); err != nil {
		t.Fatal(err)
	}
	finished := job.Wait(t.Context(), 5*time.Second)
	if finished.State != "completed" || finished.Output != "Report ready\nবাংলা 📄" || finished.Diagnostic != "diagnostic\n" {
		t.Fatalf("unexpected result: %+v", finished)
	}
}

func TestProtocolLineLimit(t *testing.T) {
	line := strings.Repeat("x", 8192) + "\n"
	if got, err := readProtocolLine(bufio.NewReader(strings.NewReader(line))); err != nil || string(got) != line {
		t.Fatal("fragmented line", err)
	}
	if got, err := readProtocolLine(bufio.NewReader(strings.NewReader(strings.Repeat("x", 16<<20) + "\n"))); err != bufio.ErrTooLong || got != nil {
		t.Fatal("oversize line", err)
	}
}
