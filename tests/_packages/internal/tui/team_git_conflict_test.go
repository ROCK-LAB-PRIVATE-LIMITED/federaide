package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/rock-lab/fedlite/internal/teamgit"
	"github.com/rock-lab/fedlite/tests/_fixtures"
)

func TestTeamConflictDialog(t *testing.T) {
	base, _ := fixtures.GitService(t)
	m := regModel(t)
	paths, ks := m.orch.Paths, m.orch.Keystore
	here, peer := paths.TeamDir(), t.TempDir()
	teamgit.InitTeamGitRepo(peer, ks, nil)
	for _, dir := range []string{here, peer} {
		if err := teamgit.SaveTeamGitRemote(paths, ks, base+"/team.git", "tester", []byte("fixture-only"), dir); err != nil {
			t.Fatal(err)
		}
	}
	write := func(dir, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	verify := func(dir, body string) {
		t.Helper()
		got, err := os.ReadFile(filepath.Join(dir, "README.md"))
		if err != nil || string(got) != body {
			t.Fatal(dir, string(got), err)
		}
	}
	run := func(dir, action string) {
		t.Helper()
		if ok, detail := teamgit.SyncTeamRemote(paths, ks, nil, action, dir, nil); !ok {
			t.Fatal(action, detail)
		}
	}
	write(here, "base")
	run(here, "push")
	run(peer, "hard-reset-remote")
	write(peer, "remote")
	run(peer, "push")
	write(here, "local")
	open := func() {
		t.Helper()
		cmd := m.handleTeamCmd([]string{"sync"})
		msg := cmd()
		m.Update(msg)
		if m.overlay != overlayTeamConflict {
			t.Fatalf("no dialog: %v", msg)
		}
		view := ansi.Strip(m.renderActiveOverlay(110, 25))
		for _, label := range []string{"Keep Local", "Keep Remote", "Ctrl+Q"} {
			if !strings.Contains(view, label) {
				t.Fatal(view)
			}
		}
		if strings.Contains(view, "Cancel") || strings.Contains(view, "Retry") || strings.Contains(view, "› ") {
			t.Fatal(view)
		}
		regPress(m, tea.KeyEnter, tea.KeyEsc, "y")
		if m.overlay != overlayTeamConflict || m.teamConflict.confirm || m.teamConflict.choice != teamGitUnselected {
			t.Fatal("dialog dismissed or accepted without selection")
		}
	}
	open()
	regPress(m, tea.KeyDown, tea.KeyEnter)
	if !m.teamConflict.confirm {
		t.Fatal("expected confirmation")
	}
	regPress(m, tea.KeyEsc)
	if m.teamConflict.confirm {
		t.Fatal("did not return to choices")
	}
	verify(here, "local")
	verify(peer, "remote")
	act := func(k any) tea.Msg {
		t.Helper()
		_, cmd := m.updateInner(regKey(k))
		if cmd == nil {
			t.Fatal("missing command")
		}
		result := cmd()
		m.Update(result)
		return result
	}
	regPress(m, tea.KeyEnter, "n", tea.KeyEnter)
	act("y")
	run(peer, "hard-reset-remote")
	verify(peer, "local")
	write(peer, "updated remote")
	run(peer, "push")
	write(here, "updated local")
	open()
	regPress(m, tea.KeyDown, tea.KeyDown, tea.KeyEnter)
	write(here, "changed after prompt")
	act("y")
	verify(here, "changed after prompt")
	open()
	regPress(m, tea.KeyDown, tea.KeyDown, tea.KeyEnter)
	act("y")
	verify(here, "updated remote")
	write(peer, "remote ahead")
	run(peer, "push")
	write(here, "another local edit")
	c := teamgit.AutoCommitState(t.Context(), paths, ks, nil, here, "automatic checkpoint", nil)
	if c == nil {
		t.Fatal("background sync dropped conflict")
	}
	m.Update(*c)
	regPress(m, tea.KeyDown, tea.KeyEnter)
	write(peer, "newer remote")
	run(peer, "push")
	act("y")
	run(peer, "hard-reset-remote")
	verify(peer, "newer remote")
	verify(here, "another local edit")
}

func TestTeamConflictDeferred(t *testing.T) {
	m := regModel(t)
	m.openTeamPicker()
	c := teamgit.Conflict{Dir: m.orch.Paths.TeamDir(), Branch: "main"}
	m.Update(c)
	if m.overlay != overlayTeams {
		t.Fatal("interrupted another dialog")
	}
	regPress(m, tea.KeyEsc)
	if m.overlay != overlayTeamConflict {
		t.Fatal("lost deferred conflict")
	}
	regPress(m, tea.KeyEsc, tea.KeyUp, tea.KeyEnter)
	if m.teamConflict == nil || !m.teamConflict.confirm || m.teamConflict.choice != teamGitRemote {
		t.Fatal("expected remote confirmation")
	}
	_, quit := m.Update(regKey(tea.KeyCtrlQ))
	if !m.quitting || quit == nil {
		t.Fatal("quit blocked")
	}
}

func TestTeamConflictOtherTeam(t *testing.T) {
	m := regModel(t)
	c := teamgit.Conflict{Dir: t.TempDir()}
	m.Update(c)
	if m.overlay != overlayNone || m.teamConflict != nil {
		t.Fatal("offered another team's conflict")
	}
}
