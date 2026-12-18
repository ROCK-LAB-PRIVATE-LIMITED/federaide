package react

import (
	"context"
	"slices"
	"strings"

	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/contractor"
	"github.com/rock-lab/fedlite/internal/i18n"
	"github.com/rock-lab/fedlite/internal/llm"
)

func (r *Runner) ForIncomingDispatch(peer string) *Runner {
	scoped := *r
	scoped.incomingDispatch, scoped.dispatchPeer = true, peer
	return &scoped
}

func (r *Runner) incomingDispatchToolNames() []string {
	policy, err := r.keystore.IncomingDispatchPolicy(r.paths.TeamDir(), r.dispatchPeer)
	if err != nil || r.dispatchPeer == "" {
		return nil
	}
	return slices.DeleteFunc(policy.Tools, func(name string) bool {
		if !strings.HasPrefix(name, contractor.Prefix) {
			return false
		}
		profile, ok := config.Contractor(name)
		if !ok || profile.Folder == "" {
			return true
		}
		folder, err := contractor.ResolveFolder(profile.Folder, "")
		return err != nil || policy.Contractors[name] != profile.Fingerprint(folder)
	})
}

func incomingDispatchAgent(agent config.AgentConfig, allowed []string) config.AgentConfig {
	agent.EnabledTools = slices.Clone(allowed)
	agent.DisabledTools = nil
	agent.AllowedMCPTools = nil
	agent.DisableAllTools = false
	return agent
}

func (r *Runner) incomingDispatchRegistry(agent config.AgentConfig) *ToolRegistry {
	allowed := r.incomingDispatchToolNames()
	if len(allowed) == 0 {
		return &ToolRegistry{keystore: r.keystore, team: r.paths.TeamDir()}
	}
	// Use a separate tool profile. Privileged calls keep their usual confirmation
	// in the dispatch chat, regardless of the foreground mode.
	terminal := TerminalRuntime{ContractorNotify: r.terminalRuntime.ContractorNotify, AuthorizeTool: func(name string) bool {
		return slices.Contains(r.incomingDispatchToolNames(), name)
	}}
	reg := BuildToolRegistry(r.paths, r.keystore, r.client, r.pacer, r.mem, incomingDispatchAgent(agent, allowed),
		ModeSemiAuto, r.mcpMgr, r.db, r.sm, r.am, r.hooks, terminal)
	r.restrictIncomingDispatch(reg, allowed)
	return reg
}

func (r *Runner) restrictIncomingDispatch(reg *ToolRegistry, allowed []string) {
	reg.llmDefs = slices.DeleteFunc(reg.llmDefs, func(def llm.ToolDefinition) bool {
		return !slices.Contains(allowed, def.Function.Name)
	})
	for name, entry := range reg.entries {
		if !entry.BoundToLLM || !slices.Contains(allowed, name) {
			delete(reg.entries, name)
			continue
		}
		execute := entry.Execute
		entry.Execute = func(ctx context.Context, args map[string]any) string {
			if ctx.Err() == nil && slices.Contains(r.incomingDispatchToolNames(), name) {
				return execute(ctx, args)
			}
			return i18n.T("dispatch_policy_denied", "This tool is disabled for the sending team.")
		}
		reg.entries[name] = entry
	}
}

// Internal built-ins that are also selectable in the incoming dispatch editor.
func AdditionalDispatchToolNames() []string {
	return []string{"get_toolresult", "set_toolresult", "get_user_clarification", "update_core_memory", "save_skill",
		"read_skill", "delete_passive_skill", "list_skills", "distill_journey", "mark_quagmire", "search_episodic_memory",
		"retrieve_episodic_memory", "update_inner_life"}
}
