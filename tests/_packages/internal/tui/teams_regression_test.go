package tui

import (
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/gitrepo"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestRegressionTeamCommands(t *testing.T) {
	m := regModel(t)
	for _, arg := range []string{"create", "switch", "delete", "workspace bad"} {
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
