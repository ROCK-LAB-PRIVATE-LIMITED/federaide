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
	name, folder     textinput.Model
	step             int
	direct, pending  bool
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
	if p.pending {
		return nil
	}
	p.problem = ""
	if key.Type == tea.KeyEsc {
		if p.adding && p.direct {
			m.overlay = p.previous
		} else if p.adding || p.deleting {
			p.adding, p.deleting = false, false
		} else {
			m.overlay = p.previous
		}
		return nil
	}
	if p.adding {
		return m.teamSetupKey(key)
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
	case "n", "N", "a", "+":
		return m.beginTeamSetup()
	case "p", "P":
		return m.openPeerPermissions(true)
	case "r", "R":
		m.overlay = overlayNone
		return m.openTeamGitCredentials("relay", nil)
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
		cursor = -1
		footer = uiText("setup_nav")
		switch p.step {
		case 0:
			title, subtitle = uiText("display_name_for_new_team"), uiText("team_setup_hint")
			rows = []string{m.modalInputView(&p.name, w)}
		case 1:
			title, subtitle = uiText("team_directory"), uiText("team_directory_hint")
			rows = []string{m.modalInputView(&p.folder, w)}
		case 2:
			title, subtitle, footer = uiText("team_review"), uiText("team_review_hint"), uiText("team_confirm")
			rows = []string{oneLine(strings.TrimSpace(p.name.Value())), oneLine(p.path()), oneLine(config.WorkspaceForTeam(p.path()))}
			if p.pending {
				subtitle, footer = uiText("team_creating"), ""
			}
		}
		title = fmt.Sprintf("%d/3  %s", p.step+1, title)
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

type teamSetupResult struct{ err error }

func (m *Model) beginTeamSetup() tea.Cmd {
	p := &m.teamPicker
	p.adding, p.step, p.problem = true, 0, ""
	p.name, p.folder = textinput.New(), textinput.New()
	p.name.CharLimit = 80
	p.folder.CharLimit = 4096
	return p.name.Focus()
}

func (p *teamPicker) input() *textinput.Model {
	switch p.step {
	case 0:
		return &p.name
	case 1:
		return &p.folder
	}
	return nil
}

func (p *teamPicker) path() string {
	dir := strings.TrimSpace(p.folder.Value())
	if dir == "" {
		dir = strings.ToLower(strings.ReplaceAll(strings.TrimSpace(p.name.Value()), " ", "_"))
	}
	if !filepath.IsAbs(dir) && !strings.HasPrefix(dir, "~/") && !strings.HasPrefix(dir, `~\`) {
		dir = filepath.Join(config.SysDir(), "teams", dir)
	}
	return config.ExpandPath(dir)
}

func (m *Model) teamSetupKey(key tea.KeyMsg) tea.Cmd {
	p := &m.teamPicker
	field := p.input()
	switch key.Type {
	case tea.KeyShiftTab, tea.KeyCtrlB:
		if p.step == 0 {
			return nil
		}
		if field != nil {
			field.Blur()
		}
		p.step--
		return p.input().Focus()
	case tea.KeyTab, tea.KeyEnter:
	default:
		if field == nil {
			return nil
		}
		var cmd tea.Cmd
		*field, cmd = field.Update(key)
		return cmd
	}
	name := strings.TrimSpace(p.name.Value())
	if p.step == 0 {
		if !filepath.IsLocal(name) || name == "." || strings.ContainsAny(name, "/\\") || strings.ContainsFunc(name, unicode.IsControl) {
			p.problem = uiText("enter_a_name_without_path")
			return nil
		}
		for _, team := range p.teams {
			if strings.EqualFold(name, strings.TrimSpace(team.Name)) {
				p.problem = uiText("team_name_conflict")
				return nil
			}
		}
		p.name.Blur()
		p.folder.Placeholder = strings.ToLower(strings.ReplaceAll(name, " ", "_"))
		p.step++
		return p.folder.Focus()
	}
	dir := p.path()
	if p.step == 1 {
		raw := strings.TrimSpace(p.folder.Value())
		if raw != "" && (raw == "." || strings.ContainsFunc(raw, unicode.IsControl) || (!filepath.IsAbs(raw) && !strings.HasPrefix(raw, "~/") && !strings.HasPrefix(raw, `~\`) && !filepath.IsLocal(raw))) {
			p.problem = uiText("team_directory_invalid")
			return nil
		}
		if config.TeamConflict(p.teams, name, dir, "") {
			p.problem = uiText("team_name_conflict")
			return nil
		}
		p.folder.Blur()
		p.step++
		return nil
	}
	if key.Type != tea.KeyEnter {
		return nil
	}
	p.pending = true
	orch := m.orch
	return func() tea.Msg { return teamSetupResult{orch.CreateTeam(dir, name)} }
}
