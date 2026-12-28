package tui

import (
	"errors"
	"slices"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/rock-lab/fedlite/internal/activeskill"
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/mcp"
	"github.com/rock-lab/fedlite/internal/mesh"
	"github.com/rock-lab/fedlite/internal/react"
)

type manageableTool struct {
	id, label  string
	alwaysSafe bool
	heading    bool
	group      []manageableTool
	open       bool
	child      bool
	schedule   *react.ScheduledToolOption
}

var externalBuiltinTools = []manageableTool{
	{id: "dispatch_subagent", label: "dispatch_subagent", alwaysSafe: true},
	{id: "read", label: "read"},
	{id: "search_web_images", label: "search_web_images"},
	{id: "search_web", label: "search_web", alwaysSafe: true},
	{id: "perform_research", label: "perform_research"},
	{id: "fetch_url", label: "fetch_url"},
	{id: "save_file", label: "save_file"},
	{id: "edit_file", label: "edit_file"},
	{id: "renderpdf", label: "renderpdf"},
	{id: "docx", label: "docx"},
	{id: "xlsx", label: "xlsx"},
	{id: "pptx", label: "pptx"},
	{id: "propose_schedule", label: "propose_schedule", alwaysSafe: true},
	{id: "propose_mcp", label: "propose_mcp"},
	{id: "run_terminal_command", label: "run_terminal_command"},
	{id: "resume_terminal_command", label: "resume_terminal_command"},
	{id: "background_terminal_job", label: "background_terminal_job"},
	{id: "resume_background_terminal", label: "resume_background_terminal"},
}

func (m *Model) manageableTools() []manageableTool {
	return m.manageableToolsFor(m.orch.ActiveAgent().Name)
}

func (m *Model) manageableToolsFor(agent string) []manageableTool {
	items := slices.Clone(externalBuiltinTools)
	if len(config.LoadGlobalSettings().SkillRepositories) > 0 {
		items = append(items, manageableTool{
			id: "searchcommonsweskills", label: uiText("common_swe_skills_label"), alwaysSafe: true,
		})
	}
	if len(mesh.PeerTeamNames(m.orch.Paths, "")) > 0 {
		items = append(items, manageableTool{id: "send_team_dispatch", label: "send_team_dispatch", alwaysSafe: true})
	}
	items = append(items,
		manageableTool{id: "prepare_active_skill", label: "prepare_active_skill"},
		manageableTool{id: "finalize_active_skill", label: "finalize_active_skill"},
		manageableTool{id: "fix_active_skill", label: "fix_active_skill"},
		manageableTool{id: "manage_active_skill", label: "manage_active_skill"})
	items = append([]manageableTool{{label: uiText("tool_picker_builtin"), heading: true}}, items...)
	if profiles := config.Contractors(); len(profiles) != 0 {
		items = append(items, manageableTool{label: uiText("contractors_heading"), heading: true})
		for _, profile := range profiles {
			items = append(items, manageableTool{id: profile.ToolName(), label: profile.Name})
		}
	}
	library := activeskill.Library{Team: m.orch.Paths.TeamDir(), Agent: agent}
	if active := library.List(); len(active) != 0 {
		items = append(items, manageableTool{label: uiText("active_skill_heading"), heading: true})
		for _, skill := range active {
			items = append(items, manageableTool{id: skill.Name, label: skill.Name})
		}
	}
	tools := m.orch.MCP.AllTools()
	if len(tools) != 0 {
		items = append(items, manageableTool{label: uiText("tool_picker_mcp"), heading: true})
	}
	slices.SortFunc(tools, func(a, b mcp.BoundTool) int {
		if a.ServerName != b.ServerName {
			return strings.Compare(a.ServerName, b.ServerName)
		}
		return strings.Compare(a.RemoteName, b.RemoteName)
	})
	for i, tool := range tools {
		if i == 0 || tool.ServerName != tools[i-1].ServerName {
			items = append(items, manageableTool{label: cleanMCPText(tool.ServerName)})
		}
		group := &items[len(items)-1]
		group.group = append(group.group, manageableTool{id: tool.Name, label: cleanMCPText(tool.RemoteName), child: true})
	}

	return items
}

type toolPicker struct {
	team       string
	agent      string
	items      []manageableTool
	draft      config.AgentConfig
	changed    map[string]config.ToolPermission
	allChanged bool
	saving     bool
	cursor     int
	offset     int
	job        *scheduleToolPicker
}

type toolPickerSavedMsg struct {
	picker *toolPicker
	err    error
}

