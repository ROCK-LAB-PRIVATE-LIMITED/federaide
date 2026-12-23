//go:build !windows

package tools

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestParallelForegroundTerminalsHaveScopedSessionIDs(t *testing.T) {
	t.Cleanup(CloseAllTerminalSessions)
	dir := t.TempDir()
	owner := TerminalOwner{Team: dir, Conversation: "chat", Agent: "agent"}
	ctx := WithTerminalOwner(context.Background(), owner)
	commands := []string{
		`printf 'Enter first value: '; read value; printf 'first:%s\n' "$value"`,
		`printf 'Enter second value: '; read value; printf 'second:%s\n' "$value"`,
	}
	results := make([]chan string, len(commands))
	for i, command := range commands {
		results[i] = make(chan string, 1)
		go func() {
			results[i] <- RunTerminalCommandWithTimeout(ctx, dir, dir, command, 3*time.Second, nil)
		}()
	}
	ids := make([]string, len(results))
	sessionID := regexp.MustCompile(`term_\d+`)
	for i, result := range results {
		paused := <-result
		ids[i] = sessionID.FindString(paused)
		if ids[i] == "" || !strings.Contains(paused, "PAUSED") {
			t.Errorf("terminal %d should pause: %s", i, paused)
		}
	}
	if t.Failed() || ids[0] == ids[1] {
		t.Fatalf("expected two distinct sessions, got %v", ids)
	}
	resume := func(ctx context.Context, id, input string) string {
		return ResumeForegroundTerminal(ctx, id, TerminalResumeOptions{Input: input, AppendNewline: true, Timeout: 3 * time.Second}, nil, nil)
	}
	for _, other := range []TerminalOwner{
		{Team: dir, Conversation: "chat", Agent: "other"},
		{Team: dir, Conversation: "chat", Agent: "agent", Worker: "worker"},
	} {
		otherCtx := WithTerminalOwner(context.Background(), other)
		if got := resume(otherCtx, ids[0], "wrong"); !strings.Contains(got, "not found") {
			t.Fatalf("%+v resumed another owner's terminal: %s", other, got)
		}
	}
	if got := resume(ctx, ids[1], "two"); !strings.Contains(got, "second:two") {
		t.Fatalf("second session output: %s", got)
	}
	if got := resume(ctx, ids[0], "one"); !strings.Contains(got, "first:one") {
		t.Fatalf("first session output: %s", got)
	}
}

func TestBackgroundJobSurvivesTurnAndNotifies(t *testing.T) {
	t.Cleanup(CloseAllTerminalSessions)
	dir := t.TempDir()
	ownerCtx := WithTerminalOwner(context.Background(), TerminalOwner{Team: dir, Conversation: "chat", Agent: "agent"})
	turn, cancel := context.WithCancel(ownerCtx)
	events := make(chan BackgroundJobEvent, 4)
	id, err := StartBackgroundJob(turn, dir, dir, `printf 'Enter value: '; read value; printf 'job-done:%s\n' "$value"`, func(e BackgroundJobEvent) { events <- e })
	cancel()
	if err != nil {
		t.Fatal(err)
	}
	next := func() BackgroundJobEvent {
		t.Helper()
		select {
		case e := <-events:
			return e
		case <-time.After(5 * time.Second):
			t.Fatal("no job event")
			return BackgroundJobEvent{}
		}
	}
	if e := next(); e.ID != id || !e.NeedsInput {
		t.Fatalf("expected prompt: %+v", e)
	}
	if got := ControlBackgroundJobWithOptions(context.Background(), id, "status", TerminalResumeOptions{}, nil); !strings.Contains(got, "not found") {
		t.Fatalf("unexpected job access: %s", got)
	}
	if got := ControlBackgroundJobWithOptions(ownerCtx, id, "input", TerminalResumeOptions{Input: "answer", AppendNewline: true}, nil); !strings.Contains(got, "Input sent") {
		t.Fatal(got)
	}
	if e := next(); e.ID != id || e.NeedsInput || e.Failed {
		t.Fatalf("expected successful exit: %+v", e)
	}
	if got := ControlBackgroundJobWithOptions(ownerCtx, id, "logs", TerminalResumeOptions{}, nil); !strings.Contains(got, "job-done:answer") {
		t.Fatal(got)
	}
}

