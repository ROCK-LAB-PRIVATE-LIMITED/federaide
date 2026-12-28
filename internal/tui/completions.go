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
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/rock-lab/fedlite/internal/affect"
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/video"
)

type CompletionCandidate struct {
	Current  bool
	Insert   string
	Label    string
	Desc     string
	AutoGo   bool // standalone slash command executes immediately on Enter
	HintOnly bool // helper row only; Tab/Enter won't insert literal placeholder text
}

type CompletionContext struct {
	Theme, Team, Mode string
	Mouse, Expanded   bool
	Agents            []config.AgentConfig
	ActiveAgent       config.AgentConfig
	WorkspaceDir      string
	Themes            []string
	MCPTools          []string
	Global            config.GlobalSettings
	GetSessions       func() []SessionEntry
	GetMCPServs       func() []string
	GetTeams          func() []string
	GetPeerTeams      func() []string
}

type cmdNode struct {
	Current  bool
	Name     string
	Desc     string
	AutoGo   bool
	NeedsArg bool
	HintOnly bool
	Variadic bool // stays on this node for arbitrary recursion depth (10+ args deep)
	Children []cmdNode
	Dynamic  func(ctx CompletionContext, consumed []string, curTok string) []cmdNode
}

var builtinToolNames = []string{
	"dispatch_subagent", "read", "search_web", "search_web_images", "perform_research", "fetch_url", "save_file", "edit_file", "renderpdf", "docx", "xlsx", "pptx",
	"run_terminal_command", "resume_terminal_command", "background_terminal_job", "resume_background_terminal",
	"send_team_dispatch", "searchcommonsweskills",
	"prepare_active_skill", "finalize_active_skill", "fix_active_skill", "manage_active_skill",
	"visual_computer_operation", "send_file_to_telegram",
}

// Only show the server origin. Paths, userinfo and query strings can contain credentials.
func endpointLabel(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" {
		return credentialStatus(raw != "")
	}
	return u.Scheme + "://" + u.Host
}

// Keep values in descriptions so accepting a suggestion inserts only the command.
func currentDesc(description, value string) string {
	if value = oneLine(safeChatText(value)); value == "" {
		return description
	}
	return description + " (" + fmt.Sprintf(uiText("current_s"), value) + ")"
}

// The option names are command tokens, even when yes/no are localized in the UI.
func markCurrent(options []cmdNode, value string) []cmdNode {
	if value == "" {
		return options
	}
	for i := range options {
		opt := &options[i]
		if opt.HintOnly {
			continue
		}
		if strings.EqualFold(opt.Name, value) || (opt.Name == "yes" || opt.Name == "no") && settingBoolText(opt.Name == "yes") == value {
			opt.Current = true
		}
	}
	return options
}

func animationSettingNodes(gs config.GlobalSettings) []cmdNode {
	animationNodes := []cmdNode{{Name: "list", Desc: uiText("show_current_animation_timings"), AutoGo: true}}
	for _, p := range animationParameters(&gs.Animation) {
		cur := p.displayValue()
		animationNodes = append(animationNodes, cmdNode{Name: p.key, Desc: currentDesc(p.title, cur), NeedsArg: true, Children: settingValueHint("<value>", cur)})
	}

	var directions []cmdNode
	for _, direction := range shortcutScrollDirections() {
		directions = append(directions, cmdNode{Name: direction.Value, Desc: direction.Key, AutoGo: true})
	}
	animationNodes = append(animationNodes, cmdNode{Name: shortcutDirectionKey, Desc: currentDesc(uiText("animation_shortcut_direction"), gs.Animation.ShortcutDirection), NeedsArg: true, Children: directions})

	var curves []cmdNode
	for _, curve := range flourishCurves() {
		curves = append(curves, cmdNode{Name: curve.Value, Desc: curve.Key, AutoGo: true})
	}
	return append(animationNodes, cmdNode{Name: flourishCurveKey, Desc: currentDesc(uiText("animation_flourish_curve"), gs.Animation.FlourishCurve), NeedsArg: true, Children: curves})
}

func standaloneSetting(key string) string {
	switch key {
	case "animation":
		return "/animations"
	case "chat_width_percent":
		return "/width"
	case "chat_alignment":
		return "/align"
	}
	return ""
}

func globalSettingNodes(gs config.GlobalSettings) []cmdNode {
	schema := affect.LoadAffectSchema(false)
	nodes := make([]cmdNode, 0, 2+len(globalSettingSpecs))

	for _, spec := range globalSettingSpecs {
		if standaloneSetting(spec.key) != "" {
			continue
		}
		var node cmdNode
		if spec.limit != nil {
			value := spec.limit.get(&schema.Limits)
			node = cmdNode{
				Desc:     fmt.Sprintf(spec.limit.desc(), value),
				NeedsArg: true,
				Children: settingValueHint(spec.limit.placeholder, fmt.Sprintf(spec.limit.format, value)),
			}
		} else {
			node = spec.completion(gs)
			if !spec.secret && spec.format != nil && len(node.Children) > 0 && !node.Children[0].HintOnly {
				markCurrent(node.Children, spec.format(gs, nil))
			}
		}
		node.Name = spec.key
		nodes = append(nodes, node)
		if spec.key == "language" {
			nodes = append(nodes,
				cmdNode{Name: "list", Desc: uiText("show_all_global_settings_and"), AutoGo: true},
			)
		}
	}
	nodes = append(nodes, cmdNode{Name: "contractors", Desc: uiText("contractors_heading"), AutoGo: true, Children: []cmdNode{
		{Name: "set", Desc: uiText("contractor_settings_set"), NeedsArg: true},
		{Name: "remove", Desc: uiText("contractor_settings_remove"), NeedsArg: true},
	}})
	return nodes
}