func (m *Model) showToolDraft(agent config.AgentConfig) {
	m.toolPicker = &toolPicker{
		team: m.orch.Paths.TeamDir(), agent: agent.Name, items: m.manageableToolsFor(agent.Name),
		draft: agent, cursor: 1, changed: make(map[string]config.ToolPermission),
	}
	m.overlay = overlayTools
	m.syncLayout()
}

func (m *Model) openToolPicker() {
	m.showToolDraft(m.orch.ActiveAgent())
}

func (m *Model) cycleToolAgent() tea.Cmd {
	p := m.toolPicker
	if p.team == m.orch.Paths.TeamDir() {
		agents := m.orch.Agents.AllAgents()
		for i, a := range agents {
			if a.Name == p.agent {
				if len(agents) > 1 {
					m.showToolDraft(agents[(i+1)%len(agents)])
				}
				return nil
			}
		}
	}
	return m.showToast(toastError, uiText("agent_or_team_changed_reopen_tools"))
}

func (m *Model) handleToolPickerKey(msg tea.KeyMsg) tea.Cmd {
	p := m.toolPicker
	if p.saving {
		if p.job != nil && !msg.Paste && msg.Type == tea.KeyEsc {
			return m.closeScheduleTools(false)
		}
		return nil
	}
	if p.job != nil && p.job.editing != nil {
		return m.editScheduledArguments(p, msg)
	}
	rows := max(1, m.height-7)
	switch msg.String() {
	case "ctrl+g":
		if p.job == nil && !msg.Paste {
			return m.cycleToolAgent()
		}
		return nil
	case "esc":
		if p.job != nil {
			return m.closeScheduleTools(false)
		}
		m.toolPicker, m.overlay = nil, overlayNone
		m.syncLayout()
		return nil
	case "up", "k":
		p.cursor = max(0, p.cursor-1)
	case "down", "j":
		p.cursor = min(len(p.items)-1, p.cursor+1)
	case "pgup":
		p.cursor = max(0, p.cursor-rows)
	case "pgdown":
		p.cursor = min(len(p.items)-1, p.cursor+rows)
	case "a":
		if p.job != nil {
			break
		}
		p.draft.DisableAllTools = !p.draft.DisableAllTools
		p.allChanged = !p.allChanged
	case "enter", "right", "left", " ", "d", "e":
		if p.cursor < 0 || p.cursor >= len(p.items) {
			break
		}
		item := &p.items[p.cursor]
		switch {
		case item.heading:
		case len(item.group) != 0:
			switch msg.String() {
			case "enter", "right", "left":
				open := msg.String() == "right" || msg.String() == "enter" && !item.open
				if open != item.open {
					item.open = open
					if open {
						p.items = slices.Insert(p.items, p.cursor+1, item.group...)
					} else {
						p.items = slices.Delete(p.items, p.cursor+1, p.cursor+1+len(item.group))
					}
				}
			case " ", "d":
				if p.job != nil {
					break
				}
				next := config.ToolDisabled
				if p.disabledCount(item.group, false) == len(item.group) {
					next = config.ToolDefault
				}
				for _, tool := range item.group {
					p.setPermission(tool.id, next)
				}
			}
		case msg.String() != "right" && msg.String() != "left":
			if p.job != nil {
				return m.selectScheduledTool(p, *item, msg.String() == "e")
			}
			if msg.String() == "e" {
				break
			}
			current := p.draft.ConfiguredToolPermission(item.id)
			next := config.ToolDefault
			if msg.String() == "d" || item.alwaysSafe {
				if current != config.ToolDisabled {
					next = config.ToolDisabled
				}
			} else if current != config.ToolSafe {
				next = config.ToolSafe
			}
			p.setPermission(item.id, next)
		}

	case "ctrl+s":
		if p.job != nil {
			return m.closeScheduleTools(true)
		}
		return m.saveToolPicker()
	}
	if p.cursor < p.offset {
		p.offset = p.cursor
	} else if p.cursor >= p.offset+rows {
		p.offset = p.cursor - rows + 1
	}
	return nil
}

func (p *toolPicker) setPermission(id string, value config.ToolPermission) {
	p.draft.SetToolPermission(id, value)
	p.changed[id] = value
}

func (p *toolPicker) disabledCount(group []manageableTool, effective bool) int {
	count := 0
	for _, tool := range group {
		if p.job != nil {
			if !slices.Contains(p.job.tools, tool.id) {
				count++
			}
			continue
		}
		if p.draft.ConfiguredToolPermission(tool.id) == config.ToolDisabled || effective && p.draft.DisableAllTools {
			count++
		}
	}
	return count
}

