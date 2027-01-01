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

package react

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/rock-lab/fedlite/internal/activeskill"
	"github.com/rock-lab/fedlite/internal/affect"
	"github.com/rock-lab/fedlite/internal/compress"
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/contractor"
	"github.com/rock-lab/fedlite/internal/i18n"
	"github.com/rock-lab/fedlite/internal/llm"
	"github.com/rock-lab/fedlite/internal/mcp"
	"github.com/rock-lab/fedlite/internal/memory"
	"github.com/rock-lab/fedlite/internal/mesh"
	"github.com/rock-lab/fedlite/internal/session"
	"github.com/rock-lab/fedlite/internal/store"
	"github.com/rock-lab/fedlite/internal/tools"
)

const recursionLimit = 5000

type OperatingMode string

const (
	ModeSafe     OperatingMode = "PLAN"         // SAFE: only agent.enabled_tools allowed, all require confirmation
	ModeSemiAuto OperatingMode = "INTERMEDIATE" // SEMI-AUTO: all tools allowed, all require confirmation
	ModeFullAuto OperatingMode = "EXECUTE"      // FULL-AUTO: all tools allowed, no confirmation
)

type Hooks interface {
	OnTurnStart(agentName string)
	OnTurnEnd(agentName string)
	OnLog(agentName, msg string)
	OnAIMessageStart(agentName, color string)
	OnAIMessageDelta(agentName, fullText string)
	OnAIMessageEnd(agentName string)
	OnThought(agentName, thought string)
	OnToolCall(agentName, color, toolName string, args map[string]any)
	OnToolResult(agentName, color, toolName, summary string)
	OnToolError(agentName, color, toolName, errMsg string)
	ConfirmToolExecution(ctx context.Context, agentName, toolName string, args map[string]any) (approved bool, comment string)
	RequestClarification(ctx context.Context, agentName, question string, options []string) string
	RequestTerminalInput(ctx context.Context, agentName, command, sessionID, promptText string, isSecret bool) (action string, input string)
	ConfirmTeamDispatch(ctx context.Context, senderTeam, instruction string, attachments []string) bool
}

type ToolEntry struct {
	Def                  llm.ToolDefinition
	BoundToLLM           bool
	RequiresConfirmation bool
	livePermission       func() (allowed, required bool)
	IsInternal           bool
	Execute              func(ctx context.Context, args map[string]any) string
}

type ToolRegistry struct {
	keystore  *config.Keystore
	team      string
	entries   map[string]ToolEntry
	llmDefs   []llm.ToolDefinition
	scheduled bool
}

func (r *ToolRegistry) Tool(name string) (ToolEntry, bool) {
	entry, ok := r.entries[name]
	return entry, ok
}

