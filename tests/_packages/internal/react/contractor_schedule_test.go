package react

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/contractor"
	"github.com/rock-lab/fedlite/internal/session"
	"github.com/rock-lab/fedlite/internal/tools"
)

type contractorScheduleHooks struct {
	Hooks
	draft  ContractorScheduleDraft
	prompt string
}

type contractorForgetHooks struct {
	Hooks
	confirm  bool
	question string
}

func (h *contractorForgetHooks) RequestClarification(_ context.Context, _, question string, options []string) string {
	h.question = question
	if h.confirm {
		return options[1]
	}
	return options[0]
}

func (h *contractorScheduleHooks) ProposeSchedule(ctx context.Context, _, prompt string, _ time.Time, _ string) bool {
	h.prompt = prompt
	var ok bool
	h.draft, ok = ProposedContractorSchedule(ctx)
	return ok
}

func TestLegacyContractorThreadReportEstimatesFileTime(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("CLAUDE_CONFIG_DIR", home)
	folder := t.TempDir()
	paths := config.NewPaths(folder)
	ks := config.NewKeystore(paths, false)
	if err := ks.Unlock("password"); err != nil {
		t.Fatal(err)
	}
	profile := contractor.Profile{Name: "claude", Format: "claude-cli"}
	owner := tools.TerminalOwner{Team: paths.TeamDir(), Agent: "Rita"}
	thread := contractor.Thread{Tool: profile.ToolName(), SessionID: "12345678-1234-1234-1234-123456789abc", Folder: folder, Fingerprint: profile.Fingerprint(folder)}
	if _, err := ks.RememberContractorThread(owner.Team, owner.Agent, thread, time.Time{}, ""); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, "projects", "project", thread.SessionID+".jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("private transcript"), 0600); err != nil {
		t.Fatal(err)
	}
	modified := time.Now().Add(-2 * time.Minute).Truncate(time.Second)
	if err := os.Chtimes(path, modified, modified); err != nil {
		t.Fatal(err)
	}
	report := func() string {
		return runContractor(t.Context(), profile, owner, folder, ks, nil, map[string]any{"action": "threads"},
			func(context.Context) bool { return true }, nil, func() bool { return false })
	}
	result := report()
	if !strings.Contains(result, `"updated_source":"file_mtime"`) ||
		!strings.Contains(result, `"updated_seconds_ago":`) ||
		!strings.Contains(result, `"harness":"claude"`) ||
		!strings.Contains(result, `"contractor":"claude"`) ||
		strings.Contains(result, "private transcript") || strings.Contains(result, thread.SessionID) {
		t.Fatalf("legacy report did not return only an estimated timestamp: %s", result)
	}
	saved, err := ks.RecentContractorThreads(owner.Team, owner.Agent, profile.ToolName())
	if err != nil || len(saved) != 1 || !saved[0].UpdatedAt.IsZero() {
		t.Fatalf("estimate replaced the stored observation: %+v (%v)", saved, err)
	}
	recorded := modified.Add(-time.Hour)
	if _, err := ks.RememberContractorThread(owner.Team, owner.Agent, thread, recorded, ""); err != nil {
		t.Fatal(err)
	}
	result = report()
	var observed []config.SavedContractorThread
	if err := json.Unmarshal([]byte(result), &observed); err != nil || len(observed) != 1 ||
		!observed[0].UpdatedAt.Equal(recorded) || strings.Contains(result, "file_mtime") {
		t.Fatalf("file time overrode the actual observation: %s (%v)", result, err)
	}
}

