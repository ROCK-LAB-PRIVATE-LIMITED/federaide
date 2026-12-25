/*
 * FEDERaiDE-Lite is a TUI agent harness that runs (almost) everywhere.
 * Copyright (C) 2026-2027  ROCK LAB PRIVATE LIMITED
 *
 * This program is free software: you can redistribute it and/or modify
 * it under the terms of the GNU Affero General Public License as published
 * by the Free Software Foundation, either version 3 of the License, or
 * (at your option) any later version.
 *
 * This program is distributed in the hope that it will be useful,
 * but WITHOUT ANY WARRANTY; without even the implied warranty of
 * MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
 * GNU Affero General Public License for more details.
 *
 * You should have received a copy of the GNU Affero General Public License
 * along with this program.  If not, see <https://www.gnu.org/licenses/>.
 */

package tui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/gitauth"
	"github.com/rock-lab/fedlite/internal/gitrepo"
	"github.com/rock-lab/fedlite/internal/mcp"
	"github.com/rock-lab/fedlite/internal/memory"
	"github.com/rock-lab/fedlite/internal/mesh"
	"github.com/rock-lab/fedlite/internal/react"
	"github.com/rock-lab/fedlite/internal/shortcuts"
	"github.com/rock-lab/fedlite/internal/teamgit"
)

func (m *Model) runOAuthCmd(mode string) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
		defer cancel()
		err := m.orch.OAuth.RunAuth(ctx, mode, func(u, code string) {
			m.hooks.send(oauthPromptMsg{url: u, code: code})
		})
		return oauthDoneMsg{err: err}
	}
}

