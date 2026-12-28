package react

import (
	"context"
	"strings"
	"time"
	"unicode"

	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/i18n"
	"github.com/rock-lab/fedlite/internal/llm"
	"github.com/rock-lab/fedlite/internal/mcp"
)

const mcpProposalTool = "propose_mcp"

func registerMCPProposal(reg *ToolRegistry, hooks Hooks, mode OperatingMode, liveMode func() OperatingMode, agent config.AgentConfig, manager *mcp.Manager, client *llm.Client) {
	def := scheduleToolDefinition(mcpProposalTool,
		i18n.T("mcp_proposal_tool", "When the user explicitly requests an MCP addition or deletion, forward one exact server name for review. If the server needs credentials, leave known env or header values as empty strings, omit secrets from args and URLs, and submit the rest of the setup. After approval, ask the user to enter credentials privately in the MCP JSON editor before activation. Never ask for credentials in chat. This tool never shows you the installed config. A saved server remains disabled until the user activates it and enables its tools manually."), "operation", "server", "example")
	def.Function.Parameters["required"] = []string{"operation", "server"}
	def.Function.Parameters["properties"].(map[string]any)["operation"] = map[string]any{"type": "string", "enum": []string{"add", "delete"}}
	allowed := hooks != nil && liveMode != nil && reg.keystore != nil && manager != nil && mode != ModeFullAuto &&
		agent.ToolPermission(mcpProposalTool) != config.ToolDisabled
	reg.entries[mcpProposalTool] = ToolEntry{Def: def, BoundToLLM: allowed, Execute: func(ctx context.Context, args map[string]any) string {
		available := func() bool {
			return allowed && ctx.Err() == nil && liveMode() != ModeFullAuto && !reg.keystore.NeedsUnlock()
		}
		if !available() {
			return i18n.T("mcp_proposal_locked", "MCP proposals require an unlocked keyring and an interactive Safe or Semi-auto chat.")
		}
		action, _ := args["operation"].(string)
		name, _ := args["server"].(string)
		example, _ := args["example"].(string)
		example = strings.TrimSpace(example)
		invalid := i18n.T("mcp_proposal_invalid", "Provide one named MCP server and a credential-free example.")
		if name == "" || len(name) > 128 || strings.TrimSpace(name) != name ||
			strings.ContainsFunc(name, unicode.IsControl) || len(example) > 16000 {
			return invalid
		}

		var draft mcp.Proposal
		var err error
		review := map[string]any{"operation": action, "server": name}
		switch action {
		case "add":
			if example == "" {
				return invalid
			}
			filter, err := reg.keystore.ManagedSecretFilter(reg.team)
			if err != nil || filter.Contains(name) || filter.Contains(example) || mcp.ContainsCredentialValue(example) {
				return invalid
			}
			draft, err = mcp.PrepareAddition(name, example)
			if err != nil && client != nil && !strings.ContainsAny(example, "{}`") {
				draft, err = draftMCPAddition(ctx, client, agent, name, example)
			}
			if err != nil || filter.Contains(draft.Draft()) || mcp.ContainsCredentialValue(draft.Draft()) {
				return invalid
			}
			review["draft"] = draft.Draft()
			review["review"] = i18n.T("mcp_proposal_add_review", "Save this server disabled. Enter any required credentials privately in the MCP JSON editor. Then clear the disabled flag, refresh, and enable its tools for the agents you choose.")
		case "delete":
			if example != "" {
				return invalid
			}
			draft, err = manager.PrepareDeletion(reg.team, name)
			review["review"] = i18n.T("mcp_proposal_delete_review", "Remove this MCP server from the current team.")
		default:
			return invalid
		}

		notSaved := i18n.T("mcp_proposal_not_saved", "The MCP proposal was not saved.")
		if !available() {
			return notSaved
		}
		// Force an explicit approval even if another tool supplied its own
		// confirmation policy. The agent never receives the review response.
		reviewCtx := context.WithValue(ctx, confirmationPolicyKey{}, func() (bool, bool) { return available(), true })
		approved, _ := hooks.ConfirmToolExecution(reviewCtx, agent.Name, mcpProposalTool, review)
		if !approved || err != nil || !available() || manager.ApplyProposal(ctx, reg.team, draft) != nil {
			return notSaved
		}
		if action == "add" {
			return i18n.T("mcp_proposal_saved_disabled", "MCP server saved disabled. If credentials are required, ask the user to fill them in privately in the MCP JSON editor before activating the server and enabling its tools. Never ask for credential values in chat.")
		}
		return i18n.T("mcp_proposal_removed", "MCP server removed after user approval.")
	}}
	if allowed {
		reg.llmDefs = append(reg.llmDefs, def)
	}
}

func draftMCPAddition(ctx context.Context, client *llm.Client, agent config.AgentConfig, name, example string) (mcp.Proposal, error) {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	model, endpoint, auth := client.ResolveEndpoint(agent)
	reply, err := client.Invoke(ctx, llm.ChatRequest{
		TimeoutSeconds: agent.RequestTimeoutSeconds(),
		Model:          model, BaseURL: endpoint, APIKey: auth, MaxOutputTokens: 2000,
		Messages: []llm.Message{
			{Role: llm.RoleSystem, Content: mcp.SetupDraftInstructions + " Include exactly one server under the exact name supplied."},
			{Role: llm.RoleUser, Content: "Exact server name: " + name + "\nInstallation notes:\n" + example},
		},
	})
	if err != nil || reply.OutputLimitReached || len(reply.ToolCalls) != 0 {
		return mcp.PrepareAddition(name, "")
	}
	return mcp.PrepareAddition(name, reply.Content)
}
