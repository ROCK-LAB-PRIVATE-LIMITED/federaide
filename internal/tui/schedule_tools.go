package tui

import (
	"context"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/react"
)

type scheduleToolPicker struct {
	panel   *schedulePanel
	tools   []string
	grants  map[string]config.ScheduleToolGrant
	input   textinput.Model
	editing *react.ScheduledToolOption
	status  string
	cancel  context.CancelFunc
}

type scheduleOptionsMsg struct {
	picker *toolPicker
	opts   []react.ScheduledToolOption
}

type scheduleGrantMsg struct {
	picker *toolPicker
	grant  config.ScheduleToolGrant
	err    error
}

func (m *Model) openScheduleTools(panel *schedulePanel) tea.Cmd {
	agent, ok := m.orch.Agents.GetAgent(panel.draft.Agent)
	if !ok {
		panel.err = uiText("schedule_tool_agent_denied")
		return nil
	}
	p := &toolPicker{agent: agent.Name, team: panel.team, draft: agent, saving: true, job: &scheduleToolPicker{
		panel: panel, tools: append([]string{}, panel.draft.Tools...), grants: maps.Clone(panel.draft.ExternalTools),
		input: textinput.New(), status: uiText("schedule_tools_loading"),
	}}
	if p.job.grants == nil {
		p.job.grants = make(map[string]config.ScheduleToolGrant)
	}
	m.overlay, m.toolPicker = overlayTools, p
	paths, manager := m.orch.Paths.Snapshot(), m.orch.MCP
	return func() tea.Msg {
		return scheduleOptionsMsg{p, react.ScheduledToolOptions(paths, manager, agent.Name)}
	}
}

func (m *Model) finishScheduleOptions(msg scheduleOptionsMsg) {
	p := msg.picker
	if m.toolPicker != p {
		return
	}
	p.saving = false
	p.job.status = ""
	p.items = []manageableTool{{heading: true, label: uiText("tool_picker_builtin")}}
	groups := make(map[string]int)
	for _, opt := range msg.opts {
		item := manageableTool{id: opt.ID, label: cleanMCPText(opt.Label), schedule: &opt}
		if opt.Group == "" {
			p.items = append(p.items, item)
			continue
		}
		index, ok := groups[opt.Group]
		if !ok {
			index = len(p.items)
			p.items = append(p.items, manageableTool{label: cleanMCPText(opt.Group)})
			groups[opt.Group] = index
		}
		item.child = true
		p.items[index].group = append(p.items[index].group, item)
	}
	// Show saved grants even if an extension is currently unavailable, so the
	// user can revoke it without reconnecting the server or restoring the skill.
	for _, id := range p.job.tools {
		if !slices.ContainsFunc(msg.opts, func(opt react.ScheduledToolOption) bool { return opt.ID == id }) {
			opt := react.ScheduledToolOption{ID: id, Label: id, Permission: id}
			p.items = append(p.items, manageableTool{id: id, label: cleanMCPText(id), schedule: &opt})
		}
	}
	p.cursor = min(1, len(p.items)-1)
}

func (m *Model) closeScheduleTools(apply bool) tea.Cmd {
	p := m.toolPicker
	if p.job.cancel != nil {
		p.job.cancel()
	}
	if apply {
		p.job.panel.draft.Tools = p.job.tools
		p.job.panel.draft.ExternalTools = p.job.grants
	}
	m.toolPicker, m.overlay = nil, overlaySchedules
	return nil
}

func (m *Model) selectScheduledTool(p *toolPicker, item manageableTool, edit bool) tea.Cmd {
	if item.schedule == nil {
		return nil
	}
	option := item.schedule
	index := slices.Index(p.job.tools, item.id)
	if index >= 0 && !edit {
		p.job.tools = slices.Delete(p.job.tools, index, index+1)
		delete(p.job.grants, item.id)
		return nil
	}
	if p.draft.ToolPermission(option.Permission) == config.ToolDisabled {
		p.job.status = uiText("schedule_tool_agent_denied")
		return nil
	}
	if !option.FixedArguments && !(option.OptionalArguments && edit) {
		if index < 0 && !edit && slices.Contains(react.ScheduledToolNames(), item.id) {
			p.job.tools = append(p.job.tools, item.id)
		}
		return nil
	}
	p.job.editing = option
	p.job.status = ""
	value := p.job.grants[item.id].Arguments
	if value == "" {
		value = option.Template
	}
	if !option.OptionalArguments && (value == "" || value == "null") {
		value = "{}"
	}
	p.job.input.CharLimit = 8192
	p.job.input.SetValue(value)
	return p.job.input.Focus()
}

func (m *Model) editScheduledArguments(p *toolPicker, key tea.KeyMsg) tea.Cmd {
	switch {
	case !key.Paste && key.Type == tea.KeyEsc:
		p.job.editing = nil
		p.job.input.Reset()
		return nil
	case !key.Paste && key.Type == tea.KeyEnter:
		name, arguments := p.job.editing.ID, strings.TrimSpace(p.job.input.Value())
		if arguments == "" && p.job.editing.OptionalArguments {
			delete(p.job.grants, name)
			if !slices.Contains(p.job.tools, name) {
				p.job.tools = append(p.job.tools, name)
			}
			p.job.editing = nil
			p.job.input.Reset()
			return nil
		}
		p.saving = true
		paths, manager := m.orch.Paths.Snapshot(), m.orch.MCP
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		p.job.cancel = cancel
		return func() tea.Msg {
			defer cancel()
			grant, err := react.ScheduledGrant(ctx, paths, manager, p.agent, name, arguments)
			return scheduleGrantMsg{p, grant, err}
		}
	default:
		var cmd tea.Cmd
		p.job.input, cmd = p.job.input.Update(key)
		return cmd
	}
}

func (m *Model) finishScheduleGrant(msg scheduleGrantMsg) {
	p := msg.picker
	if m.toolPicker != p || p.job.editing == nil {
		return
	}
	p.saving = false
	p.job.cancel = nil
	if msg.err != nil {
		p.job.status = uiText("schedule_grant_unavailable")
		return
	}
	name := p.job.editing.ID
	if !slices.Contains(p.job.tools, name) {
		p.job.tools = append(p.job.tools, name)
	}
	p.job.grants[name] = msg.grant
	p.job.editing = nil
	p.job.input.Reset()
	p.job.status = ""
}

func (m *Model) renderScheduledArguments(p *toolPicker, w, h int) string {
	p.job.input.Width = max(1, w-10)
	hint := uiText("schedule_picker_json")
	if p.job.status != "" {
		hint = p.job.status
	}
	if p.saving {
		hint = uiText("schedule_tools_loading")
	}
	subtitle := uiText("schedule_fixed_args_warning")
	if p.job.editing.OptionalArguments {
		subtitle = uiText("schedule_fetch_optional_inputs")
	}
	if p.job.editing.Inputs != "" {
		subtitle += "\n" + TruncateANSI(cleanMCPText(p.job.editing.Inputs), max(8, w-8), "…")
	}
	return m.renderOverlayModal(cleanMCPText(p.job.editing.Label), subtitle,
		[]string{p.job.input.View()}, 0, hint, w, h)
}
