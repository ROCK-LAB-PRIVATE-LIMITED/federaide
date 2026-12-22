package contractor

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestContractorProcess(t *testing.T) {
	i := slices.Index(os.Args, "--")
	if i < 0 || len(os.Args) <= i+1 {
		return
	}
	emit := json.NewEncoder(os.Stdout)
	scan := bufio.NewScanner(os.Stdin)
	recv := func() map[string]any {
		var result map[string]any
		if !scan.Scan() || json.Unmarshal(scan.Bytes(), &result) != nil {
			os.Exit(4)
		}
		return result
	}
	reply := func(event any) {
		if emit.Encode(event) != nil {
			os.Exit(5)
		}
	}
	switch os.Args[i+1] {
	case "text":
		dir, _ := os.Getwd()
		_, _ = fmt.Fprintln(os.Stdout, dir)
		_, _ = fmt.Fprint(os.Stdout, os.Args[i+2])
	case "protocol":
		first := recv()
		if first["prompt"] != "task" {
			os.Exit(6)
		}
		reply(map[string]any{"type": "request", "kind": "input", "id": "input", "prompt": "Token", "secret": true})
		input := recv()
		if input["id"] != "input" {
			os.Exit(7)
		}
		reply(map[string]any{"type": "request", "kind": "approval", "id": "approval", "prompt": "Update report"})
		answer := recv()
		if answer["id"] != "approval" || answer["approve"] != true {
			os.Exit(8)
		}
		reply(map[string]any{"type": "result", "text": "done " + input["input"].(string)})
	case "hermes", "hermes-failed":
		reply(map[string]any{"type": "system", "subtype": "init", "session_id": "session"})
		reply(map[string]any{"type": "text", "text": "partial"})
		if os.Args[i+1] == "hermes-failed" {
			reply(map[string]any{"type": "result", "text": "partial", "exit_code": 1, "error": "turn incomplete"})
			os.Exit(1)
		}
		reply(map[string]any{"type": "result", "text": "complete structured answer", "exit_code": 0})
	case "malformed":
		_, _ = fmt.Fprintln(os.Stdout, "broken JSON")
	case "unavailable":
		reply(map[string]any{"type": "request", "kind": "approval", "id": "required", "prompt": "  "})
	case "needs-permission":
		os.Exit(23)
	case "hang":
		time.Sleep(10 * time.Second)
	case "claude-cli", "claude-limit":
		if recv()["request"].(map[string]any)["subtype"] != "initialize" || !slices.Contains(os.Args, "--permission-prompt-tool") {
			os.Exit(31)
		}
		reply(map[string]any{"type": "control_response", "response": map[string]any{"subtype": "success", "request_id": "fedlite-setup"}})
		if recv()["type"] != "user" {
			os.Exit(32)
		}
		reply(map[string]any{"type": "system", "subtype": "init", "session_id": "claude-session"})
		if os.Args[i+1] == "claude-limit" {
			reply(map[string]any{"type": "stream_event", "event": map[string]any{"type": "content_block_delta",
				"delta": map[string]string{"type": "text_delta", "text": "partial work"}}})
			reply(map[string]any{"type": "rate_limit_event", "session_id": "claude-session",
				"rate_limit_info": map[string]any{"status": "rejected", "resetsAt": 1999999999}})
			reply(map[string]any{"type": "result", "subtype": "error_during_execution", "is_error": true, "result": "usage limit"})
			os.Exit(0)
		}
		if !slices.Contains(os.Args, "--resume=claude-session") {
			reply(map[string]any{"type": "control_request", "request_id": "tool-1", "request": map[string]any{
				"subtype": "can_use_tool", "tool_name": "Write", "input": map[string]any{"file_path": "report.md"},
			}})
			response := recv()["response"].(map[string]any)
			if response["request_id"] != "tool-1" || response["response"].(map[string]any)["behavior"] != "allow" {
				os.Exit(33)
			}
		}
		reply(map[string]any{"type": "result", "subtype": "success", "result": "Claude completed", "session_id": "claude-session"})
	case "hermes-acp":
		if recv()["method"] != "initialize" {
			os.Exit(34)
		}
		reply(map[string]any{"jsonrpc": "2.0", "id": 1, "result": map[string]any{
			"protocolVersion": 1, "agentCapabilities": map[string]any{"loadSession": true},
		}})
		setup := recv()
		switch setup["method"] {
		case "session/new":
			reply(map[string]any{"jsonrpc": "2.0", "id": 2, "result": map[string]any{"sessionId": "hermes-session"}})
		case "session/load":
			if setup["params"].(map[string]any)["sessionId"] != "hermes-session" {
				os.Exit(35)
			}
			reply(map[string]any{"jsonrpc": "2.0", "id": 2, "result": map[string]any{}})
		default:
			os.Exit(36)
		}
		if recv()["method"] != "session/prompt" {
			os.Exit(37)
		}
		if setup["method"] == "session/new" {
			reply(map[string]any{"jsonrpc": "2.0", "id": "permit", "method": "session/request_permission", "params": map[string]any{
				"sessionId": "hermes-session", "toolCall": map[string]any{"title": "Write report"},
				"options": []map[string]any{{"kind": "allow_always", "optionId": "permanent"}, {"kind": "allow_once", "optionId": "once"}},
			}})
			if recv()["result"].(map[string]any)["outcome"].(map[string]any)["optionId"] != "once" {
				os.Exit(38)
			}
		}
		reply(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{
			"sessionId": "hermes-session", "update": map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{
				"type": "text", "text": "Hermes completed",
			}},
		}})
		reply(map[string]any{"jsonrpc": "2.0", "id": 3, "result": map[string]any{"stopReason": "end_turn"}})
	case "literal-text", "literal-json":
		kind, expected := os.Args[i+1], os.Args[i+2]
		if len(os.Args) <= i+3 || os.Args[i+3] != "task" {
			os.Exit(50)
		}
		switch kind {
		case "literal-text":
			fmt.Fprint(os.Stderr, "Allow this step? [y/")
			fmt.Fprint(os.Stderr, "N] ")
		case "literal-json":
			fmt.Fprint(os.Stdout, "Proceed? [y/N] ")
		}
		if line, err := bufio.NewReader(os.Stdin).ReadString('\n'); err != nil || line != expected+"\n" {
			os.Exit(51)
		}
		if kind == "literal-text" {
			fmt.Println("finished")
		} else {
			fmt.Println(`{
  "result":"finished"
}`)
		}
	case "stdin-eof":
		body, err := io.ReadAll(os.Stdin)
		if err != nil || string(body) != "task" {
			os.Exit(52)
		}
		fmt.Println("finished")
	case "json-approval":
		if !scan.Scan() || scan.Text() != "task" {
			os.Exit(39)
		}
		reply(map[string]any{"type": "request", "kind": "approval", "id": "custom", "prompt": "Write report"})
		if !scan.Scan() || scan.Text() != "y" {
			os.Exit(40)
		}
		reply(map[string]any{"result": "custom completed"})
	case "codex-steer":
		if recv()["method"] != "initialize" {
			os.Exit(41)
		}
		reply(map[string]any{"id": 1, "result": map[string]any{}})
		if recv()["method"] != "initialized" {
			os.Exit(42)
		}
		thread := recv()
		if thread["method"] == "thread/start" {
			if thread["params"].(map[string]any)["ephemeral"] != false {
				os.Exit(43)
			}
		} else if thread["method"] != "thread/resume" || thread["params"].(map[string]any)["threadId"] != "thread" {
			os.Exit(44)
		}
		reply(map[string]any{"id": 2, "result": map[string]any{"thread": map[string]any{"id": "thread"}}})
		if recv()["method"] != "turn/start" {
			os.Exit(45)
		}
		reply(map[string]any{"id": 3, "result": map[string]any{"turn": map[string]any{"id": "turn"}}})
		if thread["method"] == "thread/start" {
			steer := recv()
			params := steer["params"].(map[string]any)
			if steer["method"] != "turn/steer" || params["expectedTurnId"] != "turn" ||
				params["input"].([]any)[0].(map[string]any)["text"] != "Focus on the test" {
				os.Exit(46)
			}
			reply(map[string]any{"id": steer["id"], "result": map[string]any{"turnId": "turn"}})
		}
		reply(map[string]any{"method": "turn/completed", "params": map[string]any{"threadId": "thread",
			"turn": map[string]any{"id": "turn", "status": "completed"}}})
	case "codex", "codex-write", "codex-display":
		if recv()["method"] != "initialize" {
			os.Exit(9)
		}
		reply(map[string]any{"id": 1, "result": map[string]any{}})
		if recv()["method"] != "initialized" || recv()["method"] != "thread/start" {
			os.Exit(10)
		}
		reply(map[string]any{"id": 2, "result": map[string]any{"thread": map[string]any{"id": "thread"}}})
		if recv()["method"] != "turn/start" {
			os.Exit(11)
		}
		reply(map[string]any{"id": 3, "result": map[string]any{}})
		reply(map[string]any{"method": "turn/started", "params": map[string]any{"threadId": "thread", "turn": map[string]any{"id": "turn"}}})
		if os.Args[i+1] == "codex-display" {
			fmt.Fprintln(os.Stderr, "\x1b[31mdiagnostic\x1b[0m")
			reply(map[string]any{"id": "approval", "method": "item/tool/requestUserInput", "params": map[string]any{
				"threadId": "thread", "turnId": "turn",
				"questions": []map[string]any{{"id": "question", "question": "\x1b[36mWhich report?\x1b[0m"}},
			}})
			if answer := recv(); answer["id"] != "approval" {
				os.Exit(47)
			}
			reply(map[string]any{"method": "item/completed", "params": map[string]any{"threadId": "thread", "turnId": "turn",
				"item": map[string]any{"type": "agentMessage", "text": "\x1b[32mReport ready\x1b[0m\r\nবাংলা 📄"},
			}})
			reply(map[string]any{"method": "turn/completed", "params": map[string]any{"threadId": "thread",
				"turn": map[string]any{"id": "turn", "status": "completed"},
			}})
			os.Exit(0)
		}
		reply(map[string]any{"id": "approval", "method": "item/commandExecution/requestApproval", "params": map[string]any{"threadId": "thread", "turnId": "turn", "command": "echo report " + strings.Repeat("section ", 300000) + "END OF REPORT"}})
		decision, response := "decline", "declined"
		if os.Args[i+1] == "codex-write" {
			decision, response = "accept", "written"
		}
		answer := recv()
		if answer["id"] != "approval" || answer["result"].(map[string]any)["decision"] != decision {
			os.Exit(12)
		}
		if decision == "accept" {
			if os.WriteFile("research.md", []byte("# Research\n"), 0600) != nil {
				os.Exit(13)
			}
		}
		if decision == "accept" {
			reply(map[string]any{"method": "item/completed", "params": map[string]any{
				"threadId": "thread", "turnId": "turn",
				"item": map[string]any{"type": "imageGeneration", "result": strings.Repeat("a", 3<<20)},
			}})
		}
		reply(map[string]any{"method": "item/completed", "params": map[string]any{"threadId": "thread", "turnId": "turn", "item": map[string]any{"type": "agentMessage", "text": response}}})
		reply(map[string]any{"method": "turn/completed", "params": map[string]any{"threadId": "thread", "turn": map[string]any{"id": "turn", "status": "completed"}}})
		time.Sleep(10 * time.Second) // The native server normally keeps running.
	}
	os.Exit(0)
}