func (m *Model) handleSlashCommand(cmdLine string) (tea.Cmd, bool) {
	parts := strings.Fields(cmdLine)
	cmd := strings.ToLower(parts[0])
	args := parts[1:]

	// Only the advertised, unquoted IDE actions are commands. Quoted paths
	// (including "/runsettings") and longer absolute paths remain filenames.
	if cmd == "/ide" && len(args) > 0 {
		action := strings.ToLower(args[0])
		if action == "/limits" || action == "/runsettings" || (len(args) == 1 && (action == "/mkdir" || action == "/cd" || action == "/venv")) {
			cmd, args = action, args[1:]
		}
	}
	switch cmd {
	case "/dispatch_permissions":
		return m.openDispatchPolicy(), false
	case "/background":
		m.openBackgroundManager()
		return nil, false
	case "/schedule":
		if len(args) != 0 {
			return m.showToast(toastError, uiText("schedule_usage")), false
		}
		return m.openSchedulePanel(), false
	case "/video":
		return m.handleVideoCommand(args), false
	case "/voice":
		return m.handleVoiceCommand(args), false
	case "/mictest":
		return m.handleMicTest(args), false
	case "/readback":
		return m.readback(), false
	case "/uninstall":
		return m.uninstallCommand(args)
	case "/update":
		return m.startUpdate(), false
	case "/quit", "/exit":
		return nil, true

	case "/themebg":
		if !iphoneMode.Load() {
			return m.showToast(toastWarn, uiText("unknown_command")+cmd), false
		}
		settings := config.LoadGlobalSettings()
		enabled := !settings.IPhoneThemeBackground
		if len(args) > 0 {
			value := strings.ToLower(args[0])
			if len(args) != 1 || (value != "on" && value != "off") {
				return m.showToast(toastError, uiText("themebg_usage")), false
			}
			enabled = value == "on"
		}
		if settings.IPhoneThemeBackground != enabled {
			settings.IPhoneThemeBackground = enabled
			if err := config.SaveGlobalSettings(settings); err != nil {
				return m.showToast(toastError, fmt.Sprintf(uiText("themebg_failed"), err)), false
			}
		}
		if m.background.setEnabled(enabled, m.sty.Palette.BgBase) {
			_, _, state := m.nativeChat()
			*state = nativeChatScrollback{pendingClearBeforeFlush: true}
		}
		if enabled {
			return m.showToast(toastSuccess, uiText("themebg_on")), false
		}
		return m.showToast(toastSuccess, uiText("themebg_off")), false

	case "/theme":
		if len(args) == 0 {
			return m.openThemePicker(), false
		}
		name := strings.ToLower(args[0])
		if !validThemeName(name) || len(args) != 1 {
			return m.showToast(toastError, uiText("usage_theme_name")), false
		}
		if _, custom := m.customThemes[name]; !custom {
			if _, ok := lookupTheme(name, nil); ok {
				m.themeRefresh++
				return m.saveTheme(name), false
			}
		}
		return m.refreshThemes(name), false

	case "/contractors":
		return m.contractorCommand(args), false
	case "/agents":
		m.agentList = m.orch.Agents.AllAgents()
		m.agentDefault = ""
		if preferred, ok := m.orch.Agents.GetAgent(m.orch.Agents.GetDefaultAgentName()); ok {
			m.agentDefault = preferred.Name
		} else if len(m.agentList) > 0 {
			m.agentDefault = m.agentList[0].Name
		}
		m.overlayCursor = 0
		curr := m.orch.ActiveAgent().Name
		for i, a := range m.agentList {
			if a.Name == curr {
				m.overlayCursor = i
				break
			}
		}
		m.overlay = overlayAgents
		return nil, false

	case "/sessions":
		m.openLoadChat()
		return nil, false

	case "/expand":
		return m.toggleExpanded(), false

	case "/copy":
		return m.copyLastAIResponse(), false

	case "/mouse":
		m.mouseOn = !m.mouseOn
		if m.mouseOn {
			return tea.Batch(tea.EnableMouseCellMotion, m.showToast(toastInfo, uiText("mouse_capture_enabled"))), false
		}
		if m.chatViewport != nil {
			return tea.Batch(tea.DisableMouse, m.showToast(toastInfo, uiText("mouse_scroll_disabled_terminal_selection"))), false
		}
		return tea.Batch(tea.DisableMouse, m.showToast(toastInfo, uiText("mouse_capture_disabled_native_scrollback"))), false

	case "/onboarding":
		return m.startGuidedOnboarding(strings.Join(args, " "), true), false

	case "/mkdir":
		return m.openFolderPicker(shortcuts.CreateFolder), false
	case "/cd":
		return m.openFolderPicker(shortcuts.ChangeFolder), false
	case "/venv":
		return m.startVirtualenvSetup(), false
	case "/runsettings":
		return m.startIDERunSetup(args), false

	case "/ide":
		path := strings.TrimSpace(cmdLine[len(parts[0]):])
		if len(path) >= 2 && (path[0] == '"' && path[len(path)-1] == '"' ||
			path[0] == '\'' && path[len(path)-1] == '\'') {
			path = path[1 : len(path)-1]
		}
		return m.openIDE(path), false

	case "/edit", "/edit_agent", "/edit_agents":
		return m.handleEditAgentCmd(args)

	case "/delete_agent":
		if len(args) == 0 {
			return m.showToast(toastWarn, uiText("usage_delete_agent_name")), false
		}
		name := strings.Join(args, " ")
		if len(m.orch.Agents.AllAgents()) <= 1 {
			return m.showToast(toastError, uiText("cannot_delete_last_agent")), false
		}
		a, ok := m.orch.Agents.GetAgent(name)
		if !ok {
			return m.showToast(toastError, uiText("agent_not_found_053")+name), false
		}
		if err := m.orch.Agents.DeleteAgent(a.Name); err != nil {
			return m.showToast(toastError, err.Error()), false
		}
		_ = m.orch.Keystore.SetAgentAPIKey(a.Name, false, "")
		_ = m.orch.Keystore.SetAgentAPIKey(a.Name, true, "")
		if m.orch.ActiveAgent().Name == a.Name {
			next := m.orch.Agents.AllAgents()[0]
			m.orch.SelectAgent(next.Name)
			m.refreshPromptAndSuggestions()
		}
		return m.showToast(toastSuccess, uiText("deleted")+a.Name), false

	case "/limits":
		return m.handleLimits(args), false
	case "/animations":
		return m.handleAnimationSettings(args), false

	case "/settings":
		if len(args) > 0 && strings.EqualFold(args[0], "contractors") {
			return m.handleContractorSettings(strings.TrimSpace(strings.TrimSpace(cmdLine[len(parts[0]):])[len(args[0]):])), false
		}
		if len(args) > 0 && strings.EqualFold(args[0], "language") {
			if len(args) != 2 || !slices.Contains(uiLanguages, strings.ToLower(args[1])) {
				return m.showToast(toastInfo, fmt.Sprintf(uiText("language_usage"), strings.Join(uiLanguages, ", "))), false
			}
			settings := config.LoadGlobalSettings()
			settings.UILanguage = strings.ToLower(args[1])
			if err := config.SaveGlobalSettings(settings); err != nil {
				return m.showToast(toastError, fmt.Sprintf(uiText("language_save_failed"), err)), false
			}
			setUILanguage(settings.UILanguage)
			for _, it := range m.items {
				it.Restyle(m.sty)
			}
			if m.chatViewport != nil {
				m.chatViewport.dirty = true
			} else if m.flushedCount > 0 {
				m.flushedCount = 0
				m.pendingClearBeforeFlush = true
			}
			m.refreshPromptAndSuggestions()
			m.syncLayout()
			return tea.Batch(tea.ClearScreen, m.showToast(toastSuccess, uiText("language_updated"))), false
		}
		if len(args) > 0 {
			if strings.EqualFold(args[0], "animation") {
				return m.handleAnimationSettings(args[1:]), false
			}
			target := highlightTarget(strings.ToLower(args[0]))
			if target == userHighlightTarget || target == agentHighlightTarget {
				editRGB := len(args) == 2 && strings.EqualFold(args[1], "rgb")
				if len(args) == 1 || editRGB {
					gs := config.LoadGlobalSettings()
					m.openHighlightEditor(target, *target.value(&gs), editRGB, nil)
					return nil, false
				}
			}
		}
		if len(args) == 1 {
			if strings.EqualFold(args[0], "list") {
				m.appendLog(uiText("settings"), formatAllGlobalSettings(m.orch.Keystore, m.orch.Memory))
				return nil, false
			}
			m.appendLog(uiText("settings"), formatAllGlobalSettings(m.orch.Keystore, m.orch.Memory)+uiText("usage_settings")+args[0]+" <value>")
			return nil, false
		}
		if len(args) >= 2 {
			value := strings.Join(args[1:], " ")
			msg, ok := applyGlobalSettingKV(args[0], value, m.orch.Keystore)
			if ok {
				switch strings.ToLower(args[0]) {
				case "image_search_provider":
					if strings.EqualFold(strings.TrimSpace(value), "google") {
						m.appendLog(uiText("image_provider"), uiText("google_images_warning"))
						return m.showToast(toastWarn, uiText("google_images_warning")), false
					}
				case "input_border", "input_highlight", string(userHighlightTarget), string(agentHighlightTarget):
					m.applyChatAppearance(config.LoadGlobalSettings())
				case "use_os_keychain":
					m.orch.Keystore.SetUseOSKeychain(config.LoadGlobalSettings().UseOSKeychain)
					if m.orch.Keystore.NeedsUnlock() {
						m.mode = modeUnlock
						m.resetActiveInput()
					}
				}
				if strings.HasPrefix(strings.ToLower(args[0]), "embedding_") && m.orch.Memory != nil {
					st := m.orch.Memory.DiagnosticStatus()
					m.appendLog(uiText("memory"), st.Format())
					if !st.Ready {
						return m.showToast(toastWarn, msg+" — "+st.MissingReason), false
					}
				}
				m.refreshPromptAndSuggestions()
				m.syncLayout()
				return m.showToast(toastSuccess, msg), false
			}
			return m.showToast(toastError, msg), false
		}
		if iphoneMode.Load() {
			m.appendLog(uiText("settings"), formatAllGlobalSettings(m.orch.Keystore, m.orch.Memory))
			return nil, false
		}
		return m.startSettingsForm(), false

	case "/align":
		modes := []string{"user_right", "agents_right", "both_left", "both_right"}
		nextMode := ""
		if len(args) == 0 {
			cur := GetChatAlignment()
			for i, mName := range modes {
				if mName == cur {
					nextMode = modes[(i+1)%len(modes)]
					break
				}
			}
			if nextMode == "" {
				nextMode = "user_right"
			}
		} else {
			nextMode = args[0]
		}
		msg, ok := applyGlobalSettingKV("chat_alignment", nextMode, nil)
		if !ok {
			return m.showToast(toastError, msg), false
		}
		m.syncLayout()
		return m.showToast(toastSuccess, uiText("alignment")+GetChatAlignment()), false

	case "/width":
		if len(args) == 0 {
			return m.showToast(toastInfo, fmt.Sprintf(uiText("chat_width_d_usage_width"), GetChatWidthPercent())), false
		}
		raw := strings.TrimSuffix(strings.TrimSpace(args[0]), "%")
		msg, ok := applyGlobalSettingKV("chat_width_percent", raw, nil)
		if !ok {
			return m.showToast(toastError, msg), false
		}
		m.syncLayout()
		return m.showToast(toastSuccess, fmt.Sprintf(uiText("chat_width_set_to_s"), raw)), false

	case "/mcp":
		return m.handleMCPCmd(args), false

	case "/arm":
		newMode := m.orch.CycleMode()
		m.refreshPromptAndSuggestions()
		return m.showToast(toastInfo, uiText("mode")+friendlyMode(newMode)), false

	case "/safe":
		m.orch.SetMode(react.ModeSafe)
		m.refreshPromptAndSuggestions()
		return m.showToast(toastInfo, uiText("mode_safe")), false

	case "/mode":
		if len(args) == 0 {
			return m.showToast(toastInfo, uiText("mode")+friendlyMode(m.orch.Mode())), false
		}
		switch strings.ToLower(args[0]) {
		case "safe", "plan":
			m.orch.SetMode(react.ModeSafe)
		case "semi", "semi-auto", "intermediate":
			m.orch.SetMode(react.ModeSemiAuto)
		case "full", "full-auto", "execute":
			m.orch.SetMode(react.ModeFullAuto)
		default:
			return m.showToast(toastWarn, uiText("usage_mode_safe_semi_full")), false
		}
		m.refreshPromptAndSuggestions()
		return m.showToast(toastSuccess, uiText("mode")+friendlyMode(m.orch.Mode())), false

	case "/select", "/select_agent":
		if len(args) == 0 {
			return m.showToast(toastWarn, uiText("usage_select_agent_name")), false
		}
		name := strings.Join(args, " ")
		if m.orch.SelectAgent(name) {
			m.refreshPromptAndSuggestions()
			return m.showToast(toastSuccess, uiText("active_agent")+m.orch.ActiveAgent().Name), false
		}
		return m.showToast(toastError, uiText("agent_not_found_053")+name), false

	case "/tools":
		m.openToolPicker()
		return nil, false

	case "/compress":
		return func() tea.Msg {
			if err := m.orch.CompressActiveAgent(context.Background()); err != nil {
				return cmdOutputMsg{title: uiText("compress_title"), text: uiText("compress_error") + err.Error()}
			}
			return nil
		}, false

	case "/redraw":
		if m.chatViewport != nil {
			m.chatViewport.dirty = true
			return tea.ClearScreen, false
		}
		m.flushedCount = 0
		m.pendingClearBeforeFlush = true
		return nil, false

	case "/new", "/clear", "/clear_all":
		return m.startFreshChat(false), false

	case "/new_nomem", "/clear_nomem":
		return m.startFreshChat(true), false

	case "/backstory":
		go m.orch.ForceUpdateAllBackstories(context.Background())
		return m.showToast(toastInfo, uiText("updating_backstories")), false

	case "/load":
		if len(args) == 0 {
			m.openLoadChat()
			return nil, false
		}
		if err := m.orch.LoadChatFile(strings.Join(args, " ")); err != nil {
			return m.showToast(toastError, uiText("load_error")+err.Error()), false
		}
		m.replayRestoredChat()
		return m.showToast(toastSuccess, uiText("session_loaded")), false

	case "/team", "/teams":
		if len(args) == 0 {
			m.openTeamPicker()
			return nil, false
		}
		return m.handleTeamCmd(args), false

	case "/rollback":
		steps := "1"
		if len(args) > 0 {
			steps = args[0]
		}
		target, err := m.orch.RollbackTeam(steps)
		if err != nil {
			return m.showToast(toastError, err.Error()), false
		}
		m.refreshPromptAndSuggestions()
		if m.orch.ActiveAgent().Name == "" {
			return tea.Batch(m.showToast(toastSuccess, uiText("rolled_back_to")+target), m.maybeStartOnboarding()), false
		}
		return m.showToast(toastSuccess, uiText("rolled_back_to")+target), false

	case "/send_team":
		if len(args) < 2 {
			return m.showToast(toastWarn, uiText("usage_send_team_target_team")), false
		}
		target := args[0]
		var files []string
		var words []string
		for _, a := range args[1:] {
			if strings.HasPrefix(a, "&") {
				files = append(files, strings.TrimPrefix(a, "&"))
			} else {
				words = append(words, a)
			}
		}
		inst := strings.Join(words, " ")
		return func() tea.Msg {
			res := mesh.SendDispatch(m.orch.Paths, m.orch.Keystore, target, inst, files, "", func(alert string) {
				m.hooks.OnLog("SECURITY", alert)
			})
			return cmdOutputMsg{title: "Mesh", text: res}
		}, false

	case "/secrets":
		return m.openSecrets(), false

	case "/skills":
		ag := m.orch.ActiveAgent()
		m.appendLog(uiText("skills"), memory.ListSkills(m.orch.Paths, ag.Name))
		return nil, false

	case "/memory":
		ag := m.orch.ActiveAgent()
		m.appendLog(uiText("memory"), memory.FormatPromptSections(m.orch.Paths, ag.Name, m.orch.Sessions.IsNoMemory()))
		return nil, false

	case "/inner_life", "/mood":
		all := m.orch.Agents.AllAgents()
		curr := m.orch.ActiveAgent().Name
		m.ilAgentIdx = 0
		for i, a := range all {
			if a.Name == curr {
				m.ilAgentIdx = i
				break
			}
		}
		m.ilAxisIdx = 0
		m.ilEntityIdx = 0
		m.ilScroll = 0
		m.overlay = overlayInnerLife
		return nil, false

	case "/consolidate":
		if err := m.orch.ConsolidateMemories(); err != nil {
			return m.showToast(toastError, err.Error()), false
		}
		m.wasBusy = true
		m.idleTicks = 0
		return m.showToast(toastInfo, uiText("consolidating_memory")), false

	case "/reindex_memory", "/reindex_memories":
		forceFresh := len(args) > 0 && (strings.EqualFold(args[0], "fresh") || strings.EqualFold(args[0], "reset") || strings.EqualFold(args[0], "--fresh"))
		return m.startReindex(forceFresh), false
	case "/oauth":
		mode := ""
		if len(args) > 0 {
			mode = args[0]
		}
		return m.runOAuthCmd(mode), false

	case "/help":
		help := uiText("commands_theme_name_search_themes")
		m.appendLog(uiText("help"), help+"\n"+uiText("uninstall_help"))
		return nil, false

	default:
		return m.showToast(toastWarn, uiText("unknown_command")+cmd), false
	}
}

