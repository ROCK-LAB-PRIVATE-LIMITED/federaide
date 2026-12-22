package tui

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/charmbracelet/bubbles/cursor"
	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/react"
)

type scheduleProposalMsg struct {
	ctx                   context.Context
	prompt, agent, repeat string
	start                 time.Time
	reply                 chan bool
}

type schedulePanel struct {
	team          string
	list          []config.Schedule
	draft         *config.Schedule
	proposal      *scheduleProposalMsg
	fields        textinput.Model
	prompt        *textarea.Model
	promptInitial string
	cursor        int
	edit          string
	saving        bool
	err           string
	locked        bool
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

func (h *Hooks) ProposeSchedule(ctx context.Context, agent, prompt string, start time.Time, repeat string) bool {
	reply := make(chan bool, 1)
	if h.background || !h.send(scheduleProposalMsg{ctx: ctx, prompt: prompt, agent: agent, start: start, repeat: repeat, reply: reply}) {
		return false
	}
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
		Repeat: "once", Active: true, Tools: []string{"search_web"}}
}

func (m *Model) openScheduleProposal(msg scheduleProposalMsg) tea.Cmd {
	p := &schedulePanel{team: m.orch.Paths.TeamDir(), fields: textinput.New(), proposal: &msg,
		draft: m.newSchedule(msg.agent, msg.prompt)}
	p.draft.Automatic = true
	if target, ok := react.ProposedContractorSchedule(msg.ctx); ok {
		p.draft.ContractorResume = &target.Resume
		p.draft.Workspace = target.Workspace
		p.draft.Tools = []string{}
	}
	if slices.Contains(config.ScheduleRepeatOptions(), msg.repeat) {
		p.draft.Repeat = msg.repeat
	}
	if !msg.start.IsZero() {
		p.draft.Date, p.draft.Time = msg.start.Format("2006-01-02"), msg.start.Format("15:04")
	}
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
	if !key.Paste && !key.Alt && key.Type == tea.KeyEsc {
		switch {
		case p.prompt != nil:
			p.prompt = nil
			p.promptInitial = ""
		case p.edit != "":
			p.fields.Reset()
			p.edit, p.err = "", ""
		case p.draft != nil && p.proposal == nil:
			p.draft, p.cursor, p.err = nil, 0, ""
		default:
			m.closeSchedulePanel(false)
		}
		return nil
	}
	if !key.Paste && !key.Alt && key.Type == tea.KeyCtrlO && !strings.HasPrefix(p.edit, "schedule_password_") {
		return m.openSelectedScheduleTools(p)
	}
	if p.prompt != nil {
		if !key.Paste && !key.Alt && (key.Type == tea.KeyTab || key.Type == tea.KeyCtrlS) {
			if value := p.prompt.Value(); value != p.promptInitial {
				p.draft.Prompt = value
			}
			p.prompt = nil
			p.promptInitial = ""
			return nil
		}
		var cmd tea.Cmd
		*p.prompt, cmd = p.prompt.Update(key)
		return cmd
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
		limit = len(scheduleDraftRows(p.draft, p.proposal != nil)) - 1
	}
	switch key.String() {
	case "up", "k":
		p.cursor = max(0, p.cursor-1)
	case "down", "j":
		p.cursor = min(limit, p.cursor+1)
	case "left", "h":
		m.rotateScheduleOption(p, -1)
	case "right", "l":
		m.rotateScheduleOption(p, 1)
	case "t":
		return m.openSelectedScheduleTools(p)
	case "ctrl+s":
		if p.draft != nil {
			return p.editField("schedule_password_save", "")
		}
	case "enter", " ":
		if p.draft == nil && p.locked {
			return p.editField("schedule_password_unlock", "")
		}
		if p.draft == nil {
			m.editSelectedSchedule(p)
			return nil
		}
		return m.selectScheduleField(p)
	}
	return nil
}

func (m *Model) editSelectedSchedule(p *schedulePanel) {
	if p.cursor == 0 {
		p.draft = m.newSchedule(m.orch.ActiveAgent().Name, "")
	} else {
		draft := p.list[p.cursor-1]
		draft.Tools = slices.Clone(draft.Tools)
		p.draft = &draft
	}
	p.cursor, p.err = 0, ""
}

