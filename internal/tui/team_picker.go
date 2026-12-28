package tui

import (
	"bytes"
	"fmt"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/gitauth"
	"github.com/rock-lab/fedlite/internal/gitrepo"
	"github.com/rock-lab/fedlite/internal/orchestrator"
)

const (
	setupName = iota
	setupFolder
	setupIdentity
	setupTeamURL
	setupTeamUser
	setupTeamPAT
	setupWorkspaceURL
	setupWorkspaceUser
	setupWorkspacePAT
	setupReview
)

type teamPicker struct {
	editing, restore bool
	original         teamEditDefaults
	source           config.TeamEntry
	previous         overlayKind
	teams            []config.TeamEntry
	name, folder     textinput.Model
	identity         textarea.Model
	remotes          [2]*ideGitForm
	step             int
	direct, pending  bool
	adding, deleting bool
	problem, saved   string
}

func (m *Model) openTeamPicker() {
	m.teamPicker.clearTokens()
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
	if p.pending || (p.adding && p.step == setupTeamURL && p.remotes[0].checking && key.Type != tea.KeyEsc) {
		return nil
	}
	p.problem, p.saved = "", ""
	if key.Type == tea.KeyEsc {
		p.clearTokens()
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
	case "e", "E":
		if n == 0 {
			return nil
		}
		team := p.teams[m.overlayCursor]
		dir := config.ExpandPath(team.Path)
		cmd := m.beginTeamSetup()
		p.editing = true
		p.name.CharLimit = max(p.name.CharLimit, len(team.Name))
		p.name.SetValue(team.Name)
		p.name.CursorEnd()
		p.folder.SetValue(dir)
		p.folder.CursorEnd()
		p.source = team
		p.original = teamEditDefaults{}
		return cmd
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
	subtitle := p.saved
	var rows []string
	cursor := m.overlayCursor
	switch {
	case p.adding:
		cursor = -1
		footer = uiText("setup_nav")
		switch p.step {
		case setupName:
			title, subtitle = uiText("display_name_for_new_team"), uiText("team_setup_hint")
			rows = []string{m.modalInputView(&p.name, w)}
		case setupFolder:
			title, subtitle = uiText("team_directory"), uiText("team_directory_hint")
			rows = []string{m.modalInputView(&p.folder, w)}
		case setupIdentity:
			title, subtitle, footer = uiText("team_identity_title"), uiText("team_identity_hint"), uiText("team_identity_keys")
			box, inner := fullWidthDialog(m.sty.DialogBox, w)
			hint := subtitle
			if p.problem != "" {
				hint = oneLine(p.problem)
			}
			hintHeight := strings.Count(m.sty.DialogHint.Width(inner).Render(hint), "\n") + 1
			p.identity.SetWidth(max(1, modalRowWidth(m.sty.PopupNormal, inner)))
			available := h - box.GetVerticalFrameSize() - 4 - hintHeight
			if available > 1 {
				rows = append(rows, oneLine(p.name.Value()))
				available--
			}
			p.identity.SetHeight(min(6, max(1, available)))
			rows = append(rows, strings.Split(p.identity.View(), "\n")...)
		case setupReview:
			title, subtitle, footer = uiText("team_review"), uiText("team_review_hint"), uiText("team_confirm")
			rows = []string{oneLine(strings.TrimSpace(p.name.Value())), oneLine(p.path()), oneLine(config.WorkspaceForTeam(p.path()))}
			if identity := strings.TrimSpace(p.identity.Value()); identity != "" && !p.restore {
				rows = append(rows, oneLine(identity))
			}
			for i, f := range p.remotes {
				if url := strings.TrimSpace(f.fields[0].Value()); url != "" {
					rows = append(rows, remoteLabel(i)+" · "+oneLine(url))
					if user := strings.TrimSpace(f.fields[1].Value()); user != "" {
						rows = append(rows, oneLine(user))
					}
				}
			}
			if p.canRestore() {
				subtitle, footer = uiText("team_save_hint"), uiText("team_choice_keys")
				cursor = 0
				if p.restore {
					cursor = 1
					subtitle = uiText("team_restore_hint")
				}
				rows = append([]string{uiText("team_save_choice"), uiText("team_restore_choice")}, rows...)
			}
			if p.pending {
				subtitle, footer = uiText("team_creating"), ""
				if p.restore {
					subtitle = uiText("team_restoring")
				}
			}
		default:
			repo, field := p.remoteField()
			title = remoteLabel(repo) + " · " + uiText([]string{"team_setup_url", "team_setup_username", "team_setup_pat"}[field])
			subtitle = uiText("team_optional")
			if field == 0 {
				subtitle = uiText("team_optional_remote")
			}
			if field == 2 {
				subtitle = uiText("team_optional_pat")
				rows = []string{strings.Repeat("•", min(len(p.remotes[repo].token), max(1, w-12)))}
			} else {
				rows = []string{m.modalInputView(p.input(), w)}
			}
		}
		if p.editing {
			if p.step == setupName {
				title = uiText("team_edit_name")
			}
			title = uiText("edit") + " · " + title
			if p.step == setupName {
				subtitle = oneLine(p.source.Name)
			}
			if p.step == setupTeamURL || p.step == setupWorkspaceURL {
				i, _ := p.remoteField()
				if p.original.remote[i].URL != "" {
					subtitle = uiText("team_edit_url")
				}
			}
			if p.step == setupFolder {
				subtitle = uiText("team_edit_folder")
			}
			if p.step == setupTeamPAT || p.step == setupWorkspacePAT {
				i, _ := p.remoteField()
				if p.original.remote[i].URL == p.remotes[i].fields[0].Value() {
					subtitle = uiText("team_edit_pat")
				} else if p.original.remote[i].URL != "" {
					subtitle = uiText("team_edit_new_pat")
				}
			}
			if p.step == setupReview {
				subtitle = uiText("team_edit_review")
				if from := config.ExpandPath(p.source.Path); from != p.original.dir {
					subtitle = uiText("team_edit_rebind")
					if p.original.moveFrom != "" {
						subtitle = uiText("team_edit_move")
						rows[2] = oneLine(config.WorkspaceForTeam(from))
					}
					rows = append([]string{rows[0], oneLine(from) + " →", oneLine(p.original.dir)}, rows[2:]...)
				}
				if p.pending {
					subtitle = uiText("saving")
				}
			}
		} else {
			title = fmt.Sprintf("%d/%d  %s", p.step+1, setupReview+1, title)
		}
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

func remoteLabel(i int) string {
	if i == 0 {
		return uiText("team_directory")
	}
	return uiText("team_workspace_folder")
}

func (p *teamPicker) clearTokens() {
	for _, f := range p.remotes {
		if f != nil {
			clear(f.token)
			f.token = nil
		}
	}
}

func (p *teamPicker) remoteField() (int, int) {
	offset := p.step - setupTeamURL
	return offset / 3, offset % 3
}

func (p *teamPicker) focus() tea.Cmd {
	if p.step == setupIdentity {
		return p.identity.Focus()
	}
	if input := p.input(); input != nil {
		return input.Focus()
	}
	return nil
}

func (m *Model) beginTeamSetup() tea.Cmd {
	p := &m.teamPicker
	p.editing, p.restore = false, false
	p.adding, p.step, p.problem = true, 0, ""
	p.clearTokens()
	p.name, p.folder, p.identity = textinput.New(), textinput.New(), textarea.New()
	p.identity.ShowLineNumbers = false
	p.identity.Prompt = "> "
	p.identity.CharLimit = 4096
	for i, kind := range []string{"git", "workspace"} {
		f := newGitCredentialForm(kind, "", "")
		f.fields[0].Prompt = ""
		f.fields[1].Prompt = ""
		p.remotes[i] = f
	}
	p.name.CharLimit = 80
	p.folder.CharLimit = 4096
	return p.name.Focus()
}

func (p *teamPicker) input() *textinput.Model {
	switch p.step {
	case setupName:
		return &p.name
	case setupFolder:
		return &p.folder
	case setupIdentity:
		return nil
	default:
		if p.step < setupReview {
			repo, field := p.remoteField()
			if field < 2 {
				return &p.remotes[repo].fields[field]
			}
		}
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

func (p *teamPicker) canRestore() bool {
	return !p.editing && p.step == setupReview && strings.TrimSpace(p.remotes[0].fields[0].Value()) != ""
}

func (m *Model) teamSetupKey(key tea.KeyMsg) tea.Cmd {
	p := &m.teamPicker
	field := p.input()
	if p.canRestore() && !key.Paste && !key.Alt {
		switch key.Type {
		case tea.KeyUp, tea.KeyDown, tea.KeyLeft, tea.KeyRight, tea.KeyTab:
			p.restore = !p.restore
			return nil
		}
	}
	if p.step == setupIdentity {
		switch key.String() {
		case "enter", "tab", "shift+tab", "ctrl+b":
			p.identity.Blur()
		default:
			switch key.String() {
			case "shift+enter", "alt+enter", "ctrl+j":
				key = tea.KeyMsg{Type: tea.KeyEnter}
			}
			var cmd tea.Cmd
			p.identity, cmd = p.identity.Update(key)
			return cmd
		}
	}
	switch key.Type {
	case tea.KeyShiftTab, tea.KeyCtrlB:
		p.restore = false
		if p.step == setupName {
			return nil
		}
		if field != nil {
			field.Blur()
		}
		p.step--
		if p.step == setupWorkspacePAT || p.step == setupTeamPAT {
			repo, _ := p.remoteField()
			if strings.TrimSpace(p.remotes[repo].fields[0].Value()) == "" {
				p.step -= 2
			}
		}
		return p.focus()
	case tea.KeyTab, tea.KeyEnter:
	default:
		if field == nil {
			if p.step == setupTeamPAT || p.step == setupWorkspacePAT {
				repo, _ := p.remoteField()
				f := p.remotes[repo]
				f.token = editCredential(f.token, key)
			}
			return nil
		}
		var cmd tea.Cmd
		old := field.Value()
		*field, cmd = field.Update(key)
		if (p.step == setupTeamURL || p.step == setupWorkspaceURL) && field.Value() != old {
			repo, _ := p.remoteField()
			f := p.remotes[repo]
			clear(f.token)
			f.token = f.token[:0]
		}
		return cmd
	}
	name := strings.TrimSpace(p.name.Value())
	if p.step == setupName {
		if !filepath.IsLocal(name) || name == "." || strings.ContainsAny(name, "/\\") || strings.ContainsFunc(name, unicode.IsControl) {
			p.problem = uiText("enter_a_name_without_path")
			return nil
		}
		for _, team := range p.teams {
			if p.editing && team.Path == p.source.Path {
				continue
			}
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
	if p.step == setupFolder {
		raw := strings.TrimSpace(p.folder.Value())
		if raw != "" && (raw == "." || strings.ContainsFunc(raw, unicode.IsControl) || (!filepath.IsAbs(raw) && !strings.HasPrefix(raw, "~/") && !strings.HasPrefix(raw, `~\`) && !filepath.IsLocal(raw))) {
			p.problem = uiText("team_directory_invalid")
			return nil
		}
		source := ""
		if p.editing {
			source = config.ExpandPath(p.source.Path)
			if raw == "" {
				p.problem = uiText("team_directory_invalid")
				return nil
			}
		}
		if config.TeamConflict(p.teams, name, dir, source) {
			p.problem = uiText("team_name_conflict")
			return nil
		}
		if p.editing && p.original.dir != dir {
			p.pending = true
			paths, ks, form := m.orch.Paths.Snapshot(), m.orch.Keystore, p.remotes[0]
			return func() tea.Msg { return loadTeamEdit(paths, ks, source, dir, form) }
		}
	}
	if p.editing && (p.step == setupTeamPAT || p.step == setupWorkspacePAT) {
		i, _ := p.remoteField()
		f := p.remotes[i]
		if p.original.remote[i].URL != "" && f.fields[0].Value() != p.original.remote[i].URL && len(bytes.TrimSpace(f.token)) == 0 {
			p.problem = uiText("team_edit_new_pat")
			return nil
		}
	}
	if p.step < setupReview {
		if p.step == setupTeamURL || p.step == setupWorkspaceURL {
			repo, _ := p.remoteField()
			f := p.remotes[repo]
			raw := strings.TrimSpace(field.Value())
			if raw == "" && p.editing && p.original.remote[repo].URL != "" {
				raw = p.original.remote[repo].URL
				field.SetValue(raw)
			}
			if raw == "" {
				clear(f.token)
				f.token = f.token[:0]
				f.fields[1].SetValue("")
				p.step += 2
			} else {
				url, err := gitauth.ValidateRemoteURL(raw)
				if err != nil {
					p.problem = err.Error()
					return nil
				}
				if repo == 1 && gitrepo.SameRemote(url, p.remotes[0].fields[0].Value()) {
					p.problem = uiText("workspace_git_separate_remote")
					return nil
				}
				field.SetValue(url)
				if p.step == setupTeamURL && (!p.editing || url != p.original.remote[0].URL) {
					cmd := checkAccess(f, url)
					p.problem = f.problem
					return cmd
				}
			}
		}
		if field != nil {
			field.Blur()
		}
		p.step++
		return p.focus()
	}
	if key.Type != tea.KeyEnter {
		return nil
	}
	p.pending = true
	orch := m.orch
	setup := orchestrator.TeamSetup{Restore: p.canRestore() && p.restore, Identity: strings.TrimSpace(p.identity.Value())}
	for i, remote := range []*orchestrator.TeamRemote{&setup.Team, &setup.Workspace} {
		f := p.remotes[i]
		remote.URL = strings.TrimSpace(f.fields[0].Value())
		remote.Username = strings.TrimSpace(f.fields[1].Value())
		remote.PAT = f.token
		f.token = nil
	}
	if p.editing {
		original, source := p.original, p.source
		setup.Identity = p.identity.Value()
		return func() tea.Msg { return teamSetupResult{saveTeamEdit(orch, source, name, original, setup)} }
	}
	return func() tea.Msg { return teamSetupResult{orch.CreateTeamWithSetup(dir, name, setup)} }
}