func agentSettingNodesFor(ag config.AgentConfig, ctx CompletionContext) []cmdNode {
	nodes := make([]cmdNode, 0, 1+len(agentSettingSpecs))
	nodes = append(nodes, cmdNode{Name: "list", Desc: fmt.Sprintf(uiText("show_all_settings_for_s"), ag.Name), AutoGo: true})
	if !iphoneMode.Load() {
		nodes = append(nodes, agentVoiceNode(ag, ctx.Global))
	}
	for _, spec := range agentSettingSpecs {
		node := spec.completion(ag, ctx)
		if spec.format != nil && len(node.Children) > 0 && !node.Children[0].HintOnly {
			markCurrent(node.Children, spec.format(ag, false, false))
		}
		node.Name = spec.key
		nodes = append(nodes, node)
	}
	return nodes
}

func agentToolListChildren(ctx CompletionContext, selected []string) []cmdNode {
	toolPickNodes := func() []cmdNode {
		seen := map[string]bool{}
		var out []cmdNode
		hasSkillRepositories := len(ctx.Global.SkillRepositories) > 0
		for _, t := range builtinToolNames {
			if t == "send_team_dispatch" && (ctx.GetPeerTeams == nil || len(ctx.GetPeerTeams()) == 0) {
				continue
			}
			if t == "searchcommonsweskills" && !hasSkillRepositories {
				continue
			}
			if !seen[t] {
				seen[t] = true
				out = append(out, cmdNode{Name: t, Desc: uiText("built_in_tool"), AutoGo: true})
			}
		}
		for _, p := range config.Contractors() {
			out = append(out, cmdNode{Name: p.ToolName(), Desc: uiText("contractors_heading"), AutoGo: true})
		}
		for _, t := range ctx.MCPTools {
			if !seen[t] {
				seen[t] = true
				out = append(out, cmdNode{Name: t, Desc: uiText("mcp_tool"), AutoGo: true})
			}
		}
		for _, tool := range selected {
			markCurrent(out, tool)
		}
		return out
	}
	return []cmdNode{
		{Name: "list", Desc: uiText("list_tools_in_this_set"), AutoGo: true},
		{Name: "add", Desc: uiText("add_a_tool"), NeedsArg: true, Dynamic: func(c CompletionContext, _ []string, _ string) []cmdNode { return toolPickNodes() }},
		{Name: "remove", Desc: uiText("remove_a_tool"), NeedsArg: true, Dynamic: func(c CompletionContext, _ []string, _ string) []cmdNode { return toolPickNodes() }},
		{Name: "set", Desc: uiText("replace_list_comma_separated"), NeedsArg: true, Children: []cmdNode{{Name: "<t1,t2,...>", Desc: uiText("comma_separated_tool_names"), HintOnly: true, Variadic: true}}},
		{Name: "clear", Desc: uiText("clear_all_tools_from_this"), AutoGo: true},
	}
}