func (m *Model) handleMCPCmd(args []string) tea.Cmd {
	if len(args) == 0 {
		return m.openMCPPanel(false)
	}
	if args[0] == "list" {
		tools := m.orch.MCP.AllTools()
		if len(tools) == 0 {
			m.appendLog("MCP", uiText("no_mcp_tools_loaded_use"))
			return nil
		}
		var sb strings.Builder
		sb.WriteString(uiText("loaded_mcp_tools"))
		for _, t := range tools {
			sb.WriteString(fmt.Sprintf("\n  %s / %s: %s", t.ServerName, t.RemoteName, t.Name))
		}
		m.appendLog("MCP", sb.String())
		return nil
	}

	switch args[0] {
	case "setup":
		return m.openMCPPanel(true)
	case "reload":
		return func() tea.Msg {
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			if err := m.orch.InitMCP(ctx, true); err != nil {
				return cmdOutputMsg{title: "MCP", text: uiText("reload_error") + err.Error()}
			}
			return cmdOutputMsg{title: "MCP", text: fmt.Sprintf(uiText("reloaded_d_tools"), len(m.orch.MCP.AllTools()))}
		}

	case "add", "del":
		if args[0] == "add" && len(args) < 3 {
			return m.showToast(toastWarn, uiText("usage_mcp_add_server_name"))
		}
		if len(args) < 2 {
			return m.showToast(toastWarn, uiText("usage_mcp_del_server_name"))
		}
		orch := m.orch
		team := orch.Paths.TeamDir()
		return func() tea.Msg {
			if team != orch.Paths.TeamDir() {
				return cmdOutputMsg{title: "MCP", text: uiText("active_team_changed_run_the_command_again")}
			}
			if err := editMCPServer(orch.MCP, args); err != nil {
				return cmdOutputMsg{title: "MCP", text: uiText("save_failed") + err.Error()}
			}
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			if err := orch.InitMCP(ctx, true); err != nil {
				return cmdOutputMsg{title: "MCP", text: uiText("saved_refresh_issues") + err.Error()}
			}
			return cmdOutputMsg{title: "MCP", text: fmt.Sprintf(uiText("saved_and_refreshed_d_tools"), len(orch.MCP.AllTools()))}
		}

	case "enable", "disable", "safe_allow", "safe_remove":
		if len(args) < 2 {
			return m.showToast(toastWarn, uiText("usage_mcp")+args[0]+" <tool_name>")
		}
		toolName := args[1]
		ag := m.orch.ActiveAgent()
		if _, ok := m.orch.MCP.GetTool(toolName); !ok {
			return m.showToast(toastWarn, uiText("use_the_scoped_tool_id"))
		}
		switch args[0] {
		case "enable":
			permission := config.ToolDefault
			if containsStr(ag.EnabledTools, toolName) {
				permission = config.ToolSafe
			}
			ag.SetToolPermission(toolName, permission)
		case "disable":
			ag.SetToolPermission(toolName, config.ToolDisabled)
		case "safe_allow":
			ag.SetToolPermission(toolName, config.ToolSafe)
		case "safe_remove":
			if ag.ConfiguredToolPermission(toolName) == config.ToolSafe {
				ag.SetToolPermission(toolName, config.ToolDefault)
			}
		}

		if err := m.orch.Agents.SaveAgent(ag); err != nil {
			return m.showToast(toastError, uiText("failed_to_update_agent")+err.Error())
		}
		m.orch.SelectAgent(ag.Name)
		return m.showToast(toastSuccess, fmt.Sprintf(uiText("updated_s_s"), toolName, args[0]))

	default:
		return m.showToast(toastWarn, uiText("usage_mcp_list_add_del"))
	}
}

