package tui

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/react"
)

type scheduleProposalMsg struct {
	ctx           context.Context
	prompt, agent string
	reply         chan bool
}

type schedulePanel struct {
	team     string
	list     []config.Schedule
	draft    *config.Schedule
	proposal *scheduleProposalMsg
	fields   textinput.Model
	cursor   int
	edit     string
	saving   bool
	err      string
	locked   bool
}

type schedulesLoadedMsg struct {
	panel *schedulePanel
	items map[string]config.Schedule
	err   error
}

type scheduleSavedMsg struct {
	panel *schedulePanel
	err   error
}

func (h *Hooks) ProposeSchedule(ctx context.Context, agent, prompt string) bool {
	reply := make(chan bool, 1)
	h.send(scheduleProposalMsg{ctx: ctx, prompt: prompt, agent: agent, reply: reply})
	select {
	case <-ctx.Done():
		return false
	case result := <-reply:
		return result
	}
}

func (m *Model) openSchedulePanel() tea.Cmd {
	p := &schedulePanel{team: m.orch.Paths.TeamDir(), fields: textinput.New()}
	m.overlay, m.schedulePanel = overlaySchedules, p
	return m.loadSchedules(p)
}

func (m *Model) loadSchedules(p *schedulePanel) tea.Cmd {
	return func() tea.Msg {
		items, err := m.orch.Keystore.Schedules(p.team)
		return schedulesLoadedMsg{p, items, err}
	}
}

func (m *Model) finishSchedulesLoad(msg schedulesLoadedMsg) tea.Cmd {
	p := m.schedulePanel
	if p == nil || msg.panel != p {
		return nil
	}
	if msg.err != nil {
		p.locked = errors.Is(msg.err, config.ErrKeystoreLocked)
		p.err = uiText("schedule_keyring_unavailable")
		return nil
	}
	p.locked, p.err = false, ""
	p.list = nil
	for _, job := range msg.items {
		p.list = append(p.list, job)
	}
	slices.SortFunc(p.list, func(a, b config.Schedule) int { return strings.Compare(a.ID, b.ID) })
	p.cursor = min(p.cursor, len(p.list))
	return nil
}

func (m *Model) newSchedule(agent, prompt string) *config.Schedule {
	now := time.Now().Add(time.Minute)
	return &config.Schedule{ID: rand.Text(), Agent: agent, Prompt: prompt,
		Workspace: m.orch.Paths.WorkspaceDir(), Date: now.Format("2006-01-02"), Time: now.Format("15:04"),
		Repeat: "daily", Active: true, Tools: []string{"search_web"}}
}

func (m *Model) openScheduleProposal(msg scheduleProposalMsg) tea.Cmd {
	p := &schedulePanel{team: m.orch.Paths.TeamDir(), fields: textinput.New(), proposal: &msg,
		draft: m.newSchedule(msg.agent, msg.prompt)}
	m.overlay, m.schedulePanel = overlaySchedules, p
	return nil
}

func (m *Model) closeSchedulePanel(approved bool) {
	p := m.schedulePanel
	if p != nil {
		p.fields.Reset()
		if p.proposal != nil {
			p.proposal.reply <- approved
		}
	}
	m.overlay, m.schedulePanel = overlayNone, nil
}

func (m *Model) scheduleKey(key tea.KeyMsg) tea.Cmd {
	p := m.schedulePanel
	if p == nil || p.saving {
		return nil
	}
	if key.Type == tea.KeyEsc {
		switch {
		case p.edit != "":
			p.fields.Reset()
			p.edit = ""
		case p.draft != nil && p.proposal == nil:
			p.draft, p.cursor, p.err = nil, 0, ""
		default:
			m.closeSchedulePanel(false)
		}
		return nil
	}
	if p.edit != "" {
		if key.Type != tea.KeyEnter || key.Paste {
			var cmd tea.Cmd
			p.fields, cmd = p.fields.Update(key)
			return cmd
		}
		return m.finishScheduleField(p)
	}
	limit := len(p.list)
	if p.draft != nil {
		limit = len(scheduleDraftRows(p.draft)) - 1
	}
	switch key.String() {
	case "up", "k":
		p.cursor = max(0, p.cursor-1)
	case "down", "j":
		p.cursor = min(limit, p.cursor+1)
	case "ctrl+o":
		if p.draft != nil {
			return m.openScheduleTools(p)
		}
	case "ctrl+s":
		if p.draft != nil {
			return p.editField("schedule_password_save", "")
		}
	case "enter", " ":
		if p.draft == nil && p.locked {
			return p.editField("schedule_password_unlock", "")
		}
		if p.draft == nil {
			if p.cursor == 0 {
				p.draft = m.newSchedule(m.orch.ActiveAgent().Name, "")
			} else if p.cursor <= len(p.list) {
				draft := p.list[p.cursor-1]
				draft.Tools = slices.Clone(draft.Tools)
				p.draft = &draft
			}
			p.cursor, p.err = 0, ""
			return nil
		}
		return m.selectScheduleField(p)
	}
	return nil
}