func buildSlashCommandTree(ctx CompletionContext) []cmdNode {
	mcpToolNodes := func() []cmdNode {
		out := make([]cmdNode, 0, len(ctx.MCPTools))
		for _, name := range ctx.MCPTools {
			out = append(out, cmdNode{Name: name, Desc: uiText("mcp_tool"), AutoGo: true})
		}
		return out
	}

	ideActions := []cmdNode{
		{Name: "/limits", Desc: uiText("ide_limits_title"), AutoGo: true, Dynamic: func(CompletionContext, []string, string) []cmdNode { return limitNodes() }},
		{Name: "/runsettings", Desc: uiText("configure_ide_executables_and_flags"), AutoGo: true},
		{Name: "/mkdir", Desc: uiText("ide_create_folder"), AutoGo: true},
		{Name: "/cd", Desc: currentDesc(uiText("ide_change_folder"), ctx.WorkspaceDir), AutoGo: true},
		{Name: "/venv", Desc: uiText("ide_venv_manager"), AutoGo: true},
	}
	nodes := []cmdNode{
		{Name: "/help", Desc: uiText("show_all_commands_shortcuts"), AutoGo: true},
		{Name: "/theme", Desc: currentDesc(uiText("interactive_theme_picker_or_theme"), ctx.Theme), AutoGo: true, Dynamic: func(c CompletionContext, _ []string, _ string) []cmdNode {
			var out []cmdNode
			for _, t := range c.Themes {
				out = append(out, cmdNode{Name: t, Desc: uiText("apply_save_theme"), AutoGo: true})
			}
			return out
		}},
		{Name: "/contractors", Desc: uiText("contractors_heading"), AutoGo: true, Children: []cmdNode{
			{Name: "add", Desc: uiText("contractor_add"), AutoGo: true},
			{Name: "edit", Desc: uiText("contractor_edit"), NeedsArg: true, Dynamic: func(_ CompletionContext, _ []string, _ string) []cmdNode {
				var names []cmdNode
				for _, p := range config.Contractors() {
					names = append(names, cmdNode{Name: p.Name, AutoGo: true})
				}
				return names
			}},
			{Name: "delete", Desc: uiText("contractor_delete_action"), AutoGo: true, Dynamic: func(_ CompletionContext, _ []string, _ string) []cmdNode {
				var names []cmdNode
				for _, p := range config.ConfiguredContractors() {
					if p.Name != "" {
						names = append(names, cmdNode{Name: p.Name, AutoGo: true})
					}
				}
				return names
			}},
		}},
		{Name: "/agents", Desc: currentDesc(uiText("interactive_agent_switcher_editor"), ctx.ActiveAgent.Name), AutoGo: true},
		{Name: "/animations", Desc: uiText("animation_parameters"), AutoGo: true, Children: animationSettingNodes(config.LoadGlobalSettings())},
		{Name: "/schedule", Desc: uiText("schedule_title"), AutoGo: true},
		{Name: "/background", Desc: uiText("background_manager_title"), AutoGo: true},
		{Name: "/dispatch_permissions", Desc: uiText("dispatch_policy_title"), AutoGo: true},
		{Name: "/onboarding", Desc: uiText("add_an_agent_with_guided"), AutoGo: true},
		{Name: "/ide", Desc: uiText("browse_files_or_open_the"), NeedsArg: true, Children: []cmdNode{{Name: "<path>", Desc: uiText("file_or_directory_to_open"), HintOnly: true, NeedsArg: true}}},
		{Name: "/edit", Desc: currentDesc(uiText("configure_an_existing_agent_or"), ctx.ActiveAgent.Name), NeedsArg: true, Dynamic: func(c CompletionContext, _ []string, _ string) []cmdNode {
			var out []cmdNode
			for _, a := range c.Agents {
				agCopy := a
				out = append(out, cmdNode{
					Name:     agCopy.Name,
					Desc:     fmt.Sprintf(uiText("target_agent_s"), agCopy.ActiveModel()),
					NeedsArg: true,
					Dynamic: func(c2 CompletionContext, _ []string, _ string) []cmdNode {
						return agentSettingNodesFor(agCopy, c2)
					},
				})
			}
			out = append(out, agentSettingNodesFor(c.ActiveAgent, c)...)
			return out
		}},
		{Name: "/delete_agent", Desc: uiText("delete_an_agent"), NeedsArg: true, Dynamic: func(c CompletionContext, _ []string, _ string) []cmdNode {
			var out []cmdNode
			for _, a := range c.Agents {
				out = append(out, cmdNode{Name: a.Name, Desc: a.ActiveModel(), AutoGo: true})
			}
			return out
		}},
		{Name: "/select", Desc: currentDesc(uiText("switch_active_agent"), ctx.ActiveAgent.Name), NeedsArg: true, Dynamic: func(c CompletionContext, _ []string, _ string) []cmdNode {
			var out []cmdNode
			for _, a := range c.Agents {
				out = append(out, cmdNode{Name: a.Name, Desc: a.ActiveModel(), AutoGo: true})
			}
			return out
		}},
		{Name: "/settings", Desc: uiText("open_settings_modal_or_set"), AutoGo: true, Dynamic: func(c CompletionContext, _ []string, _ string) []cmdNode {
			return globalSettingNodes(c.Global)
		}},
		{Name: "/width", Desc: currentDesc(uiText("set_chat_block_width_percentage"), fmt.Sprintf("%d%%", ctx.Global.ChatWidthPercent)), NeedsArg: true, Children: []cmdNode{
			{Name: "60", Desc: uiText("60_width"), AutoGo: true},
			{Name: "70", Desc: uiText("70_width"), AutoGo: true},
			{Name: "80", Desc: uiText("80_width_default"), AutoGo: true},
			{Name: "90", Desc: uiText("90_width"), AutoGo: true},
			{Name: "100", Desc: uiText("full_width"), AutoGo: true},
		}},
		{Name: "/align", Desc: currentDesc(uiText("cycle_or_set_chat_alignment"), ctx.Global.ChatAlignment), AutoGo: true, Children: []cmdNode{
			{Name: "user_right", Desc: uiText("user_right_agents_left_default_636"), AutoGo: true},
			{Name: "agents_right", Desc: uiText("user_left_agents_right_634"), AutoGo: true},
			{Name: "both_left", Desc: uiText("both_user_and_agents_left"), AutoGo: true},
			{Name: "both_right", Desc: uiText("both_user_and_agents_right"), AutoGo: true},
		}},
		{Name: "/mcp", Desc: uiText("edit_mcp_config_and_refresh"), AutoGo: true, Children: []cmdNode{
			{Name: "setup", Desc: uiText("mcp_setup_title"), AutoGo: true},
			{Name: "list", Desc: uiText("list_loaded_mcp_tools"), AutoGo: true},
			{Name: "reload", Desc: uiText("reload_all_mcp_servers"), AutoGo: true},
			{Name: "add", Desc: uiText("add_an_mcp_server"), NeedsArg: true, Children: []cmdNode{
				{Name: "<server_name>", Desc: uiText("unique_mcp_server_name"), HintOnly: true, NeedsArg: true, Children: []cmdNode{
					{Name: "<command_or_url>", Desc: uiText("executable_npx_uvx_or_http"), HintOnly: true, NeedsArg: true, Children: []cmdNode{
						{Name: "[args...]", Desc: uiText("optional_cli_arguments_for_command"), HintOnly: true, Variadic: true},
					}},
				}},
			}},
			{Name: "del", Desc: uiText("remove_an_mcp_server"), NeedsArg: true, Dynamic: func(c CompletionContext, _ []string, _ string) []cmdNode {
				if c.GetMCPServs == nil {
					return nil
				}
				var out []cmdNode
				for _, s := range c.GetMCPServs() {
					out = append(out, cmdNode{Name: s, Desc: uiText("delete_mcp_server"), AutoGo: true})
				}
				return out
			}},
			{Name: "enable", Desc: uiText("unblock_a_tool_on_active"), NeedsArg: true, Dynamic: func(c CompletionContext, _ []string, _ string) []cmdNode { return mcpToolNodes() }},
			{Name: "disable", Desc: uiText("force_disable_a_tool_on"), NeedsArg: true, Dynamic: func(c CompletionContext, _ []string, _ string) []cmdNode { return mcpToolNodes() }},
			{Name: "safe_allow", Desc: uiText("allow_tool_with_confirm_in"), NeedsArg: true, Dynamic: func(c CompletionContext, _ []string, _ string) []cmdNode { return mcpToolNodes() }},
			{Name: "safe_remove", Desc: uiText("remove_tool_from_safe_mode"), NeedsArg: true, Dynamic: func(c CompletionContext, _ []string, _ string) []cmdNode { return mcpToolNodes() }},
		}},
		{Name: "/tools", Desc: currentDesc(uiText("manage_active_agent_tools_ctrl"), ctx.ActiveAgent.Name), AutoGo: true},
		{Name: "/mode", Desc: currentDesc(uiText("show_permission_mode"), ctx.Mode), AutoGo: true},
		// Completing a partial command must not raise permissions.
		{Name: "/semi", Desc: uiText("all_tools_allowed_high_priv")},
		{Name: "/yolo", Desc: uiText("all_tools_allowed_without_confirmation")},
		{Name: "/arm", Desc: currentDesc(uiText("cycle_permission_mode"), ctx.Mode), AutoGo: true},
		{Name: "/safe", Desc: uiText("switch_to_safe_mode"), AutoGo: true},
		{Name: "/memory", Desc: uiText("inspect_active_agent_core_memory"), AutoGo: true},
		{Name: "/skills", Desc: uiText("list_active_and_passive_skills"), AutoGo: true},
		{Name: "/secrets", Desc: uiText("secrets_manage"), AutoGo: true},
		{Name: "/consolidate", Desc: uiText("consolidate_prune_core_memorylets"), AutoGo: true},
		{Name: "/mood", Desc: uiText("open_inner_life_affect_inspector"), AutoGo: true},
		{Name: "/redraw", Desc: uiText("repaint_the_terminal_and_keep"), AutoGo: true},
		{Name: "/reindex_memory", Desc: uiText("re_index_episodic_memory_resumes"), AutoGo: true, Children: []cmdNode{
			{Name: "fresh", Desc: uiText("wipe_all_embeddings_and_rebuild"), AutoGo: true},
		}},
		{Name: "/compress", Desc: uiText("compress_active_agent_history"), AutoGo: true},
		{Name: "/new", Desc: uiText("start_fresh_chat_session"), AutoGo: true},
		{Name: "/new_nomem", Desc: uiText("start_fresh_no_memory_session"), AutoGo: true},
		{Name: "/backstory", Desc: uiText("translate_all_agent_backstories"), AutoGo: true},
		{Name: "/load", Desc: uiText("browse_and_load_saved_sessions"), AutoGo: true, Dynamic: func(c CompletionContext, _ []string, _ string) []cmdNode {
			if c.GetSessions == nil {
				return nil
			}
			var out []cmdNode
			for _, s := range c.GetSessions() {
				out = append(out, cmdNode{
					Name:   s.FilePath,
					Desc:   fmt.Sprintf("%s (%s, %s)", s.Title, s.Agent, s.ModTime),
					AutoGo: true,
				})
			}
			return out
		}},
		{Name: "/team", Desc: currentDesc(uiText("teams_git_remotes_encrypted_mesh"), ctx.Team), NeedsArg: true, Children: []cmdNode{
			{Name: "list", Desc: uiText("list_registered_team_workspaces"), AutoGo: true},
			{Name: "create", Desc: uiText("create_switch_to_a_new"), AutoGo: true, Children: []cmdNode{
				{Name: "<team_name>", Desc: uiText("display_name_for_new_team"), HintOnly: true, NeedsArg: true, Children: []cmdNode{
					{Name: "[folder_or_path]", Desc: uiText("optional_directory_name_or_path"), HintOnly: true},
				}},
			}},
			{Name: "switch", Desc: currentDesc(uiText("switch_active_team_workspace"), ctx.Team), NeedsArg: true, Dynamic: func(c CompletionContext, _ []string, _ string) []cmdNode {
				if c.GetTeams == nil {
					return nil
				}
				var out []cmdNode
				for _, t := range c.GetTeams() {
					out = append(out, cmdNode{Name: t, Desc: uiText("switch_to_team") + t, AutoGo: true})
				}
				return out
			}},
			{Name: "delete", Desc: uiText("unregister_or_purge_a_team"), NeedsArg: true, Dynamic: func(c CompletionContext, _ []string, _ string) []cmdNode {
				if c.GetTeams == nil {
					return nil
				}
				var out []cmdNode
				for _, t := range c.GetTeams() {
					out = append(out, cmdNode{
						Name:     t,
						Desc:     uiText("team_to_remove"),
						NeedsArg: true,
						Children: []cmdNode{{Name: "purge", Desc: uiText("also_delete_team_files_from"), AutoGo: true}},
					})
				}
				return out
			}},
			{Name: "readme", Desc: uiText("view_or_update_team_charter"), NeedsArg: true, Children: []cmdNode{
				{Name: "[charter_text...]", Desc: uiText("leave_empty_to_view_or_293"), HintOnly: true, Variadic: true},
			}},
			{Name: "git", Desc: uiText("configure_team_git_remote_pat"), NeedsArg: true, Children: []cmdNode{
				{Name: "<remote_url>", Desc: uiText("https_git_remote_url"), HintOnly: true},
			}},
			{Name: "pull", Desc: uiText("pull_merge_from_team_remote"), AutoGo: true},
			{Name: "push", Desc: uiText("push_team_commits_to_remote"), AutoGo: true},
			{Name: "sync", Desc: uiText("bi_directional_team_git_sync"), AutoGo: true},
			{Name: "auto_merge", Desc: uiText("attempt_automatic_merge_on_conflict"), AutoGo: true},
			{Name: "force_push", Desc: uiText("overwrite_remote_with_local_state"), AutoGo: true},
			{Name: "reset_remote", Desc: uiText("reset_local_team_state_to"), AutoGo: true},
			{Name: "relay", Desc: uiText("configure_encrypted_mesh_relay_repo"), AutoGo: true, Children: []cmdNode{
				{Name: "<relay_url>", Desc: uiText("https_relay_repo_url"), HintOnly: true},
			}},
			{Name: "psk", Desc: uiText("psk_replace"), AutoGo: true},
			{Name: "peers", Desc: uiText("sync_list_peer_teams_on"), AutoGo: true},
			{Name: "poll", Desc: uiText("poll_mesh_relay_inbox_now"), AutoGo: true},
		}},
		{Name: "/send_team", Desc: uiText("send_encrypted_dispatch_to_peer"), NeedsArg: true, Dynamic: func(c CompletionContext, _ []string, _ string) []cmdNode {
			var out []cmdNode
			if c.GetPeerTeams != nil {
				for _, pt := range c.GetPeerTeams() {
					out = append(out, cmdNode{
						Name:     pt,
						Desc:     uiText("target_peer_team"),
						NeedsArg: true,
						Children: []cmdNode{{Name: "<instruction...>", Desc: uiText("task_message_and_optional_file"), HintOnly: true, Variadic: true}},
					})
				}
			}
			if len(out) == 0 {
				out = append(out, cmdNode{
					Name:     "<target_team>",
					Desc:     uiText("peer_team_name_on_relay"),
					HintOnly: true,
					NeedsArg: true,
					Children: []cmdNode{{Name: "<instruction...>", Desc: uiText("task_message_and_optional_file"), HintOnly: true, Variadic: true}},
				})
			}
			return out
		}},
		{Name: "/rollback", Desc: uiText("roll_back_team_git_history"), NeedsArg: true, Children: []cmdNode{
			{Name: "1", Desc: uiText("roll_back_1_commit_head"), AutoGo: true},
			{Name: "2", Desc: uiText("roll_back_2_commits_head"), AutoGo: true},
			{Name: "3", Desc: uiText("roll_back_3_commits_head"), AutoGo: true},
			{Name: "5", Desc: uiText("roll_back_5_commits_head"), AutoGo: true},
		}},
		{Name: "/oauth", Desc: uiText("authenticate_chatgpt_oauth_subscription"), AutoGo: true, Children: []cmdNode{
			{Name: "device", Desc: uiText("device_code_flow_recommended_for"), AutoGo: true},
			{Name: "local", Desc: uiText("localhost_browser_callback_flow"), AutoGo: true},
		}},
		{Name: "/expand", Desc: currentDesc(uiText("toggle_expanded_tool_thinking_blocks"), settingBoolText(ctx.Expanded)), AutoGo: true},
		{Name: "/copy", Desc: uiText("copy_last_ai_response_to"), AutoGo: true},
		{Name: "/mouse", Desc: currentDesc(uiText("toggle_mouse_wheel_capture"), settingBoolText(ctx.Mouse)), AutoGo: true},
		{Name: "/uninstall", Desc: uiText("uninstall_title"), AutoGo: true, Children: []cmdNode{
			{Name: "normal", Desc: uiText("uninstall_normal"), AutoGo: true},
			{Name: "thorough", Desc: uiText("uninstall_thorough"), AutoGo: true},
			{Name: "extreme", Desc: uiText("uninstall_extreme"), AutoGo: true},
			{Name: "confirm", Desc: uiText("uninstall_confirm_hint"), AutoGo: true},
			{Name: "cancel", Desc: uiText("uninstall_cancel_hint"), AutoGo: true},
		}},
		{Name: "/update", Desc: uiText("install_the_latest_release_for"), AutoGo: true},
		{Name: "/quit", Desc: uiText("exit_fed_lite"), AutoGo: true},
	}
	if !iphoneMode.Load() {
		nodes = append(nodes, voiceCommandNode(ctx.Global), cmdNode{Name: "/mictest", Desc: uiText("voice_mictest"), AutoGo: true},
			cmdNode{Name: "/readback", Desc: uiText("voice_readback"), AutoGo: true},
			cmdNode{Name: "/video", Desc: currentDesc(uiText("video_frames_description"), fmt.Sprint(video.FrameCount(ctx.Global.VideoFrames))), NeedsArg: true, Children: []cmdNode{
				{Name: "default", Desc: uiText("video_frames_default")},
			}})
	} else {
		nodes = append(nodes, cmdNode{Name: "/themebg", Desc: currentDesc(uiText("themebg_toggle"), settingBoolText(ctx.Global.IPhoneThemeBackground)), AutoGo: true, Children: []cmdNode{
			{Name: "on", Desc: uiText("themebg_on"), AutoGo: true},
			{Name: "off", Desc: uiText("themebg_off"), AutoGo: true},
		}})
	}
	switch ctx.Mode {
	case uiText("badge_safe"):
		markCurrent(nodes, "/safe")
	case uiText("mode_semi_auto"):
		markCurrent(nodes, "/semi")
	case uiText("mode_full_auto"):
		markCurrent(nodes, "/yolo")
	}
	return append(nodes, ideActions...)
}