func TestRateLimitedContractorCanResumeFromNewChatAndScheduledRun(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("FEDLITE_CONTRACTOR_SCHEDULE_CHILD", "1")
	folder, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("FEDLITE_CONTRACTOR_TEST_FOLDER", folder)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	profile := contractor.Profile{Name: "codex", Executable: exe, Format: "codex-app-server", Arguments: []string{"-test.run=^TestContractorScheduleChild$"}}
	settings := config.DefaultGlobalSettings()
	settings.Contractors = []contractor.Profile{profile}
	if err := config.SaveGlobalSettings(settings); err != nil {
		t.Fatal(err)
	}

	paths := config.NewPaths(folder)
	keyring := config.NewKeystore(paths, false)
	if err := keyring.Unlock("password"); err != nil {
		t.Fatal(err)
	}
	owner := tools.TerminalOwner{Team: paths.TeamDir(), Conversation: "first-chat", Agent: "Rita"}
	run := func(ks *config.Keystore, args map[string]any) contractor.Snapshot {
		t.Helper()
		raw := runContractor(t.Context(), profile, owner, folder, ks, nil, args, func(context.Context) bool { return true }, nil, func() bool { return false })
		var state contractor.Snapshot
		if err := json.Unmarshal([]byte(raw), &state); err != nil {
			t.Fatalf("contractor result %q: %v", raw, err)
		}
		return state
	}
	first := run(keyring, map[string]any{"action": "start", "prompt": "Build the report"})
	if first.State != "rate_limited" || first.ResumeRef == "" || first.UsageLimit == nil || first.Folder != folder {
		t.Fatalf("contractor did not save a resumable quota interruption: %+v", first)
	}
	var preview contractor.Snapshot
	raw, _ := json.Marshal(first)
	if err := json.Unmarshal([]byte(contractorModelResult(profile.ToolName(), string(raw))), &preview); err != nil ||
		!strings.Contains(preview.Output, "line-01") || !strings.Contains(preview.Output, "line-50") || strings.Contains(preview.Output, "line-25") {
		t.Fatalf("quota output did not use head and tail: %+v (%v)", preview, err)
	}
	CloseContractors(owner.Team, owner.Conversation, true)

	reopened := config.NewKeystore(paths, false)
	if err := reopened.Unlock("password"); err != nil {
		t.Fatal(err)
	}
	if _, err := reopened.ContractorThread(owner.Team, "another-agent", first.ResumeRef); err == nil {
		t.Fatal("resume reference resolved under another agent")
	}
	owner.Conversation = "another-chat"
	list := runContractor(t.Context(), profile, owner, folder, reopened, nil, map[string]any{"action": "threads"},
		func(context.Context) bool { return true }, nil, func() bool { return false })
	var recent []config.SavedContractorThread
	if err := json.Unmarshal([]byte(list), &recent); err != nil || len(recent) != 1 ||
		recent[0].Reference != first.ResumeRef || recent[0].Folder != folder ||
		!recent[0].UpdatedAt.Equal(first.UpdatedAt) || recent[0].Harness != "codex" ||
		!strings.Contains(list, `"updated_seconds_ago":`) {
		t.Fatalf("new chat could not find the saved thread: %s (%v)", list, err)
	}
	defer CloseContractors(owner.Team, owner.Conversation, true)
	second := run(reopened, map[string]any{"action": "resume", "resume_ref": first.ResumeRef})
	if second.State != "completed" || second.Output != "Continued in the original folder" || second.ResumeRef != first.ResumeRef {
		t.Fatalf("new chat did not resume the exact thread: %+v", second)
	}
	thread, err := reopened.ContractorThread(owner.Team, owner.Agent, first.ResumeRef)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reopened.RememberContractorThread(owner.Team, owner.Agent, thread, first.UpdatedAt, first.Harness); err != nil {
		t.Fatal(err)
	}
	recent, err = reopened.RecentContractorThreads(owner.Team, owner.Agent, profile.ToolName())
	if err != nil || len(recent) != 1 || !recent[0].UpdatedAt.Equal(second.UpdatedAt) || !second.UpdatedAt.After(first.UpdatedAt) {
		t.Fatalf("an older observation replaced the resumed thread's activity time: %+v (%v)", recent, err)
	}

	hooks := &contractorScheduleHooks{}
	registry := &ToolRegistry{keystore: reopened, team: owner.Team, entries: map[string]ToolEntry{}}
	agent := config.AgentConfig{Name: owner.Agent}
	registerScheduleProposal(registry, hooks, ModeSafe, func() OperatingMode { return ModeSafe }, agent)
	next := time.Now().Add(2 * time.Hour)
	reply := registry.entries[scheduleProposalTool].Execute(t.Context(), map[string]any{"resume_ref": first.ResumeRef, "start_at": next.Format(scheduleStartLayout)})
	if !strings.Contains(reply, "Schedule saved") || hooks.draft.Workspace != folder || hooks.prompt == "" {
		t.Fatalf("resume proposal did not pin the folder: %s %+v", reply, hooks.draft)
	}
	job := config.Schedule{ID: "resume", Agent: owner.Agent, Prompt: hooks.prompt,
		Date: next.Format("2006-01-02"), Time: next.Format("15:04"), Workspace: folder,
		Repeat: "once", Tools: []string{}, Automatic: true, Active: true, ContractorResume: &hooks.draft.Resume}
	wrongFolder := job
	wrongFolder.Workspace = t.TempDir()
	if err := reopened.SaveSchedule(owner.Team, "password", wrongFolder); err == nil {
		t.Fatal("schedule accepted a different folder")
	}
	if err := reopened.SaveSchedule(owner.Team, "password", job); err != nil {
		t.Fatal(err)
	}
	agents := session.NewAgentManager(paths, reopened)
	chat := session.NewDetachedSession(paths, nil, agents, nil).Scope()
	defer CloseContractors(owner.Team, chat.CurrentSessionID(), true)
	runner := &Runner{paths: paths, keystore: reopened, sm: chat}
	_, output, err := runner.RunScheduledContractor(t.Context(), job)
	if err != nil || !strings.Contains(output.Content, "Continued in the original folder") {
		t.Fatalf("schedule did not resume the reviewed thread: %v %s", err, output.Content)
	}

	otherRef, err := reopened.RememberContractorThread(owner.Team, owner.Agent, contractor.Thread{
		Tool: profile.ToolName(), Folder: t.TempDir(), SessionID: "unrelated-session",
	}, time.Now(), "codex")
	if err != nil {
		t.Fatal(err)
	}
	forgetArgs := map[string]any{"action": "forget", "resume_ref": first.ResumeRef}
	if invalid := validateContractorArgs(forgetArgs); invalid != "" {
		t.Fatalf("forget arguments were rejected: %s", invalid)
	}
	forgetHooks := &contractorForgetHooks{}
	forget := func(h Hooks, p contractor.Profile, o tools.TerminalOwner, permit func(context.Context) bool) string {
		// Simulate foreground Full Auto. The confirmation must still be shown.
		return runContractor(t.Context(), p, o, t.TempDir(), reopened, h, forgetArgs, permit, nil, func() bool { return true })
	}
	allow := func(context.Context) bool { return true }
	otherAgent, otherProfile := owner, profile
	otherAgent.Agent, otherProfile.Name = "another-agent", "another-profile"
	forget(forgetHooks, profile, otherAgent, allow)
	forget(forgetHooks, otherProfile, owner, allow)
	if forgetHooks.question != "" {
		t.Fatal("forget exposed a saved session outside its agent or profile")
	}
	forget(nil, profile, owner, allow)
	forget(forgetHooks, profile, owner, allow)
	if !strings.Contains(forgetHooks.question, folder) || !strings.Contains(forgetHooks.question, first.ResumeRef) {
		t.Fatalf("confirmation lacked the recorded folder or reference: %s", forgetHooks.question)
	}
	if _, err := reopened.ContractorThread(owner.Team, owner.Agent, first.ResumeRef); err != nil {
		t.Fatalf("declining confirmation removed tracking: %v", err)
	}
	forgetHooks.confirm = true
	if result := forget(forgetHooks, profile, owner, allow); !strings.Contains(result, "FEDERaiDE forgot") {
		t.Fatalf("confirmed forget failed: %s", result)
	}
	if _, err := reopened.ContractorThread(owner.Team, owner.Agent, first.ResumeRef); err == nil {
		t.Fatal("forgotten reference still resolves")
	}
	if checked := run(reopened, map[string]any{"action": "status", "job_id": second.ID}); checked.ResumeRef != "" || checked.CanResume {
		t.Fatalf("checking a retained job resurrected forgotten tracking: %+v", checked)
	}
	recent, err = reopened.RecentContractorThreads(owner.Team, owner.Agent, profile.ToolName())
	if err != nil || len(recent) != 1 || recent[0].Reference != otherRef {
		t.Fatalf("forget did not remove exactly one reference from the index: %+v (%v)", recent, err)
	}
	if _, _, err = runner.RunScheduledContractor(t.Context(), job); err == nil {
		t.Fatal("a scheduled resume still resolved the forgotten reference")
	}
}