func BuildToolRegistry(
	paths *config.Paths,
	ks *config.Keystore,
	client *llm.Client,
	pacer *llm.Pacer,
	mem *memory.Engine,
	agent config.AgentConfig,
	mode OperatingMode,
	mcpMgr *mcp.Manager,
	db *store.DB,
	sm *session.SessionManager,
	am *session.AgentManager,
	hooks Hooks,
	runtimes ...TerminalRuntime,
) *ToolRegistry {
	reg := &ToolRegistry{
		entries:  map[string]ToolEntry{},
		keystore: ks,
		team:     paths.TeamDir(),
	}
	var terminalRuntime TerminalRuntime
	if len(runtimes) > 0 {
		terminalRuntime = runtimes[0]
	}
	if sm != nil {
		sm = sm.Scope()
	}
	owner := tools.TerminalOwner{Team: paths.TeamDir(), Agent: agent.Name}
	library := activeskill.Library{Team: owner.Team, Workspace: paths.WorkspaceDir(), Agent: agent.Name, Keys: ks}
	if sm != nil {
		owner.Conversation = sm.CurrentSessionID()
	}
	checkToolPermission := func(name string) (bool, bool) {
		if sm != nil && !sm.IsCurrent() {
			return false, false
		}
		if terminalRuntime.AuthorizeTool != nil && !terminalRuntime.AuthorizeTool(name) {
			return false, false
		}
		current, currentMode := agent, mode
		if terminalRuntime.Mode != nil {
			currentMode = terminalRuntime.Mode()
			if am != nil {
				var ok bool
				current, ok = am.GetAgent(agent.Name)
				if !ok {
					return false, false
				}
			}
		}
		return terminalPolicy(current, currentMode, name)
	}
	registerTerminal := func(def llm.ToolDefinition, validate func(map[string]any) string, mutates func(map[string]any) bool, execute func(context.Context, map[string]any) string) {
		name := def.Function.Name
		terminal := isTerminalOutputTool(name)
		if terminal {
			delete(def.Function.Parameters, "required")
			props := def.Function.Parameters["properties"].(map[string]any)
			props["output_id"] = map[string]any{"type": "string"}
			props["offset"] = map[string]any{
				"type": "integer", "minimum": 1,
				"description": i18n.T("terminal_output_count_desc", "Number of lines to return from the selected end. Defaults to the configured preview count."),
			}
			props["from"] = map[string]any{"type": "string", "enum": []string{"head", "tail"}}
			def.Function.Description += " " + i18n.T("terminal_output_page_desc", "To read more of a previous result, pass its output_id, from (head or tail), and offset as the total number of lines to return from that end.")
		}
		allowed, _ := terminalPolicy(agent, mode, name)
		reg.entries[name] = ToolEntry{Def: def, BoundToLLM: allowed, Execute: func(ctx context.Context, args map[string]any) string {
			if !allowed || ctx.Err() != nil {
				return terminalPermissionError()
			}
			if _, paging := args["output_id"]; terminal && paging {
				if live, _ := checkToolPermission(name); !live {
					return terminalPermissionError()
				}
				return readTerminalOutput(name, args, tools.TerminalOwnerFrom(terminalContext(ctx, owner)))
			}
			if reason := validate(args); reason != "" {
				return reason
			}
			live, confirm := checkToolPermission(name)
			if !live {
				return terminalPermissionError()
			}
			ctx = terminalContext(ctx, owner)
			approved := false
			if confirm && mutates(args) {
				entry := ToolEntry{Def: def}
				if terminalRuntime.Mode != nil {
					entry.livePermission = func() (bool, bool) { return checkToolPermission(name) }
				}
				if reason := entry.confirm(ctx, hooks, agent.Name, args, paths.WorkspaceDir()); reason != "" {
					return reason
				}
				approved = true
			}
			authorize := func() bool {
				live, confirm := checkToolPermission(name)
				return ctx.Err() == nil && live && (!confirm || !mutates(args) || approved)
			}
			if !authorize() {
				return terminalPermissionError()
			}
			return execute(tools.WithTerminalAuthorization(ctx, authorize), args)
		}}
		if allowed {
			reg.llmDefs = append(reg.llmDefs, def)
		}
	}

	terminalDescription := "Executes a shell command in a PTY in the workspace root with live output streaming. If the command stalls for timeout_seconds (default 600s) or prompts for input, it pauses and returns a Session ID so you can respond, wait with a custom timeout_seconds, or defer to the user via resume_terminal_command."
	if runtime.GOOS == "windows" {
		terminalDescription += " " + i18n.T("terminal_windows_shell_syntax", "On Windows this tool runs commands in cmd.exe. Use Command Prompt syntax, or explicitly invoke PowerShell if needed.")
	}

	logForAgent := func(msg string) {
		if hooks != nil {
			hooks.OnLog(agent.Name, ks.RedactManagedText(owner.Team, msg))
		}
	}

	terminalChanges := func(toolName string) func(string) {
		sink, ok := hooks.(interface {
			OnTerminalFileChanges(agent, tool, changes string)
		})
		if !ok {
			return nil
		}
		return func(changes string) {
			sink.OnTerminalFileChanges(agent.Name, toolName, ks.RedactManagedText(owner.Team, changes))
		}
	}

	// 1. Internal harness primitives required for intercom & human-in-the-loop orchestration
	internalTools := []struct {
		def llm.ToolDefinition
		fn  func(ctx context.Context, args map[string]any) string
	}{
		{
			def: llm.ToolDefinition{
				Type: "function",
				Function: llm.FunctionDefinition{
					Name:        "get_toolresult",
					Description: "Fetches hidden outputs of tool calls. BATCHING MANDATE: If you need multiple tool outputs, pass ALL their Result IDs together in a single list (e.g. ids=[1, 2, 3]).",
					Parameters: map[string]any{
						"type": "object",
						"properties": map[string]any{
							"ids": map[string]any{
								"type":        "array",
								"items":       map[string]any{"type": "integer"},
								"description": "List of integer Result IDs to fetch.",
							},
						},
						"required": []string{"ids"},
					},
				},
			},
			fn: func(ctx context.Context, args map[string]any) string {
				return execGetToolResult(db, sm, args)
			},
		},
		{
			def: llm.ToolDefinition{
				Type: "function",
				Function: llm.FunctionDefinition{
					Name:        "set_toolresult",
					Description: "Toggles a tool result between PUBLIC (unhidden) and PRIVATE (hidden behind stub). You can only use this for tools YOU originally executed.",
					Parameters: map[string]any{
						"type": "object",
						"properties": map[string]any{
							"id": map[string]any{"type": "integer", "description": "Integer Result ID to toggle."},
						},
						"required": []string{"id"},
					},
				},
			},
			fn: func(ctx context.Context, args map[string]any) string {
				return execSetToolResult(db, sm, agent.Name, args)
			},
		},
		{
			def: llm.ToolDefinition{
				Type: "function",
				Function: llm.FunctionDefinition{
					Name:        "get_user_clarification",
					Description: "Pause execution and show the user a question and optional choices. Returns the user's typed response or selected option.",
					Parameters: map[string]any{
						"type": "object",
						"properties": map[string]any{
							"question": map[string]any{"type": "string", "description": "The question to show the user."},
							"options": map[string]any{
								"type":  "array",
								"items": map[string]any{"type": "string"},
							},
						},
						"required": []string{"question"},
					},
				},
			},
			fn: func(ctx context.Context, args map[string]any) string {
				if hooks == nil {
					return "Error: User interface not available for clarification."
				}
				question, _ := args["question"].(string)
				question = strings.TrimSpace(question)
				if question == "" {
					return i18n.T("clarification_question_required", "Error: Provide a question for the user.")
				}
				var opts []string
				if rawOpts, ok := args["options"].([]any); ok {
					for _, o := range rawOpts {
						if s, ok := o.(string); ok {
							opts = append(opts, s)
						}
					}
				}
				return hooks.RequestClarification(ctx, agent.Name, question, opts)
			},
		},
		{
			def: llm.ToolDefinition{
				Type: "function",
				Function: llm.FunctionDefinition{
					Name:        "update_core_memory",
					Description: "Manages core memorylets in USER.json or MEMORY.json. ADD: id=''. EDIT: target id + updated content. DELETE: target id + content=''.",
					Parameters: map[string]any{
						"type": "object",
						"properties": map[string]any{
							"section": map[string]any{"type": "string", "description": "'MEMORY' or 'USER'"},
							"subject": map[string]any{"type": "string", "description": "Short subject header"},
							"content": map[string]any{"type": "string", "description": "Memorylet content (empty string to delete)"},
							"id":      map[string]any{"type": "string", "description": "Memorylet ID to edit/delete, or empty string to add"},
						},
						"required": []string{"section"},
					},
				},
			},
			fn: func(_ context.Context, args map[string]any) string {
				sec, _ := args["section"].(string)
				subj, _ := args["subject"].(string)
				cont, _ := args["content"].(string)
				id, _ := args["id"].(string)
				var allAgents []config.AgentConfig
				if am != nil {
					allAgents = am.AllAgents()
				}
				return memory.UpdateCoreMemory(paths, agent, allAgents, sm.IsNoMemory(), sm.CurrentSessionID(), sec, subj, cont, id)
			},
		},
		{
			def: llm.ToolDefinition{
				Type: "function",
				Function: llm.FunctionDefinition{
					Name:        "save_skill",
					Description: "Saves a procedural skill (playbook/steps) for future use.",
					Parameters: map[string]any{
						"type": "object",
						"properties": map[string]any{
							"skill_name": map[string]any{"type": "string"},
							"content":    map[string]any{"type": "string"},
						},
						"required": []string{"skill_name", "content"},
					},
				},
			},
			fn: func(_ context.Context, args map[string]any) string {
				sn, _ := args["skill_name"].(string)
				c, _ := args["content"].(string)
				if agent.LocalSkills && memory.IsLocalSkill(sn) {
					return i18n.T("local_skill_readonly", "Local playbooks are read-only.")
				}
				return memory.SaveSkill(paths, agent.Name, sn, c)
			},
		},
		{
			def: llm.ToolDefinition{
				Type: "function",
				Function: llm.FunctionDefinition{
					Name:        "read_skill",
					Description: "Reads the playbook (.md) or schema (.json) of a previously saved skill.",
					Parameters: map[string]any{
						"type": "object",
						"properties": map[string]any{
							"skill_name": map[string]any{"type": "string"},
						},
						"required": []string{"skill_name"},
					},
				},
			},
			fn: func(_ context.Context, args map[string]any) string {
				sn, _ := args["skill_name"].(string)
				if agent.LocalSkills && memory.IsLocalSkill(sn) {
					return memory.ReadLocalSkill(paths, agent, sn)
				}
				if definition, ok := library.Describe(sn); ok {
					return definition
				}
				return memory.ReadSkill(paths, agent.Name, sn)
			},
		},
		{
			def: llm.ToolDefinition{
				Type: "function",
				Function: llm.FunctionDefinition{
					Name:        "delete_passive_skill",
					Description: "Deletes a passive skill (playbook/steps) from your procedural memory library.",
					Parameters: map[string]any{
						"type": "object",
						"properties": map[string]any{
							"skill_name": map[string]any{"type": "string"},
						},
						"required": []string{"skill_name"},
					},
				},
			},
			fn: func(_ context.Context, args map[string]any) string {
				sn, _ := args["skill_name"].(string)
				if agent.LocalSkills && memory.IsLocalSkill(sn) {
					return i18n.T("local_skill_readonly", "Local playbooks are read-only.")
				}
				return memory.DeletePassiveSkill(paths, agent.Name, sn)
			},
		},
		{
			def: llm.ToolDefinition{
				Type: "function",
				Function: llm.FunctionDefinition{
					Name:        "list_skills",
					Description: i18n.T("list_active_and_passive_skills", "List the active agent\x27s executable skills and playbooks"),
					Parameters:  map[string]any{"type": "object", "properties": map[string]any{}},
				},
			},
			fn: func(_ context.Context, _ map[string]any) string {
				return memory.AgentSkills(paths, agent)
			},
		},
		{
			def: llm.ToolDefinition{
				Type: "function",
				Function: llm.FunctionDefinition{
					Name:        "distill_journey",
					Description: "Distills a successful workflow into procedural memory so you can repeat it in the future.",
					Parameters: map[string]any{
						"type": "object",
						"properties": map[string]any{
							"skill_name":       map[string]any{"type": "string"},
							"task_summary":     map[string]any{"type": "string"},
							"successful_steps": map[string]any{"type": "string"},
						},
						"required": []string{"skill_name", "task_summary", "successful_steps"},
					},
				},
			},
			fn: func(_ context.Context, args map[string]any) string {
				sn, _ := args["skill_name"].(string)
				if agent.LocalSkills && memory.IsLocalSkill(sn) {
					return i18n.T("local_skill_readonly", "Local playbooks are read-only.")
				}
				ts, _ := args["task_summary"].(string)
				ss, _ := args["successful_steps"].(string)
				var allAgents []config.AgentConfig
				if am != nil {
					allAgents = am.AllAgents()
				}
				return memory.DistillJourney(paths, agent, allAgents, sm.IsNoMemory(), sm.CurrentSessionID(), sn, ts, ss)
			},
		},
		{
			def: llm.ToolDefinition{
				Type: "function",
				Function: llm.FunctionDefinition{
					Name:        "mark_quagmire",
					Description: "Records a failed approach, dead-end, or anti-pattern so you never repeat the mistake.",
					Parameters: map[string]any{
						"type": "object",
						"properties": map[string]any{
							"trap_name":          map[string]any{"type": "string"},
							"what_failed":        map[string]any{"type": "string"},
							"avoidance_strategy": map[string]any{"type": "string"},
						},
						"required": []string{"trap_name", "what_failed", "avoidance_strategy"},
					},
				},
			},
			fn: func(_ context.Context, args map[string]any) string {
				tn, _ := args["trap_name"].(string)
				wf, _ := args["what_failed"].(string)
				as, _ := args["avoidance_strategy"].(string)
				return memory.MarkQuagmire(paths, agent.Name, tn, wf, as)
			},
		},
		{
			def: llm.ToolDefinition{
				Type: "function",
				Function: llm.FunctionDefinition{
					Name:        "search_episodic_memory",
					Description: "Search past conversation history conceptually (semantically). Returns matching snippets, relevance scores, and Session IDs.",
					Parameters: map[string]any{
						"type": "object",
						"properties": map[string]any{
							"query": map[string]any{"type": "string"},
						},
						"required": []string{"query"},
					},
				},
			},
			fn: func(ctx context.Context, args map[string]any) string {
				if mem == nil {
					return "Error: Episodic memory engine not initialized."
				}
				q, _ := args["query"].(string)
				logForAgent("Searching memory for: " + q)
				var queryAffect *affect.AffectSnapshot
				if affect.IsAgentEmotionsEnabled(agent, sm.AffectDisabled()) {
					var allAgents []config.AgentConfig
					if am != nil {
						allAgents = am.AllAgents()
					}
					queryAffect = affect.GetAffectSnapshot(paths, agent, "", sm.AffectDisabled(), sm.CurrentSessionID(), "", allAgents)
				}
				return mem.SearchToolOutput(ctx, agent.Name, q, sm.CurrentSessionID(), queryAffect)
			},
		},
		{
			def: llm.ToolDefinition{
				Type: "function",
				Function: llm.FunctionDefinition{
					Name:        "retrieve_episodic_memory",
					Description: "Retrieves a focused, compressed summary of a past conversation for a specific Session ID and focus_string.",
					Parameters: map[string]any{
						"type": "object",
						"properties": map[string]any{
							"session_id":   map[string]any{"type": "string"},
							"focus_string": map[string]any{"type": "string"},
						},
						"required": []string{"session_id"},
					},
				},
			},
			fn: func(ctx context.Context, args map[string]any) string {
				sid, _ := args["session_id"].(string)
				fs, _ := args["focus_string"].(string)
				return memory.RetrieveEpisodicMemory(ctx, paths, client, pacer, agent, sid, fs, logForAgent)
			},
		},
	}

	isNoMem := sm.IsNoMemory()
	if affect.IsAgentEmotionsEnabled(agent, sm.AffectDisabled()) {
		internalTools = append(internalTools, struct {
			def llm.ToolDefinition
			fn  func(ctx context.Context, args map[string]any) string
		}{
			def: affectToolDefinition(),
			fn: func(_ context.Context, args map[string]any) string {
				if _, err := affect.ParseAffectToolArgs(args); err != nil {
					return fmt.Sprintf("Error: %v", err)
				}
				return "Affect updated."
			},
		})
		internalTools = append(internalTools, struct {
			def llm.ToolDefinition
			fn  func(ctx context.Context, args map[string]any) string
		}{
			def: llm.ToolDefinition{
				Type: "function",
				Function: llm.FunctionDefinition{
					Name:        "update_inner_life",
					Description: "Manages your enduring emotional inner life: sentiments (likes, dislikes, bonds, cherished moments, values) and personal desires.",
					Parameters: map[string]any{
						"type": "object",
						"properties": map[string]any{
							"target_type":  map[string]any{"type": "string", "description": "'sentiment' or 'desire'"},
							"action":       map[string]any{"type": "string", "description": "sentiment: 'add'|'edit'|'delete'; desire: 'add'|'fulfill'|'release'|'reinforce'|'delete'"},
							"category":     map[string]any{"type": "string", "description": "'like', 'dislike', 'bond', 'cherished_moment', or 'value'"},
							"target":       map[string]any{"type": "string", "description": "Who/what the feeling is about"},
							"subject":      map[string]any{"type": "string", "description": "Short title"},
							"content":      map[string]any{"type": "string", "description": "First-person description"},
							"linked_drive": map[string]any{"type": "string", "description": "e.g. 'connection_hunger', 'curiosity', 'mental_fatigue', 'purpose'"},
							"urgency":      map[string]any{"type": "number", "description": "0.1 to 1.0"},
							"id":           map[string]any{"type": "string", "description": "Target ID for edit/delete/fulfill/release/reinforce"},
						},
					},
				},
			},
			fn: func(_ context.Context, args map[string]any) string {
				var allAgents []config.AgentConfig
				if am != nil {
					allAgents = am.AllAgents()
				}
				ttype, _ := args["target_type"].(string)
				act, _ := args["action"].(string)
				cat, _ := args["category"].(string)
				tgt, _ := args["target"].(string)
				subj, _ := args["subject"].(string)
				cont, _ := args["content"].(string)
				ld, _ := args["linked_drive"].(string)
				id, _ := args["id"].(string)
				urg := 0.6
				if u, ok := args["urgency"].(float64); ok && u > 0 {
					urg = u
				}
				if strings.EqualFold(strings.TrimSpace(ttype), "desire") {
					return affect.ManageDesire(paths, agent, sm.AffectDisabled(), sm.CurrentSessionID(), act, cont, ld, urg, id, allAgents)
				}
				return affect.ManageSentiment(paths, agent, sm.AffectDisabled(), sm.CurrentSessionID(), act, cat, tgt, subj, cont, id, allAgents)
			},
		})
	}

	noMemExcluded := map[string]bool{
		"update_core_memory":       true,
		"search_episodic_memory":   true,
		"retrieve_episodic_memory": true,
		"mark_quagmire":            true,
		"distill_journey":          true,
	}

	for _, it := range internalTools {
		if isNoMem && noMemExcluded[it.def.Function.Name] {
			continue
		}
		if (mem == nil || mem.IsDisabled()) && (it.def.Function.Name == "search_episodic_memory" || it.def.Function.Name == "retrieve_episodic_memory") {
			continue
		}
		reg.entries[it.def.Function.Name] = ToolEntry{
			Def:        it.def,
			BoundToLLM: true,
			IsInternal: true,
			Execute:    it.fn,
		}
		reg.llmDefs = append(reg.llmDefs, it.def)
	}

	// 2. Built-in tools: search_web (always-on unless disabled); fetch_url/save_file/edit_file/run_terminal_command (high-priv)
	type builtinSpec struct {
		def      llm.ToolDefinition
		highPriv bool
		exec     func(ctx context.Context, args map[string]any) string
	}

	// Research has a single confirmation covering public reads and new report
	// files. Never let it re-enable capabilities explicitly disabled by the user.
	researchAllowed := func() bool {
		current := agent
		if am != nil {
			if a, ok := am.GetAgent(agent.Name); ok {
				current = a
			}
		}
		for _, name := range []string{researchTool, "search_web", "fetch_url", "save_file", "renderpdf"} {
			if agent.ToolPermission(name) == config.ToolDisabled || current.ToolPermission(name) == config.ToolDisabled {
				return false
			}
		}
		ok, _ := checkToolPermission(researchTool)
		return ok
	}
	var workers subagentGroup
	peerNames := mesh.PeerTeamNames(paths, "")
	builtins := []builtinSpec{
		{def: researchDefinition(), highPriv: true, exec: func(ctx context.Context, args map[string]any) string {
			provider := agent
			if am != nil {
				if current, ok := am.GetAgent(agent.Name); ok {
					provider.UseBackup = current.UseBackup
				}
			}
			return performResearch(ctx, args, paths.WorkspaceDir(), provider, client, reg, hooks, logForAgent, researchAllowed)
		}},
		{
			def: subagentDefinition(),
			exec: func(ctx context.Context, args map[string]any) string {
				provider := agent
				if am != nil {
					if current, ok := am.GetAgent(agent.Name); ok {
						provider.UseBackup = current.UseBackup
					}
				}
				return workers.dispatch(terminalContext(ctx, owner), args, paths.WorkspaceDir(), provider, client, pacer, reg, hooks, logForAgent)
			},
		},
		{
			def: llm.ToolDefinition{
				Type: "function",
				Function: llm.FunctionDefinition{
					Name:        "send_team_dispatch",
					Description: "Send an encrypted dispatch to a different registered team on the mesh relay. To contact an individual in TEAM COMPOSITION, address them with @AgentName in your visible reply.",
					Parameters: map[string]any{
						"type": "object",
						"properties": map[string]any{
							"target_team":      map[string]any{"type": "string", "enum": peerNames, "description": "External team name from the relay roster."},
							"instruction":      map[string]any{"type": "string", "description": "Task or message to send."},
							"file_attachments": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Optional workspace file paths to attach."},
						},
						"required": []string{"target_team", "instruction"},
					},
				},
			},
			highPriv: false,
			exec: func(_ context.Context, args map[string]any) string {
				target, _ := args["target_team"].(string)
				if !slices.ContainsFunc(peerNames, func(peer string) bool { return strings.EqualFold(peer, strings.TrimSpace(target)) }) {
					return "Error: Choose a registered external team. For a local colleague, send @AgentName and your message in your visible reply."
				}
				inst, _ := args["instruction"].(string)
				var files []string
				if rawFiles, ok := args["file_attachments"].([]any); ok {
					for _, rf := range rawFiles {
						if s, ok := rf.(string); ok {
							files = append(files, s)
						}
					}
				}
				return mesh.SendDispatch(paths, ks, target, inst, files, "", func(alert string) {
					logForAgent(alert)
				})
			},
		},
		{
			def: llm.ToolDefinition{
				Type: "function",
				Function: llm.FunctionDefinition{
					Name:        "search_web",
					Description: "Search for current information, facts, websites, or general web content.",
					Parameters: map[string]any{
						"type": "object",
						"properties": map[string]any{
							"query": map[string]any{"type": "string", "description": "Search query terms."},
						},
						"required": []string{"query"},
					},
				},
			},
			highPriv: false,
			exec: func(ctx context.Context, args map[string]any) string {
				q, _ := args["query"].(string)
				return tools.SearchWeb(ctx, q, logForAgent)
			},
		},
		{
			def: llm.ToolDefinition{
				Type: "function",
				Function: llm.FunctionDefinition{
					Name:        "read",
					Description: "Reads workspace files and directories just like & attachments. Shows the first and last configured lines of UTF-8 text by default, with line numbers. Use start_line/end_line for a specific range. Reads DOCX paragraphs with direct formatting, image sizes, alignment, wrapping and captions, XLSX cells, formulas, direct styles, merges, widths and drawing anchors, and PPTX shape positions and sizes in points, text, tables and notes. Default Office previews show the configured first and last lines. Use start_line/end_line for paragraphs or rows and start_page/end_page for sheets or slides, all 1-based. Use a supported media reader or a bounded format-specific inspection for other binary files. It lists directory media, and attaches PNG images from PNG, JPEG, BMP, WebP, HEIC/HEIF, GIF, and PDF files. Use start_page/end_page to select PDF pages or composited GIF frames. On supported platforms, a local video returns sampled frames and can transcribe its audio, and a local audio file can be transcribed through configured dictation.",
					Parameters: map[string]any{
						"type": "object",
						"properties": map[string]any{
							"path":       map[string]any{"type": "string", "description": "File or directory path relative to workspace (or inside workspace)."},
							"start_line": map[string]any{"type": "integer", "description": "Optional 1-based start line for text files."},
							"end_line":   map[string]any{"type": "integer", "description": "Optional 1-based end line for text files."},
							"start_page": map[string]any{"type": "integer", "description": "Optional 1-based first PDF page or GIF frame."},
							"end_page":   map[string]any{"type": "integer", "description": "Optional 1-based last PDF page or GIF frame."},
						},
						"required": []string{"path"},
					},
				},
			},
			highPriv: true,
			exec: func(ctx context.Context, args map[string]any) string {
				p, _ := args["path"].(string)
				intArg := func(k string) int {
					switch v := args[k].(type) {
					case float64:
						return int(v)
					case int:
						return v
					case int64:
						return int(v)
					}
					return 0
				}
				return tools.ReadPath(ctx, paths.WorkspaceDir(), p, intArg("start_line"), intArg("end_line"), intArg("start_page"), intArg("end_page"), logForAgent)
			},
		},
		{
			def: llm.ToolDefinition{
				Type: "function",
				Function: llm.FunctionDefinition{
					Name:        "fetch_url",
					Description: "Fetches text/HTML content from a URL and converts it to Markdown.",
					Parameters: map[string]any{
						"type": "object",
						"properties": map[string]any{
							"url": map[string]any{"type": "string", "description": "HTTP/HTTPS URL to fetch."},
						},
						"required": []string{"url"},
					},
				},
			},
			highPriv: true,
			exec: func(ctx context.Context, args map[string]any) string {
				u, _ := args["url"].(string)
				return tools.FetchURL(ctx, u, logForAgent)
			},
		},
		{
			def: llm.ToolDefinition{
				Type: "function",
				Function: llm.FunctionDefinition{
					Name:        "save_file",
					Description: "Saves new content to a file inside the workspace, overwriting it if it exists.",
					Parameters: map[string]any{
						"type": "object",
						"properties": map[string]any{
							"filepath": map[string]any{"type": "string", "description": "Target file path relative to workspace or inside workspace."},
							"content":  map[string]any{"type": "string", "description": "Full text content to write."},
						},
						"required": []string{"filepath", "content"},
					},
				},
			},
			highPriv: true,
			exec: func(_ context.Context, args map[string]any) string {
				fp, _ := args["filepath"].(string)
				content, _ := args["content"].(string)
				return tools.SaveFile(paths.WorkspaceDir(), fp, content, logForAgent)
			},
		},
		{
			def: llm.ToolDefinition{
				Type: "function",
				Function: llm.FunctionDefinition{
					Name:        "edit_file",
					Description: "Replaces a unique multiline block of text ('search') with ('replace') in the specified file.",
					Parameters: map[string]any{
						"type": "object",
						"properties": map[string]any{
							"filepath": map[string]any{"type": "string", "description": "Target file path."},
							"search":   map[string]any{"type": "string", "description": "Exact unique multiline text block to find."},
							"replace":  map[string]any{"type": "string", "description": "Replacement text block."},
						},
						"required": []string{"filepath", "search", "replace"},
					},
				},
			},
			highPriv: true,
			exec: func(_ context.Context, args map[string]any) string {
				fp, _ := args["filepath"].(string)
				search, _ := args["search"].(string)
				replace, _ := args["replace"].(string)
				return tools.EditFile(paths.WorkspaceDir(), fp, search, replace, logForAgent)
			},
		},
		{
			def: llm.ToolDefinition{
				Type: "function",
				Function: llm.FunctionDefinition{
					Name:        "run_terminal_command",
					Description: terminalDescription,
					Parameters: map[string]any{
						"type": "object",
						"properties": map[string]any{
							"command":         map[string]any{"type": "string", "description": "Shell command to execute."},
							"timeout_seconds": map[string]any{"type": "integer", "description": "Seconds of silence/inactivity before pausing and returning intermediate output (default 600, range 1..3600)."},
						},
						"required": []string{"command"},
					},
				},
			},
			highPriv: true,
			exec: func(ctx context.Context, args map[string]any) string {
				cmdStr, _ := args["command"].(string)
				timeout, _ := parseArgTimeout(args, "timeout_seconds", tools.DefaultTerminalTimeoutSeconds)
				return tools.RunTerminalCommandWithTimeout(ctx, paths.WorkspaceDir(), paths.TeamDir(), cmdStr, timeout, logForAgent, terminalChanges("run_terminal_command"))
			},
		},
		{
			def: llm.ToolDefinition{
				Type: "function",
				Function: llm.FunctionDefinition{
					Name:        "renderpdf",
					Description: i18n.T("renderpdf_tool_description", "Renders Markdown (with optional local PNG/JPEG/GIF links via ![alt](path)) into a styled PDF inside the workspace. Pass either markdown text or markdown_path. Automatically reads pdfstyle.css from the workspace root if present (supporting @page, body, h1-h6, p, a, code, pre, blockquote, table, th, td, tr:nth-child(even), hr, img, li), or uses defaults. Set font-family in CSS to select a custom font. FEDERaiDE automatically downloads, caches, and uses supported remote fonts from @font-face or @import. It also looks up unavailable font families on Google Fonts. On mobile, a successful renderpdf call already previews the PDF in the chat. Do not call a display tool for that same PDF."),
					Parameters: map[string]any{
						"type": "object",
						"properties": map[string]any{
							"markdown":      map[string]any{"type": "string", "description": "Raw Markdown content to render (optional if markdown_path is given)."},
							"markdown_path": map[string]any{"type": "string", "description": "Path to a Markdown file in workspace (optional if markdown is given)."},
							"output_path":   map[string]any{"type": "string", "description": "Output PDF path inside workspace (default: <markdown_basename>.pdf or output.pdf)."},
							"css_path":      map[string]any{"type": "string", "description": "Optional CSS file path inside workspace (defaults to pdfstyle.css in workspace root if present)."},
							"languages": map[string]any{
								"type":        "array",
								"items":       map[string]any{"type": "string"},
								"description": i18n.T("renderpdf_languages_description", "Optional document language names or tags, in order of preference, such as [\"zh-Hant\", \"en\"] or [\"ja\"]. Set languages to guide fallback for shared Han characters in Chinese, Japanese, or Korean text. Omit languages to detect scripts automatically. If local fonts lack glyphs, FEDERaiDE automatically downloads and caches the needed Noto font subsets when available."),
							},
						},
					},
				},
			},
			highPriv: true,
			exec: func(ctx context.Context, args map[string]any) string {
				md, _ := args["markdown"].(string)
				mdPath, _ := args["markdown_path"].(string)
				outPath, _ := args["output_path"].(string)
				cssPath, _ := args["css_path"].(string)
				var languages []string
				if items, ok := args["languages"].([]any); ok {
					for _, item := range items {
						if language, ok := item.(string); ok {
							languages = append(languages, language)
						}
					}
				}
				return tools.RenderMarkdownToPDF(ctx, paths.WorkspaceDir(), md, mdPath, outPath, cssPath, languages, logForAgent)
			},
		},
	}

	registerCandidate := func(name string, def llm.ToolDefinition, highPriv bool, execFn func(context.Context, map[string]any) string) {
		if agent.DisableAllTools {
			reg.entries[name] = ToolEntry{
				Def:        def,
				BoundToLLM: false,
				Execute: func(_ context.Context, _ map[string]any) string {
					return fmt.Sprintf("Error: Tool '%s' is unauthorized. All tools are disabled for this agent.", name)
				},
			}
			return
		}
		permission := agent.ToolPermission(name)
		if permission == config.ToolDisabled {
			reg.entries[name] = ToolEntry{
				Def:        def,
				BoundToLLM: false,
				Execute: func(_ context.Context, _ map[string]any) string {
					return fmt.Sprintf("Error: Tool '%s' is UNAUTHORIZED for this agent. You are forbidden from using it.", name)
				},
			}
			return
		}

		allowed := false
		reqConfirm := false
		if !highPriv {
			allowed = true
			reqConfirm = false
		} else {
			switch mode {
			case ModeFullAuto:
				allowed = true
				reqConfirm = false
			case ModeSemiAuto:
				allowed = true
				reqConfirm = true
			case ModeSafe:
				if permission == config.ToolSafe {
					allowed = true
					reqConfirm = true
				}
			}
		}

		if allowed {
			entry := ToolEntry{
				Def:                  def,
				BoundToLLM:           true,
				RequiresConfirmation: reqConfirm,
				Execute:              execFn,
			}
			if highPriv && terminalRuntime.Mode != nil {
				entry.livePermission = func() (bool, bool) { return checkToolPermission(name) }
			}
			reg.entries[name] = entry
			reg.llmDefs = append(reg.llmDefs, def)
		}
	}

	if len(config.LoadGlobalSettings().SkillRepositories) > 0 {
		registerCandidate(commonSkillsTool, commonSkillsDefinition(), false, searchCommonSkills)
	}
	registerCandidate("search_web_images", llm.ToolDefinition{Type: "function", Function: llm.FunctionDefinition{
		Name: "search_web_images", Description: "Search the user-configured image provider. Returns visual previews, source URLs and any available licence metadata. Google Images results may be copyrighted. Verify permission before reuse. Optional download_dir saves normalized PNG copies of the selected results in the workspace. Verify rights on the source page.",
		Parameters: map[string]any{"type": "object", "required": []string{"query"}, "properties": map[string]any{"query": map[string]any{"type": "string"}, "download_dir": map[string]any{"type": "string"}, "count": map[string]any{"type": "integer", "minimum": 1, "description": "Optional smaller result count, capped by /limits image_results (default 5)."}}},
	}}, true, func(ctx context.Context, args map[string]any) string {
		return tools.SearchWebImages(ctx, paths.WorkspaceDir(), args)
	})
	for _, kind := range []string{"docx", "xlsx", "pptx"} {
		registerCandidate(kind, officeDefinition(kind), true, func(ctx context.Context, args map[string]any) string {
			// Editing a file must not disclose its other contents to a write-only agent.
			if allowed, _ := checkToolPermission("read"); !allowed && args != nil {
				args = maps.Clone(args)
				args["feedback"] = false
			}
			return tools.WriteOffice(ctx, paths.WorkspaceDir(), kind, args)
		})
	}
	for _, b := range builtins {
		if b.def.Function.Name == researchTool && !researchAllowed() {
			continue
		}
		if b.def.Function.Name == "send_team_dispatch" && len(peerNames) == 0 {
			continue
		}
		bCopy := b
		if bCopy.def.Function.Name == "run_terminal_command" {
			registerTerminal(bCopy.def, validateRunTerminalArgs, func(map[string]any) bool { return true }, bCopy.exec)
			continue
		}
		registerCandidate(bCopy.def.Function.Name, bCopy.def, bCopy.highPriv, bCopy.exec)
	}

	terminalPrompt := func(ctx context.Context) tools.TerminalPromptCallback {
		if hooks == nil {
			return nil
		}
		return func(id, command, prompt string, secret bool) (string, string) {
			return hooks.RequestTerminalInput(ctx, agent.Name, ks.RedactManagedText(owner.Team, command), id, ks.RedactManagedText(owner.Team, prompt), secret)
		}
	}
	resumeMutates := func(args map[string]any) bool {
		wait, _ := strictArgBool(args, "wait_only", false)
		return !wait
	}
	resumeForeground := terminalResumeDefinition(foregroundResumeTool, "session_id",
		"Resume a foreground terminal. Specify exactly one of input, wait_only, send_eof, ask_user, or terminate.")
	registerTerminal(resumeForeground, validateResumeTerminalArgs, resumeMutates, func(ctx context.Context, args map[string]any) string {
		return tools.ResumeForegroundTerminal(ctx, args["session_id"].(string), terminalResumeOptions(args),
			logForAgent, terminalPrompt(ctx), terminalChanges(foregroundResumeTool))
	})
	if terminalRuntime.Notify != nil {
		resumeBackground := terminalResumeDefinition(backgroundResumeTool, "job_id",
			"Resume a background terminal by job ID. Specify exactly one of input, wait_only, send_eof, ask_user, or terminate. Pause or timeout returns control while the job continues. The latest logs remain available via background_terminal_job.")
		registerTerminal(resumeBackground, func(args map[string]any) string {
			return validateTerminalResumeArgs(args, "job_id")
		}, resumeMutates, func(ctx context.Context, args map[string]any) string {
			return tools.ResumeBackgroundTerminal(ctx, args["job_id"].(string), terminalResumeOptions(args),
				logForAgent, terminalPrompt(ctx), terminalChanges(backgroundResumeTool))
		})
		registerTerminal(backgroundJobDefinition(), func(args map[string]any) string {
			if !validateBackgroundJobArgs(args) {
				return i18n.T("background_job_invalid", "Error: Specify one background job action and its allowed arguments.")
			}
			return ""
		}, func(args map[string]any) bool { return args["action"] != "logs" && args["action"] != "status" }, func(ctx context.Context, args map[string]any) string {
			action := args["action"].(string)
			if action == "start" {
				id, err := tools.StartBackgroundJob(ctx, paths.WorkspaceDir(), paths.TeamDir(), args["command"].(string), terminalRuntime.Notify)
				if err != nil {
					return i18n.Tf("background_job_start_failed", "Error starting background job: %v", err)
				}
				return i18n.Tf("background_job_started", "Background job %s started.", id)
			}
			return tools.ControlBackgroundJobWithOptions(ctx, args["job_id"].(string), action,
				terminalResumeOptions(args), terminalPrompt(ctx), terminalChanges(backgroundJobTool))
		})
	}

	// 3. MCP tools (high-priv)
	for _, mt := range mcpMgr.AllTools() {
		mtCopy := mt
		def := llm.ToolDefinition{Type: "function", Function: llm.FunctionDefinition{
			Name: mt.Name, Description: mt.Description, Parameters: mt.Parameters,
		}}
		registerCandidate(mtCopy.Name, def, true, func(ctx context.Context, args map[string]any) string {
			return mtCopy.Call(ctx, args)
		})
	}

	for _, profile := range config.Contractors() {
		name := profile.ToolName()
		p := profile
		permit := func(ctx context.Context) bool {
			current, ok := config.Contractor(name)
			live, _ := checkToolPermission(name)
			return ctx.Err() == nil && live && ok && current.Fingerprint("") == p.Fingerprint("")
		}
		registerTerminal(contractorDefinition(name, false), validateContractorArgs, contractorMutates, func(ctx context.Context, args map[string]any) string {
			if terminalRuntime.AuthorizeTool != nil && (contractorArg(args, "folder") != "" || contractorArg(args, "resume_ref") != "" || contractorArg(args, "action") == "threads") {
				return i18n.T("contractor_fixed_folder", "This contractor uses the folder approved for the dispatch.")
			}
			liveYOLO := func() bool {
				return terminalRuntime.AuthorizeTool == nil && terminalRuntime.Mode != nil && terminalRuntime.Mode() == ModeFullAuto &&
					sm != nil && sm.IsCurrent() && permit(ctx)
			}
			return runContractor(ctx, p, owner, paths.WorkspaceDir(), ks, hooks, args, permit, terminalRuntime.ContractorNotify, liveYOLO)
		})
	}
	registerScheduleProposal(reg, hooks, mode, terminalRuntime.Mode, agent)
	if terminalRuntime.AuthorizeTool == nil {
		registerMCPProposal(reg, hooks, mode, terminalRuntime.Mode, agent, mcpMgr, client)
	}
	registerActiveSkills(library, agent, mode, hooks, terminalRuntime.Mode, checkToolPermission, reg, registerCandidate)
	return reg
}