func (m *Model) openSelectedScheduleTools(p *schedulePanel) tea.Cmd {
	if p.draft != nil && p.draft.ContractorResume != nil {
		return nil
	}
	if p.draft == nil {
		if p.locked {
			return p.editField("schedule_password_unlock", "")
		}
		m.editSelectedSchedule(p)
		p.cursor = 2
	}
	return m.openScheduleTools(p)
}

func (m *Model) selectScheduleField(p *schedulePanel) tea.Cmd {
	if m.rotateScheduleOption(p, 1) {
		return nil
	}
	s := p.draft
	switch p.cursor {
	case 1:
		input := textarea.New()
		input.Prompt = ""
		input.ShowLineNumbers = false
		input.MaxHeight = 0
		input.CharLimit = max(8192, utf8.RuneCountInString(s.Prompt))
		styleComposerInputs(m.sty.Palette, &input, &p.fields)
		input.Cursor.SetMode(cursor.CursorStatic)
		input.SetValue(s.Prompt)
		input.Focus()
		input, _ = input.Update(tea.KeyMsg{Type: tea.KeyCtrlHome})
		p.prompt, p.err = &input, ""
		p.promptInitial = input.Value()
	case 2:
		return m.openSelectedScheduleTools(p)
	case 3:
		if s.ContractorResume == nil {
			return p.editField("schedule_folder", s.Workspace)
		}
	case 4:
		return p.editField("schedule_date", s.Date)
	case 5:
		return p.editField("schedule_time", s.Time)
	case 11:
		return p.editField("schedule_password_save", "")
	case 12:
		if p.proposal == nil {
			return p.editField("schedule_password_delete", "")
		}
	}
	return nil
}

func (m *Model) rotateScheduleOption(p *schedulePanel, step int) bool {
	s := p.draft
	if s == nil {
		return false
	}
	index := func(current, size int) int {
		if current < 0 && step < 0 {
			return size - 1
		}
		return (current + step + size) % size
	}
	switch p.cursor {
	case 0:
		if p.proposal == nil && s.ContractorResume == nil {
			agents := m.orch.Agents.AllAgents()
			if len(agents) > 0 {
				i := slices.IndexFunc(agents, func(a config.AgentConfig) bool { return strings.EqualFold(a.Name, s.Agent) })
				next := agents[index(i, len(agents))].Name
				if !strings.EqualFold(next, s.Agent) {
					s.Agent, s.Tools, s.ExternalTools = next, []string{"search_web"}, nil
				}
			}
		}
	case 6:
		if s.ContractorResume == nil {
			repeats := config.ScheduleRepeatOptions()
			s.Repeat = repeats[index(slices.Index(repeats, s.Repeat), len(repeats))]
		}
	case 7:
		s.Active = !s.Active
	case 8:
		s.Automatic = !s.Automatic
	case 9:
		s.State.Memory = !s.State.Memory
	case 10:
		s.State.Affect = !s.State.Affect
	default:
		return false
	}
	return true
}

func (p *schedulePanel) editField(key, value string) tea.Cmd {
	p.edit, p.err = key, ""
	p.fields.Reset()
	p.fields.EchoMode = textinput.EchoNormal
	if strings.HasPrefix(key, "schedule_password_") {
		p.fields.EchoMode = textinput.EchoPassword
		p.fields.EchoCharacter = '•'
	}
	p.fields.CharLimit = 8192
	p.fields.SetValue(value)
	return p.fields.Focus()
}

