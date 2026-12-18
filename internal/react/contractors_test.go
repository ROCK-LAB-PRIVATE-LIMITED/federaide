package react

import (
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

func TestTerminalOutputVariantsShareLineSettingAndScope(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	settings := config.LoadGlobalSettings()
	if settings.ToolOutputContextLines != 20 {
		t.Fatal("incorrect default line count")
	}
	settings.ToolOutputContextLines = 2
	if err := config.SaveGlobalSettings(settings); err != nil {
		t.Fatal(err)
	}
	owner := tools.TerminalOwner{Team: home, Conversation: "current", Agent: "agent", Worker: "worker"}
	other := owner
	other.Worker = "other"
	longLine := strings.Repeat("界", 40000)
	raw := strings.Join([]string{"start", longLine, "third", "middle", "fifth", "sixth", "last"}, "\n")
	for _, tool := range []string{"run_terminal_command", foregroundResumeTool, backgroundJobTool, backgroundResumeTool} {
		t.Run(tool, func(t *testing.T) {
			if !isTerminalOutputTool(tool) {
				t.Fatal("terminal variant is missing from output paging")
			}
			preview := terminalModelOutput(tool, raw, nil, owner)
			if !strings.HasPrefix(preview, "start\n"+longLine+"\n") || !strings.Contains(preview, "\nsixth\nlast\n") || strings.Contains(preview, "middle") {
				t.Fatal("wrong initial excerpt")
			}
			_, hint, ok := strings.Cut(preview, "output_id=\"")
			id, _, _ := strings.Cut(hint, "\"")
			if !ok || id == "" {
				t.Fatal("missing output ID")
			}
			args := map[string]any{"output_id": id, "from": "head", "offset": 2}
			if got := readTerminalOutput(tool, args, owner); !strings.HasPrefix(got, "third\nmiddle\n") || !strings.Contains(got, "from=head") {
				t.Fatal("incorrect head page")
			}
			args["from"] = "tail"
			if got := readTerminalOutput(tool, args, owner); !strings.HasPrefix(got, "middle\nfifth\n") || !strings.Contains(got, "from=tail") {
				t.Fatal("incorrect tail page")
			}
			if got := readTerminalOutput(tool, args, other); strings.Contains(got, "middle") {
				t.Fatal("terminal output leaked to another worker")
			}
		})
	}
	original := contractor.Snapshot{ID: "contractor-1", State: "completed", Output: raw}
	got := contractorModelResult("contractor_codex", encodeContractorResult(original))
	var preview contractor.Snapshot
	if err := json.Unmarshal([]byte(got), &preview); err != nil || preview.Output != excerptOutputLines(raw, 2) {
		t.Fatal("contractor did not honor the shared line setting")
	}
}