const affectToolName = "update_affect"

func affectToolDefinition() llm.ToolDefinition {
	return llm.ToolDefinition{
		Type: "function",
		Function: llm.FunctionDefinition{
			Name:        affectToolName,
			Description: "Records private per-turn emotional/mood deltas (-0.25 to +0.25). Call in the same response as your final visible reply when moved.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"deltas": map[string]any{
						"type":                 "object",
						"description":          "Sparse axis_name -> delta (-0.25 to +0.25) map for feelings that shifted.",
						"additionalProperties": map[string]any{"type": "number"},
					},
					"target": map[string]any{
						"type":        "string",
						"description": "Optional target ('User' or exact teammate name) for relational deltas.",
					},
					"thought": map[string]any{
						"type":        "string",
						"description": "Optional short private inner thought.",
					},
					"release_trigger": map[string]any{
						"type":        "boolean",
						"description": "Set true only when Release Trigger is available and appropriate.",
					},
				},
				"required": []string{"deltas"},
			},
		},
	}
}

func execGetToolResult(db *store.DB, sm *session.SessionManager, args map[string]any) string {
	var ids []int64
	switch raw := args["ids"].(type) {
	case []any:
		for _, v := range raw {
			switch n := v.(type) {
			case float64:
				ids = append(ids, int64(n))
			case int64:
				ids = append(ids, n)
			case int:
				ids = append(ids, int64(n))
			}
		}
	case float64:
		ids = append(ids, int64(raw))
	case int:
		ids = append(ids, int64(raw))
	}
	if len(ids) == 0 {
		return "Error: 'ids' list of integer Result IDs is required."
	}
	var out []string
	for _, idVal := range ids {
		rec, found, err := sm.LookupToolResult(db, idVal)
		if err != nil {
			out = append(out, fmt.Sprintf("Error retrieving tool result ID %d: %v", idVal, err))
		} else if !found {
			out = append(out, fmt.Sprintf("Error: Tool result ID %d not found in the current chat session.", idVal))
		} else {
			out = append(out, fmt.Sprintf("Result (ID %d) successfully retrieved for tool '%s':\n\n%s", idVal, rec.ToolName, rec.Output))
		}
	}
	return strings.Join(out, "\n\n")
}

