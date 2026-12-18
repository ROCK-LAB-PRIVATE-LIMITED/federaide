package tui

import (
	"slices"
	"strings"
	"testing"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/react"
)

func TestSchedulePickerKeepsDraftAndAgentPermissionsSeparate(t *testing.T) {
	m := &Model{height: 14, sty: LoadTheme("kitt"), overlay: overlayTools}
	job := &config.Schedule{Tools: []string{"search_web"}}
	panel := &schedulePanel{draft: job}
	picker := &toolPicker{
		agent: "Rita", draft: config.AgentConfig{DisabledTools: []string{"edit_file"}},
		job: &scheduleToolPicker{panel: panel, tools: []string{"search_web"}, grants: make(map[string]config.ScheduleToolGrant)},
	}
	m.toolPicker = picker
	m.finishScheduleOptions(scheduleOptionsMsg{picker: picker, opts: []react.ScheduledToolOption{
		{ID: "search_web", Label: "search_web", Permission: "search_web"},
		{ID: "renderpdf", Label: "renderpdf", Permission: "renderpdf"},
		{ID: "edit_file", Label: "edit_file", Permission: "edit_file"},
		{ID: "mcp_example", Label: "Read", Group: "MCP · Example", Permission: "mcp_example", FixedArguments: true},
	}})
	picker.cursor = 2
	m.handleToolPickerKey(tea.KeyMsg{Type: tea.KeySpace})
	if len(job.Tools) != 1 {
		t.Fatal("picker changed the schedule before applying the draft")
	}
	picker.cursor = 3
	m.handleToolPickerKey(tea.KeyMsg{Type: tea.KeySpace})
	if len(picker.job.tools) != 2 || picker.job.status != uiText("schedule_tool_agent_denied") {
		t.Fatal("picker enabled an agent-denied tool")
	}
	view := m.renderToolPicker(40, 14)
	if !strings.Contains(view, "renderpdf") || !strings.Contains(view, "edit_file") {
		t.Fatalf("compact picker lost tool rows: %q", view)
	}
	m.handleToolPickerKey(tea.KeyMsg{Type: tea.KeyCtrlS})
	if m.overlay != overlaySchedules || len(job.Tools) != 2 || job.Tools[1] != "renderpdf" || len(picker.changed) != 0 {
		t.Fatal("applying the schedule grant altered the normal agent permission editor")
	}
}

func TestScheduledFetchCanUseAgentChosenURL(t *testing.T) {
	m := &Model{}
	option := react.ScheduledToolOption{ID: "fetch_url", Permission: "fetch_url", OptionalArguments: true}
	item := manageableTool{id: option.ID, schedule: &option}
	picker := &toolPicker{job: &scheduleToolPicker{
		grants: make(map[string]config.ScheduleToolGrant),
		input:  textinput.New(),
	}}
	m.selectScheduledTool(picker, item, false)
	if !slices.Contains(picker.job.tools, option.ID) || picker.job.editing != nil {
		t.Fatal("enabling fetch_url required a fixed URL")
	}
	picker.job.grants[option.ID] = config.ScheduleToolGrant{Arguments: `{"url":"https://example.org"}`}
	m.selectScheduledTool(picker, item, true)
	if picker.job.editing == nil || picker.job.input.Value() == "" {
		t.Fatal("the existing URL was not shown for editing")
	}
	picker.job.input.SetValue("")
	m.editScheduledArguments(picker, tea.KeyMsg{Type: tea.KeyEnter})
	if _, fixed := picker.job.grants[option.ID]; fixed || !slices.Contains(picker.job.tools, option.ID) {
		t.Fatal("clearing the fixed URL did not leave the dynamic grant enabled")
	}
}