func splitSlashTokens(raw string) (tokens []string, curStart int, trailingSpace bool) {
	i := 0
	n := len(raw)
	for i < n {
		for i < n && (raw[i] == ' ' || raw[i] == '\t') {
			i++
		}
		if i >= n {
			return tokens, n, true
		}
		curStart = i
		var quote byte
		var tok strings.Builder
		for i < n {
			c := raw[i]
			if quote != 0 {
				if c == '\\' && i+1 < n {
					tok.WriteByte(raw[i+1])
					i += 2
					continue
				}
				if c == quote {
					quote = 0
					i++
					continue
				}
				tok.WriteByte(c)
				i++
			} else {
				if c == ' ' || c == '\t' {
					break
				}
				if c == '"' || c == '\'' {
					quote = c
					i++
					continue
				}
				tok.WriteByte(c)
				i++
			}
		}
		tokens = append(tokens, tok.String())
		if i < n && (raw[i] == ' ' || raw[i] == '\t') {
			j := i
			for j < n && (raw[j] == ' ' || raw[j] == '\t') {
				j++
			}
			if j == n {
				return tokens, n, true
			}
		}
	}
	return tokens, curStart, false
}

func nodeChildren(n cmdNode, ctx CompletionContext, consumed []string, curTok string) []cmdNode {
	var out []cmdNode
	if len(n.Children) > 0 {
		out = append(out, n.Children...)
	}
	if n.Dynamic != nil {
		out = append(out, n.Dynamic(ctx, consumed, curTok)...)
	}
	switch n.Name {
	case "/theme":
		markCurrent(out, ctx.Theme)
	case "/select", "/edit":
		markCurrent(out, ctx.ActiveAgent.Name)
	case "/width":
		markCurrent(out, fmt.Sprint(ctx.Global.ChatWidthPercent))
	case "/align":
		markCurrent(out, ctx.Global.ChatAlignment)
	case "/themebg":
		if ctx.Global.IPhoneThemeBackground {
			markCurrent(out, "on")
		} else {
			markCurrent(out, "off")
		}
	case shortcutDirectionKey:
		markCurrent(out, ctx.Global.Animation.ShortcutDirection)
	case flourishCurveKey:
		markCurrent(out, ctx.Global.Animation.FlourishCurve)
	case "switch":
		if len(consumed) > 0 && consumed[0] == "/team" {
			markCurrent(out, ctx.Team)
		}
	}
	return out
}

