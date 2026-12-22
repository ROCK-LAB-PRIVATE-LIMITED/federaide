package react

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/contractor"
	"github.com/rock-lab/fedlite/internal/session"
	"github.com/rock-lab/fedlite/internal/tools"
)

func TestScheduledContractorOwnsGrantFolderAndPrompt(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	folder, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	paths := config.NewPaths(folder)
	paths.SetWorkspaceDir(folder)
	keyring := config.NewKeystore(paths, false)
	if err := keyring.Unlock("password"); err != nil {
		t.Fatal(err)
	}
	agents := session.NewAgentManager(paths, keyring)
	agent := config.AgentConfig{Name: "Rita", DisableAllTools: true}
	if err := agents.SaveAgent(agent); err != nil {
		t.Fatal(err)
	}
	settings := config.DefaultGlobalSettings()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	profile := contractor.Profile{Name: "codex", Executable: exe, Arguments: []string{"-test.run=^TestScheduledContractorChild$", "--", "{prompt}"}, Format: "text"}
	settings.Contractors = []contractor.Profile{profile, {Name: "claude", Executable: exe, Format: "text"}}
	if err := config.SaveGlobalSettings(settings); err != nil {
		t.Fatal(err)
	}
	if agent.ConfiguredToolPermission(profile.ToolName()) != config.ToolDisabled {
		t.Fatal("foreground contractor access defaulted on")
	}
	name := profile.ToolName()
	grant, err := ScheduledGrant(t.Context(), paths, nil, agent.Name, name, `{"prompt":"approved task"}`)
	if err != nil {
		t.Fatal(err)
	}
	job := config.Schedule{ID: "test-contractors", Agent: agent.Name, Prompt: "Work", Workspace: folder, Date: "2026-12-18", Time: "09:00", Repeat: "once", Active: true,
		Tools: []string{name}, ExternalTools: map[string]config.ScheduleToolGrant{name: grant}}
	if err := keyring.SaveSchedule(paths.TeamDir(), "password", job); err != nil {
		t.Fatal(err)
	}
	stored, err := keyring.Schedules(paths.TeamDir())
	if err != nil {
		t.Fatal(err)
	}
	chat := session.NewDetachedSession(paths, nil, agents, nil).Scope()
	defer CloseContractors(paths.TeamDir(), chat.CurrentSessionID(), true)
	r := (&Runner{paths: paths, keystore: keyring, am: agents, sm: chat}).ForSchedule(stored[job.ID])
	reg, err := r.scheduledRegistry()
	if err != nil {
		t.Fatal(err)
	}
	entry, ok := reg.Tool(name)
	if !ok || !entry.BoundToLLM {
		t.Fatal("schedule lost its authorized contractor")
	}
	if _, ok := reg.Tool("contractor_claude"); ok {
		t.Fatal("schedule inherited another profile")
	}
	if got := entry.Execute(t.Context(), map[string]any{"action": "start", "prompt": "different"}); got != invalidContractorArgs() {
		t.Fatal(got)
	}
	var result contractor.Snapshot
	got := entry.Execute(t.Context(), map[string]any{"action": "start"})
	if err := json.Unmarshal([]byte(got), &result); err != nil || result.State != "completed" || result.Output != "approved task" {
		t.Fatalf("%s: %v", got, err)
	}
	settings.Contractors[0].TimeoutSeconds = 99
	if err := config.SaveGlobalSettings(settings); err != nil {
		t.Fatal(err)
	}
	if got := entry.Execute(t.Context(), map[string]any{"action": "start"}); !strings.Contains(got, "permission") {
		t.Fatal(got)
	}
}

func TestScheduledContractorChild(t *testing.T) {
	for i, arg := range os.Args {
		if arg == "--" && i+1 < len(os.Args) {
			_, _ = os.Stdout.WriteString(os.Args[i+1])
			os.Exit(0)
		}
	}
}

func TestIncomingContractorPolicyPinsOnlyChosenProfile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	folder := t.TempDir()
	paths := config.NewPaths(folder)
	keyring := config.NewKeystore(paths, false)
	if err := keyring.Unlock("password"); err != nil {
		t.Fatal(err)
	}
	profile := contractor.Profile{Name: "codex", Executable: "codex", Arguments: []string{"app-server"}, Format: "codex-app-server", Folder: folder}
	settings := config.DefaultGlobalSettings()
	settings.Contractors = []contractor.Profile{profile}
	if err := config.SaveGlobalSettings(settings); err != nil {
		t.Fatal(err)
	}
	peer := strings.Repeat("a", 64)
	r := (&Runner{paths: paths, keystore: keyring}).ForIncomingDispatch(peer)
	if len(r.incomingDispatchToolNames()) != 0 {
		t.Fatal("incoming contractor access defaulted on")
	}
	if err := keyring.SaveIncomingDispatchPolicy(paths.TeamDir(), peer, "password", config.IncomingDispatchPolicy{Tools: []string{profile.ToolName()}}); err != nil {
		t.Fatal(err)
	}
	if names := r.incomingDispatchToolNames(); len(names) != 1 || names[0] != profile.ToolName() {
		t.Fatalf("%v", names)
	}
	settings.Contractors[0].Folder = t.TempDir()
	if err := config.SaveGlobalSettings(settings); err != nil {
		t.Fatal(err)
	}
	if len(r.incomingDispatchToolNames()) != 0 {
		t.Fatal("grant survived a change to the fixed contractor folder")
	}
}

