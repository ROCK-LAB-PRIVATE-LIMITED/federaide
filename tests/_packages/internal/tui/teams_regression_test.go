package tui

import (
	"bytes"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/gitrepo"
	"github.com/rock-lab/fedlite/internal/mesh"
	"github.com/rock-lab/fedlite/tests/_fixtures"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestRegressionTeamCommands(t *testing.T) {
	m := regModel(t)
	for _, arg := range []string{"switch", "delete", "workspace bad"} {
		m.handleTeamCmd(strings.Fields(arg))
		if m.toastType != toastWarn || m.toastText == "" {
			t.Fatal(arg, m.toastText)
		}
	}
	for _, name := range []string{"One", "Two"} {
		m.handleTeamCmd([]string{"create", name})
		if m.orch.Paths.TeamName() != name {
			t.Fatal(name, m.orch.Paths.TeamName(), m.toastText)
		}
	}
	two := m.orch.Paths.TeamDir()
	for _, args := range [][]string{{"create", "One"}, {"create", "oNe", "other"}, {"create", "Unique", "o_ne"}, {"switch", filepath.Join(t.TempDir(), "one")}} {
		m.handleTeamCmd(args)
		if m.toastType != toastError || m.orch.Paths.TeamDir() != two {
			t.Fatalf("accepted colliding team %v: %s", args, m.toastText)
		}
	}
	m.handleTeamCmd(nil)
	if !strings.Contains(m.items[len(m.items)-1].(*SystemLogItem).Text, "Two") {
		t.Error("team list missing")
	}
	m.handleTeamCmd([]string{"switch", "oNE"})
	if m.orch.Paths.TeamName() != "One" {
		t.Fatal(m.toastText)
	}
	paths := m.orch.Paths
	before := gitrepo.WorkspaceAllowlist(paths.LoadTeamSettings())
	for _, rule := range []string{"docs", "reset"} {
		m.handleTeamCmd([]string{"workspace", "whitelist", rule})
		actual := gitrepo.WorkspaceAllowlist(paths.LoadTeamSettings())
		if rule == "docs" && !slices.Contains(actual, rule) || rule == "reset" && !slices.Equal(before, actual) {
			t.Error(rule, actual, m.toastText)
		}
	}
	m.handleTeamCmd([]string{"workspace", "whitelist"})
	m.handleTeamCmd([]string{"workspace", "off"})
	for _, action := range []string{"pull", "push", "sync"} {
		msg := m.handleTeamCmd([]string{"workspace", action})().(cmdOutputMsg)
		if msg.text == "" || msg.text == uiText("ide_git_done") {
			t.Error(action, msg)
		}
		msg = m.handleTeamCmd([]string{action})().(cmdOutputMsg)
		if !strings.Contains(msg.text, uiText("failed_suffix")) {
			t.Error(action, msg)
		}
	}
	m.handleTeamCmd([]string{"readme"})
	if err := os.WriteFile(filepath.Join(two, "README.md"), []byte("second team fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	m.handleTeamCmd([]string{"switch", two})
	m.handleTeamCmd([]string{"readme"})
	if !strings.Contains(m.items[len(m.items)-1].(*SystemLogItem).Text, "second team fixture") {
		t.Error("wrong readme", m.toastText)
	}
	m.handleTeamCmd([]string{"delete", "Missing"})
	if m.toastType != toastError {
		t.Fatal("missing team accepted")
	}
	m.handleTeamCmd([]string{"delete", "Two"})
	if m.orch.Paths.TeamDir() == two {
		t.Fatal("deleted team still active")
	}
	for _, entry := range config.LoadGlobalSettings().RegisteredTeams {
		if entry.Name == "Two" {
			t.Fatal("registration still present")
		}
	}
	if _, err := os.Stat(filepath.Join(two, "README.md")); err != nil {
		t.Fatal("unregister removed data", err)
	}
}

func TestRenameActiveLegacyTeam(t *testing.T) {
	m := regModel(t)
	m.handleTeamCmd([]string{"create", "Studio_legacy"})
	paths := m.orch.Paths
	dir := paths.TeamDir()
	m.handleTeamCmd([]string{"rename", "Studio", "West"})
	if paths.TeamName() != "Studio West" || paths.TeamDir() != dir {
		t.Fatal(paths.TeamName(), m.toastText)
	}
	m.handleTeamCmd([]string{"rename", "Default"})
	if paths.TeamName() != "Studio West" {
		t.Fatal("accepted duplicate name")
	}
	for _, team := range config.LoadGlobalSettings().RegisteredTeams {
		if team.Path == dir && team.Name == "Studio West" {
			return
		}
	}
	t.Fatal("team registration did not follow the rename")
}

func TestTeamSetupSteps(t *testing.T) {
	m := regModel(t)
	for _, item := range buildSlashCommandTree(CompletionContext{}) {
		if item.Name == "/teams" {
			t.Fatal("obsolete alias")
		}
	}
	m.handleSlashCommand("/teams")
	if m.overlay == overlayTeams {
		t.Fatal("obsolete command still active")
	}
	m.handleSlashCommand("/team create")
	if m.overlay != overlayTeams || !m.teamPicker.adding {
		t.Fatal("missing team setup")
	}
	old := m.orch.Paths.TeamDir()
	regPress(m, "Field Lab", tea.KeyEnter, "../escape", tea.KeyEnter)
	if m.teamPicker.problem == "" || m.teamPicker.step != 1 {
		t.Fatal("invalid directory accepted")
	}
	regPress(m, tea.KeyCtrlU, "custom", tea.KeyEnter)
	if m.teamPicker.step != 2 || !strings.Contains(m.renderTeamPicker(120, 40), "Field Lab") {
		t.Fatal(m.teamPicker.problem)
	}
	regPress(m, tea.KeyCtrlB, tea.KeyEsc)
	if m.overlay != overlayNone || m.orch.Paths.TeamDir() != old || len(config.LoadGlobalSettings().RegisteredTeams) != 1 {
		t.Fatal("cancel changed registration")
	}
	m.handleSlashCommand("/team create")
	regPress(m, "Field Lab", tea.KeyEnter, "custom", tea.KeyEnter)
	shortcutStep(t, m, tea.KeyEnter)
	if m.mode != modeOnboarding || filepath.Base(m.orch.Paths.TeamDir()) != "custom" {
		t.Fatal("custom path not applied")
	}
}

func TestRelaySetupSteps(t *testing.T) {
	base, _ := fixtures.GitService(t)
	m := regModel(t)
	m.handleSlashCommand("/team")
	regPress(m, "r", "file:///invalid", tea.KeyEnter)
	f := m.gitCredentials
	if f == nil || f.problem == "" || f.cursor != 0 {
		t.Fatal("invalid URL accepted")
	}
	regPress(m, tea.KeyCtrlU, base+"/relay.git", tea.KeyEnter, "tester", tea.KeyEnter, tea.KeyEnter)
	if f.problem == "" || f.cursor != 2 {
		t.Fatal("missing PAT accepted on a new remote")
	}
	regPress(m, "fixture-only", tea.KeyEnter, "test channel")
	if f.cursor != 3 {
		t.Fatal(f.cursor, f.problem)
	}
	for _, key := range []tea.KeyType{tea.KeyEnter, tea.KeyCtrlB, tea.KeyShiftTab, tea.KeyEnter, tea.KeyEnter} {
		view := m.renderActiveOverlay(80, 24)
		if strings.Contains(view, "fixture-only") || strings.Contains(view, "test channel") {
			t.Fatal("unmasked secret")
		}
		regPress(m, key)
	}
	if f.cursor != 4 {
		t.Fatal("review missing")
	}
	pat, psk := f.token, f.psk
	regPress(m, tea.KeyEsc)
	if !bytes.Equal(pat, make([]byte, len(pat))) || !bytes.Equal(psk, make([]byte, len(psk))) || m.orch.Paths.LoadTeamSettings().MeshRelayURL != "" {
		t.Fatal("cancel retained secrets or saved setup")
	}
	m.handleSlashCommand("/team relay " + base + "/relay.git")
	regPress(m, tea.KeyEnter, "tester", tea.KeyEnter, "fixture-only", tea.KeyEnter, "test", tea.KeySpace, "channel", tea.KeyEnter)
	f = m.gitCredentials
	pat, psk = f.token, f.psk
	cmd := m.handleTeamGitCredentialKey(regKey(tea.KeyEnter))
	if cmd == nil || m.gitCredentials != nil {
		t.Fatal("missing save")
	}
	result := cmd().(cmdOutputMsg)
	if result.text != uiText("relay_configured_and_team_manifest_published") {
		t.Fatal(result.text)
	}
	if !bytes.Equal(pat, make([]byte, len(pat))) || !bytes.Equal(psk, make([]byte, len(psk))) {
		t.Fatal("save retained secrets")
	}
	if seed, err := mesh.GetOrCreateSeed(m.orch.Paths, m.orch.Keystore, ""); err != nil || seed != "test channel" {
		t.Fatal("missing PSK", err)
	}
	if err := mesh.ConfigureRelay(m.orch.Paths, m.orch.Keystore, base+"/relay.git", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := mesh.ConfigureRelay(m.orch.Paths, m.orch.Keystore, base+"/other.git", "", nil, nil); err == nil {
		t.Fatal("reused PAT on another remote")
	}
	if url, _ := mesh.RelayRemote(m.orch.Paths, m.orch.Keystore, ""); url != base+"/relay.git" {
		t.Fatal("changed relay")
	}
}

func TestTeamPSKWriteOnly(t *testing.T) {
	m := regModel(t)
	const key = "fixture-channel-only"
	n, h := len(m.items), len(m.history)
	for _, prefix := range []string{"/team psk ", "/TEAMS PSK ", "/team PSK\n"} {
		m.input.SetValue(prefix + key)
		if strings.Contains(m.View(), key) {
			t.Fatal("inline key rendered")
		}
		m.resetActiveInput()
		m.handleChatSubmit(prefix+key, nil)
		if len(m.history) != h || len(m.items) != n || m.gitCredentials != nil || strings.Contains(m.toastText, key) {
			t.Fatal("inline key accepted or retained")
		}
	}
	for _, cancel := range []bool{true, false} {
		m.handleChatSubmit("/team psk", nil)
		regPress(m, tea.KeyCtrlB, tea.KeyEnter)
		f := m.gitCredentials
		if f == nil || f.cursor != 3 || f.problem == "" {
			t.Fatal("missing blank key guard")
		}
		for _, invalid := range []string{"first\nsecond", strings.Repeat("x", 4097)} {
			m.handleTeamGitCredentialKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(invalid), Paste: true})
			regPress(m, tea.KeyEnter)
			if f.cursor != 3 || !f.invalidPSK || len(f.psk) != 0 {
				t.Fatal("invalid key not rejected")
			}
			regPress(m, tea.KeyCtrlU)
		}
		regPress(m, key)
		buf := f.psk
		if len(buf) == 0 || strings.Contains(m.renderActiveOverlay(80, 24), key) {
			t.Fatal("unmasked entry")
		}
		regPress(m, tea.KeyEnter)
		if f.cursor != 4 || strings.Contains(m.renderActiveOverlay(80, 24), key) {
			t.Fatal("unsafe review")
		}
		if cancel {
			regPress(m, tea.KeyEsc)
		} else {
			cmd := m.handleTeamGitCredentialKey(tea.KeyMsg{Type: tea.KeyEnter})
			if cmd == nil || cmd().(cmdOutputMsg).text != uiText("updated_channel_psk") {
				t.Fatal("save failed")
			}
			if got, err := mesh.GetOrCreateSeed(m.orch.Paths, m.orch.Keystore, ""); err != nil || got != key {
				t.Fatal("wrong stored key")
			}
		}
		if !bytes.Equal(buf, make([]byte, len(buf))) || m.gitCredentials != nil || len(m.history) != h || len(m.items) != n {
			t.Fatal("secret form not cleared")
		}
	}
}
