package tui

import (
	"fmt"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/rock-lab/fedlite/internal/config"
)

type teamPicker struct {
	previous         overlayKind
	teams            []config.TeamEntry
	name             textinput.Model
	adding, deleting bool
	problem          string
}

func (m *Model) openTeamPicker() {
	m.teamPicker = teamPicker{previous: m.overlay, teams: config.LoadGlobalSettings().RegisteredTeams}
	m.overlay, m.overlayCursor = overlayTeams, 0
	for i, team := range m.teamPicker.teams {
		if config.ExpandPath(team.Path) == m.orch.Paths.TeamDir() {
			m.overlayCursor = i
			break
		}
	}
}

func (m *Model) teamPickerKey(key tea.KeyMsg) tea.Cmd {
	p := &m.teamPicker
	p.problem = ""
	if key.Type == tea.KeyEsc {
		if p.adding || p.deleting {
			p.adding, p.deleting = false, false
		} else {
			m.overlay = p.previous
		}
		return nil
	}
	if p.adding {
		if key.Type != tea.KeyEnter {
			var cmd tea.Cmd
			p.name, cmd = p.name.Update(key)
			return cmd
		}
		name := strings.TrimSpace(p.name.Value())
		if !filepath.IsLocal(name) || name == "." || strings.ContainsAny(name, "/\\") || strings.ContainsFunc(name, unicode.IsControl) {
			p.problem = uiText("enter_a_name_without_path")
			return nil
		}
		folder := filepath.Join(config.SysDir(), "teams", strings.ToLower(strings.ReplaceAll(name, " ", "_")))
		if err := m.orch.CreateTeam(folder, name); err != nil {
			p.problem = err.Error()
			return nil
		}
		m.overlay = overlayNone
		m.resetChatAfterTeamSwitch()
		agent := m.orch.ActiveAgent().Name
		return m.startGuidedOnboarding(agent, agent == "")
	}
	if key.Paste || key.Alt {
		return nil
	}
	n := len(p.teams)
	if p.deleting {
		switch key.String() {
		case "y", "Y":
			team := p.teams[m.overlayCursor]
			m.overlay = overlayNone
			return m.handleTeamCmd([]string{"delete", config.ExpandPath(team.Path)})
		case "n", "N":
			p.deleting = false
		}
		return nil
	}
	switch key.String() {
	case "n", "a", "+":
		p.adding = true
		p.name = textinput.New()
		p.name.Width = max(1, m.width-12)
		p.name.CharLimit = 80
		return p.name.Focus()
	case "up", "k":
		if n > 0 {
			m.overlayCursor = (m.overlayCursor + n - 1) % n
		}
	case "down", "j":
		if n > 0 {
			m.overlayCursor = (m.overlayCursor + 1) % n
		}
	case "d", "delete":
		if n <= 1 {
			p.problem = uiText("cannot_delete_the_only_remaining")
		} else {
			p.deleting = true
		}
	case "enter":
		if n == 0 {
			return nil
		}
		team := p.teams[m.overlayCursor]
		if config.ExpandPath(team.Path) == m.orch.Paths.TeamDir() {
			m.overlay = p.previous
			return nil
		}
		m.overlay = overlayNone
		return m.handleTeamCmd([]string{"switch", team.Path})
	}
	return nil
}

func (m *Model) renderTeamPicker(w, h int) string {
	p := &m.teamPicker
	title, footer := uiText("team_picker"), uiText("team_picker_keys")
	subtitle := ""
	var rows []string
	cursor := m.overlayCursor
	switch {
	case p.adding:
		p.name.Width = max(1, w-12)
		title, subtitle, footer = uiText("display_name_for_new_team"), uiText("team_setup_hint"), uiText("enter_next_esc_cancel")
		rows, cursor = []string{p.name.View()}, -1
	case p.deleting:
		team := p.teams[cursor]
		title, subtitle, footer = fmt.Sprintf(uiText("team_remove_title"), oneLine(team.Name)), uiText("team_keep_files"), uiText("team_remove_keys")
		rows, cursor = []string{oneLine(team.Path)}, -1
	default:
		for _, team := range p.teams {
			label := oneLine(team.Name)
			if config.ExpandPath(team.Path) == m.orch.Paths.TeamDir() {
				label += uiText("agent_active_tag")
			}
			rows = append(rows, label+"   "+oneLine(team.Path))
		}
	}
	if p.problem != "" {
		subtitle = oneLine(p.problem)
	}
	return m.renderOverlayModal(title, subtitle, rows, cursor, footer, w, h)
}