func findExactNode(nodes []cmdNode, tok string) (cmdNode, bool) {
	for _, n := range nodes {
		if !n.HintOnly && strings.EqualFold(n.Name, tok) {
			return n, true
		}
	}
	for _, n := range nodes {
		if n.HintOnly {
			return n, true
		}
	}
	return cmdNode{}, false
}

func rankAndFilterNodes(nodes []cmdNode, query string, isRoot bool) []cmdNode {
	if query == "" {
		return nodes
	}
	qLow := strings.ToLower(query)
	qNoSlash := strings.TrimPrefix(qLow, "/")

	type ranked struct {
		node cmdNode
		rank int
		idx  int
	}
	var matches []ranked
	var hints []cmdNode

	for idx, n := range nodes {
		if n.HintOnly {
			hints = append(hints, n)
			continue
		}
		nLow := strings.ToLower(n.Name)
		rank := -1
		switch {
		case nLow == qLow:
			rank = 0
		case strings.HasPrefix(nLow, qLow):
			rank = 1
		case strings.Contains(nLow, qNoSlash):
			rank = 2
		case !isRoot && strings.Contains(strings.ToLower(n.Desc), qNoSlash):
			rank = 3
		}
		if rank >= 0 {
			matches = append(matches, ranked{node: n, rank: rank, idx: idx})
		}
	}
	if len(matches) == 0 && len(hints) > 0 {
		return hints
	}
	sort.Slice(matches, func(i, j int) bool {
		if matches[i].rank != matches[j].rank {
			return matches[i].rank < matches[j].rank
		}
		return matches[i].idx < matches[j].idx
	})
	out := make([]cmdNode, len(matches))
	for i, m := range matches {
		out[i] = m.node
	}
	return out
}