func execSetToolResult(db *store.DB, sm *session.SessionManager, callerAgent string, args map[string]any) string {
	var idVal int64
	switch v := args["id"].(type) {
	case float64:
		idVal = int64(v)
	case int64:
		idVal = v
	case int:
		idVal = int64(v)
	}
	if idVal == 0 {
		return "Error: valid integer 'id' required."
	}
	rec, found, err := sm.LookupToolResult(db, idVal)
	if err != nil {
		return fmt.Sprintf("Error: %v", err)
	}
	if !found {
		return fmt.Sprintf("Error: Tool result ID %d not found in the current chat session.", idVal)
	}
	if callerAgent != "HUMAN" && callerAgent != rec.AgentName {
		return fmt.Sprintf("Error: You (%s) cannot toggle Tool Result %d because it was executed by %s. Only the original executing agent or the human user can toggle it.",
			callerAgent, idVal, rec.AgentName)
	}

	var updated store.ToolResultRecord
	var ok bool
	err = sm.WhileCurrent(func() error {
		var err error
		updated, ok, err = db.ToggleToolResultVisibility(idVal, rec.SessionID)
		return err
	})
	if err != nil || !ok {
		return fmt.Sprintf("Error toggling tool result: %v", err)
	}
	var newTag, statusDesc string
	if updated.IsPublic {
		newTag = fmt.Sprintf("<AGENT_INTERCOM_TOOL_RESPONSE agent=\"%s\" tool=\"%s\" id=\"%d\">\n%s\n</AGENT_INTERCOM_TOOL_RESPONSE>",
			updated.AgentName, updated.ToolName, updated.ID, updated.Output)
		statusDesc = "PUBLIC (visible to all agents)"
	} else {
		argsStr := updated.Args
		if argsStr == "" {
			argsStr = "None"
		}
		stub := fmt.Sprintf("[Tool Output Hidden]\n- Tool Name: %s\n- Result ID: %d\n- Arguments: %s\n- Time: %s\n- Action: Use get_toolresult(ids=[%d]) to read output privately, or set_toolresult(id=%d) to make public.",
			updated.ToolName, updated.ID, argsStr, updated.Timestamp, updated.ID, updated.ID)
		newTag = fmt.Sprintf("<AGENT_INTERCOM_TOOL_RESPONSE agent=\"%s\" tool=\"%s\" id=\"%d\">\n%s\n</AGENT_INTERCOM_TOOL_RESPONSE>",
			updated.AgentName, updated.ToolName, updated.ID, stub)
		statusDesc = "PRIVATE (hidden behind stub)"
	}
	sm.ReplaceToolResponseAcrossSessions(updated.ID, newTag)
	return fmt.Sprintf("Tool result ID %d toggled to %s.", updated.ID, statusDesc)
}

func (res RunResult) HistoryMessage() session.HistoryMessage {
	return session.HistoryMessage{Content: res.FullAIResponse, ToolOutputs: res.ToolOutputs, ToolCalls: res.ToolCalls, AffectSnapshot: res.AffectSnapshot, Turn: res.Turn, SentAt: res.SentAt}
}

type RunResult struct {
	Turn           *llm.TurnContext
	SentAt         string
	FullAIResponse string
	ToolCalls      []session.ToolCallRecord
	ToolOutputs    []session.ToolOutputRecord
	AffectSnapshot *affect.AffectSnapshot
	Aborted        bool
}

