package react

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/rock-lab/fedlite/internal/activeskill"
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/contractor"
	"github.com/rock-lab/fedlite/internal/i18n"
	"github.com/rock-lab/fedlite/internal/llm"
)

const (
	prepareActiveSkillTool  = "prepare_active_skill"
	finalizeActiveSkillTool = "finalize_active_skill"
	fixActiveSkillTool      = "fix_active_skill"
	manageActiveSkillTool   = "manage_active_skill"
)

// ActiveSkillManagementTools lists the permission-managed tool IDs used by clients.
func ActiveSkillManagementTools() []string {
	return []string{prepareActiveSkillTool, finalizeActiveSkillTool, fixActiveSkillTool, manageActiveSkillTool}
}

type activeSkillRegistration func(string, llm.ToolDefinition, bool, func(context.Context, map[string]any) string)

func registerActiveSkills(library activeskill.Library, agent config.AgentConfig, mode OperatingMode, hooks Hooks,
	liveMode func() OperatingMode, checkPermission func(string) (bool, bool),
	reg *ToolRegistry, register activeSkillRegistration) {
	define := func(name, description string, required []string, fields map[string]string) llm.ToolDefinition {
		props := make(map[string]any, len(fields))
		for key, fieldType := range fields {
			field := map[string]any{"type": fieldType}
			if fieldType == "array" {
				field["items"] = map[string]any{"type": "string"}
			}
			props[key] = field
		}
		return llm.ToolDefinition{Type: "function", Function: llm.FunctionDefinition{
			Name: name, Description: description,
			Parameters: map[string]any{"type": "object", "required": required, "properties": props},
		}}
	}
	result := func(output string, err error) string {
		if err != nil {
			filter, filterErr := library.Keys.ManagedSecretFilter(library.Team)
			if filterErr != nil {
				return filterErr.Error()
			}
			return fmt.Sprintf(i18n.T("active_skill_error", "Active skill failed: %s"), filter.Redact(err.Error())) + "\n" + output
		}
		if output == "" {
			return i18n.T("active_skill_completed", "Active skill operation completed.")
		}
		return output
	}
	text := func(args map[string]any, name string) string {
		value, _ := args[name].(string)
		return value
	}
	list := func(args map[string]any, name string) []string {
		items, ok := args[name].([]any)
		if !ok {
			return nil
		}
		value := make([]string, 0, len(items))
		for _, item := range items {
			if str, ok := item.(string); ok {
				value = append(value, str)
			}
		}
		return value
	}
	line := func(args map[string]any, name string) int {
		value, _ := args[name].(float64)
		if value < 0 || value > 8<<20 || value != float64(int(value)) {
			return -1
		}
		return int(value)
	}

	if mode != ModeSafe {
		const prepare = prepareActiveSkillTool
		register(prepare, define(prepare, i18n.T("active_skill_prepare_tool",
			"Stage workspace source files, run optional build commands, install Python dependencies, and validate the entry point with test inputs. Source can read an explicitly referenced FEDLITE_SECRET_NAME environment variable. Use %mnemonic% in runtime argument values."),
			[]string{"tool_name", "source_paths", "entry_point", "test_input"}, map[string]string{
				"tool_name": "string", "source_paths": "array", "entry_point": "string", "test_input": "object",
				"dependencies": "array", "custom_dependency_paths": "array", "pre_install_commands": "array", "arg_order": "array",
			}), true, func(ctx context.Context, args map[string]any) string {
			input, ok := args["test_input"].(map[string]any)
			if !ok {
				return i18n.T("active_skill_invalid", "Invalid active skill name, path, or arguments.")
			}
			output, err := library.Prepare(ctx, list(args, "source_paths"), activeskill.Manifest{
				Name: text(args, "tool_name"), EntryPoint: text(args, "entry_point"), TestInput: input,
				Dependencies: list(args, "dependencies"), LocalDeps: list(args, "custom_dependency_paths"),
				Before: list(args, "pre_install_commands"), ArgOrder: list(args, "arg_order"),
			})
			if err == nil {
				output += "\n" + i18n.T("active_skill_prepared", "Validation passed. Call finalize_active_skill to register the skill.")
			}
			return result(output, err)
		})
		const finalize = finalizeActiveSkillTool
		register(finalize, define(finalize, i18n.T("active_skill_finalize_tool", "Register a successfully tested active skill with a description and usage guide."),
			[]string{"tool_name", "tool_description", "usage_guide"}, map[string]string{
				"tool_name": "string", "tool_description": "string", "usage_guide": "string", "arg_order": "array",
			}), true, func(ctx context.Context, args map[string]any) string {
			return result("", library.Finalize(ctx, text(args, "tool_name"), text(args, "tool_description"), text(args, "usage_guide"), list(args, "arg_order")))
		})
		const manage = manageActiveSkillTool
		register(manage, define(manage, i18n.T("active_skill_manage_tool", "Rename or remove a registered active skill."),
			[]string{"action", "tool_name"}, map[string]string{"action": "string", "tool_name": "string", "new_name": "string"}),
			true, func(_ context.Context, args map[string]any) string {
				return result("", library.Manage(text(args, "tool_name"), text(args, "action"), text(args, "new_name")))
			})
	}

	const fix = fixActiveSkillTool
	register(fix, define(fix, i18n.T("active_skill_fix_tool",
		"List, read, edit, replace, test, update documentation, install dependencies, or commit a registered active skill. Use action list, read, edit, replace, test, documentation, install, or commit."),
		[]string{"tool_name", "action"}, map[string]string{
			"tool_name": "string", "action": "string", "documentation": "string", "tool_description": "string",
			"file_path": "string", "source_path": "string", "content": "string", "commit_message": "string",
			"dependencies": "array", "arg_order": "array", "start_line": "integer", "end_line": "integer",
		}), false, func(ctx context.Context, args map[string]any) string {
		action := text(args, "action")
		if action != "list" && action != "read" {
			currentMode := mode
			if liveMode != nil {
				currentMode = liveMode()
			}
			if currentMode == ModeSafe {
				return i18n.T("active_skill_safe", "Active skill execution and changes require SEMI-AUTO or FULL-AUTO mode.")
			}
			if currentMode == ModeSemiAuto || liveMode != nil {
				entry := ToolEntry{Def: llm.ToolDefinition{Function: llm.FunctionDefinition{Name: fix}}, RequiresConfirmation: true}
				if liveMode != nil {
					entry.livePermission = func() (bool, bool) {
						if liveMode() == ModeSafe {
							return false, false
						}
						return checkPermission(fix)
					}
				}
				if reason := entry.confirm(ctx, hooks, agent.Name, args, library.Workspace); reason != "" {
					return reason
				}
			}
		}
		output, err := library.Revise(ctx, text(args, "tool_name"), activeskill.Revision{
			Action: action, File: text(args, "file_path"), Source: text(args, "source_path"), Content: text(args, "content"),
			Documentation: text(args, "documentation"), Description: text(args, "tool_description"),
			CommitMessage: text(args, "commit_message"), Dependencies: list(args, "dependencies"), ArgOrder: list(args, "arg_order"),
			StartLine: line(args, "start_line"), EndLine: line(args, "end_line"),
		})
		return result(output, err)
	})
	if mode == ModeSafe {
		return
	}
	for _, m := range library.List() {
		if strings.HasPrefix(m.Name, contractor.Prefix) {
			continue
		}
		name := m.Name
		if _, exists := reg.entries[name]; exists || name == prepareActiveSkillTool || name == finalizeActiveSkillTool ||
			name == manageActiveSkillTool || name == fixActiveSkillTool {
			continue
		}
		var sample []string
		for key := range m.TestInput {
			sample = append(sample, key)
		}
		sort.Strings(sample)
		props := make(map[string]any, len(sample)+len(m.ArgOrder))
		for _, key := range append(sample, m.ArgOrder...) {
			entry := map[string]any{}
			if value, exists := m.TestInput[key]; exists {
				if raw, err := json.Marshal(value); err == nil {
					entry["description"] = fmt.Sprintf(i18n.T("active_skill_argument_example", "Example: %s"), string(raw))
				}
			}
			props[key] = entry
		}
		definition := llm.ToolDefinition{Type: "function", Function: llm.FunctionDefinition{
			Name: name, Description: m.Description,
			Parameters: map[string]any{"type": "object", "properties": props, "additionalProperties": true},
		}}
		register(name, definition, true, func(ctx context.Context, args map[string]any) string {
			return result(library.Execute(ctx, name, args))
		})
	}
}