func nodesToCandidates(nodes []cmdNode) []CompletionCandidate {
	out := make([]CompletionCandidate, 0, len(nodes))
	for _, n := range nodes {
		if n.HintOnly {
			out = append(out, CompletionCandidate{
				Label:    n.Name,
				Desc:     n.Desc,
				HintOnly: true,
			})
			continue
		}
		ins := n.Name
		if strings.ContainsAny(ins, " \t") {
			ins = `"` + strings.ReplaceAll(ins, `"`, `\"`) + `"`
		}
		if n.NeedsArg || len(n.Children) > 0 || n.Dynamic != nil {
			ins += " "
		}
		label := n.Name
		if n.NeedsArg && !strings.HasPrefix(label, "<") && !strings.HasPrefix(label, "[") {
			// Show subcommand names cleanly in label
			if len(n.Children) > 0 {
				var subNames []string
				for i, ch := range n.Children {
					if i >= 4 {
						subNames = append(subNames, "...")
						break
					}
					subNames = append(subNames, ch.Name)
				}
				label = fmt.Sprintf("%s <%s>", n.Name, strings.Join(subNames, "|"))
			}
		}
		out = append(out, CompletionCandidate{
			Insert:  ins,
			Current: n.Current,
			Label:   label,
			Desc:    n.Desc,
			AutoGo:  n.AutoGo,
		})
	}
	return out
}