func (m *Model) selectScheduleField(p *schedulePanel) tea.Cmd {
	s := p.draft
	switch p.cursor {
	case 0:
		agents := m.orch.Agents.AllAgents()
		if len(agents) > 0 && p.proposal == nil {
			i := slices.IndexFunc(agents, func(a config.AgentConfig) bool { return a.Name == s.Agent })
			next := agents[(i+1)%len(agents)].Name
			if next != s.Agent {
				s.Agent, s.Tools, s.ExternalTools = next, []string{"search_web"}, nil
			}
		}
	case 1:
		return p.editField("schedule_prompt", s.Prompt)
	case 2:
		return p.editField("schedule_folder", s.Workspace)
	case 3:
		return p.editField("schedule_date", s.Date)
	case 4:
		return p.editField("schedule_time", s.Time)
	case 5:
		repeats := []string{"daily", "weekly", "monthly", "annually"}
		s.Repeat = repeats[(slices.Index(repeats, s.Repeat)+1)%len(repeats)]
	case 6:
		s.Active = !s.Active
	case 7:
		s.Automatic = !s.Automatic
	case 8:
		return m.openScheduleTools(p)
	case 9:
		return p.editField("schedule_password_save", "")
	case 10:
		if p.proposal == nil {
			return p.editField("schedule_password_delete", "")
		}
	}
	return nil
}

func (p *schedulePanel) editField(key, value string) tea.Cmd {
	p.edit, p.err = key, ""
	p.fields.Reset()
	p.fields.EchoMode = textinput.EchoNormal
	if strings.HasPrefix(key, "schedule_password_") {
		p.fields.EchoMode = textinput.EchoPassword
	}
	p.fields.CharLimit = 8192
	p.fields.SetValue(value)
	return p.fields.Focus()
}

func (m *Model) finishScheduleField(p *schedulePanel) tea.Cmd {
	value := p.fields.Value()
	field := p.edit
	p.fields.Reset()
	p.edit = ""
	switch field {
	case "schedule_prompt":
		p.draft.Prompt = value
	case "schedule_folder":
		if strings.TrimSpace(value) != "" {
			p.draft.Workspace = config.ExpandPath(value)
		}
	case "schedule_date":
		p.draft.Date = value
	case "schedule_time":
		p.draft.Time = value
	case "schedule_password_save", "schedule_password_delete", "schedule_password_unlock":
		if p.proposal != nil && (p.proposal.ctx.Err() != nil || m.orch.Mode() == react.ModeFullAuto) {
			m.closeSchedulePanel(false)
			return nil
		}
		if m.orch.Paths.TeamDir() != p.team {
			m.closeSchedulePanel(false)
			return nil
		}
		p.saving = true
		var draft config.Schedule
		if p.draft != nil {
			draft = *p.draft
		}
		return func() tea.Msg {
			var err error
			if field == "schedule_password_unlock" || p.proposal != nil {
				_, readErr := m.orch.Keystore.Schedules(p.team)
				if errors.Is(readErr, config.ErrKeystoreLocked) {
					err = m.orch.Keystore.Unlock(value)
					if err != nil {
						return scheduleSavedMsg{p, err}
					}
				}
			}
			if field == "schedule_password_save" {
				err = m.orch.Keystore.SaveSchedule(p.team, value, draft)
			} else if field == "schedule_password_delete" {
				err = m.orch.Keystore.DeleteSchedule(p.team, value, draft.ID)
			}
			return scheduleSavedMsg{p, err}
		}
	}
	return nil
}

func (m *Model) finishScheduleSave(msg scheduleSavedMsg) tea.Cmd {
	p := m.schedulePanel
	if p == nil || p != msg.panel {
		return nil
	}
	p.saving = false
	if msg.err != nil {
		p.err = uiText("schedule_save_failed")
		return nil
	}
	if p.proposal != nil {
		m.closeSchedulePanel(true)
		return nil
	}
	p.draft, p.cursor, p.err = nil, 0, ""
	return m.loadSchedules(p)
}

func scheduleDraftRows(s *config.Schedule) []string {
	mark := func(on bool) string {
		if on {
			return "[x]"
		}
		return "[ ]"
	}
	rows := []string{
		uiText("schedule_agent") + "  " + backgroundText(s.Agent),
		uiText("schedule_prompt") + "  " + strings.ReplaceAll(backgroundText(s.Prompt), "\n", " "),
		uiText("schedule_folder") + "  " + backgroundText(s.Workspace),
		uiText("schedule_date") + "  " + s.Date,
		uiText("schedule_time") + "  " + s.Time,
		uiText("schedule_repeat") + "  " + uiText("schedule_repeat_"+s.Repeat),
		mark(s.Active) + " " + uiText("schedule_enabled"),
		mark(s.Automatic) + " " + uiText("schedule_automatic"),
	}
	rows = append(rows, fmt.Sprintf("%s · %d", uiText("schedule_tools"), len(s.Tools)))
	return append(rows, uiText("schedule_save"), uiText("schedule_delete"))
}

func (m *Model) renderSchedulePanel(w, h int) string {
	p := m.schedulePanel
	if p == nil {
		return ""
	}
	footer := uiText("schedule_controls")
	var rows []string
	if p.draft == nil {
		if p.locked {
			rows = append(rows, uiText("schedule_password_unlock"))
		} else {
			rows = append(rows, uiText("schedule_add"))
		}
		for _, job := range p.list {
			rows = append(rows, fmt.Sprintf("%s %s · %s · %s", job.Date, job.Time, backgroundText(job.Agent),
				strings.ReplaceAll(backgroundText(job.Prompt), "\n", " ")))
		}
	} else {
		rows = scheduleDraftRows(p.draft)
		if p.proposal != nil {
			rows = rows[:len(rows)-1]
		}
	}
	if p.edit != "" {
		p.fields.Width = max(1, w-12)
		return m.renderOverlayModal(uiText("schedule_title"), uiText(p.edit), []string{p.fields.View()}, 0,
			uiText("schedule_controls"), w, h)
	} else if p.err != "" {
		footer = p.err + "\n" + footer
	}
	return m.renderOverlayModal(uiText("schedule_title"), "", rows, p.cursor, footer, w, h)
}