func TestContractorModelPreviewKeepsHeadTailAndJobState(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	lines := make([]string, 100)
	for i := range lines {
		lines[i] = fmt.Sprintf("report-line-%03d", i+1)
	}
	longLine := strings.Repeat("界", 50000)
	lines[0] += longLine
	original := contractor.Snapshot{ID: "contractor-9", State: "waiting", Output: strings.Join(lines, "\n"),
		Request: &contractor.Request{ID: "approval-2", Kind: "input", Prompt: longLine}}
	raw, _ := json.Marshal(original)
	var result contractor.Snapshot
	if err := json.Unmarshal([]byte(contractorModelResult("contractor_codex", string(raw))), &result); err != nil {
		t.Fatal(err)
	}
	if result.ID != original.ID || result.Request == nil || result.Request.ID != "approval-2" || result.Request.Prompt != longLine {
		t.Fatalf("wrong waiting metadata: %+v", result)
	}
	if strings.Contains(result.Output, "report-line-021") || !strings.Contains(result.Output, "report-line-020") || !strings.Contains(result.Output, "report-line-100") || !strings.Contains(result.Output, longLine) {
		t.Fatalf("wrong progress excerpt: %s", result.Output)
	}
	original.State, original.Request = "completed", nil
	raw, _ = json.Marshal(original)
	if err := json.Unmarshal([]byte(contractorModelResult("contractor_codex", string(raw))), &result); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"report-line-001", "report-line-020", "report-line-081", "report-line-100", "60 lines omitted"} {
		if !strings.Contains(result.Output, want) {
			t.Fatalf("missing %s", want)
		}
	}
	if strings.Contains(result.Output, "report-line-050") {
		t.Fatal("included middle content in the preview")
	}
}

func TestContractorOutputPagesCanRecoverRetainedUnicode(t *testing.T) {
	lines := []string{"first", strings.Repeat("界📄", 16000), "", "fourth", "last"}
	original := contractor.Snapshot{ID: "contractor-9", State: "completed", Output: strings.Join(lines, "\n")}
	for _, from := range []string{"head", "tail"} {
		var pages []string
		for offset := 0; ; {
			page := contractorOutputPage(original, "output", from, offset, 2)
			if page.Page.Direction != from || page.Page.Offset != offset {
				t.Fatalf("invalid page at offset %d: %+v", offset, page.Page)
			}
			if from == "head" {
				pages = append(pages, page.Output)
			} else {
				pages = append([]string{page.Output}, pages...)
			}
			if page.Page.NextOffset == 0 {
				break
			}
			if page.Page.NextOffset <= offset {
				t.Fatal("pagination never advanced")
			}
			offset = page.Page.NextOffset
		}
		if strings.Join(pages, "\n") != original.Output {
			t.Fatalf("%s pagination lost text", from)
		}
	}
	if reason := validateContractorArgs(map[string]any{"action": "output", "job_id": "contractor-9", "offset": 3.5}); reason == "" {
		t.Fatal("accepted a fractional offset")
	}
}

type contractorRequestHooks struct {
	Hooks
	approvals, inputs int
}

func (h *contractorRequestHooks) OnLog(string, string) {}

func (h *contractorRequestHooks) ConfirmToolExecution(context.Context, string, string, map[string]any) (bool, string) {
	h.approvals++
	return true, ""
}

func (h *contractorRequestHooks) RequestTerminalInput(context.Context, string, string, string, string, bool) (string, string) {
	h.inputs++
	return "send", "human answer"
}