func helperProfile(t *testing.T, mode, format string, args ...string) Profile {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return Profile{Name: "test", Executable: exe, Arguments: append([]string{"-test.run=^TestContractorProcess$", "--", mode}, args...), Format: format, TimeoutSeconds: 8}
}

func TestTextPreservesWorkingDirectoryAndLiteralPrompt(t *testing.T) {
	var manager Manager
	p := helperProfile(t, "text", "text", "{prompt}")
	folder := t.TempDir()
	prompt := `spaces, "quotes", $ and ;`
	j, err := manager.Start(t.Context(), p, Owner{}, folder, prompt, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Stop()
	got := j.Wait(t.Context(), 5*time.Second)
	if got.UpdatedAt.IsZero() || got.UpdatedSecondsAgo == nil {
		t.Fatalf("text contractor did not report last activity: %+v", got)
	}
	lines := strings.SplitN(got.Output, "\n", 2)
	resolved, _ := filepath.EvalSymlinks(folder)
	actual, _ := filepath.EvalSymlinks(lines[0])
	if got.State != "completed" || len(lines) != 2 || actual != resolved || lines[1] != prompt {
		t.Fatalf("%+v", got)
	}
}

func TestContractorHarnessNamesAreIndependentOfTheProfileName(t *testing.T) {
	for _, test := range []struct{ format, executable, want string }{
		{"codex-app-server", "company-codex-wrapper", "codex"},
		{"claude-cli", "company-claude-wrapper", "claude"},
		{"acp", "hermes", "hermes"},
		{"acp", "custom-acp", "acp"},
		{"text", "custom-cli", "custom"},
	} {
		profile := Profile{Name: "research", Format: test.format, Executable: test.executable}
		if got := profile.Harness(); got != test.want {
			t.Errorf("%s %s reported %q, want %q", test.format, test.executable, got, test.want)
		}
	}
}

func TestWaitResumeOwnershipAndCallbacks(t *testing.T) {
	var manager Manager
	p := helperProfile(t, "protocol", "protocol")
	owner := Owner{Team: "team", Chat: "first", Agent: "agent", Worker: "worker"}
	events := make(chan Event, 8)
	j, err := manager.Start(t.Context(), p, owner, t.TempDir(), "task", true, func(e Event) { events <- e })
	if err != nil {
		t.Fatal(err)
	}
	defer j.Stop()
	for _, key := range []Owner{{Team: "team", Chat: "second", Agent: "agent"}, {Team: "team", Chat: "first", Agent: "agent", Worker: "another"}} {
		if manager.Find(j.ID, key, p) != nil {
			t.Fatalf("other owner can see the contractor: %+v", key)
		}
	}
	parent := owner
	parent.Worker = ""
	if manager.Find(j.ID, parent, p) != j {
		t.Fatal("owning parent cannot see its worker's detached job")
	}
	changed := p
	changed.TimeoutSeconds++
	if manager.Find(j.ID, owner, changed) != nil {
		t.Fatal("changed profile retained access")
	}
	got := j.Wait(t.Context(), 5*time.Second)
	if got.State != "waiting" || got.Request == nil || !got.Request.Secret {
		t.Fatalf("%+v", got)
	}
	waitingAt := got.UpdatedAt
	if waitingAt.IsZero() || !j.Snapshot().UpdatedAt.Equal(waitingAt) {
		t.Fatal("polling changed the last activity time")
	}
	if err := j.Reply("input", "private", false, false); err == nil {
		t.Fatal("model provided a secret")
	}
	if err := j.Reply("input", "private", false, true); err != nil {
		t.Fatal(err)
	}
	got = j.Wait(t.Context(), 5*time.Second)
	if got.State != "waiting" || got.Request == nil || got.Request.Kind != "approval" {
		t.Fatalf("%+v", got)
	}
	if err := j.Reply("approval", "", true, false); err == nil {
		t.Fatal("model approved a request")
	}
	if err := j.Reply("approval", "", true, true); err != nil {
		t.Fatal(err)
	}
	got = j.Wait(t.Context(), 5*time.Second)
	if got.State != "completed" || got.Output != "done [redacted]" {
		t.Fatalf("%+v", got)
	}
	if !got.UpdatedAt.After(waitingAt) {
		t.Fatal("completion and new output did not advance the last activity time")
	}
	for _, state := range []string{"started", "waiting", "waiting", "completed"} {
		select {
		case event := <-events:
			if event.State != state || event.ID != j.ID {
				t.Fatalf("want %s, got %+v", state, event)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("lost contractor callback")
		}
	}
}

func TestCodexApprovalRoundTrip(t *testing.T) {
	var m Manager
	p := helperProfile(t, "codex", "codex-app-server")
	j, err := m.Start(t.Context(), p, Owner{}, t.TempDir(), "task", false, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Stop()
	first := j.Wait(t.Context(), 5*time.Second)
	if first.State != "waiting" || first.Request == nil || first.Request.Kind != "approval" || !strings.Contains(first.Request.Prompt, "END OF REPORT") {
		t.Fatalf("%+v", first)
	}
	if err := j.Reply(first.Request.ID, "", false, true); err != nil {
		t.Fatal(err)
	}
	if got := j.Wait(t.Context(), 5*time.Second); got.State != "completed" || got.Output != "declined" {
		t.Fatalf("%+v", got)
	}
}

func TestContractorFailsClosedAndCleansUp(t *testing.T) {
	for _, tc := range []struct {
		mode, format, state string
		timeout             int
	}{
		{"malformed", "protocol", "failed", 8},
		{"unavailable", "protocol", "permission_unavailable", 8},
		{"hang", "text", "timed_out", 1},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			p := helperProfile(t, tc.mode, tc.format)
			p.TimeoutSeconds = tc.timeout
			var m Manager
			j, err := m.Start(t.Context(), p, Owner{}, t.TempDir(), "task", false, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer j.Stop()
			if got := j.Wait(t.Context(), 5*time.Second); got.State != tc.state || got.Request != nil {
				t.Fatalf("%+v", got)
			}
		})
	}
	var m Manager
	blocked := helperProfile(t, "needs-permission", "text")
	blocked.PermissionExitCode = 23
	denied, err := m.Start(t.Context(), blocked, Owner{}, t.TempDir(), "task", false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := denied.Wait(t.Context(), 5*time.Second); got.State != "permission_unavailable" {
		t.Fatalf("%+v", got)
	}
	p := helperProfile(t, "hang", "text")
	j, err := m.Start(t.Context(), p, Owner{Chat: "chat"}, t.TempDir(), "task", false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := j.Wait(t.Context(), time.Millisecond); got.State != "running" {
		t.Fatalf("%+v", got)
	}
	m.Close(func(owner Owner, _ bool) bool { return owner.Chat == "chat" })
	if got := j.Wait(t.Context(), 5*time.Second); got.State != "cancelled" {
		t.Fatalf("%+v", got)
	}
}

func TestApprovedFolderRejectsSymlinkEscape(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(dir, "shortcut")); err != nil {
		t.Skip(err)
	}
	if _, err := ResolveFolder(dir, "shortcut"); err == nil {
		t.Fatal("accepted an out-of-scope working directory")
	}
}

func TestCodexLongApprovalCanCompleteFileTask(t *testing.T) {
	var m Manager
	p := helperProfile(t, "codex-write", "codex-app-server")
	folder := t.TempDir()
	j, err := m.Start(t.Context(), p, Owner{}, folder, "write a report", false, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Stop()
	waiting := j.Wait(t.Context(), 5*time.Second)
	if waiting.State != "waiting" || waiting.Request == nil {
		t.Fatalf("%+v", waiting)
	}
	if _, err := os.Stat(filepath.Join(folder, "research.md")); !os.IsNotExist(err) {
		t.Fatal("file appeared before approval")
	}
	if err := j.Reply(waiting.Request.ID, "", true, false); err == nil {
		t.Fatal("agent approved the request")
	}
	if err := j.Reply(waiting.Request.ID, "", true, true); err != nil {
		t.Fatal(err)
	}
	if result := j.Wait(t.Context(), 5*time.Second); result.State != "completed" {
		t.Fatalf("%+v", result)
	}
	content, err := os.ReadFile(filepath.Join(folder, "research.md"))
	if err != nil || string(content) != "# Research\n" {
		t.Fatalf("%q %v", content, err)
	}
}

func TestHermesUsesTerminalJSONLEvent(t *testing.T) {
	for _, tc := range []struct{ mode, state, output string }{
		{"hermes", "completed", "complete structured answer"},
		{"hermes-failed", "failed", "partial"},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			var m Manager
			p := helperProfile(t, tc.mode, "hermes")
			j, err := m.Start(t.Context(), p, Owner{}, t.TempDir(), "task", false, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer j.Stop()
			if got := j.Wait(t.Context(), 5*time.Second); got.State != tc.state || got.Output != tc.output {
				t.Fatalf("%+v", got)
			}
		})
	}
}

func TestStopApprovalPolicyNeverSendsApproval(t *testing.T) {
	var manager Manager
	profile := helperProfile(t, "codex-write", "codex-app-server")
	profile.ApprovalMode = ApprovalStop
	folder := t.TempDir()
	job, err := manager.Start(t.Context(), profile, Owner{}, folder, "write", false, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer job.Stop()
	result := job.Wait(t.Context(), 5*time.Second)
	if result.State != "permission_unavailable" || result.Request != nil || !strings.Contains(result.Diagnostic, "profile stops") {
		t.Fatalf("%+v", result)
	}
	if _, err := os.Stat(filepath.Join(folder, "research.md")); !os.IsNotExist(err) {
		t.Fatal("contractor wrote a file under the stop policy")
	}
}

func TestNativeContractorStreamApprovalAndResume(t *testing.T) {
	for _, fixture := range []struct{ helper, format, output string }{
		{"claude-cli", "claude-cli", "Claude completed"},
		{"hermes-acp", "acp", "Hermes completed"},
	} {
		t.Run(fixture.format, func(t *testing.T) {
			var manager Manager
			profile := helperProfile(t, fixture.helper, fixture.format)
			owner := Owner{Team: "team", Chat: "chat", Agent: "agent"}
			job, err := manager.Start(t.Context(), profile, owner, t.TempDir(), "task", false, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer job.Stop()
			result := job.Wait(t.Context(), 3*time.Second)
			if result.State != "waiting" || result.Request == nil || result.Request.Kind != "approval" {
				t.Fatalf("approval not surfaced: %+v", result)
			}
			release, ok := job.ClaimRequest(result.Request.ID)
			if !ok {
				t.Fatal("could not claim approval")
			}
			if _, ok := job.ClaimRequest(result.Request.ID); ok {
				t.Fatal("duplicate claim")
			}
			if err := job.Reply(result.Request.ID, "", true, false); err == nil {
				t.Fatal("model answered a protected request")
			}
			if err := job.Reply(result.Request.ID, "", true, true); err != nil {
				t.Fatal(err)
			}
			release()
			result = job.Wait(t.Context(), 3*time.Second)
			if result.State != "completed" || result.Output != fixture.output || !result.CanResume {
				t.Fatalf("wrong completion: %+v", result)
			}
			foreign := owner
			foreign.Chat = "another-chat"
			if manager.Find(job.ID, foreign, profile) != nil {
				t.Fatal("native session escaped its chat")
			}
			followup, err := manager.Resume(t.Context(), job, "continue", nil)
			if err != nil {
				t.Fatal(err)
			}
			defer followup.Stop()
			if result := followup.Wait(t.Context(), 3*time.Second); result.State != "completed" {
				t.Fatalf("wrong resume result: %+v", result)
			}
			if _, err := manager.Resume(t.Context(), job, "duplicate", nil); err == nil {
				t.Fatal("stale job forked the native session")
			}
		})
	}
}

func TestCodexInterjectsAndResumesInTheOriginalChat(t *testing.T) {
	var manager Manager
	profile := helperProfile(t, "codex-steer", "codex-app-server")
	job, err := manager.Start(t.Context(), profile, Owner{Chat: "chat"}, t.TempDir(), "task", false, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer job.Stop()
	deadline := time.Now().Add(3 * time.Second)
	for !job.Snapshot().CanInterject && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if err := job.Interject(t.Context(), "Focus on the test"); err != nil {
		t.Fatal(err)
	}
	if result := job.Wait(t.Context(), 3*time.Second); result.State != "completed" || !result.CanResume {
		t.Fatalf("wrong completion: %+v", result)
	}
	followup, err := manager.Resume(t.Context(), job, "continue", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer followup.Stop()
	if result := followup.Wait(t.Context(), 3*time.Second); result.State != "completed" {
		t.Fatalf("wrong resume result: %+v", result)
	}
}

func TestCustomJSONApprovalWritesTheConfiguredLine(t *testing.T) {
	var manager Manager
	profile := helperProfile(t, "json-approval", "json")
	profile.ApprovalReply, profile.DenialReply = "y", "n"
	job, err := manager.Start(t.Context(), profile, Owner{Chat: "chat"}, t.TempDir(), "task", false, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer job.Stop()
	result := job.Wait(t.Context(), 3*time.Second)
	if result.Request == nil || result.Request.Kind != "approval" {
		t.Fatalf("wrong request: %+v", result)
	}
	if err := job.Reply(result.Request.ID, "", true, true); err != nil {
		t.Fatal(err)
	}
	if result := job.Wait(t.Context(), 3*time.Second); result.State != "completed" || !strings.Contains(result.Output, "custom completed") {
		t.Fatalf("wrong result: %+v", result)
	}
}

func TestClaudeRateLimitPreservesItsThreadAndPartialOutput(t *testing.T) {
	var manager Manager
	profile := helperProfile(t, "claude-limit", "claude-cli")
	job, err := manager.Start(t.Context(), profile, Owner{Chat: "chat"}, t.TempDir(), "task", false, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer job.Stop()
	result := job.Wait(t.Context(), 5*time.Second)
	thread, ok := job.SavedThread()
	if !ok || thread.SessionID != "claude-session" || result.State != "rate_limited" || !result.CanResume ||
		result.UsageLimit == nil || result.UsageLimit.ResetAt == nil || result.UsageLimit.ResetAt.Unix() != 1999999999 ||
		result.Output != "partial work" || !strings.Contains(result.Diagnostic, "usage limit") {
		t.Fatalf("quota result lost its continuation: %+v, %+v", result, thread)
	}
}