func (m *Model) saveToolPicker() tea.Cmd {
	p := m.toolPicker
	p.saving = true
	orch := m.orch
	return func() tea.Msg {
		agent, ok := orch.Agents.GetAgent(p.agent)
		if !ok || p.team != orch.Paths.TeamDir() {
			return toolPickerSavedMsg{picker: p, err: errors.New(uiText("agent_or_team_changed_reopen_tools"))}
		}
		if p.allChanged {
			agent.DisableAllTools = p.draft.DisableAllTools
		}
		for name, permission := range p.changed {
			agent.SetToolPermission(name, permission)
		}
		var err error
		if len(p.changed) > 0 || p.allChanged {
			err = orch.Agents.SaveAgent(agent)
		}
		return toolPickerSavedMsg{picker: p, err: err}
	}
}

func (m *Model) finishToolPickerSave(msg toolPickerSavedMsg) tea.Cmd {
	if m.toolPicker != msg.picker {
		return nil
	}
	if msg.err != nil {
		m.toolPicker.saving = false
		return m.showToast(toastError, uiText("could_not_save_tools")+msg.err.Error())
	}
	m.toolPicker, m.overlay = nil, overlayNone
	m.refreshPromptAndSuggestions()
	m.syncLayout()
	return m.showToast(toastSuccess, uiText("tool_permissions_saved_for")+msg.picker.agent)
}

func (m *Model) renderToolPicker(w, h int) string {
	p := m.toolPicker
	if p.job != nil && p.job.editing != nil {
		return m.renderScheduledArguments(p, w, h)
	}
	global := uiText("disable_all_tools_a_off")
	if p.draft.DisableAllTools {
		global = m.sty.ToolError.Render(uiText("disable_all_tools_a_on"))
	}
	rows := max(1, h-7)
	start := min(p.offset, p.cursor)
	if p.cursor >= start+rows {
		start = p.cursor - rows + 1
	}
	lines := []string{uiText("tool_picker_title") + cleanMCPText(p.agent), global, ""}
	if p.job != nil {
		lines = []string{uiText("schedule_tools") + " · " + cleanMCPText(p.agent), p.job.status, ""}
	}
	for index, item := range p.items[start:min(len(p.items), start+rows)] {
		pointer := "  "
		if index+start == p.cursor {
			pointer = "> "
		}
		if item.heading {
			lines = append(lines, pointer+m.sty.DialogTitle.Render(item.label))
			continue
		}
		if len(item.group) != 0 {
			arrow, mark := "▸", "✓"
			if item.open {
				arrow = "▾"
			}
			switch count := p.disabledCount(item.group, true); {
			case count == len(item.group):
				mark = "✗"
			case count != 0:
				mark = "·"
			}
			lines = append(lines, pointer+arrow+" "+mark+" "+item.label)
			continue
		}
		if item.child {
			pointer += "    "
		}
		mark := m.sty.DialogHint.Render("·")
		label := item.label
		if p.job != nil && item.schedule != nil {
			if slices.Contains(p.job.tools, item.id) {
				mark = m.sty.ToolSuccess.Render("✓")
				if item.schedule.OptionalArguments {
					if _, fixed := p.job.grants[item.id]; fixed {
						label += " · " + uiText("schedule_fetch_fixed_url")
					} else {
						label += " · " + uiText("schedule_fetch_public_urls")
					}
				}
			}
		} else if permission := p.draft.ToolPermission(item.id); permission == config.ToolDisabled {
			mark = m.sty.ToolError.Bold(true).Render("✗")
		} else if item.alwaysSafe || permission == config.ToolSafe {
			mark = m.sty.ToolSuccess.Bold(true).Render("✓")
		}
		prefix := pointer + mark + " "
		if index+start == p.cursor {
			label = m.rollLine("tools.selected", label, w-lipgloss.Width(prefix), false)
		}
		lines = append(lines, prefix+label)
	}
	saveHint := m.rollLine("tools.save", uiText("tool_picker_agent_keys"), w, false)
	if p.saving {
		saveHint = uiText("saving")
	}
	lines = append(lines, "", uiText("tool_picker_legend"),
		m.rollLine("tools.shortcuts", uiText("tool_picker_group_keys"), w, false), saveHint)
	if p.job != nil {
		lines = lines[:len(lines)-3]
		lines = append(lines, m.rollLine("tools.shortcuts", uiText("schedule_picker_keys"), w, false))
	}
	for i, line := range lines {
		lines[i] = TruncateANSI(line, w, "…")
	}
	return strings.Join(lines, "\n")
}
