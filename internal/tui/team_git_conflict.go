package tui

import (
	"fmt"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/rock-lab/fedlite/internal/teamgit"
)

const (
	teamGitUnselected = iota
	teamGitLocal
	teamGitRemote
)

type teamConflictDialog struct {
	conflict teamgit.Conflict
	choice   int
	confirm  bool
}

func (h *Hooks) OnTeamGitConflict(c teamgit.Conflict) { h.send(c) }

func (m *Model) teamGitCmd(action string, expected *teamgit.Conflict) tea.Cmd {
	orch := m.orch
	dir := orch.Paths.TeamDir()
	return func() tea.Msg {
		ok, detail, c := orch.TeamGitAction(dir, action, expected)
		if c != nil {
			return *c
		}
		if ok {
			return cmdOutputMsg{title: uiText("git"), text: action + ": " + detail}
		}
		if detail == "CONFLICT" {
			detail = uiText("team_git_unmerged")
		}
		return cmdOutputMsg{title: uiText("git"), text: action + uiText("failed_suffix") + detail}
	}
}

// Background pulls can finish during onboarding, typing or another modal.
// Keep the result until chat is available, without hijacking another dialog.
func (m *Model) showTeamConflict() {
	d := m.teamConflict
	if d == nil {
		return
	}
	if d.conflict.Dir != m.orch.Paths.TeamDir() {
		m.teamConflict = nil
		if m.overlay == overlayTeamConflict {
			m.overlay = overlayNone
		}
		return
	}
	if m.mode == modeChat && m.overlay == overlayNone && m.activeBackgroundChat() == nil && !m.orch.IsBusy() {
		m.overlay = overlayTeamConflict
	}
}

func (m *Model) teamConflictKey(key tea.KeyMsg) tea.Cmd {
	d := m.teamConflict
	if d == nil || key.Paste || key.Alt {
		return nil
	}
	closeDialog := func() { m.overlay = overlayNone; m.teamConflict = nil }
	if d.confirm {
		switch key.String() {
		case "esc", "n", "N":
			d.confirm = false
		case "y", "Y":
			action := "force-push"
			if d.choice == teamGitRemote {
				action = "hard-reset-remote"
			}
			closeDialog()
			return m.teamGitCmd(action, &d.conflict)
		}
		return nil
	}
	switch key.String() {
	case "up", "k", "down", "j":
		if d.choice == teamGitLocal || (d.choice == teamGitUnselected && (key.String() == "up" || key.String() == "k")) {
			d.choice = teamGitRemote
		} else {
			d.choice = teamGitLocal
		}
	case "enter":
		d.confirm = d.choice != teamGitUnselected
	}
	return nil
}

func (m *Model) renderTeamConflict(w, h int) string {
	d := m.teamConflict
	if d == nil {
		return ""
	}
	c := d.conflict
	title := uiText("team_git_conflict")
	label := oneLine(m.orch.Paths.TeamName()) + " · " + oneLine(c.Branch)
	if d.confirm {
		warning := "team_git_local_warning"
		if d.choice == teamGitRemote {
			warning = "team_git_remote_warning"
		}
		return m.renderOverlayModal(title, uiText(warning), []string{label, fmt.Sprintf(uiText("team_git_revisions"), c.Local, c.Remote)}, -1, uiText("team_git_confirm_keys"), w, h)
	}
	rows := []string{uiText("team_git_local"), uiText("team_git_remote")}
	return m.renderOverlayModal(title, label+"\n"+uiText("team_git_merge_failed"), rows, d.choice-1, uiText("team_git_choice_keys"), w, h)
}