func completeAmpersandOrMention(raw string, ctx CompletionContext) (int, []CompletionCandidate, bool) {
	// Look for &file / &folder token
	if lastAmp := strings.LastIndex(raw, "&"); lastAmp != -1 && (lastAmp == 0 || raw[lastAmp-1] == ' ' || raw[lastAmp-1] == '\t') {
		partial := raw[lastAmp+1:]
		hasUnescapedSpace := false
		for i := 0; i < len(partial); i++ {
			if (partial[i] == ' ' || partial[i] == '\t') && (i == 0 || partial[i-1] != '\\') {
				hasUnescapedSpace = true
				break
			}
		}
		if !hasUnescapedSpace && ctx.WorkspaceDir != "" {
			searchStr := strings.ReplaceAll(partial, `\ `, " ")
			dirPart := filepath.Dir(searchStr)
			basePart := filepath.Base(searchStr)
			if searchStr == "" || strings.HasSuffix(searchStr, "/") || strings.HasSuffix(searchStr, string(filepath.Separator)) {
				dirPart = strings.TrimRight(searchStr, "/\\")
				if dirPart == "" {
					dirPart = "."
				}
				basePart = ""
			}
			targetDir := ctx.WorkspaceDir
			if dirPart != "." && dirPart != "" {
				cand := filepath.Clean(filepath.Join(ctx.WorkspaceDir, dirPart))
				if rel, err := filepath.Rel(ctx.WorkspaceDir, cand); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
					targetDir = cand
				} else {
					return 0, nil, true
				}
			}
			if entries, err := os.ReadDir(targetDir); err == nil {
				var items []CompletionCandidate
				baseLow := strings.ToLower(basePart)
				for _, ent := range entries {
					name := ent.Name()
					if name == ".git" || name == "node_modules" || name == "__pycache__" {
						continue
					}
					if basePart != "" && !strings.HasPrefix(strings.ToLower(name), baseLow) {
						continue
					}
					full := filepath.Join(targetDir, name)
					rel, err := filepath.Rel(ctx.WorkspaceDir, full)
					if err != nil {
						continue
					}
					relSlash := filepath.ToSlash(rel)
					ins := "&" + strings.ReplaceAll(relSlash, " ", `\ `)
					desc := uiText("file_2")
					if ent.IsDir() {
						relSlash += "/"
						ins += "/"
						desc = uiText("directory_attach_text_files")
					} else {
						ext := strings.ToLower(filepath.Ext(name))
						if ext == ".png" || ext == ".jpg" || ext == ".jpeg" || ext == ".gif" || ext == ".webp" {
							desc = uiText("image_attachment")
						} else if ext == ".pdf" {
							desc = uiText("pdf_attachment_renders_pages_as_png")
						} else if info, iErr := ent.Info(); iErr == nil {
							desc = fmt.Sprintf(uiText("file_1f_kb"), float64(info.Size())/1024.0)
						}
						ins += " "
					}
					items = append(items, CompletionCandidate{
						Insert: ins,
						Label:  "&" + relSlash,
						Desc:   desc,
					})
				}
				sort.Slice(items, func(i, j int) bool { return items[i].Label < items[j].Label })
				return lastAmp, items, true
			}
		}
	}

	// Look for @ or @@ token at cursor end
	lastSpace := strings.LastIndexAny(raw, " \t")
	tok := raw[lastSpace+1:]
	if strings.HasPrefix(tok, "@@") {
		q := strings.ToLower(strings.TrimPrefix(tok, "@@"))
		var items []CompletionCandidate
		for _, a := range ctx.Agents {
			if strings.Contains(strings.ToLower(a.Name), q) {
				items = append(items, CompletionCandidate{
					Insert: "@@" + a.Name + " ",
					Label:  "@@" + a.Name,
					Desc:   uiText("parallel_dispatch") + a.ActiveModel() + ")",
				})
			}
		}
		return lastSpace + 1, items, true
	}
	if strings.HasPrefix(tok, "@") {
		q := strings.ToLower(strings.TrimPrefix(tok, "@"))
		var items []CompletionCandidate
		specials := []CompletionCandidate{
			{Insert: "@team ", Label: "@team", Desc: uiText("broadcast_to_all_team_agents")},
			{Insert: "@room ", Label: "@room", Desc: uiText("broadcast_to_active_session_agents")},
			{Insert: "@resume ", Label: "@resume", Desc: uiText("resume_paused_agent_queue")},
		}
		for _, sp := range specials {
			if strings.Contains(strings.ToLower(sp.Label), q) {
				items = append(items, sp)
			}
		}
		for _, a := range ctx.Agents {
			if strings.Contains(strings.ToLower(a.Name), q) {
				items = append(items, CompletionCandidate{
					Insert: "@" + a.Name + " ",
					Label:  "@" + a.Name,
					Desc:   uiText("sequential_handoff") + a.ActiveModel() + ")",
				})
			}
		}
		return lastSpace + 1, items, true
	}
	return 0, nil, false
}

func ComputeCompletions(raw string, ctx CompletionContext) (tokenStart int, items []CompletionCandidate) {
	if raw == "" {
		return 0, nil
	}
	trimmedLeft := strings.TrimLeft(raw, " \t")
	if strings.HasPrefix(trimmedLeft, "/") {
		// Allow &file completion inside slash commands like /send_team alpha msg &file
		if st, ampItems, handled := completeAmpersandOrMention(raw, ctx); handled && len(ampItems) > 0 && strings.Contains(trimmedLeft, " ") {
			return st, ampItems
		}

		tokens, curStart, trailingSpace := splitSlashTokens(raw)
		rootNodes := buildSlashCommandTree(ctx)
		if len(tokens) == 0 {
			return 0, nil
		}
		if len(tokens) == 1 && !trailingSpace {
			filtered := rankAndFilterNodes(rootNodes, tokens[0], true)
			return curStart, nodesToCandidates(filtered)
		}

		// Walk arbitrarily deep through subcommand nodes
		depthLimit := len(tokens)
		if !trailingSpace {
			depthLimit--
		}
		curNodes := rootNodes
		var activeVariadic *cmdNode
		for d := 0; d < depthLimit; d++ {
			matched, ok := findExactNode(curNodes, tokens[d])
			if !ok {
				if activeVariadic != nil {
					continue
				}
				return curStart, nil
			}
			if matched.Variadic {
				vCopy := matched
				activeVariadic = &vCopy
				curNodes = []cmdNode{matched}
				continue
			}
			nextChildren := nodeChildren(matched, ctx, tokens[:d+1], "")
			if len(nextChildren) == 0 {
				if activeVariadic != nil {
					curNodes = []cmdNode{*activeVariadic}
					continue
				}
				return curStart, nil
			}
			curNodes = nextChildren
		}

		curTok := ""
		if !trailingSpace && len(tokens) > 0 {
			curTok = tokens[len(tokens)-1]
		}
		filtered := rankAndFilterNodes(curNodes, curTok, false)
		return curStart, nodesToCandidates(filtered)
	}

	st, mItems, _ := completeAmpersandOrMention(raw, ctx)
	return st, mItems
}

