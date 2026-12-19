package tui

import (
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/contractor"
	"github.com/rock-lab/fedlite/internal/orchestrator"
)

func TestContractorSetupProbeProcess(t *testing.T) {
	marker := slices.Index(os.Args, "--")
	if marker < 0 || marker+1 >= len(os.Args) {
		return
	}
	switch os.Args[marker+1] {
	case "pass":
		task, err := io.ReadAll(os.Stdin)
		if err != nil || !strings.Contains(string(task), "FEDLITE_CONTRACTOR_OK") {
			os.Exit(2)
		}
		_, _ = fmt.Fprintln(os.Stdout, "FEDLITE_CONTRACTOR_OK")
	case "wrong":
		_, _ = fmt.Fprintln(os.Stdout, "unexpected output")
	case "approval":
		_, _ = fmt.Fprintln(os.Stdout, `{"type":"request","id":"1","kind":"approval","prompt":"Example request"}`)
		_, _ = io.ReadAll(os.Stdin)
	}
	os.Exit(0)
}

func TestContractorSetupProbeVerifiesOutputAndRejectsApproval(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name, format string
		pass         bool
	}{
		{"pass", "text", true},
		{"wrong", "text", false},
		{"approval", "protocol", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			p := contractor.Profile{Name: "probe", Executable: executable, Arguments: []string{"-test.run=^TestContractorSetupProbeProcess$", "--", test.name}, Format: test.format}
			if err := probeContractor(t.Context(), p, t.TempDir()); (err == nil) != test.pass {
				t.Fatalf("probe error %v, expected success %t", err, test.pass)
			}
		})
	}
}

func TestContractorEditorSavesOnlyAfterSuccessfulProbe(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	profile := contractor.Profile{Name: "smoke", Executable: executable, Arguments: []string{"-test.run=^TestContractorSetupProbeProcess$", "--", "pass"}, Format: "text"}
	panel := &contractorPanel{home: home, draft: &profile, step: contractorReview, input: textinput.New()}
	paths := config.NewPaths(home)
	model := &Model{contractorPanel: panel, overlay: overlayContractors, orch: &orchestrator.Orchestrator{Paths: paths, Keystore: config.NewKeystore(paths, false)}}
	probe := model.advanceContractor(panel)
	if probe == nil {
		t.Fatal("review did not start a probe")
	}
	if len(config.Contractors()) != 0 {
		t.Fatal("draft saved before probe finished")
	}
	result := probe().(contractorTestResult)
	if result.err != nil {
		t.Fatal(result.err)
	}
	model.finishContractorTest(result)
	if saved, ok := config.Contractor(profile.ToolName()); !ok || !slices.Equal(saved.Arguments, profile.Arguments) {
		t.Fatalf("profile was not saved: %+v", saved)
	}
	panel.edit(0)
	panel.draft.Arguments[2] = "wrong"
	if panel.profiles[0].Arguments[2] != "pass" {
		t.Fatal("editing mutated the saved profile")
	}
	panel.step = contractorReview
	failed := model.advanceContractor(panel)().(contractorTestResult)
	if failed.err == nil {
		t.Fatal("a failing probe succeeded")
	}
	model.finishContractorTest(failed)
	if panel.draft == nil || panel.err == "" {
		t.Fatal("a failed edit should stay open with an error")
	}
	if saved, _ := config.Contractor(profile.ToolName()); saved.Arguments[2] != "pass" {
		t.Fatal("failed edit replaced saved arguments")
	}
}

func TestContractorListDeletesOnlyAfterConfirmation(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	settings := config.LoadGlobalSettings()
	settings.Contractors = []contractor.Profile{
		{Name: "invalid", Format: "unsupported"},
		{Name: "other", Executable: "codex", Format: "codex-app-server"},
	}
	if err := config.SaveGlobalSettings(settings); err != nil {
		t.Fatal(err)
	}
	panel := &contractorPanel{profiles: config.ConfiguredContractors()}
	model := &Model{contractorPanel: panel, overlay: overlayContractors, sty: LoadTheme("kitt")}
	if !strings.Contains(model.renderContractors(80, 18), uiText("contractor_delete_action")) {
		t.Fatal("the manager did not show Delete contractor")
	}
	model.contractorKey(tea.KeyMsg{Type: tea.KeyDown})
	model.contractorKey(tea.KeyMsg{Type: tea.KeyEnter})
	if !panel.deletePicker || panel.deleteProfile != nil {
		t.Fatal("Delete should open a profile picker")
	}
	model.contractorKey(tea.KeyMsg{Type: tea.KeyEnter})
	if panel.deleteProfile == nil || panel.deleteProfile.Name != "invalid" {
		t.Fatal("the picker did not open confirmation for the selected profile")
	}
	model.contractorKey(tea.KeyMsg{Type: tea.KeyEsc})
	model.contractorKey(tea.KeyMsg{Type: tea.KeyEsc})
	if panel.deletePicker || panel.deleteProfile != nil || len(config.ConfiguredContractors()) != 2 {
		t.Fatal("escaping the picker or confirmation removed a contractor")
	}
	model.contractorKey(tea.KeyMsg{Type: tea.KeyCtrlD})
	if panel.deleteProfile == nil || panel.deleteProfile.Name != "invalid" {
		t.Fatal("saved invalid profile was missing from the delete flow")
	}
	model.contractorKey(tea.KeyMsg{Type: tea.KeyEnter})
	if panel.deleteProfile != nil || len(config.ConfiguredContractors()) != 2 {
		t.Fatal("the default confirmation choice did not cancel")
	}
	model.contractorKey(tea.KeyMsg{Type: tea.KeyDelete})
	model.contractorKey(tea.KeyMsg{Type: tea.KeyDown})
	model.contractorKey(tea.KeyMsg{Type: tea.KeyEnter})
	if got := config.ConfiguredContractors(); len(got) != 1 || got[0].Name != "other" || len(panel.profiles) != 1 {
		t.Fatalf("list did not refresh after deleting just the selected profile: %+v", got)
	}
}

func TestContractorDeleteCommandCompletesAndRequiresConfirmation(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	settings := config.LoadGlobalSettings()
	settings.Contractors = []contractor.Profile{{Name: "repair_me", Format: "unsupported"}}
	if err := config.SaveGlobalSettings(settings); err != nil {
		t.Fatal(err)
	}
	_, commands := ComputeCompletions("/contractors ", CompletionContext{})
	if !slices.ContainsFunc(commands, func(candidate CompletionCandidate) bool { return strings.TrimSpace(candidate.Insert) == "delete" }) {
		t.Fatal("Delete is missing from command completion")
	}
	_, names := ComputeCompletions("/contractors delete ", CompletionContext{})
	if !slices.ContainsFunc(names, func(candidate CompletionCandidate) bool { return candidate.Insert == "repair_me" }) {
		t.Fatal("an invalid saved profile was missing from delete completion")
	}
	model := &Model{orch: &orchestrator.Orchestrator{Paths: config.NewPaths(home)}}
	model.contractorCommand([]string{"delete", "repair_me"})
	panel := model.contractorPanel
	if panel == nil || panel.deleteProfile == nil || panel.deleteProfile.Name != "repair_me" ||
		panel.deleteCursor != 0 || len(config.ConfiguredContractors()) != 1 {
		t.Fatal("the named command did not open a safe confirmation")
	}
	model.contractorKey(tea.KeyMsg{Type: tea.KeyDown})
	model.contractorKey(tea.KeyMsg{Type: tea.KeyEnter})
	if len(config.ConfiguredContractors()) != 0 {
		t.Fatal("the confirmed removal did not delete the profile")
	}
}