func (r *Runner) WithAssignment(hint string) *Runner {
	scoped := *r
	scoped.assignment = hint
	return &scoped
}

type Runner struct {
	assignment       string
	retryState       string
	intercomBrake    func()
	paths            *config.Paths
	db               *store.DB
	keystore         *config.Keystore
	client           *llm.Client
	pacer            *llm.Pacer
	mcpMgr           *mcp.Manager
	mem              *memory.Engine
	sm               *session.SessionManager
	am               *session.AgentManager
	hooks            Hooks
	terminalRuntime  TerminalRuntime
	scheduled        *config.Schedule
	incomingDispatch bool
	dispatchPeer     string
}

func NewRunner(
	paths *config.Paths,
	db *store.DB,
	ks *config.Keystore,
	client *llm.Client,
	pacer *llm.Pacer,
	mcpMgr *mcp.Manager,
	mem *memory.Engine,
	sm *session.SessionManager,
	am *session.AgentManager,
	hooks Hooks,
) *Runner {
	return &Runner{
		paths:    paths,
		db:       db,
		keystore: ks,
		client:   client,
		pacer:    pacer,
		mcpMgr:   mcpMgr,
		mem:      mem,
		sm:       sm,
		am:       am,
		hooks:    hooks,
	}
}

func (r *Runner) ForSession(sm *session.SessionManager) *Runner {
	if sm == r.sm {
		return r
	}
	scoped := *r
	scoped.sm = sm
	scoped.hooks = ScopeHooks(r.hooks, sm)
	return &scoped
}

// WithIntercomBrake lets the scheduler cancel sibling turns before this
// response can start tools. Tool arguments never enter the dispatch parser.
func (r *Runner) WithIntercomBrake(stop func()) *Runner {
	scoped := *r
	scoped.intercomBrake = stop
	return &scoped
}

func (r *Runner) WithTerminalRuntime(runtime TerminalRuntime) *Runner {
	scoped := *r
	scoped.terminalRuntime = runtime
	return &scoped
}

func (r *Runner) putCheckpoint(threadID string, step int, messages []llm.Message) error {
	messages = withoutCommonSkills(messages)
	return r.sm.WhileCurrent(func() error {
		return r.db.PutCheckpoint(threadID, step, messages)
	})
}

// ToolInput returns messages and an optional acknowledgement. Acknowledge
// only after the complete tool block and user input are in the model history.
type ToolInput func(before bool) ([]string, func())

// RunWithToolInput accepts user steering before and after each tool. Finish
// the protocol's tool result block before emitting any user messages.
func (r *Runner) RunWithToolInput(ctx context.Context, agent config.AgentConfig, mode OperatingMode, overrideThreadID, incomingPrompt string, toolInput ToolInput) (RunResult, error) {
	return r.ForSession(r.sm.Scope()).run(ctx, agent, mode, overrideThreadID, incomingPrompt, "", toolInput)
}