// Keep each command and description together so only the description can roll.
func renderSlashCompletionsPopup(sty Styles, items []CompletionCandidate, selected, width, height int, rollDescription func(string, int) string) string {
	compact := iphoneMode.Load()
	maxEntries := 4
	if compact {
		maxEntries = 3
	}
	boxed := !compact && height >= 4 && width >= 8
	if boxed {
		frameWidth, frameHeight := sty.PopupBox.GetFrameSize()
		width, height = width-frameWidth, height-frameHeight
	}
	count := min(maxEntries, height/2, len(items))
	if count < 1 || width < 3 {
		return ""
	}
	start := min(len(items)-count, max(0, selected-count+1))
	rows := make([]string, 0, 2*count)
	for i := start; i < start+count; i++ {
		item := items[i]
		bg := sty.Palette.BgBase
		if i%2 != 0 {
			bg = sty.Palette.BgLeastVisible
		}
		row := filledStyle(bg)
		labelStyle := row.Foreground(lipgloss.Color(sty.Palette.FgBase)).Bold(true)
		descStyle := row.Foreground(lipgloss.Color(sty.Palette.FgMoreSubtle))
		marker := "  "
		if item.HintOnly {
			labelStyle = labelStyle.Foreground(lipgloss.Color(sty.Palette.Accent))
		} else if i == selected {
			marker = "› "
			if compact {
				marker = "> "
			}
			labelStyle = sty.PopupSelected.Padding(0)
			descStyle = labelStyle.Bold(false)
		}
		if item.Current {
			if compact {
				item.Label = "* " + item.Label
			} else {
				item.Label = "✓ " + item.Label
			}
		}
		label := marker + TruncateANSI(oneLine(item.Label), width-2, "…")
		description := oneLine(item.Desc)
		if i == selected {
			description = rollDescription(description, width-2)
		} else {
			description = TruncateANSI(description, width-2, "…")
		}
		rows = append(rows,
			labelStyle.Render(label+strings.Repeat(" ", max(0, width-lipgloss.Width(label)))),
			descStyle.Render("  "+description+strings.Repeat(" ", max(0, width-2-lipgloss.Width(description)))),
		)
	}
	popup := strings.Join(rows, "\n")
	if boxed {
		return sty.PopupBox.Render(popup)
	}
	return popup
}

func renderCompletionsPopup(sty Styles, items []CompletionCandidate, selected int, maxWidth int, rollSelected func(string, int) string) string {
	if len(items) == 0 {
		return ""
	}
	if iphoneMode.Load() {
		maxShow := 6
		start := 0
		if selected >= maxShow {
			start = selected - maxShow + 1
		}
		end := minInt(len(items), start+maxShow)
		w := max(1, maxWidth)
		normal := sty.PopupNormal.Padding(0).Inline(true)
		active := sty.PopupSelected.Padding(0).Inline(true)
		var rows []string
		for i := start; i < end; i++ {
			it := items[i]
			line := it.Label + "  " + it.Desc
			style := normal
			if i == selected && !it.HintOnly {
				line = "> " + rollSelected(line, w-2)
				style = active
			} else {
				line = TruncateANSI("  "+line, w, "…")
			}
			line += strings.Repeat(" ", max(0, w-lipgloss.Width(line)))
			rows = append(rows, style.Render(line))
		}
		return strings.Join(rows, "\n")
	}
	maxShow := 8
	start := 0
	if selected >= maxShow {
		start = selected - maxShow + 1
	}
	end := minInt(len(items), start+maxShow)
	box := sty.PopupBox
	if maxWidth <= box.GetHorizontalFrameSize()+2 {
		box = box.Border(lipgloss.Border{}).Padding(0)
	}
	w := max(1, maxWidth-box.GetHorizontalFrameSize())

	colW := 22
	for i := start; i < end; i++ {
		lw := lipgloss.Width(items[i].Label)
		if lw > colW && lw <= 36 {
			colW = lw
		}
	}

	var rows []string
	for i := start; i < end; i++ {
		it := items[i]
		lbl := TruncateANSI(it.Label, colW, "…")
		pad := strings.Repeat(" ", maxInt(0, colW-lipgloss.Width(lbl)))
		desc := it.Desc
		if i == selected && !it.HintOnly {
			pad := strings.Repeat(" ", max(0, colW-lipgloss.Width(it.Label)))
			line := rollSelected(it.Label+pad+"  "+desc, max(0, w-2))
			rows = append(rows, sty.PopupSelected.Width(w).Render(line))
		} else {
			lColor := sty.Palette.FgBase
			if it.HintOnly {
				lColor = sty.Palette.Accent
			}
			lStyled := lipgloss.NewStyle().Foreground(lipgloss.Color(lColor)).Bold(true).Render(lbl + pad)
			dStyled := sty.PopupDesc.Render("  " + desc)
			rows = append(rows, sty.PopupNormal.Width(w).Render(TruncateANSI(lStyled+dStyled, max(0, w-2), "…")))
		}
	}
	return box.MaxWidth(maxWidth).Render(strings.Join(rows, "\n"))
}
