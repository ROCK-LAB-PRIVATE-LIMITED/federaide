package tui

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/rock-lab/fedlite/internal/config"
)

func shortcutStep(t *testing.T, m *Model, key tea.KeyType) tea.Cmd {
	t.Helper()
	_, cmd := m.updateInner(regKey(key))
	if cmd == nil {
		t.Fatalf("expected an action for %s", key.String())
	}
	_, next := m.updateInner(cmd())
	return next
}

func TestTeamPickerWorkflow(t *testing.T) {
	m := regModel(t)
	original := m.orch.Paths.TeamDir()
	regPress(m, tea.KeyF1, "d")
	if m.overlay != overlayTeams || m.teamPicker.deleting || m.teamPicker.problem == "" {
		t.Fatal("last team not protected")
	}
	regPress(m, "n", "../bad", tea.KeyEnter)
	if m.teamPicker.problem == "" || m.orch.Paths.TeamDir() != original {
		t.Fatal("unsafe name")
	}
	regPress(m, tea.KeyEsc, "n", "DEFAULT", tea.KeyEnter)
	if m.teamPicker.problem == "" || m.orch.Paths.TeamDir() != original {
		t.Fatal("duplicate team")
	}
	regPress(m, tea.KeyEsc, "n", "My Lab", tea.KeyEnter, tea.KeyEnter)
	if m.teamPicker.step != 2 || m.orch.Paths.TeamDir() != original {
		t.Fatal("created before review")
	}
	regPress(m, "Research", tea.KeyCtrlJ, "Review", tea.KeyEnter, tea.KeyCtrlB)
	if m.teamPicker.step != setupIdentity || !strings.Contains(m.renderTeamPicker(42, 16), "Research") {
		t.Fatal("missing multiline identity after navigating back")
	}
	regPress(m, tea.KeyEnter, tea.KeyEnter, tea.KeyEnter)
	if m.teamPicker.step != setupReview {
		t.Fatal("missing review")
	}
	shortcutStep(t, m, tea.KeyEnter)
	created := m.orch.Paths.TeamDir()
	if data, err := os.ReadFile(filepath.Join(created, "README.md")); err != nil || string(data) != "Research\nReview" {
		t.Fatalf("README %q: %v", data, err)
	}
	if m.mode != modeOnboarding || m.onb == nil || m.onb.step != onbStepProvider || m.overlay != overlayNone || created == original {
		t.Fatal("not in agent setup", m.mode, m.overlay, m.teamPicker.problem)
	}
	regPress(m, tea.KeyEsc, tea.KeyF1)
	if m.overlay != overlayTeams || m.overlayCursor != 1 || !strings.Contains(m.renderActiveOverlay(80, 24), "My Lab") {
		t.Fatal("missing active team", m.mode, m.overlay)
	}
	regPress(m, tea.KeyUp, tea.KeyEnter)
	if m.orch.Paths.TeamDir() != original {
		t.Fatal("failed to switch")
	}
	regPress(m, tea.KeyF1, tea.KeyDown, "d", "n")
	if len(config.LoadGlobalSettings().RegisteredTeams) != 2 || m.teamPicker.deleting {
		t.Fatal("cancelled delete changed registry")
	}
	regPress(m, "d", "y")
	if len(config.LoadGlobalSettings().RegisteredTeams) != 1 {
		t.Fatal("delete failed")
	}
	if _, err := os.Stat(created); err != nil {
		t.Fatal("deleted team files", err)
	}
}

