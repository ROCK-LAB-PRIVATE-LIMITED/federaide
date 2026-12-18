package react

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/contractor"
	"github.com/rock-lab/fedlite/internal/session"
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