func TestContractorScheduleChild(t *testing.T) {
	if os.Getenv("FEDLITE_CONTRACTOR_SCHEDULE_CHILD") != "1" {
		return
	}
	decoder, encoder := json.NewDecoder(os.Stdin), json.NewEncoder(os.Stdout)
	recv := func() map[string]any {
		var request map[string]any
		if decoder.Decode(&request) != nil {
			os.Exit(1)
		}
		return request
	}
	send := func(value any) {
		if encoder.Encode(value) != nil {
			os.Exit(2)
		}
	}
	if recv()["method"] != "initialize" {
		os.Exit(3)
	}
	send(map[string]any{"id": 1, "result": map[string]any{}})
	recv()
	thread := recv()
	params, _ := thread["params"].(map[string]any)
	working, _ := os.Getwd()
	if working != os.Getenv("FEDLITE_CONTRACTOR_TEST_FOLDER") || params["cwd"] != working {
		os.Exit(4)
	}
	resume := thread["method"] == "thread/resume"
	if resume && params["threadId"] != "vendor-thread" || !resume && thread["method"] != "thread/start" {
		os.Exit(5)
	}
	send(map[string]any{"id": 2, "result": map[string]any{"thread": map[string]any{"id": "vendor-thread"}}})
	recv()
	send(map[string]any{"id": 3, "result": map[string]any{"turn": map[string]any{"id": "turn"}}})
	status := "completed"
	text := "Continued in the original folder"
	completion := map[string]any{"id": "turn"}
	if !resume {
		var lines []string
		for i := 1; i <= 50; i++ {
			lines = append(lines, fmt.Sprintf("line-%02d", i))
		}
		text = strings.Join(lines, "\n")
		status = "failed"
		completion["error"] = map[string]string{"codexErrorInfo": "usageLimitExceeded"}
	}
	send(map[string]any{"method": "item/completed", "params": map[string]any{"threadId": "vendor-thread", "turnId": "turn",
		"item": map[string]string{"type": "agentMessage", "text": text}}})
	completion["status"] = status
	send(map[string]any{"method": "turn/completed", "params": map[string]any{"threadId": "vendor-thread", "turn": completion}})
	os.Exit(0)
}