func TestTerminalExitedWhilePausedRetainsOutput(t *testing.T) {
	t.Cleanup(CloseAllTerminalSessions)
	ctx := WithTerminalOwner(context.Background(), TerminalOwner{Agent: "retains-output"})
	dir := t.TempDir()
	s, err := startTerminalSession(ctx, dir, dir, `printf 'final result\n'`, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	s.actionMu.Unlock()
	select {
	case <-s.procDone:
	case <-time.After(5 * time.Second):
		t.Fatal("process did not exit")
	}
	if got := RunTerminalCommandWithTimeout(ctx, dir, dir, "printf next", DefaultTerminalTimeoutSeconds*time.Second, nil); !strings.Contains(got, "next") {
		t.Fatal(got)
	}
	got := ResumeForegroundTerminal(ctx, s.id, TerminalResumeOptions{AppendNewline: true, WaitOnly: true, Timeout: time.Second}, nil, nil)
	if !strings.Contains(got, "final result") {
		t.Fatal(got)
	}
}

func TestBackgroundResumeWaitInputAndEOFPreserveLogs(t *testing.T) {
	t.Cleanup(CloseAllTerminalSessions)
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	dir := t.TempDir()
	id, err := StartBackgroundJob(ctx, dir, dir, `printf 'Enter first value: '; IFS= read -r line; printf 'payload:%s\nEnter another value: ' "$line"; IFS= read -r final || printf 'got EOF\n'`, nil)
	if err != nil {
		t.Fatal(err)
	}
	resume := func(opts TerminalResumeOptions, log func(string)) string {
		opts.Timeout = 300 * time.Millisecond
		return ResumeBackgroundTerminal(ctx, id, opts, log, nil)
	}
	out := resume(TerminalResumeOptions{WaitOnly: true}, nil)
	if !strings.Contains(out, "Enter first value:") || !strings.Contains(out, "resume_background_terminal") || !strings.Contains(out, "job_id=") {
		t.Fatalf("background wait did not return the resume instructions: %s", out)
	}
	out = resume(TerminalResumeOptions{Input: "part", AppendNewline: false}, nil)
	if strings.Contains(out, "payload:part") || !strings.Contains(out, "PAUSED") {
		t.Fatalf("input without a newline executed prematurely: %s", out)
	}
	var logs []string
	out = resume(TerminalResumeOptions{Input: " two", AppendNewline: true}, func(line string) { logs = append(logs, line) })
	if !strings.Contains(out, "payload:part two") || !strings.Contains(strings.Join(logs, "\n"), "payload:part two") {
		t.Fatalf("background resume did not return and stream the assembled input: %q / %v", out, logs)
	}
	out = resume(TerminalResumeOptions{SendEOF: true}, nil)
	if !strings.Contains(out, "got EOF") || strings.Contains(out, "EXIT_ERROR") {
		t.Fatalf("background EOF did not reach the terminal: %s", out)
	}
	out = ControlBackgroundJobWithOptions(ctx, id, "logs", TerminalResumeOptions{}, nil)
	if !strings.Contains(out, "payload:part two") || !strings.Contains(out, "got EOF") {
		t.Fatalf("resuming consumed the retained log tail: %s", out)
	}
}

func TestBackgroundWorkerPasswordHandoff(t *testing.T) {
	t.Cleanup(CloseAllTerminalSessions)
	dir := t.TempDir()
	worker := TerminalOwner{Team: dir, Conversation: "chat", Agent: "parent", Worker: "worker"}
	parent := worker
	parent.Worker = ""
	workerCtx := WithTerminalOwner(t.Context(), worker)
	parentCtx := WithTerminalOwner(t.Context(), parent)
	events := make(chan BackgroundJobEvent, 4)
	id, err := StartBackgroundJob(workerCtx, dir, dir, `printf 'Password: '; IFS= read -r value; printf 'echoed:%s\n' "$value"`, func(e BackgroundJobEvent) { events <- e })
	if err != nil {
		t.Fatal(err)
	}
	CloseWorkerTerminals(worker)
	select {
	case event := <-events:
		if !event.NeedsInput || event.ID != id {
			t.Fatalf("expected a prompt event: %+v", event)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("worker's background job did not request input")
	}
	for _, other := range []TerminalOwner{
		{Team: dir, Conversation: "chat", Agent: "parent", Worker: "sibling"},
		{Team: dir, Conversation: "chat", Agent: "other"},
		{Team: dir, Conversation: "different", Agent: "parent"},
	} {
		ctx := WithTerminalOwner(t.Context(), other)
		if got := ResumeBackgroundTerminal(ctx, id, TerminalResumeOptions{Terminate: true}, nil, nil); !strings.Contains(got, "not found") {
			t.Fatalf("resume allowed a different owner: %+v: %s", other, got)
		}
	}
	if got := ResumeForegroundTerminal(parentCtx, id, TerminalResumeOptions{Terminate: true}, nil, nil); !strings.Contains(got, "not found") {
		t.Fatalf("foreground tool accepted a background ID: %s", got)
	}
	if got := ControlBackgroundJobWithOptions(workerCtx, id, "status", TerminalResumeOptions{}, nil); !strings.Contains(got, "running") {
		t.Fatalf("worker lost access to its job: %s", got)
	}
	if got := ControlBackgroundJobWithOptions(parentCtx, id, "input", TerminalResumeOptions{Input: "blocked-legacy-value", AppendNewline: true}, nil); !strings.Contains(got, "requires masked entry") {
		t.Fatalf("legacy background input accepted a password: %s", got)
	}
	if got := ResumeBackgroundTerminal(parentCtx, id, TerminalResumeOptions{Input: "blocked-resume-value", AppendNewline: true}, nil, nil); !strings.Contains(got, "requires masked entry") {
		t.Fatalf("background resume accepted direct password input: %s", got)
	}
	const secret = "fake-review-password"
	opts := TerminalResumeOptions{AskUser: true, AppendNewline: true, Prompt: "Enter the requested value"}
	var stream []string
	got := ResumeBackgroundTerminal(parentCtx, id, opts, func(line string) { stream = append(stream, line) }, func(_, _, prompt string, masked bool) (string, string) {
		if !masked || prompt != opts.Prompt {
			t.Fatalf("expected the custom masked prompt, got %q with masked=%t", prompt, masked)
		}
		return "send", secret
	})
	tail := ControlBackgroundJobWithOptions(parentCtx, id, "logs", TerminalResumeOptions{}, nil)
	for _, output := range []string{got, tail, strings.Join(stream, "\n")} {
		if strings.Contains(output, secret) || strings.Contains(output, "blocked-") || !strings.Contains(output, "echoed:[REDACTED]") {
			t.Fatalf("secret was not redacted: %q", output)
		}
	}
}

func TestBackgroundExplicitMaskAndPromptControls(t *testing.T) {
	t.Cleanup(CloseAllTerminalSessions)
	dir := t.TempDir()
	ctx := t.Context()
	id, err := StartBackgroundJob(ctx, dir, dir, `printf 'Enter a value: '; IFS= read -r value; printf 'echoed:%s\n' "$value"`, nil)
	if err != nil {
		t.Fatal(err)
	}
	opts := TerminalResumeOptions{IsSecret: true, Prompt: "Hidden value", AppendNewline: true}
	ask := func(action, input string) string {
		return ControlBackgroundJobWithOptions(ctx, id, "ask_user", opts, func(_, _, prompt string, masked bool) (string, string) {
			if prompt != opts.Prompt || !masked {
				t.Fatalf("expected explicit secret entry: %q, %t", prompt, masked)
			}
			return action, input
		})
	}
	if got := ask("delegate", ""); !strings.Contains(got, "handed back") {
		t.Fatalf("Tab did not return the prompt to the agent: %s", got)
	}
	opts.AppendNewline = false
	if got := ask("send", "fake-"); !strings.Contains(got, "Input sent") {
		t.Fatalf("explicit secret entry did not send the input: %s", got)
	}
	if got := ControlBackgroundJobWithOptions(ctx, id, "input", TerminalResumeOptions{Input: "unmasked", AppendNewline: true}, nil); !strings.Contains(got, "requires masked entry") {
		t.Fatalf("partial masked input released the prompt to plain input: %s", got)
	}
	opts.AppendNewline = true
	if got := ask("send", "token"); !strings.Contains(got, "Input sent") {
		t.Fatalf("masked entry did not complete the line: %s", got)
	}
	got := ResumeBackgroundTerminal(ctx, id, TerminalResumeOptions{WaitOnly: true, Timeout: time.Second}, nil, nil)
	if !strings.Contains(got, "echoed:[REDACTED][REDACTED]") || strings.Contains(got, "fake-") || strings.Contains(got, "token") {
		t.Fatalf("explicit secret leaked in the resumed result: %s", got)
	}

	id, err = StartBackgroundJob(ctx, dir, dir, "read value", nil)
	if err != nil {
		t.Fatal(err)
	}
	got = ask("abort", "")
	if !strings.Contains(got, "stopped") || strings.Contains(got, "EXIT_ERROR") {
		t.Fatalf("Esc did not stop the background job: %s", got)
	}
	if got := ControlBackgroundJobWithOptions(ctx, id, "status", TerminalResumeOptions{}, nil); !strings.Contains(got, "stopped") {
		t.Fatalf("Esc left the background job running: %s", got)
	}
}

func TestCancellingBackgroundResumeLeavesJobRunning(t *testing.T) {
	t.Cleanup(CloseAllTerminalSessions)
	dir := t.TempDir()
	id, err := StartBackgroundJob(t.Context(), dir, dir, "read value", nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	opts := TerminalResumeOptions{WaitOnly: true, Timeout: time.Second}
	if got := ResumeBackgroundTerminal(ctx, id, opts, nil, nil); !strings.Contains(got, "cancelled") {
		t.Fatalf("wait did not return when cancelled: %s", got)
	}
	if got := ControlBackgroundJobWithOptions(t.Context(), id, "status", TerminalResumeOptions{}, nil); !strings.Contains(got, "running") {
		t.Fatalf("cancelling a wait killed the background job: %s", got)
	}
}

func TestBackgroundNaturalFailureStillNotifies(t *testing.T) {
	t.Cleanup(CloseAllTerminalSessions)
	dir := t.TempDir()
	events := make(chan BackgroundJobEvent, 2)
	id, err := StartBackgroundJob(t.Context(), dir, dir, "exit 7", func(event BackgroundJobEvent) { events <- event })
	if err != nil {
		t.Fatal(err)
	}
	select {
	case event := <-events:
		if event.ID != id || !event.Failed || event.NeedsInput {
			t.Fatalf("natural failure did not produce a failed exit event: %+v", event)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("natural failure did not notify")
	}
	out := ResumeBackgroundTerminal(t.Context(), id, TerminalResumeOptions{WaitOnly: true}, nil, nil)
	if !strings.Contains(out, "EXIT_ERROR: exit status 7") {
		t.Fatalf("resuming the exited job did not return the exit error: %s", out)
	}
}

func TestBackgroundResumeCursorAndLogsKeepFullOutput(t *testing.T) {
	t.Cleanup(CloseAllTerminalSessions)
	dir := t.TempDir()
	id, err := StartBackgroundJob(t.Context(), dir, dir, `printf 'old-output\nEnter value: '; read value; printf '%0100000d\nfinal-output\n' 0`, nil)
	if err != nil {
		t.Fatal(err)
	}
	got := ResumeBackgroundTerminal(t.Context(), id, TerminalResumeOptions{WaitOnly: true, Timeout: time.Second}, nil, nil)
	if !strings.Contains(got, "old-output") {
		t.Fatalf("initial wait missed output: %s", got)
	}
	got = ResumeBackgroundTerminal(t.Context(), id, TerminalResumeOptions{Input: "answer", AppendNewline: true, Timeout: time.Second}, nil, nil)
	if strings.Contains(got, "old-output") || !strings.Contains(got, "final-output") {
		t.Fatalf("resume cursor lost new output from the latest cursor: %.100s (length %d)", got, len(got))
	}
	logs := ControlBackgroundJobWithOptions(t.Context(), id, "logs", TerminalResumeOptions{}, nil)
	if !strings.Contains(logs, "old-output") || !strings.Contains(logs, "final-output") || !strings.Contains(logs, strings.Repeat("0", 100000)) {
		t.Fatalf("incomplete retained logs: %.100s (length %d)", logs, len(logs))
	}
}

func TestAgentTerminalCatOmitsBinaryAndCompletes(t *testing.T) {
	t.Cleanup(CloseAllTerminalSessions)
	dir := t.TempDir()
	f, err := os.Create(filepath.Join(dir, "payload.bin"))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(4 << 20); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	output := RunTerminalCommandWithTimeout(ctx, dir, dir, "cat payload.bin", 3*time.Second, nil)
	if !strings.Contains(output, "Binary terminal output omitted") || strings.Contains(output, "EXIT_ERROR") || len(output) > 300 {
		t.Fatalf("terminal did not finish with a bounded binary notice: %q", output)
	}
}

func TestAgentTerminalContinuousBinaryReturnsControl(t *testing.T) {
	if _, err := os.Stat("/dev/zero"); err != nil {
		t.Skip("/dev/zero unavailable")
	}
	t.Cleanup(CloseAllTerminalSessions)
	dir := t.TempDir()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	output := RunTerminalCommandWithTimeout(ctx, dir, dir, "cat /dev/zero", time.Minute, nil)
	id := regexp.MustCompile(`term_\d+`).FindString(output)
	if id == "" || !strings.Contains(output, "Binary terminal output omitted") || !strings.Contains(output, "PAUSED") {
		t.Fatalf("continuous output did not yield back to the caller: %q", output)
	}
	stopped := ResumeForegroundTerminal(ctx, id, TerminalResumeOptions{Terminate: true, Timeout: time.Second}, nil, nil)
	if !strings.Contains(stopped, "stopped") {
		t.Fatalf("could not stop the paused terminal: %q", stopped)
	}
}

func TestTerminalDoesNotLogCommand(t *testing.T) {
	dir := t.TempDir()
	for _, command := range []string{
		"printf 'ok\\n'",
		"# Error: failed CONFLICT\nprintf 'ok\\n'",
		"# Error: failed CONFLICT\nprintf 'ok\\n'\nexit 1",
	} {
		result := RunTerminalCommandWithTimeout(t.Context(), dir, dir, command, DefaultTerminalTimeoutSeconds*time.Second, func(line string) {
			if strings.Contains(line, "printf") || strings.Contains(line, "CONFLICT") {
				t.Errorf("command leaked into terminal log: %q", line)
			}
		})
		if !strings.Contains(result, "ok") {
			t.Errorf("missing terminal output: %q", result)
		}
	}
}