func (m *Model) finishScheduleField(p *schedulePanel) tea.Cmd {
	value := p.fields.Value()
	field := p.edit
	password := strings.HasPrefix(field, "schedule_password_")
	if password && value == "" {
		p.err = uiText("schedule_password_empty")
		return nil
	}
	p.fields.Reset()
	p.err = ""
	if !password {
		p.edit = ""
	}
	switch field {
	case "schedule_folder":
		if strings.TrimSpace(value) != "" {
			p.draft.Workspace = config.ExpandPath(value)
		}
	case "schedule_date":
		p.draft.Date = strings.TrimSpace(value)
	case "schedule_time":
		p.draft.Time = strings.TrimSpace(value)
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
			if m.orch.Paths.TeamDir() != p.team || p.proposal != nil && (p.proposal.ctx.Err() != nil || m.orch.Mode() == react.ModeFullAuto) {
				return scheduleSavedMsg{p, context.Canceled}
			}
			var err error
			if field == "schedule_password_unlock" || p.proposal != nil {
				_, readErr := m.orch.Keystore.Schedules(p.team)
				if errors.Is(readErr, config.ErrKeystoreLocked) {
					err = m.orch.Keystore.Unlock(value)
					if err != nil {
						return scheduleSavedMsg{p, err}
					}
				} else if readErr != nil {
					return scheduleSavedMsg{p, readErr}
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
	if errors.Is(msg.err, context.Canceled) {
		m.closeSchedulePanel(false)
		return nil
	}
	if msg.err != nil {
		if errors.Is(msg.err, config.ErrInvalidMasterPassword) {
			p.err = uiText("schedule_password_wrong")
			return p.fields.Focus()
		}
		var fieldErr *config.ScheduleFieldError
		detail := cleanMCPText(msg.err.Error())
		if errors.As(msg.err, &fieldErr) {
			detail = uiText("schedule_invalid_" + fieldErr.Field)
			if fieldErr.Field == "folder_access" {
				detail = fmt.Sprintf(detail, cleanMCPText(fieldErr.Error()))
			}
		}
		p.err = fmt.Sprintf(uiText("schedule_save_failed"), detail)
		if p.edit != "schedule_password_unlock" {
			p.edit = ""
		}
		return nil
	}
	p.edit = ""
	if p.proposal != nil {
		m.closeSchedulePanel(true)
		return nil
	}
	p.draft, p.cursor, p.err = nil, 0, ""
	return m.loadSchedules(p)
}

func schedulePromptPreview(prompt string) string {
	first, rest, _ := strings.Cut(strings.TrimSpace(prompt), "\n")
	first = backgroundText(strings.ReplaceAll(first, "\t", " "))
	if rest != "" {
		first += " …"
	}
	return first
}

func scheduleDraftRows(s *config.Schedule, proposal bool) []string {
	mark := func(on bool) string {
		if on {
			return "[x]"
		}
		return "[ ]"
	}
	agent := backgroundText(s.Agent)
	if !proposal {
		agent = "‹ " + agent + " ›"
	}
	rows := []string{
		uiText("schedule_agent") + "  " + agent,
		uiText("schedule_prompt") + "  " + schedulePromptPreview(s.Prompt),
		fmt.Sprintf("%s · %d", uiText("schedule_tools"), len(s.Tools)),
		uiText("schedule_folder") + "  " + backgroundText(s.Workspace),
		uiText("schedule_date") + "  " + s.Date,
		uiText("schedule_time") + "  " + s.Time,
		uiText("schedule_repeat") + "  ‹ " + uiText("schedule_repeat_"+s.Repeat) + " ›",
		mark(s.Active) + " " + uiText("schedule_enabled"),
		mark(s.Automatic) + " " + uiText("schedule_automatic"),
		mark(s.State.Memory) + " " + uiText("background_memory_permission"),
		mark(s.State.Affect) + " " + uiText("background_affect_permission"),
		uiText("schedule_save"),
	}
	if s.ContractorResume != nil {
		rows[2] = fmt.Sprintf(uiText("schedule_contractor_resume_target"), PrettyToolName(s.ContractorResume.Tool), s.ContractorResume.Reference)
	}
	if !proposal {
		rows = append(rows, uiText("schedule_delete"))
	}
	return rows
}

func (m *Model) renderSchedulePanel(w, h int) string {
	p := m.schedulePanel
	if p == nil {
		return ""
	}
	if p.prompt != nil {
		return m.renderSchedulePrompt(p.prompt, w, h)
	}
	if strings.HasPrefix(p.edit, "schedule_password_") {
		return m.renderSchedulePassword(p, w, h)
	}
	footer := uiText("schedule_list_controls")
	var rows []string
	if p.draft == nil {
		if p.locked {
			rows = append(rows, uiText("schedule_password_unlock"))
		} else {
			rows = append(rows, uiText("schedule_add"))
		}
		for _, job := range p.list {
			rows = append(rows, fmt.Sprintf("%s %s · %s · %s", job.Date, job.Time, backgroundText(job.Agent),
				schedulePromptPreview(job.Prompt)))
		}
	} else {
		rows = scheduleDraftRows(p.draft, p.proposal != nil)
		footer = uiText("schedule_controls")
	}
	if p.edit != "" {
		p.fields.Width = max(1, w-12)
		return m.renderOverlayModal(uiText("schedule_title"), uiText(p.edit), []string{p.fields.View()}, 0,
			uiText("schedule_field_controls"), w, h)
	}
	detail := p.err
	if detail == "" && p.draft != nil {
		if p.proposal != nil {
			detail = uiText("schedule_propose_review")
		}
		switch p.cursor {
		case 8:
			detail = uiText("schedule_automatic_help")
		case 9:
			detail = uiText("background_memory_help")
		case 10:
			detail = uiText("background_affect_help")
		}
	}
	return m.renderOverlayModal(uiText("schedule_title"), detail, rows, p.cursor, footer, w, h)
}

func (m *Model) renderSchedulePassword(p *schedulePanel, w, h int) string {
	title, controls := "schedule_save", "schedule_password_save_keys"
	switch p.edit {
	case "schedule_password_delete":
		title, controls = "schedule_delete", "schedule_password_delete_keys"
	case "schedule_password_unlock":
		title, controls = "schedule_password_unlock_title", "schedule_password_unlock_keys"
	}
	return m.renderKeyringPassword(&p.fields, title, controls, p.err, p.saving, w, h)
}

func (m *Model) renderKeyringPassword(field *textinput.Model, title, controls, detail string, checking bool, w, h int) string {
	box, innerW := fullWidthDialog(m.sty.DialogBox.Padding(0, 1), min(w, 54))
	if h < 7 {
		box, innerW = fullWidthDialog(m.sty.DialogBox.Border(lipgloss.Border{}).Padding(0), min(w, 54))
	}
	room := max(1, h-box.GetVerticalFrameSize())
	if checking {
		controls = "schedule_password_checking"
	}
	if width := max(1, innerW-3); field.Width != width {
		field.Width = width
		field.SetCursor(field.Position())
	}
	input := *field
	input.Prompt = ""
	input.Placeholder = uiText("schedule_password_label")
	input.TextStyle = m.sty.DialogTitle.Bold(false)
	input.PlaceholderStyle = m.sty.DialogHint
	var lines []string
	if room >= 3 {
		lines = append(lines, m.sty.DialogTitle.Render(TruncateANSI(uiText(title), innerW, "…")))
	}
	if room >= 5 && detail == "" {
		lines = append(lines, m.sty.DialogHint.Render(TruncateANSI(uiText("schedule_password_label"), innerW, "…")))
		input.Placeholder = ""
	}
	lines = append(lines, m.sty.ComposerFill.Padding(0, 1).Width(innerW).Render(input.View()))
	if room > len(lines)+1 && detail != "" {
		errLines := wrapPlainLine(detail, innerW)
		lines = append(lines, m.sty.DialogErr.Render(strings.Join(errLines[:min(len(errLines), room-len(lines)-1)], "\n")))
	}
	if room > len(lines) {
		lines = append(lines, m.sty.DialogHint.Render(TruncateANSI(uiText(controls), innerW, "…")))
	}
	return lipgloss.PlaceHorizontal(w, lipgloss.Center, box.Render(strings.Join(lines, "\n")))
}

func (m *Model) renderSchedulePrompt(input *textarea.Model, w, h int) string {
	box, innerW := fullWidthDialog(m.sty.DialogBox.Padding(0, 1), w)
	footer := wrapPlainLine(uiText("schedule_prompt_controls"), innerW)
	if h < box.GetVerticalFrameSize()+2+len(footer) {
		box, innerW = fullWidthDialog(m.sty.DialogBox.Border(lipgloss.Border{}).Padding(0), w)
		footer = wrapPlainLine(uiText("schedule_prompt_controls"), innerW)
	}
	rows := max(1, h-box.GetVerticalFrameSize())
	footer = footer[:min(len(footer), rows-1)]
	var parts []string
	if rows >= len(footer)+2 {
		parts = append(parts, m.sty.DialogTitle.Render(TruncateANSI(uiText("schedule_prompt"), innerW, "…")))
	}
	input.SetWidth(innerW)
	input.SetHeight(rows - len(footer) - len(parts))
	parts = append(parts, input.View())
	if len(footer) > 0 {
		parts = append(parts, m.sty.DialogHint.Render(strings.Join(footer, "\n")))
	}
	return box.Render(strings.Join(parts, "\n"))
}
