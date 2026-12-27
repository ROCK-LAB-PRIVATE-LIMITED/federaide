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
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/rock-lab/fedlite/internal/affect"
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/llm"
	"github.com/rock-lab/fedlite/internal/memory"
)

func isAgentSettingKey(k string) bool {
	return findAgentSetting(k) != nil
}

func parseBoolFlag(s string) (bool, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "true", "1", "yes", "on":
		return true, true
	case "false", "0", "no", "off":
		return false, true
	default:
		return false, false
	}
}

func formatAllGlobalSettings(ks *config.Keystore, mem *memory.Engine) string {
	gs := config.LoadGlobalSettings()
	schema := affect.LoadAffectSchema(false)

	var sb strings.Builder
	sb.WriteString(uiText("global_settings_change_directly_via_settings_key"))
	for _, spec := range globalSettingSpecs {
		var value string
		if spec.limit != nil {
			value = fmt.Sprintf(spec.limit.format, spec.limit.get(&schema.Limits))
		} else {
			value = spec.format(gs, ks)
		}
		fmt.Fprintf(&sb, "\n  %-32s = %s", spec.key, value)
	}
	sb.WriteString("\n\n" + formatAnimationSettings(gs.Animation))
	if mem != nil {
		sb.WriteString("\n\n")
		sb.WriteString(mem.DiagnosticStatus().Format())
	}
	return sb.String()
}

func formatAgentSettingsSummary(ag config.AgentConfig, hasKey, hasBackupKey bool) string {
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf(uiText("agent_settings_for_s_edit_agent_s"), ag.Name, ag.Name))
	for _, spec := range agentSettingSpecs {
		if spec.format != nil {
			value := spec.format(ag, hasKey, hasBackupKey)
			if spec.key == "api_key" || (spec.key == "backup_api_key" && strings.TrimSpace(ag.BackupModel) != "") {
				endpoint := ag
				endpoint.UseBackup = spec.key == "backup_api_key"
				if llm.IsChatGPTOAuthAgent(endpoint) {
					value = uiText("oauth") + " · " + value
				}
			}
			fmt.Fprintf(&sb, "\n  %-30s = %s", spec.key, value)
		}
	}
	if !iphoneMode.Load() {
		fmt.Fprintf(&sb, "\n  voice = %s · %s", settingBoolText(agentVoiceEnabled(ag, config.LoadGlobalSettings())), ag.VoxFederaide)
	}
	return sb.String()
}

func (m *Model) hasAgentCredential(agent config.AgentConfig, backup bool) bool {
	agent.UseBackup = backup
	if (!backup || strings.TrimSpace(agent.BackupModel) != "") && llm.IsChatGPTOAuthAgent(agent) {
		return m.orch.OAuth.HasSession()
	}
	key := m.orch.Keystore.GetAgentAPIKey(agent.Name, backup)
	return key != "" && key != llm.ChatGPTOAuthMarkerKey
}

func (m *Model) editAgentConfiguration(name string) tea.Cmd {
	agent, ok := m.orch.Agents.GetAgent(name)
	if !ok {
		return m.showToast(toastWarn, uiText("agent_not_found_052")+name)
	}
	return m.startGuidedOnboarding(agent.Name, false)
}

func (m *Model) handleEditAgentCmd(args []string) (tea.Cmd, bool) {
	if !iphoneMode.Load() {
		if cmd, handled := m.editAgentVoice(args); handled {
			return cmd, false
		}
	}
	if len(args) == 0 {
		return m.editAgentConfiguration(m.orch.ActiveAgent().Name), false
	}

	target := m.orch.ActiveAgent()
	rest := args

	if len(args) == 1 {
		a0 := strings.ToLower(args[0])
		if a0 == "list" {
			hasK := m.hasAgentCredential(target, false)
			hasBK := m.hasAgentCredential(target, true)
			m.appendLog(uiText("agent_046"), formatAgentSettingsSummary(target, hasK, hasBK))
			return nil, false
		}
		if isAgentSettingKey(a0) {
			hasK := m.hasAgentCredential(target, false)
			hasBK := m.hasAgentCredential(target, true)
			m.appendLog(uiText("agent_046"), formatAgentSettingsSummary(target, hasK, hasBK)+uiText("usage_edit_agent")+a0+" <value>")
			return nil, false
		}
		return m.editAgentConfiguration(args[0]), false
	}

	if ag, ok := m.orch.Agents.GetAgent(args[0]); ok && (strings.EqualFold(args[1], "list") || isAgentSettingKey(args[1])) {
		target = ag
		rest = args[1:]
	} else if !isAgentSettingKey(args[0]) {
		// Check multi-word agent name if opening modal
		joined := strings.Join(args, " ")
		if _, ok := m.orch.Agents.GetAgent(joined); ok {
			return m.editAgentConfiguration(joined), false
		}
		return m.showToast(toastWarn, uiText("unknown_agent_or_setting_key")+args[0]), false
	}

	key := strings.ToLower(strings.TrimSpace(rest[0]))
	if key == "list" {
		hasK := m.hasAgentCredential(target, false)
		hasBK := m.hasAgentCredential(target, true)
		m.appendLog(uiText("agent_046"), formatAgentSettingsSummary(target, hasK, hasBK))
		return nil, false
	}
	if len(rest) < 2 {
		return m.showToast(toastWarn, fmt.Sprintf(uiText("usage_edit_agent_s_s_604"), target.Name, key)), false
	}

	val := strings.TrimSpace(strings.Join(rest[1:], " "))
	wasActive := strings.EqualFold(m.orch.ActiveAgent().Name, target.Name)
	spec := findAgentSetting(key)
	result := spec.apply(agentSettingEdit{model: m, agent: &target, key: spec.key, args: rest, value: val, wasActive: wasActive})
	if result.done {
		return result.cmd, false
	}

	if err := m.orch.Agents.SaveAgent(target); err != nil {
		return m.showToast(toastError, uiText("save_failed")+err.Error()), false
	}
	if wasActive {
		m.orch.SelectAgent(target.Name)
	}
	m.refreshPromptAndSuggestions()
	m.syncLayout()
	return m.showToast(toastSuccess, result.message), false
}