func (r *Runner) run(ctx context.Context, agent config.AgentConfig, mode OperatingMode, overrideThreadID string, incomingPrompt string, firstProviderFailure string, toolInput ToolInput) (RunResult, error) {
	if err := ctx.Err(); err != nil {
		return RunResult{Aborted: true}, err
	}
	if !r.sm.IsCurrent() {
		return RunResult{Aborted: true}, context.Canceled
	}
	agent = r.sm.AgentWithBackgroundState(agent)
	secrets, err := r.keystore.ManagedSecretFilter(r.paths.TeamDir())
	if err != nil {
		return RunResult{}, err
	}
	provider := agent
	model, baseURL, apiKey := r.client.ResolveEndpoint(provider)
	if apiKey == "" {
		return RunResult{}, fmt.Errorf("agent %s not configured (API key missing)", agent.Name)
	}

	threadID := overrideThreadID
	if threadID == "" {
		threadID = fmt.Sprintf("%s_%s", r.sm.ToolSessionID(), agent.Name)
		if r.sm.IsBranch() {
			defer r.db.DeleteThreadCheckpoints(threadID)
		}
	}
	if r.hooks != nil && !strings.Contains(overrideThreadID, "_rst_") {
		r.hooks.OnTurnStart(agent.Name)
		defer r.hooks.OnTurnEnd(agent.Name)
	}

	var reg *ToolRegistry
	if r.scheduled != nil {
		reg, err = r.scheduledRegistry()
		if err != nil {
			return RunResult{}, err
		}
	} else if r.incomingDispatch {
		reg = r.incomingDispatchRegistry(agent)
	} else {
		reg = BuildToolRegistry(r.paths, r.keystore, r.client, r.pacer, r.mem, agent, mode, r.mcpMgr, r.db, r.sm, r.am, r.hooks, r.terminalRuntime)
	}
	noAffect := r.sm.AffectDisabled()
	emotionsActive := affect.IsAgentEmotionsEnabled(agent, noAffect)
	if emotionsActive {
		if reg.entries == nil {
			reg.entries = map[string]ToolEntry{}
		}
		if _, exists := reg.Tool(affectToolName); !exists {
			def := affectToolDefinition()
			reg.entries[affectToolName] = ToolEntry{
				Def:        def,
				BoundToLLM: true,
				IsInternal: true,
				Execute: func(_ context.Context, args map[string]any) string {
					if _, err := affect.ParseAffectToolArgs(args); err != nil {
						return fmt.Sprintf("Error: %v", err)
					}
					return "Affect updated."
				},
			}
			reg.llmDefs = append(reg.llmDefs, def)
		}
	}
	var allAgents []config.AgentConfig
	if r.am != nil {
		allAgents = r.am.AllAgents()
	}
	interlocutor := "User"
	if incomingPrompt != "" {
		icRe := regexp.MustCompile(`<AGENT_INTERCOM\s+sender="([^"]+)"[^>]*>`)
		if matches := icRe.FindAllStringSubmatch(incomingPrompt, -1); len(matches) > 0 {
			interlocutor = strings.TrimSpace(matches[len(matches)-1][1])
		}
	}
	if emotionsActive && !strings.Contains(overrideThreadID, "_rst_") {
		_ = r.sm.WhileCurrent(func() error {
			affect.OnTurnStart(r.paths, agent, incomingPrompt, noAffect, r.sm.CurrentSessionID(), allAgents)
			return nil
		})
	}
	// Capture persistent state once, after OnTurnStart. Ephemeral state stays
	// live across tools, including changes made by update_inner_life.
	stateTime := time.Now().Format(time.RFC3339)
	readState := func() string {
		participants := []string{"User"}
		if name := config.LoadGlobalSettings().UserName; name != "" {
			participants = append(participants, name)
		}
		participants = append(participants, r.sm.ActiveAgentNames()...)
		block := affect.BuildTurnInnerStateBlock(r.paths, agent, participants, incomingPrompt, noAffect, r.sm.CurrentSessionID(), allAgents)
		return secrets.Redact(strings.Replace(block, "<INNER_STATE ", `<INNER_STATE timestamp="`+stateTime+`" `, 1))
	}
	persistent := emotionsActive && agent.AffectHistory == "persistent"
	turn := llm.TurnContext{Assignment: r.assignment, Suffix: agent.AffectPosition == "suffix"}
	if persistent {
		if r.retryState != "" {
			turn.InnerState = r.retryState
		} else {
			turn.InnerState = readState()
		}
	}
	var stored *llm.TurnContext
	if emotionsActive || turn.Assignment != "" {
		turn.ID = rand.Text()
		stored = &turn
	}
	firstReply := true
	var sentAt string
	var streamFilter *affect.AffectStreamFilter
	var turnAffectUpdates []affect.AffectUpdate
	if emotionsActive {
		streamFilter = affect.NewAffectStreamFilter()
	}

	// 1. Hydrate messages from HistoryMessage and heal missing tool outputs
	history := r.sm.GetHistory(agent.Name)
	langchainMessages := hydrateMessages(history, r.scheduled == nil && agent.IsCapableVision, r.hooks, agent.Name)

	// 2. Sync with SQLite checkpointer & heal any dangling tool_calls
	cpState, err := r.db.GetCheckpoint(threadID)
	if err != nil {
		return RunResult{}, err
	}

	var activeMessages []llm.Message
	var stepCounter int
	if cpState == nil || len(cpState.Messages) == 0 {
		activeMessages = langchainMessages
		stepCounter = 0
		if err := r.putCheckpoint(threadID, stepCounter, activeMessages); err != nil {
			return RunResult{}, err
		}
	} else {
		existing := cpState.Messages
		stepCounter = cpState.Step
		systemPromptChanged := false
		if len(langchainMessages) > 0 && langchainMessages[0].Role == llm.RoleSystem {
			system := langchainMessages[0]
			if existing[0].Role != llm.RoleSystem {
				existing = append([]llm.Message{system}, existing...)
				systemPromptChanged = true
			} else if existing[0].Content != system.Content {
				existing[0] = system
				systemPromptChanged = true
			}
		}

		// Heal dangling tool_calls in checkpointer
		needed := map[string]string{}
		var neededOrder []string
		for _, m := range existing {
			for _, tc := range m.ToolCalls {
				if tc.ID != "" {
					if _, ok := needed[tc.ID]; !ok {
						neededOrder = append(neededOrder, tc.ID)
					}
					tName := tc.Function.Name
					if tName == "" {
						tName = "tool"
					}
					needed[tc.ID] = tName
				}
			}
			if m.Role == llm.RoleTool && m.ToolCallID != "" {
				delete(needed, m.ToolCallID)
			}
		}
		if len(needed) > 0 {
			if r.hooks != nil {
				r.hooks.OnLog(agent.Name, i18n.Tf("log_healing_tools", "Healing %d incomplete tool calls in checkpointer...", len(needed)))
			}
			for _, tid := range neededOrder {
				tName, stillOpen := needed[tid]
				if !stillOpen {
					continue
				}
				existing = append(existing, llm.Message{
					Role:       llm.RoleTool,
					Name:       tName,
					ToolCallID: tid,
					Content:    "[Tool execution was interrupted or cancelled during session transition.]",
				})
			}
			stepCounter++
			if err := r.putCheckpoint(threadID, stepCounter, existing); err != nil {
				return RunResult{}, err
			}
		}

		// Diff sync missing messages from session JSON into checkpointer
		existingCounts := make(map[string]int, len(existing))
		for _, m := range existing {
			existingCounts[messageKey(m)]++
		}
		var missing []llm.Message
		for _, m := range langchainMessages {
			if m.Role == llm.RoleSystem {
				continue
			}
			if key := messageKey(m); existingCounts[key] > 0 {
				existingCounts[key]--
			} else {
				missing = append(missing, m)
			}
		}
		if len(missing) > 0 || systemPromptChanged {
			existing = append(existing, missing...)
			stepCounter++
			if err := r.putCheckpoint(threadID, stepCounter, existing); err != nil {
				return RunResult{}, err
			}
		}
		activeMessages = existing
	}

	// 3. ReAct Loop with Stream Retries, Empty-Response Guardrail, and _rst_ Recovery
	const maxEmptyReplies = 5
	const maxImageFailures = 5
	const providerAttempts = 5
	emptyReplies, imageFailures := 0, 0
	providerFailures := 0

	var fullAIResponse strings.Builder
	var collectedCalls []session.ToolCallRecord
	var collectedOutputs []session.ToolOutputRecord
	var serialToolMu sync.Mutex
	attachmentStart := len(activeMessages)
	for attachmentStart > 0 && activeMessages[attachmentStart-1].Role != llm.RoleAssistant {
		attachmentStart--
	}
	attachmentWarnings := make(map[string]bool)
	warnAttachment := func(index int, message string) {
		if r.hooks == nil || index < attachmentStart || attachmentWarnings[message] {
			return
		}
		attachmentWarnings[message] = true
		r.hooks.OnLog(agent.Name, i18n.Tf("log_attachment_warning", "Attachment warning: %s", message))
	}

	for {
		turnErr := func() error {
			stepLimit := recursionLimit
			if r.scheduled != nil {
				stepLimit = 32
			}
			for step := 0; step < stepLimit; step++ {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				if !r.sm.IsCurrent() {
					return context.Canceled
				}

				preprocessed := activeMessages
				if r.scheduled == nil {
					preprocessed = r.client.PreprocessMessagesWithAttachmentWarnings(ctx, activeMessages, agent.IsCapableVision, r.paths.WorkspaceDir(), warnAttachment)
				} else {
					preprocessed = slices.Clone(activeMessages)
				}
				if emotionsActive {
					for pi := range preprocessed {
						if preprocessed[pi].Role == llm.RoleAssistant && strings.Contains(strings.ToUpper(preprocessed[pi].Content), "<AFFECT_UPDATE") {
							preprocessed[pi].Content = affect.StripAffectTags(preprocessed[pi].Content)
						}
					}
				}
				live := turn
				if emotionsActive && !persistent {
					live.InnerState = readState()
				}
				preprocessed = projectTurns(preprocessed, live, stored, persistent)

				var currentAIText, privateThought strings.Builder
				mountedBox := false

				chatReq := llm.ChatRequest{
					TimeoutSeconds:  agent.RequestTimeoutSeconds(),
					Model:           model,
					BaseURL:         baseURL,
					APIKey:          apiKey,
					Messages:        preprocessed,
					Tools:           reg.llmDefs,
					Temperature:     agent.Temperature,
					ReasoningEffort: agent.ReasoningEffort,
				}
				emitVisible := func(text string) {
					if text == "" {
						return
					}
					currentAIText.WriteString(text)
					if r.hooks == nil {
						return
					}
					if !mountedBox {
						if strings.TrimSpace(text) == "" {
							return
						}
						r.hooks.OnAIMessageStart(agent.Name, agent.Color)
						mountedBox = true
					}
					r.hooks.OnAIMessageDelta(agent.Name, secrets.RedactStream(currentAIText.String(), false))
				}
				emitText := func(delta string) {
					if emotionsActive && streamFilter != nil {
						delta = streamFilter.Feed(delta)
					}
					emitVisible(delta)
				}
				var resp llm.ChatResponse
				var streamErr error
				if provider.StreamingEnabled() {
					resp, streamErr = r.client.Stream(ctx, chatReq, emitText, func(thought string) {
						if secrets.HasSecrets() {
							privateThought.WriteString(thought)
						} else if r.hooks != nil && strings.TrimSpace(thought) != "" {
							r.hooks.OnThought(agent.Name, thought)
						}
					})
					if r.hooks != nil && privateThought.Len() != 0 {
						r.hooks.OnThought(agent.Name, secrets.Redact(privateThought.String()))
					}
				} else {
					resp, streamErr = r.client.Invoke(ctx, chatReq)
					if streamErr == nil {
						if r.hooks != nil && strings.TrimSpace(resp.Thought) != "" {
							r.hooks.OnThought(agent.Name, secrets.Redact(resp.Thought))
						}
						if resp.Content != "" {
							emitText(resp.Content)
						}
					}
				}
				if streamErr == nil && emotionsActive && streamFilter != nil {
					remVisible, segUpdates := streamFilter.FinalizeSegment()
					if len(segUpdates) > 0 {
						turnAffectUpdates = append(turnAffectUpdates, segUpdates...)
					}
					emitVisible(remVisible)
				}
				visibleText := secrets.Redact(currentAIText.String())
				if mountedBox && r.hooks != nil {
					if secrets.HasSecrets() {
						r.hooks.OnAIMessageDelta(agent.Name, visibleText)
					}
					r.hooks.OnAIMessageEnd(agent.Name)
				}
				if err := ctx.Err(); err != nil {
					fullAIResponse.WriteString(visibleText)
					return err
				}
				if streamErr != nil {
					if emotionsActive {
						streamFilter = affect.NewAffectStreamFilter()
					}
					return streamErr
				}
				if fullAIResponse.Len() > 0 && visibleText != "" {
					fullAIResponse.WriteByte('\n')
				}
				fullAIResponse.WriteString(visibleText)
				var affectCalls, nonAffectCalls []llm.ToolCall
				if emotionsActive {
					for _, tc := range resp.ToolCalls {
						if tc.Function.Name == affectToolName {
							affectCalls = append(affectCalls, tc)
						} else {
							nonAffectCalls = append(nonAffectCalls, tc)
						}
					}
				} else {
					nonAffectCalls = resp.ToolCalls
				}
				brakeHit := r.intercomBrake != nil && session.IntercomBrake(visibleText)
				if brakeHit {
					r.intercomBrake()
					resp.ToolCalls = nil
				}
				terminalAffectOnly := emotionsActive && len(affectCalls) > 0 && len(nonAffectCalls) == 0 && strings.TrimSpace(currentAIText.String()) != ""
				if brakeHit || terminalAffectOnly {
					for _, tc := range affectCalls {
						parsedArgs, err := tc.ParseArgsStrict()
						if err == nil {
							parsedArgs = secrets.RedactArguments(parsedArgs)
							var upd affect.AffectUpdate
							upd, err = affect.ParseAffectToolArgs(parsedArgs)
							if err == nil {
								turnAffectUpdates = append(turnAffectUpdates, upd)
							}
						}
						if err != nil && r.hooks != nil {
							r.hooks.OnLog(agent.Name, i18n.Tf("log_affect_malformed", "Affect update malformed (error): %s", secrets.Redact(err.Error())))
						}
					}
					resp.ToolCalls = nil
				}
				providerFailures = 0
				if len(resp.ToolCalls) == 0 && strings.TrimSpace(currentAIText.String()) == "" {
					return llm.ErrEmptyResponse
				}
				imageFailures = 0
				respContent := resp.Content
				if emotionsActive {
					respContent = affect.StripAffectTags(respContent)
				}
				aiMsg := llm.Message{
					Role:      llm.RoleAssistant,
					Content:   secrets.Redact(respContent),
					ToolCalls: resp.ToolCalls,
				}
				if firstReply {
					aiMsg.Turn = stored
					firstReply = false
				}
				if len(resp.ToolCalls) == 0 {
					sentAt = time.Now().Format(time.RFC3339)
					aiMsg.SentAt = sentAt
				}
				activeMessages = append(activeMessages, aiMsg)
				stepCounter++
				_ = r.putCheckpoint(threadID, stepCounter, activeMessages)

				if len(resp.ToolCalls) == 0 {
					return nil // Agent node produced final text response without tool calls.
				}

				// Record & announce tool calls
				for _, tc := range resp.ToolCalls {
					parsedArgs := secrets.RedactArguments(tc.ParsedArgs())
					if tc.Function.Name != commonSkillsTool && tc.Function.Name != affectToolName {
						collectedCalls = append(collectedCalls, session.ToolCallRecord{
							ID:           tc.ID,
							Type:         tc.Type,
							Name:         tc.Function.Name,
							Args:         parsedArgs,
							ExtraContent: tc.ExtraContent,
						})
					}
					if r.hooks != nil && tc.Function.Name != affectToolName {
						r.hooks.OnToolCall(agent.Name, agent.Color, tc.Function.Name, parsedArgs)
					}
				}

				// Steering supersedes unstarted calls. Return a matching result
				// for every call so providers can accept the next user input.
				var steering []string
				var acknowledge func()
				batchStart := len(collectedOutputs)
				for _, tc := range resp.ToolCalls {
					tName := tc.Function.Name
					parsedArgs, parseErr := tc.ParseArgsStrict()
					parsedArgs = secrets.RedactArguments(parsedArgs)
					if toolInput != nil && len(steering) == 0 {
						steering, acknowledge = toolInput(true)
					}
					if len(steering) > 0 {
						const skipped = "[Skipped because the user sent new instructions.]"
						activeMessages = append(activeMessages, llm.Message{Role: llm.RoleTool, Name: tName, ToolCallID: tc.ID, Content: skipped})
						if tName != commonSkillsTool && tName != affectToolName {
							out := session.ToolOutputRecord{Name: tName, ToolCallID: tc.ID, Content: skipped}
							collectedOutputs = append(collectedOutputs, out)
						}
						if r.hooks != nil && tName != affectToolName {
							r.hooks.OnToolError(agent.Name, agent.Color, tName, i18n.T("steering_skipped", skipped))
						}
						continue
					}

					var rawOut string
					func() {
						serialToolMu.Lock()
						defer serialToolMu.Unlock()

						if ctx.Err() != nil {
							rawOut = "Error: Tool execution aborted by user."
							return
						}
						if parseErr != nil {
							rawOut = fmt.Sprintf("Error: Malformed JSON arguments for tool '%s' (%v). Please re-call '%s' with a properly formatted JSON object.", tName, parseErr, tName)
							return
						}

						entry, exists := reg.Tool(tName)
						if !exists {
							rawOut = fmt.Sprintf("Error: Tool '%s' is not registered.", tName)
							return
						}
						if entry.RequiresConfirmation || entry.livePermission != nil {
							reason, approved := entry.confirmResult(ctx, r.hooks, agent.Name, parsedArgs, r.paths.WorkspaceDir())
							if reason != "" {
								rawOut = reason
								return
							}
							if emotionsActive && approved {
								affect.ApplyTelemetryEvent(r.paths, agent, "user_confirm_approved", 1.0, true, noAffect, r.sm.CurrentSessionID(), nil, "User", allAgents)
							}
						}
						rawOut = entry.Execute(ctx, parsedArgs)
					}()

					if ctx.Err() != nil {
						return ctx.Err()
					}

					rawOut = secrets.Redact(rawOut)
					toolMsg := llm.Message{
						Role:       llm.RoleTool,
						Name:       tName,
						ToolCallID: tc.ID,
						Content:    rawOut,
					}
					if tName == commonSkillsTool {
						if toolInput != nil {
							steering, acknowledge = toolInput(false)
						}
						activeMessages = append(activeMessages, toolMsg)
						if r.hooks != nil {
							summary, _, _ := strings.Cut(rawOut, "\n")
							r.hooks.OnToolResult(agent.Name, agent.Color, tName, scrubSummary(summary))
						}
						continue
					}
					if tName == affectToolName {
						if parseErr == nil {
							if upd, uErr := affect.ParseAffectToolArgs(parsedArgs); uErr == nil {
								turnAffectUpdates = append(turnAffectUpdates, upd)
							} else {
								toolMsg.Content = fmt.Sprintf("Error: Invalid arguments for '%s': %v", affectToolName, uErr)
							}
						}
						if toolInput != nil {
							steering, acknowledge = toolInput(false)
						}
						activeMessages = append(activeMessages, toolMsg)
						continue
					}

					entry, exists := reg.Tool(tName)
					contextContent := rawOut
					var compressedContent string
					timedMedia := r.scheduled == nil && tName == "read" && tools.IsTimedMediaResult(rawOut)
					if strings.HasPrefix(tName, contractor.Prefix) {
						contextContent = contractorModelResult(tName, rawOut)
						if contextContent != rawOut {
							compressedContent = contextContent
						}
					} else if isTerminalOutputTool(tName) {
						owner := tools.TerminalOwner{Team: r.paths.TeamDir(), Conversation: r.sm.CurrentSessionID(), Agent: agent.Name}
						contextContent = terminalModelOutput(tName, rawOut, parsedArgs, owner)
						if contextContent != rawOut {
							compressedContent = contextContent
						}
					} else if r.scheduled == nil && exists && !entry.IsInternal && !timedMedia && tName != "search_web_images" {
						cRes, origRes := compress.ApplyMinicompressIfNeeded(
							ctx, r.client, r.pacer, tName, parsedArgs, rawOut, agent,
							func(m string) {
								if r.hooks != nil {
									r.hooks.OnLog(agent.Name, m)
								}
							},
						)
						rawOut = origRes
						if cRes != origRes {
							contextContent = cRes
							compressedContent = cRes
						}
					}

					if toolInput != nil {
						steering, acknowledge = toolInput(false)
					}
					outRec := session.ToolOutputRecord{
						Name:              tName,
						Content:           rawOut,
						CompressedContent: compressedContent,
						ToolCallID:        tc.ID,
					}
					collectedOutputs = append(collectedOutputs, outRec)
					if emotionsActive && !session.PrivateInternalTools[tName] {
						var evName, tgtEnt string
						switch {
						case tName == "dispatch_subagent":
							evName = "subagent_success"
							if strings.HasPrefix(rawOut, "Error:") {
								evName = "subagent_error"
							}
						case strings.Contains(rawOut, "was rejected by the user"):
							if strings.Contains(rawOut, "User comment:") {
								evName = "user_confirm_rejected_with_comment"
							} else {
								evName = "user_confirm_rejected"
							}
							tgtEnt = "User"
						case strings.Contains(rawOut, "No match found"):
							evName = "edit_miss"
						case strings.HasPrefix(rawOut, "Error:") || strings.HasPrefix(rawOut, "Error ") || strings.HasPrefix(rawOut, "MCP Error:") || strings.HasPrefix(rawOut, "MCP Tool Execution Failed:"):
							evName = "tool_error"
						default:
							evName = "tool_success"
						}
						affect.ApplyTelemetryEvent(r.paths, agent, evName, 1.0, true, noAffect, r.sm.CurrentSessionID(), nil, tgtEnt, allAgents)
					}

					if r.hooks != nil {
						switch {
						case timedMedia || strings.HasPrefix(tName, contractor.Prefix):
							r.hooks.OnToolResult(agent.Name, agent.Color, tName, scrubSummaryText(rawOut))
						case tName != "search_web":
							display := scrubSummaryText(contextContent)
							if len(display) > 4000 {
								preview := scrubSummaryText(rawOut)
								if isTerminalOutputTool(tName) {
									preview = terminalPreviewBody(preview)
								}
								emitToolPreview(r.hooks, agent.Name, tName, previewTail(preview, 10))
							}
							if len(display) > 4000 {
								display = display[:4000] + "..."
							}
							r.hooks.OnToolResult(agent.Name, agent.Color, tName, display)
						case tools.SearchFailed(rawOut):
							r.hooks.OnToolError(agent.Name, agent.Color, tName, "")
						default:
							r.hooks.OnToolResult(agent.Name, agent.Color, tName, "")
						}
					}

					toolMsg.Content = contextContent
					activeMessages = append(activeMessages, toolMsg)
				}
				if len(steering) > 0 && len(collectedOutputs) > batchStart {
					// Keep the transcript association without mixing user input into tool data.
					collectedOutputs[len(collectedOutputs)-1].UserRemarks = steering
				}
				for _, text := range steering {
					activeMessages = append(activeMessages, llm.Message{Role: llm.RoleUser, Content: text})
				}
				if acknowledge != nil {
					acknowledge()
				}

				stepCounter++
				_ = r.putCheckpoint(threadID, stepCounter, activeMessages)
			}
			return fmt.Errorf("recursion limit (%d) exceeded", stepLimit)
		}()

		if turnErr != nil {
			if ctx.Err() != nil {
				// Interrupted / aborted: heal any incomplete tool_calls and persist partial work.
				r.healAndSaveAborted(agent, fullAIResponse.String(), collectedCalls, &collectedOutputs, allAgents, stored)
				return RunResult{
					FullAIResponse: fullAIResponse.String(),
					ToolCalls:      collectedCalls,
					ToolOutputs:    collectedOutputs,
					Aborted:        true,
				}, ctx.Err()
			}

			if errors.Is(turnErr, llm.ErrEmptyResponse) {
				providerFailures = 0
				emptyReplies++
				if emptyReplies >= maxEmptyReplies {
					return RunResult{}, errors.New(i18n.Tf("error_empty_reply_limit", "The provider returned no final reply after %d attempts.", maxEmptyReplies))
				}
				if r.hooks != nil {
					r.hooks.OnLog(agent.Name, i18n.Tf("log_empty_resp_guardrail", "Empty response received. Injecting guardrail (%d/%d)...", emptyReplies, maxEmptyReplies))
				}
				activeMessages = append(activeMessages, llm.Message{
					Role:    llm.RoleUser,
					Content: "System Guardrail: You have not provided a final text response to the user. Continue the turn and give the user a visible reply.",
				})
				stepCounter++
				_ = r.putCheckpoint(threadID, stepCounter, activeMessages)
				continue
			}

			errLower := strings.ToLower(turnErr.Error())
			if failure, retryDelay := chatProviderRetry(turnErr, provider.StreamingEnabled()); failure != "" {
				providerFailures++
				if providerFailures == providerAttempts {
					label, nextLabel := "primary", "backup"
					if provider.UseBackup {
						label, nextLabel = nextLabel, label
					}
					exhausted := fmt.Sprintf("%s model %s failed after %d attempts (%s)", label, model, providerAttempts, failure)
					if firstProviderFailure != "" {
						return RunResult{}, fmt.Errorf("both providers failed. %s. %s", firstProviderFailure, exhausted)
					}
					if strings.TrimSpace(provider.BackupModel) == "" {
						return RunResult{}, fmt.Errorf("%s. No backup model is configured", exhausted)
					}
					next := provider
					next.UseBackup = !provider.UseBackup
					nextModel, nextURL, nextKey := r.client.ResolveEndpoint(next)
					if next.UseBackup && !llm.IsChatGPTOAuthAgent(next) && strings.TrimRight(nextURL, "/") != strings.TrimRight(baseURL, "/") &&
						r.keystore.GetAgentAPIKey(agent.Name, true) == "" {
						return RunResult{}, fmt.Errorf("%s. Set a backup API key for the backup endpoint", exhausted)
					}
					if nextKey == "" {
						return RunResult{}, fmt.Errorf("%s. The %s model has no API key", exhausted, nextLabel)
					}
					if err := r.am.SetBackupProvider(ctx, agent.Name, next.UseBackup); err != nil {
						return RunResult{}, fmt.Errorf("could not switch to the %s provider: %w", nextLabel, err)
					}
					firstProviderFailure = exhausted
					provider = next
					model, baseURL, apiKey = nextModel, nextURL, nextKey
					providerFailures = 0
					if r.hooks != nil {
						r.hooks.OnLog(agent.Name, i18n.Tf("log_provider_switch", "Provider switch: %s. Now using %s model %s.", exhausted, nextLabel, model))
					}
					continue
				}
				log := func(text string) {
					if r.hooks != nil {
						r.hooks.OnLog(agent.Name, text)
					}
				}
				if err := waitForProviderRetry(ctx, r.hooks, agent.Name, failure, providerFailures+1, providerAttempts, retryDelay, log); err != nil {
					r.healAndSaveAborted(agent, fullAIResponse.String(), collectedCalls, &collectedOutputs, allAgents, stored)
					return RunResult{Aborted: true}, err
				}
				continue
			}
			imageFailures++

			// Self-heal if API rejected an image_url/base64 block
			if (strings.Contains(errLower, "image_url") || strings.Contains(errLower, "base64")) && imageFailures < maxImageFailures {
				warnAttachment(attachmentStart, i18n.T("log_image_stripped_retry", "The provider rejected an image attachment. Retrying without images."))
				for i := range activeMessages {
					activeMessages[i].Parts = nil
					activeMessages[i].Content = strings.ReplaceAll(activeMessages[i].Content, "[ImageBase64:", "[ImageText:")
					activeMessages[i].Content = strings.ReplaceAll(activeMessages[i].Content, "[Attached Image:", "[ImagePath:")
				}
				stepCounter++
				_ = r.putCheckpoint(threadID, stepCounter, activeMessages)
				if emotionsActive {
					streamFilter = affect.NewAffectStreamFilter()
				}
				continue
			}

			// Automated _rst_ state corruption / schema error recovery
			isSchemaErr := false
			for _, term := range []string{"400", "invalid", "empty", "badrequest", "toolmessage", "tool_calls", "validation", "argument"} {
				if strings.Contains(errLower, term) {
					isSchemaErr = true
					break
				}
			}
			if isSchemaErr && !strings.Contains(threadID, "_rst_") {
				if r.hooks != nil {
					r.hooks.OnLog(agent.Name, i18n.T("log_state_recovery", "State Corruption or API Error Detected. Performing Automated Recovery..."))
				}
				newThread := fmt.Sprintf("%s_rst_%d", threadID, time.Now().Unix())
				retry := *r
				retry.retryState = turn.InnerState
				return retry.run(ctx, provider, mode, newThread, incomingPrompt, firstProviderFailure, toolInput)
			}
			_ = r.sm.WhileCurrent(func() error { return r.db.DeleteThreadCheckpoints(threadID) })
			return RunResult{}, turnErr
		}

		break
	}

	finalResp := strings.TrimSpace(fullAIResponse.String())
	var affectSnap *affect.AffectSnapshot
	if emotionsActive && ctx.Err() == nil && (finalResp != "" || len(collectedOutputs) > 0 || len(collectedCalls) > 0) {
		finalResp = affect.StripAffectTags(finalResp)
		isConsolidation := strings.Contains(incomingPrompt, "[Memory Consolidation Task]")
		lastThought := ""
		for i := len(turnAffectUpdates) - 1; i >= 0; i-- {
			if turnAffectUpdates[i].Thought != "" {
				lastThought = turnAffectUpdates[i].Thought
				break
			}
		}
		_ = r.sm.WhileCurrent(func() error {
			affect.OnTurnComplete(r.paths, agent, turnAffectUpdates, isConsolidation, len(collectedOutputs) > 0, interlocutor, noAffect, r.sm.CurrentSessionID(), allAgents)
			affectSnap = affect.GetAffectSnapshot(r.paths, agent, lastThought, noAffect, r.sm.CurrentSessionID(), interlocutor, allAgents)
			return nil
		})
	}
	return RunResult{
		FullAIResponse: finalResp, Turn: stored, SentAt: sentAt,
		ToolCalls:      collectedCalls,
		ToolOutputs:    collectedOutputs,
		AffectSnapshot: affectSnap,
	}, nil
}