func TestContractorAskAndYOLOHandleMultipleRequests(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name, mode, action string
		live, leaveYOLO    bool
		approvals          int
	}{
		{"ask_in_yolo", contractor.ApprovalAsk, "ask_user", true, false, 1},
		{"yolo_opted_in", contractor.ApprovalYOLO, "approve", true, false, 1},
		{"left_yolo_before_reply", contractor.ApprovalAsk, "ask_user", true, true, 2},
		{"yolo_not_active", contractor.ApprovalYOLO, "", false, false, 2},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("FEDLITE_REQUEST_CHILD", "1")
			dir := t.TempDir()
			paths := config.NewPaths(dir)
			ks := config.NewKeystore(paths, false)
			profile := contractor.Profile{Name: "test", Executable: exe, Format: "protocol", ApprovalMode: test.mode,
				Arguments: []string{"-test.run=^TestContractorRequestChild$"}}
			owner := tools.TerminalOwner{Team: paths.TeamDir(), Conversation: test.name, Agent: "Rita"}
			defer CloseContractors(owner.Team, owner.Conversation, true)
			hooks := &contractorRequestHooks{}
			live := test.live
			run := func(args map[string]any) string {
				return runContractor(t.Context(), profile, owner, dir, ks, hooks, args,
					func(context.Context) bool { return true }, nil, func() bool { return live })
			}
			raw := run(map[string]any{"action": "start", "prompt": "test"})
			var result contractor.Snapshot
			if test.live {
				if err := json.Unmarshal([]byte(raw), &result); err != nil || result.State != "waiting" || result.Request == nil ||
					result.Request.Kind != "approval" || hooks.approvals != 0 {
					t.Fatalf("agent did not receive the pending approval: %s (err=%v)", raw, err)
				}
				live = !test.leaveYOLO
				raw = run(map[string]any{"action": test.action, "job_id": result.ID, "request_id": result.Request.ID})
			}
			if err := json.Unmarshal([]byte(raw), &result); err != nil || result.State != "completed" || hooks.inputs != 1 || hooks.approvals != test.approvals {
				t.Fatalf("approvals=%d inputs=%d result=%s error=%v", hooks.approvals, hooks.inputs, raw, err)
			}
		})
	}
}

func TestContractorRequestChild(t *testing.T) {
	if os.Getenv("FEDLITE_REQUEST_CHILD") != "1" {
		return
	}
	decoder := json.NewDecoder(os.Stdin)
	var task map[string]any
	if decoder.Decode(&task) != nil {
		os.Exit(1)
	}
	fmt.Println(`{"type":"request","id":"input","kind":"input","prompt":"Question?","user_only":true}`)
	var input struct{ Input string }
	if decoder.Decode(&input) != nil || input.Input != "human answer" {
		os.Exit(1)
	}
	fmt.Println(`{"type":"request","id":"approve","kind":"approval","prompt":"Permission?"}`)
	var approval struct{ Approve bool }
	if decoder.Decode(&approval) != nil || !approval.Approve {
		os.Exit(1)
	}
	fmt.Println(`{"type":"request","id":"user-approve","kind":"approval","prompt":"User-only permission?","user_only":true}`)
	approval.Approve = false
	if decoder.Decode(&approval) != nil || !approval.Approve {
		os.Exit(1)
	}
	fmt.Println(`{"type":"result","text":"done"}`)
	os.Exit(0)
}

func TestDirectContractorLeavesOutputForAgentAndRequiresLiveYOLOToApprove(t *testing.T) {
	t.Setenv("FEDLITE_DIRECT_APPROVAL_CHILD", "1")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	paths := config.NewPaths(dir)
	ks := config.NewKeystore(paths, false)
	profile := contractor.Profile{Name: "direct", Executable: exe, Format: "text",
		Arguments: []string{"-test.run=^TestDirectContractorApprovalChild$", "--", "{prompt}"}}
	owner := tools.TerminalOwner{Team: paths.TeamDir(), Conversation: "direct-approval", Agent: "Rita"}
	defer CloseContractors(owner.Team, owner.Conversation, true)
	live := true
	run := func(args map[string]any) string {
		return runContractor(t.Context(), profile, owner, dir, ks, nil, args,
			func(context.Context) bool { return true }, nil, func() bool { return live })
	}
	var status contractor.Snapshot
	raw := run(map[string]any{"action": "start", "prompt": "test", "timeout_seconds": 1})
	if err := json.Unmarshal([]byte(raw), &status); err != nil || !status.CanInput || status.Request != nil ||
		status.State != "running" || !strings.Contains(status.Output, "Continue?") {
		t.Fatalf("prompt did not reach the agent as ordinary output: %s (%v)", raw, err)
	}

	approve := map[string]any{"action": "approve", "job_id": status.ID, "timeout_seconds": 3}
	live = false
	if got := run(approve); !strings.Contains(got, "requires foreground YOLO") {
		t.Fatalf("approve outside YOLO: %s", got)
	}
	live = true
	raw = run(approve)
	if err := json.Unmarshal([]byte(raw), &status); err != nil || status.State != "completed" || !strings.Contains(status.Output, "Approved") {
		t.Fatalf("approval did not reach the contractor: %s (%v)", raw, err)
	}
}

func TestDirectContractorApprovalChild(t *testing.T) {
	if os.Getenv("FEDLITE_DIRECT_APPROVAL_CHILD") != "1" {
		return
	}
	fmt.Print("Continue? [y/N] ")
	response, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil || response != "y\n" {
		os.Exit(1)
	}
	fmt.Println("Approved")
	os.Exit(0)
}