// Keep the remaining JSON intact when a legacy subcommand edits one server.
func editMCPServer(manager *mcp.Manager, args []string) error {
	raw, err := manager.LoadConfigRaw()
	if err != nil {
		return err
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		return err
	}
	if doc == nil {
		return errors.New(uiText("mcp_config_must_be_a_json_object"))
	}
	servers := make(map[string]json.RawMessage)
	if data := doc["mcpServers"]; len(data) > 0 {
		if err := json.Unmarshal(data, &servers); err != nil {
			return err
		}
	}
	if args[0] == "del" {
		delete(servers, args[1])
	} else {
		if servers == nil {
			servers = make(map[string]json.RawMessage)
		}
		var server mcp.ServerConfig
		if target := args[2]; strings.HasPrefix(target, "http://") || strings.HasPrefix(target, "https://") {
			server.URL = target
		} else {
			server.Command, server.Args = args[2], args[3:]
		}
		servers[args[1]], err = json.Marshal(server)
		if err != nil {
			return err
		}
	}
	doc["mcpServers"], err = json.Marshal(servers)
	if err != nil {
		return err
	}
	updated, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	return manager.SaveConfigRaw(string(updated))
}

func (m *Model) handleTeamCmd(args []string) tea.Cmd {
	alertFn := func(alert string) { m.hooks.OnLog("SECURITY", alert) }
	if len(args) == 0 || args[0] == "list" {
		gs := config.LoadGlobalSettings()
		curr := m.orch.Paths.TeamDir()
		var sb strings.Builder
		sb.WriteString(uiText("registered_teams"))
		for _, t := range gs.RegisteredTeams {
			abs := config.ExpandPath(t.Path)
			mark := " "
			if abs == curr {
				mark = "*"
			}
			remote, _ := teamgit.TeamGitRemote(m.orch.Paths, m.orch.Keystore, abs)
			fmt.Fprintf(&sb, "\n %s %s: %s", mark, t.Name, abs)
			if remote != "" {
				fmt.Fprintf(&sb, uiText("remote_s"), remote)
			}
		}
		sb.WriteString(uiText("team_subcommands_help"))
		sb.WriteString("\n" + uiText("workspace_git_help"))
		m.appendLog(uiText("team_553"), sb.String())
		return nil
	}

	sub := strings.ToLower(args[0])
	rest := args[1:]
	switch sub {
	case "rename":
		name := strings.TrimSpace(strings.Join(rest, " "))
		if name == "" || strings.ContainsFunc(name, unicode.IsControl) || strings.ContainsAny(name, "/\\") || name == "." || name == ".." {
			return m.showToast(toastWarn, uiText("enter_a_name_without_path"))
		}
		paths := m.orch.Paths.Snapshot()
		dir := paths.TeamDir()
		gs := config.LoadGlobalSettings()
		if config.TeamConflict(gs.RegisteredTeams, name, dir, dir) {
			return m.showToast(toastWarn, uiText("team_name_conflict"))
		}
		found := false
		for i, team := range gs.RegisteredTeams {
			if config.ExpandPath(team.Path) == dir {
				gs.RegisteredTeams[i].Name = name
				found = true
			}
		}
		if !found {
			gs.RegisteredTeams = append(gs.RegisteredTeams, config.TeamEntry{Name: name, Path: dir})
		}
		old := paths.LoadTeamSettings()
		updated := old
		updated.TeamName = name
		if err := paths.SaveTeamSettings(updated); err != nil {
			return m.showToast(toastError, uiText("save_failed")+err.Error())
		}
		if err := config.SaveGlobalSettings(gs); err != nil {
			_ = paths.SaveTeamSettings(old)
			return m.showToast(toastError, uiText("save_failed")+err.Error())
		}
		return m.showToast(toastSuccess, fmt.Sprintf(uiText("team_renamed"), name))

	case "create":
		if len(rest) < 1 {
			return m.showToast(toastWarn, uiText("usage_team_create_name_folder"))
		}
		name := rest[0]
		folder := ""
		if len(rest) >= 2 {
			folder = rest[1]
		} else {
			safe := strings.ToLower(strings.ReplaceAll(name, " ", "_"))
			folder = filepath.Join(config.SysDir(), "teams", safe)
		}
		if !filepath.IsAbs(folder) && !strings.HasPrefix(folder, "~/") {
			folder = filepath.Join(config.SysDir(), "teams", folder)
		}
		if err := m.orch.CreateTeam(folder, name); err != nil {
			return m.showToast(toastError, uiText("create_failed")+err.Error())
		}
		m.resetChatAfterTeamSwitch()
		oCmd := m.maybeStartOnboarding()
		return tea.Batch(m.showToast(toastSuccess, uiText("created_switched_to")+name), oCmd)

	case "switch":
		if len(rest) < 1 {
			return m.showToast(toastWarn, uiText("usage_team_switch_name_or"))
		}
		target := strings.Join(rest, " ")
		gs := config.LoadGlobalSettings()
		resolvedPath := ""
		resolvedName := ""
		for _, t := range gs.RegisteredTeams {
			if strings.EqualFold(t.Name, target) || config.ExpandPath(t.Path) == config.ExpandPath(target) {
				resolvedPath = t.Path
				resolvedName = t.Name
				break
			}
		}
		if resolvedPath == "" {
			resolvedPath = target
		}
		if err := m.orch.SwitchTeam(resolvedPath, resolvedName); err != nil {
			return m.showToast(toastError, uiText("switch_failed")+err.Error())
		}
		m.resetChatAfterTeamSwitch()
		if m.orch.ActiveAgent().Name == "" {
			return tea.Batch(m.showToast(toastSuccess, uiText("team_556")+m.orch.Paths.TeamName()), m.maybeStartOnboarding())
		}
		return m.showToast(toastSuccess, uiText("team_556")+m.orch.Paths.TeamName())

	case "delete":
		if len(rest) < 1 {
			return m.showToast(toastWarn, uiText("usage_team_delete_name_purge"))
		}
		target := rest[0]
		purge := len(rest) > 1 && strings.EqualFold(rest[1], "purge")
		gs := config.LoadGlobalSettings()
		if len(gs.RegisteredTeams) <= 1 {
			return m.showToast(toastError, uiText("cannot_delete_the_only_remaining"))
		}
		var delPath, delName string
		var kept []config.TeamEntry
		for _, t := range gs.RegisteredTeams {
			if delPath == "" && (strings.EqualFold(t.Name, target) || (!purge && filepath.IsAbs(target) && config.ExpandPath(t.Path) == target)) {
				delPath = config.ExpandPath(t.Path)
				delName = t.Name
				continue
			}
			kept = append(kept, t)
		}
		if delPath == "" {
			return m.showToast(toastError, uiText("team_not_found")+target)
		}
		if delPath == m.orch.Paths.TeamDir() {
			if err := m.orch.SwitchTeam(kept[0].Path, kept[0].Name); err != nil {
				return m.showToast(toastError, uiText("switch_failed")+err.Error())
			}
			m.resetChatAfterTeamSwitch()
			gs = config.LoadGlobalSettings()
		}
		gs.RegisteredTeams = kept
		_ = config.SaveGlobalSettings(gs)
		go mesh.UnpublishTeam(m.orch.Paths, m.orch.Keystore, delName, delPath, alertFn)
		if purge && len(delPath) > 3 && delPath != config.HomeDir() {
			_ = os.RemoveAll(mesh.RelayLocalDir(m.orch.Paths, delPath))
			_ = os.RemoveAll(delPath)
		}
		if m.orch.ActiveAgent().Name == "" {
			return tea.Batch(m.showToast(toastSuccess, uiText("deleted_team")+delName), m.maybeStartOnboarding())
		}
		return m.showToast(toastSuccess, uiText("deleted_team")+delName)

	case "readme":
		readmePath := filepath.Join(m.orch.Paths.TeamDir(), "README.md")
		if len(rest) == 0 {
			b, err := os.ReadFile(readmePath)
			if err != nil {
				m.appendLog(uiText("team_553"), uiText("no_readme_md_set_for"))
				return nil
			}
			m.appendLog(uiText("team_553"), string(b))
			return nil
		}
		txt := strings.Join(rest, " ")
		if err := os.WriteFile(readmePath, []byte(txt), 0o644); err != nil {
			return m.showToast(toastError, uiText("write_failed")+err.Error())
		}
		go mesh.PublishTeamManifest(m.orch.Paths, m.orch.Keystore, m.orch.Paths.TeamName(), txt, "", "", alertFn)
		return m.showToast(toastSuccess, uiText("updated_team_readme_md"))

	case "workspace":
		paths, ks := m.orch.Paths, m.orch.Keystore
		team := paths.TeamDir()
		if len(rest) == 0 {
			return m.openTeamGitCredentials("workspace", nil)
		}
		action := strings.ToLower(rest[0])
		switch action {
		case "whitelist":
			if len(rest) == 1 {
				m.appendLog(uiText("workspace_git_title"), strings.Join(gitrepo.WorkspaceAllowlist(paths.LoadTeamSettings()), " "))
				return nil
			}
			rules := rest[1:]
			if len(rules) == 1 && strings.EqualFold(rules[0], "reset") {
				rules = nil
			}
			if err := gitrepo.SetWorkspaceAllowlist(paths, team, rules); err != nil {
				return m.showToast(toastError, err.Error())
			}
			return m.showToast(toastSuccess, uiText("workspace_allowlist_saved"))
		case "off":
			if err := gitrepo.SaveWorkspaceRemote(context.Background(), paths, ks, team, "", "", nil); err != nil {
				return m.showToast(toastError, err.Error())
			}
			return m.showToast(toastSuccess, uiText("workspace_git_disabled"))
		case "pull", "push", "sync":
			return func() tea.Msg {
				ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
				defer cancel()
				err := gitrepo.WorkspaceOperation(ctx, paths, ks, team, action, "Workspace checkpoint", func() { alertFn(gitauth.CompromisedMessage()) })
				if err != nil {
					return cmdOutputMsg{title: uiText("workspace_git_title"), text: err.Error()}
				}
				return cmdOutputMsg{title: uiText("workspace_git_title"), text: uiText("ide_git_done")}
			}
		default:
			return m.showToast(toastWarn, uiText("workspace_git_help"))
		}

	case "git", "relay":
		return m.openTeamGitCredentials(sub, rest)

	case "pull", "push", "sync", "auto_merge", "force_push", "reset_remote":
		act := strings.ReplaceAll(sub, "_", "-")
		if act == "reset-remote" {
			act = "hard-reset-remote"
		}
		return func() tea.Msg {
			ok, msg := teamgit.SyncTeamRemote(m.orch.Paths, m.orch.Keystore, m.orch.DB, act, "", alertFn)
			if ok {
				if act == "pull" || act == "sync" || act == "hard-reset-remote" {
					m.orch.Agents.LoadAgents()
					go m.orch.Sessions.SyncAllSessions()
				}
				return cmdOutputMsg{title: "Git", text: act + ": " + msg}
			}
			if msg == "CONFLICT" {
				return cmdOutputMsg{title: "Git", text: uiText("conflict_detected_resolve_via_team_auto_merge")}
			}
			return cmdOutputMsg{title: uiText("git"), text: act + uiText("failed_suffix") + msg}
		}

	case "psk":
		if len(rest) == 0 {
			seed, err := mesh.GetOrCreateSeed(m.orch.Paths, m.orch.Keystore, "")
			if err != nil {
				return m.showToast(toastError, err.Error())
			}
			m.appendLog(uiText("mesh"), uiText("current_channel_psk")+seed)
			return nil
		}
		if err := mesh.SetSeed(m.orch.Paths, m.orch.Keystore, strings.Join(rest, " "), ""); err != nil {
			return m.showToast(toastError, err.Error())
		}
		go mesh.AutoPublishManifest(m.orch.Paths, m.orch.Keystore, "", alertFn)
		return m.showToast(toastSuccess, uiText("updated_channel_psk"))

	case "peers":
		return func() tea.Msg {
			_ = mesh.SyncRelayRepo(m.orch.Paths, m.orch.Keystore, "", alertFn)
			peers := mesh.DiscoverPeerTeams(m.orch.Paths, "")
			if len(peers) == 0 {
				return cmdOutputMsg{title: "Mesh", text: uiText("no_peer_teams_detected_on_this_channel")}
			}
			var sb strings.Builder
			sb.WriteString(uiText("peer_teams_hdr"))
			for pName, desc := range peers {
				sb.WriteString(fmt.Sprintf("\n - %s: %s", pName, desc))
			}
			return cmdOutputMsg{title: "Mesh", text: sb.String()}
		}

	case "poll":
		go m.orch.CheckMeshInbox()
		return m.showToast(toastInfo, uiText("polling_mesh_relay_inbox"))

	default:
		return m.showToast(toastWarn, uiText("unknown_team_subcommand")+sub)
	}
}