func chatProviderRetry(err error, streaming bool) (string, time.Duration) {
	var status int
	_, _ = fmt.Sscanf(err.Error(), "HTTP %d:", &status)
	text := strings.ToLower(err.Error())
	settings := config.LoadGlobalSettings()
	delay := settings.APIRetryDelay
	var message string
	switch {
	case status == http.StatusTooManyRequests || status == 0 && llm.IsRateLimitError(err):
		message = "Provider rate limit (429)"
		delay = settings.QuotaRetryDelay
	case status >= 500 && status <= 599:
		message = fmt.Sprintf("Provider unavailable (HTTP %d)", status)
	case status == 0 && (strings.Contains(text, "503") || strings.Contains(text, "service unavailable")):
		message = "Provider unavailable (503)"
	case status == 0 && (strings.Contains(text, "connection") || strings.Contains(text, "reset") ||
		strings.Contains(text, "timeout") || strings.Contains(text, "eof")):
		message = "Provider connection interrupted"
		if streaming {
			delay = settings.StreamRetryDelay
		}
	default:
		return "", 0
	}
	if delay <= 0 {
		delay = 15
	}
	return message, time.Duration(delay * float64(time.Second))
}

// Match each result at most once. Legacy records without IDs use name and
// occurrence order, after reserving exact matches for modern records.
func matchToolOutputs(calls []session.ToolCallRecord, outputs []session.ToolOutputRecord) []*session.ToolOutputRecord {
	matched := make([]*session.ToolOutputRecord, len(calls))
	byID := make(map[string]*session.ToolOutputRecord)
	legacy := make(map[string][]*session.ToolOutputRecord)
	for i := range outputs {
		out := &outputs[i]
		if out.ToolCallID != "" {
			byID[out.ToolCallID] = out
		} else if out.Name != "" {
			legacy[out.Name] = append(legacy[out.Name], out)
		}
	}
	for i, call := range calls {
		if call.ID != "" {
			matched[i] = byID[call.ID]
			delete(byID, call.ID)
			continue
		}
		if queue := legacy[call.Name]; len(queue) > 0 {
			matched[i] = queue[0]
			legacy[call.Name] = queue[1:]
		}
	}
	for i, call := range calls {
		if queue := legacy[call.Name]; matched[i] == nil && len(queue) > 0 {
			matched[i] = queue[0]
			legacy[call.Name] = queue[1:]
		}
	}
	// Older calls may lack IDs even when the stored result has one.
	// Only use unclaimed results here, never a conflicting pair of IDs.
	if len(byID) > 0 {
		remaining := make(map[string][]*session.ToolOutputRecord)
		for i := range outputs {
			out := &outputs[i]
			if out.Name != "" && byID[out.ToolCallID] == out {
				remaining[out.Name] = append(remaining[out.Name], out)
			}
		}
		for i, call := range calls {
			if queue := remaining[call.Name]; call.ID == "" && matched[i] == nil && len(queue) > 0 {
				matched[i] = queue[0]
				remaining[call.Name] = queue[1:]
			}
		}
	}
	return matched
}