func TestFolderTreeWorkflow(t *testing.T) {
	m := regModel(t)
	defer m.shutdownIDE()
	root := m.orch.Paths.WorkspaceDir()
	child := filepath.Join(root, "parent", "child")
	if err := os.MkdirAll(child, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "parent", "ignore.txt"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	shortcutStep(t, m, tea.KeyF7)
	regPress(m, tea.KeyDown)
	shortcutStep(t, m, tea.KeyRight)
	regPress(m, tea.KeyRight)
	s := m.ide
	if s.browser.dir.entries[s.browser.cursor].path != child || strings.Contains(m.renderActiveOverlay(80, 24), "ignore.txt") {
		t.Fatal("folder tree did not expand correctly")
	}
	regPress(m, tea.KeyEnter, "not created", tea.KeyEsc)
	if s.creating || s.pathAction == "" {
		t.Fatal("escape lost tree")
	}
	regPress(m, tea.KeyEnter, "new folder")
	refresh := shortcutStep(t, m, tea.KeyEnter)
	if refresh == nil {
		t.Fatal(s.message)
	}
	m.Update(refresh())
	if _, err := os.Stat(filepath.Join(child, "new folder")); err != nil {
		t.Fatal(err)
	}
	if m.orch.Paths.WorkspaceDir() != root {
		t.Fatal("F7 changed the workspace")
	}
	shortcutStep(t, m, tea.KeyF8)
	regPress(m, tea.KeyEsc)
	if m.ide != s || m.overlay != overlayIDE || m.orch.Paths.WorkspaceDir() != root {
		t.Fatal("cancel lost previous tab")
	}
	shortcutStep(t, m, tea.KeyF8)
	regPress(m, tea.KeyDown)
	shortcutStep(t, m, tea.KeyEnter)
	if m.orch.Paths.WorkspaceDir() != filepath.Join(child, "new folder") {
		t.Fatal("wrong folder", m.orch.Paths.WorkspaceDir())
	}
}

func TestRunWizardWorkflow(t *testing.T) {
	m := regModel(t)
	m.setActiveInputValue("unfinished draft")
	regPress(m, tea.KeyF9)
	s := m.ideRunSetup
	if s == nil || m.overlay != overlayRunSetup || !strings.Contains(ansi.Strip(m.renderActiveOverlay(80, 24)), "1/3") {
		t.Fatal("missing wizard")
	}
	regPress(m, tea.KeyDown)
	if s.input.Value() == "python" {
		t.Fatal("language selection did not move")
	}
	s.input.SetValue("unknown")
	regPress(m, tea.KeyEnter)
	if s.problem == "" || s.step != 0 {
		t.Fatal("accepted unknown language")
	}
	s.input.SetValue("bash")
	shortcutStep(t, m, tea.KeyEnter)
	s.input.SetValue("")
	regPress(m, tea.KeyEnter)
	if s.step != 1 || s.problem == "" {
		t.Fatal("accepted empty executable")
	}
	s.input.SetValue("sh")
	regPress(m, tea.KeyEnter)
	s.input.SetValue("-x {file}")
	regPress(m, tea.KeyCtrlP)
	if s.step != 1 || s.input.Value() != "sh" {
		t.Fatal("lost executable")
	}
	regPress(m, tea.KeyEnter)
	if s.input.Value() != "-x {file}" {
		t.Fatal("lost flags")
	}
	shortcutStep(t, m, tea.KeyEnter)
	cfg, err := loadIDERunConfigs()
	if err != nil || cfg["bash"].Executable != "sh" || cfg["bash"].Flags != "-x {file}" || m.activeInputValue() != "unfinished draft" || m.ideRunSetup != nil {
		t.Fatal(cfg, err, m.activeInputValue())
	}
	regPress(m, tea.KeyF9, tea.KeyEsc)
	if m.overlay != overlayNone || m.activeInputValue() != "unfinished draft" {
		t.Fatal("lost draft on cancel")
	}
}

func TestVenvWizardWorkflow(t *testing.T) {
	m := regModel(t)
	root := m.orch.Paths.WorkspaceDir()
	regPress(m, tea.KeyF10)
	if !strings.Contains(m.renderActiveOverlay(90, 22), "Create a new environment") {
		t.Fatal("missing actions")
	}
	regPress(m, tea.KeyDown, tea.KeyEnter, tea.KeyCtrlP, tea.KeyEsc)
	if _, err := os.Stat(filepath.Join(root, ".venv")); !os.IsNotExist(err) {
		t.Fatal("created environment on cancel")
	}
	regPress(m, tea.KeyF10, tea.KeyEnter)
	shortcutStep(t, m, tea.KeyEnter)
	if m.ideRunSetup == nil || m.ideRunSetup.problem == "" {
		t.Fatal("accepted missing environment")
	}
	python := filepath.Join(root, "my env", "bin", "python")
	if runtime.GOOS == "windows" {
		python = filepath.Join(root, "my env", "Scripts", "python.exe")
	}
	if err := os.MkdirAll(filepath.Dir(python), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(python, nil, 0700); err != nil {
		t.Fatal(err)
	}
	m.ideRunSetup.input.SetValue("my env")
	shortcutStep(t, m, tea.KeyEnter)
	cfg, err := loadIDERunConfigs()
	if err != nil || cfg["python"].Executable != python {
		t.Fatal(cfg, err)
	}
	regPress(m, tea.KeyF10, tea.KeyUp, tea.KeyEnter)
	shortcutStep(t, m, tea.KeyEnter)
	cfg, err = loadIDERunConfigs()
	if err != nil || cfg["python"].Executable == python {
		t.Fatal("default not restored", cfg, err)
	}
}

func TestVenvWizardCreatesEnvironment(t *testing.T) {
	if testing.Short() {
		t.Skip("runs python -m venv")
	}
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("no python3")
	}
	if err := exec.Command("python3", "-c", "import venv, ensurepip").Run(); err != nil {
		t.Skip("requires Python venv and ensurepip")
	}
	m := regModel(t)
	regPress(m, tea.KeyF10, tea.KeyDown, tea.KeyEnter)
	m.ideRunSetup.input.SetValue("test env")
	shortcutStep(t, m, tea.KeyEnter)
	if m.ideRunSetup != nil {
		t.Fatal(m.ideRunSetup.problem)
	}
	cfg, err := loadIDERunConfigs()
	if err != nil {
		t.Fatal(err)
	}
	exe := cfg["python"].Executable
	if !strings.HasPrefix(exe, filepath.Join(m.orch.Paths.WorkspaceDir(), "test env")+string(filepath.Separator)) {
		t.Fatalf("unexpected interpreter %q", exe)
	}
	if output, err := exec.Command(exe, "-c", "import sys; assert sys.prefix != sys.base_prefix").CombinedOutput(); err != nil {
		t.Fatalf("interpreter failed: %s %v", output, err)
	}
	regPress(m, tea.KeyF10, tea.KeyDown, tea.KeyEnter)
	m.ideRunSetup.input.SetValue("test env")
	shortcutStep(t, m, tea.KeyEnter)
	if m.ideRunSetup == nil || m.ideRunSetup.problem == "" {
		t.Fatal("replaced existing directory")
	}
}

func TestShortcutEditorPreservation(t *testing.T) {
	m := regModel(t)
	defer m.shutdownIDE()
	m.openIDEScreen("", true)
	s := m.ide
	s.creating = false
	m.Update(m.loadIDEFile("unsaved.txt")())
	regPress(m, "unsaved text")
	if !s.buffer.dirty {
		t.Fatal("missing dirty buffer")
	}
	for _, key := range []tea.KeyType{tea.KeyF7, tea.KeyF8, tea.KeyF9, tea.KeyF10} {
		if key == tea.KeyF7 || key == tea.KeyF8 {
			shortcutStep(t, m, key)
		} else {
			regPress(m, key)
		}
		regPress(m, tea.KeyEsc)
		if m.overlay != overlayIDE || m.ide != s || !s.buffer.dirty || len(m.ideScreens) != 1 {
			t.Fatalf("%v lost the editor", key)
		}
	}
}
