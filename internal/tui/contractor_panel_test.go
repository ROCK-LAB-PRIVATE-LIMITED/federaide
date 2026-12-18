package tui

import (
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/charmbracelet/bubbles/textinput"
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
		if err != nil || !strings.Contains(string(task), contractorProbeToken) {
			os.Exit(2)
		}
		_, _ = fmt.Fprintln(os.Stdout, contractorProbeToken)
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