func (r *Runner) healAndSaveAborted(agent config.AgentConfig, partialAI string, calls []session.ToolCallRecord, outputs *[]session.ToolOutputRecord, allAgents []config.AgentConfig, turns ...*llm.TurnContext) {
	if !r.sm.IsCurrent() {
		return
	}
	matched := matchToolOutputs(calls, *outputs)
	for i, tc := range calls {
		if matched[i] == nil {
			*outputs = append(*outputs, session.ToolOutputRecord{
				Name:       tc.Name,
				Content:    "Error: Tool execution aborted by user.",
				ToolCallID: tc.ID,
			})
			if r.hooks != nil {
				r.hooks.OnToolError(agent.Name, agent.Color, tc.Name, "Error: Tool execution aborted by user.")
			}
		}
	}
	var abortSnap *affect.AffectSnapshot
	noAffect := r.sm.AffectDisabled()
	if affect.IsAgentEmotionsEnabled(agent, noAffect) {
		_ = r.sm.WhileCurrent(func() error {
			affect.OnTurnAbort(r.paths, agent, noAffect, r.sm.CurrentSessionID(), allAgents)
			abortSnap = affect.GetAffectSnapshot(r.paths, agent, "", noAffect, r.sm.CurrentSessionID(), "", allAgents)
			return nil
		})
	}
	if len(*outputs) > 0 || len(calls) > 0 {
		resp := strings.TrimSpace(partialAI)
		if resp == "" {
			resp = "[Operation Aborted by User]"
		}
		msg := session.HistoryMessage{Content: resp, ToolOutputs: *outputs, ToolCalls: calls, AffectSnapshot: abortSnap}
		if len(turns) > 0 {
			msg.Turn = turns[0]
		}
		r.sm.BroadcastTurn(agent.Name, true, msg)
	}
}

var inlineAttachmentRE = regexp.MustCompile(`data:(?:image|application/pdf);base64,[A-Za-z0-9+/=]+`)
var attachedImageTagRe = regexp.MustCompile(`\[Attached Image:\s*(.*?)\]`)

func hydrateMessages(history []session.HistoryMessage, isVisionCapable bool, hooks Hooks, agentName string) []llm.Message {
	var msgs []llm.Message
	for _, hm := range history {
		content := hm.Content
		if !isVisionCapable {
			content = inlineAttachmentRE.ReplaceAllString(content, "[Attachment stripped: Agent not vision capable]")
		}
		switch hm.Role {
		case "system":
			msgs = append(msgs, llm.Message{Role: llm.RoleSystem, Content: content})
		case "human":
			msgs = append(msgs, llm.Message{Role: llm.RoleUser, Content: content, SentAt: hm.SentAt, PromptID: hm.PromptID})
		case "ai":
			tcs := make([]llm.ToolCall, 0, len(hm.ToolCalls))
			for _, tc := range hm.ToolCalls {
				argsBytes, _ := json.Marshal(tc.Args)
				tcType := tc.Type
				if tcType == "" {
					tcType = "function"
				}
				tcs = append(tcs, llm.ToolCall{
					ID:           tc.ID,
					Type:         tcType,
					Function:     llm.FunctionCall{Name: tc.Name, Arguments: string(argsBytes)},
					ExtraContent: tc.ExtraContent,
				})
			}
			msgs = append(msgs, llm.Message{
				Role: llm.RoleAssistant, Turn: hm.Turn, SentAt: hm.SentAt,
				Content:   content,
				ToolCalls: tcs,
			})
			if len(hm.ToolCalls) > 0 {
				var steering []string
				matched := matchToolOutputs(hm.ToolCalls, hm.ToolOutputs)
				for i, tc := range hm.ToolCalls {
					out := matched[i]
					tcID := tc.ID
					if tcID == "" {
						tcID = "unknown"
					}
					if out != nil {
						toolContent := out.CompressedContent
						if toolContent == "" {
							toolContent = out.Content
						}
						_, requestedTerminalOutput := tc.Args["output_id"]
						if strings.HasPrefix(tc.Name, contractor.Prefix) && out.Content != "" {
							toolContent = contractorModelResult(tc.Name, out.Content)
						} else if isTerminalOutputTool(tc.Name) && out.CompressedContent == "" && !requestedTerminalOutput {
							toolContent = excerptOutputLines(toolContent, outputLinesPerEnd())
						}
						steering = append(steering, out.UserRemarks...)
						msgs = append(msgs, llm.Message{
							Role:       llm.RoleTool,
							Name:       tc.Name,
							ToolCallID: tcID,
							Content:    toolContent,
						})
						if isVisionCapable && tc.Name != "search_web_images" && strings.Contains(toolContent, "[Attached Image:") {
							for _, m := range attachedImageTagRe.FindAllStringSubmatch(toolContent, -1) {
								msgs = append(msgs, llm.Message{
									Role:    llm.RoleUser,
									Content: fmt.Sprintf("[Attached Image: %s]", strings.TrimSpace(m[1])),
								})
							}
						}
					} else {
						if hooks != nil {
							hooks.OnLog(agentName, i18n.Tf("log_healing_interrupted_tool", "Healing interrupted tool call: %s", tc.Name))
						}
						msgs = append(msgs, llm.Message{
							Role:       llm.RoleTool,
							Name:       tc.Name,
							ToolCallID: tcID,
							Content:    "[Tool execution was interrupted or cancelled during session transition.]",
						})
					}
				}
				for _, text := range steering {
					msgs = append(msgs, llm.Message{Role: llm.RoleUser, Content: text})
				}
			}
		}
	}
	return msgs
}

func messageKey(m llm.Message) string {
	// A checkpoint holds separate assistant steps, while history combines
	// the same turn into a single reply. Match their shared first step once.
	if m.Role == llm.RoleAssistant && m.Turn != nil && m.Turn.ID != "" {
		return "turn:" + m.Turn.ID
	}
	if m.Role == llm.RoleUser && m.PromptID != "" {
		return "targeted:" + m.PromptID
	}
	if len(m.Parts) > 0 {
		b, _ := json.Marshal(m.Parts)
		return string(m.Role) + ":" + string(b)
	}
	return string(m.Role) + ":" + m.Content
}

var validTermSessionIDRe = regexp.MustCompile(`^term_\d+$`)

func strictArgBool(args map[string]any, key string, def bool) (bool, error) {
	v, exists := args[key]
	if !exists || v == nil {
		return def, nil
	}
	switch x := v.(type) {
	case bool:
		return x, nil
	case string:
		clean := strings.ToLower(strings.TrimSpace(x))
		switch clean {
		case "true":
			return true, nil
		case "false":
			return false, nil
		default:
			return def, fmt.Errorf("parameter '%s' must be a JSON boolean (true/false), got %q — do not concatenate multiple parameters into one field", key, x)
		}
	default:
		return def, fmt.Errorf("parameter '%s' must be a boolean (true/false), got %T", key, v)
	}
}

func parseArgTimeout(args map[string]any, key string, defSec int) (time.Duration, error) {
	v, exists := args[key]
	if !exists || v == nil {
		return time.Duration(defSec) * time.Second, nil
	}
	var secs float64
	switch x := v.(type) {
	case float64:
		secs = x
	case int:
		secs = float64(x)
	case string:
		var n float64
		if _, err := fmt.Sscanf(strings.TrimSpace(x), "%f", &n); err != nil || strings.ContainsAny(x, ",=") {
			return 0, fmt.Errorf("parameter '%s' must be a number of seconds (1..3600), got %q", key, x)
		}
		secs = n
	default:
		return 0, fmt.Errorf("parameter '%s' must be a number of seconds (1..3600), got %T", key, v)
	}
	if secs < 1 || secs > 3600 {
		return 0, fmt.Errorf("parameter '%s' must be between 1 and 3600 seconds", key)
	}
	return time.Duration(secs * float64(time.Second)), nil
}

func validateRunTerminalArgs(args map[string]any) string {
	for k := range args {
		if k != "command" && k != "timeout_seconds" {
			return fmt.Sprintf("Error: Unknown parameter '%s' in run_terminal_command. Valid parameters: command, timeout_seconds.", k)
		}
	}
	cmdStr, ok := args["command"].(string)
	if !ok || strings.TrimSpace(cmdStr) == "" {
		return "Error: 'command' must be a non-empty string."
	}
	if _, err := parseArgTimeout(args, "timeout_seconds", tools.DefaultTerminalTimeoutSeconds); err != nil {
		return fmt.Sprintf("Error: Invalid run_terminal_command argument: %v", err)
	}
	return ""
}

func validateResumeTerminalArgs(args map[string]any) string {
	return validateTerminalResumeArgs(args, "session_id")
}

func validateTerminalResumeArgs(args map[string]any, idField string) string {
	allowed := map[string]bool{
		idField: true, "input": true, "append_newline": true,
		"send_eof": true, "wait_only": true, "ask_user": true,
		"prompt": true, "is_secret": true, "terminate": true,
		"timeout_seconds": true,
	}
	for k := range args {
		if !allowed[k] {
			return i18n.Tf("terminal_resume_unknown_field", "Error: Unknown terminal resume parameter %q.", k)
		}
	}
	rawSID, ok := args[idField].(string)
	sid := strings.TrimSpace(rawSID)
	if !ok || !validTermSessionIDRe.MatchString(sid) {
		return i18n.Tf("terminal_resume_invalid_id", "Error: Provide the exact terminal ID, such as term_1, in %q.", idField)
	}
	for _, bKey := range []string{"append_newline", "send_eof", "wait_only", "ask_user", "is_secret", "terminate"} {
		if _, err := strictArgBool(args, bKey, false); err != nil {
			return i18n.Tf("terminal_resume_invalid_arg", "Error: Invalid terminal resume argument: %v", err)
		}
	}
	if _, err := parseArgTimeout(args, "timeout_seconds", 0); err != nil {
		return i18n.Tf("terminal_resume_invalid_arg", "Error: Invalid terminal resume argument: %v", err)
	}
	for _, sKey := range []string{"input", "prompt"} {
		if v, exists := args[sKey]; exists && v != nil {
			if _, isStr := v.(string); !isStr {
				return i18n.Tf("terminal_resume_string_arg", "Error: Terminal resume parameter %q must be a string.", sKey)
			}
		}
	}
	askUser, _ := strictArgBool(args, "ask_user", false)
	waitOnly, _ := strictArgBool(args, "wait_only", false)
	sendEOF, _ := strictArgBool(args, "send_eof", false)
	terminate, _ := strictArgBool(args, "terminate", false)
	_, input := args["input"].(string)
	isSecret, _ := strictArgBool(args, "is_secret", false)
	prompt, _ := args["prompt"].(string)
	if !askUser && (isSecret || prompt != "") {
		return i18n.T("terminal_resume_prompt_args", "Error: Set ask_user=true to supply prompt or is_secret.")
	}
	actions := 0
	for _, active := range []bool{askUser, waitOnly, sendEOF, terminate, input} {
		if active {
			actions++
		}
	}
	if actions != 1 {
		return i18n.T("terminal_resume_one_action", "Error: Specify exactly one resume action: ask_user, input, wait_only, send_eof, or terminate.")
	}

	return ""
}
func scrubSummaryText(s string) string {
	s = regexp.MustCompile(`\[ImageBase64:\s*[^\]]+\]`).ReplaceAllString(s, "[ImageBase64: <data_transmitted>]")
	return regexp.MustCompile(`data:image/[a-zA-Z]+;base64,[A-Za-z0-9+/=\s]{20,}`).ReplaceAllString(s, "<base64_data_omitted>")
}

func scrubSummary(s string) string {
	s = scrubSummaryText(s)
	if len(s) > 4000 {
		return s[:4000] + "..."
	}
	return s
}
