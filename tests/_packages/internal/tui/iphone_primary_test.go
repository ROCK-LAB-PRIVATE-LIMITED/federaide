package tui

import (
	"slices"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func TestIPhoneDialogCommands(t *testing.T) {
	previous := iphoneMode.Swap(true)
	t.Cleanup(func() { iphoneMode.Store(previous) })
	m := regModel(t)
	defer m.shutdownIDE()
	for _, prefix := range []string{"", "/ide "} {
		for _, name := range []string{"/runsettings", "/venv", "/mkdir", "/cd"} {
			line := prefix + name
			start, items := ComputeCompletions(line, m.completionContext())
			if start != len(prefix) || !slices.ContainsFunc(items, func(c CompletionCandidate) bool { return c.Insert == name && c.AutoGo }) {
				t.Errorf("missing completion for %s: %v", line, items)
			}
			m.handleSlashCommand(line)
			if !m.iphonePrimaryView().visible() || m.syncAltScreenCmd() != nil {
				t.Fatalf("%s did not open in primary buffer", line)
			}
			switch name {
			case "/runsettings", "/venv":
				if m.overlay != overlayRunSetup || (m.ideRunSetup.base != "") != (name == "/venv") {
					t.Fatalf("wrong wizard for %s", line)
				}
				m.closeRunWizard()
			default:
				if m.overlay != overlayIDE || m.ide.pathAction == "" {
					t.Fatalf("missing picker for %s", line)
				}
				m.closeIDE()
			}
		}
	}
	m.handleSlashCommand("/team")
	if m.overlay != overlayTeams || m.syncAltScreenCmd() != nil {
		t.Fatal("missing team picker")
	}
	m.overlay = overlayNone
	m.handleSlashCommand("/team create")
	if !m.iphonePrimaryView().visible() || m.syncAltScreenCmd() != nil {
		t.Fatal("team setup left primary buffer")
	}
	m.teamPickerKey(regKey(tea.KeyEsc))
	m.handleSlashCommand("/team relay")
	if !m.iphonePrimaryView().visible() || m.syncAltScreenCmd() != nil {
		t.Fatal("relay setup left primary buffer")
	}
	m.handleTeamGitCredentialKey(regKey(tea.KeyEsc))
	m.handleSlashCommand("/team list")
	if m.overlay != overlayNone {
		t.Fatal("changed explicit team list")
	}
	cmd, _ := m.handleSlashCommand("/ide /runsettings bash")
	if m.ideRunSetup == nil || cmd == nil {
		t.Fatal("missing language wizard")
	}
	m.updateInner(cmd())
	if m.ideRunSetup.language != "bash" || m.ideRunSetup.step != 1 {
		t.Fatal("language not forwarded")
	}
	m.closeRunWizard()
	for _, path := range []string{"/runsettings", "/venv", "/cd", "/mkdir", "/runsettings/subfolder"} {
		arg := "\"" + path + "\""
		if path == "/runsettings/subfolder" {
			arg = path
		}
		m.handleSlashCommand("/ide " + arg)
		if m.overlay != overlayIDE || m.ide.pathAction != "" || m.ide.path.Value() != path {
			t.Fatalf("path interpreted as a command: %q", arg)
		}
		m.closeIDE()
	}
}
