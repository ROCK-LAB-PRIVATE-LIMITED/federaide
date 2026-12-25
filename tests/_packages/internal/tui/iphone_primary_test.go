package tui

import (
	"slices"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func TestIPhoneDialogCommands(t *testing.T) {
	previous := iphoneMode.Swap(true)
	t.Cleanup(func() { iphoneMode.Store(previous) })
	m := regModel(t)
	defer m.shutdownIDE()

	for _, name := range []string{"/runsettings", "/venv", "/mkdir", "/cd"} {
		line := name
		start, items := ComputeCompletions(line, m.completionContext())
		if start != 0 || !slices.ContainsFunc(items, func(c CompletionCandidate) bool { return c.Insert == name && c.AutoGo }) {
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
	cmd, _ := m.handleSlashCommand("/runsettings bash")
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
		if path != "/runsettings" {
			arg = path
		}
		m.handleSlashCommand("/ide " + arg)
		if m.overlay != overlayIDE || m.ide.pathAction != "" || m.ide.path.Value() != path {
			t.Fatalf("path interpreted as a command: %q", arg)
		}
		m.closeIDE()
	}
}

func TestRootCommandCleanup(t *testing.T) {
	m := regModel(t)
	has := func(prefix, name string) bool {
		_, items := ComputeCompletions(prefix, m.completionContext())
		return slices.ContainsFunc(items, func(c CompletionCandidate) bool { return strings.TrimSpace(c.Insert) == name })
	}
	for _, name := range []string{"/load", "/mood", "/safe", "/edit", "/dispatch_permissions", "/animations", "/width", "/align", "/limits", "/select", "/delete_agent", "/onboarding", "/arm", "/mode", "/send_team", "/contractors"} {
		if !has("/", name) {
			t.Errorf("missing %s", name)
		}
	}
	if !has("/team ", "peers") {
		t.Error("missing team peers")
	}
	for _, name := range []string{"/sessions", "/inner_life"} {
		m.toastText = ""
		m.handleSlashCommand(name)
		if has("/", name) || m.overlay != overlayNone || m.toastText != uiText("unknown_command")+name {
			t.Errorf("still active %s", name)
		}
	}
	for _, name := range []string{"/mkdir", "/cd", "/venv", "/runsettings", "/limits"} {
		if has("/ide ", name) {
			t.Errorf("nested IDE command %s", name)
		}
	}
	for name, root := range map[string]string{"animation": "/animations", "chat_alignment": "/align", "chat_width_percent": "/width"} {
		m.toastText = ""
		m.handleSlashCommand("/settings " + name + " 75")
		if has("/settings ", name) || m.toastText != uiText("use_root_command")+root {
			t.Errorf("nested setting %s", name)
		}
	}
}
