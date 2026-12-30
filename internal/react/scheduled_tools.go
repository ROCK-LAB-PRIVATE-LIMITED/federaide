package react

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/rock-lab/fedlite/internal/activeskill"
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/contractor"
	"github.com/rock-lab/fedlite/internal/i18n"
	"github.com/rock-lab/fedlite/internal/llm"
	"github.com/rock-lab/fedlite/internal/mcp"
	"github.com/rock-lab/fedlite/internal/memory"
	"github.com/rock-lab/fedlite/internal/mesh"
	"github.com/rock-lab/fedlite/internal/tools"
)

func ScheduledToolNames() []string {
	return []string{"search_web", "read", "save_file", "edit_file", "renderpdf", "fetch_url", "get_user_clarification", "list_skills", "read_skill", commonSkillsTool, "send_team_dispatch", subagentToolName}
}

const scheduledSkillPrefix = "scheduled_skill_"

type ScheduledToolOption struct {
	ID, Label, Group  string
	Template, Inputs  string
	FixedArguments    bool
	OptionalArguments bool
}

func ScheduledToolOptions(paths *config.Paths, manager *mcp.Manager, agent string) []ScheduledToolOption {
	var options []ScheduledToolOption
	for _, name := range ScheduledToolNames() {
		if name == commonSkillsTool && len(config.LoadGlobalSettings().SkillRepositories) == 0 {
			continue
		}
		option := ScheduledToolOption{ID: name, Label: name}
		if name == "fetch_url" {
			option.OptionalArguments, option.Inputs = true, "url"
		}
		if name == "send_team_dispatch" {
			if len(mesh.PeerTeamNames(paths, "")) == 0 {
				continue
			}
			option.FixedArguments, option.Template, option.Inputs = true, `{"target_team":"","instruction":""}`, "target_team, instruction"
		}
		options = append(options, option)
	}
	for _, p := range config.Contractors() {
		options = append(options, ScheduledToolOption{ID: p.ToolName(), Label: p.Name, Group: i18n.T("contractors_heading", "Contractors"),
			Template: `{"prompt":""}`, Inputs: "prompt / allow_dynamic_prompt", FixedArguments: true})
	}
	library := activeskill.Library{Team: paths.TeamDir(), Agent: agent}
	for _, skill := range library.List() {
		template, _ := json.Marshal(skill.TestInput)
		options = append(options, ScheduledToolOption{ID: scheduledSkillPrefix + skill.Name, Label: skill.Name,
			Group:    i18n.T("active_skill_heading", "Active skills"),
			Template: string(template), Inputs: strings.Join(skill.ArgOrder, ", "), FixedArguments: true})
	}
	for _, tool := range manager.AllTools() {
		properties, _ := tool.Parameters["properties"].(map[string]any)
		var keys []string
		for key := range properties {
			keys = append(keys, key)
		}
		slices.Sort(keys)
		options = append(options, ScheduledToolOption{ID: tool.Name, Label: tool.RemoteName,
			Group: "MCP · " + tool.ServerName, Inputs: strings.Join(keys, ", "), FixedArguments: true})
	}
	return options
}

func ScheduledGrant(ctx context.Context, paths *config.Paths, manager *mcp.Manager, agent, name, arguments string) (config.ScheduleToolGrant, error) {
	args, err := decodeScheduledArguments(arguments)
	if err != nil {
		return config.ScheduleToolGrant{}, err
	}
	var fingerprint string
	switch {
	case name == "fetch_url":
		target, _ := args["url"].(string)
		u, err := url.Parse(target)
		if err != nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") || len(args) != 1 {
			return config.ScheduleToolGrant{}, invalidScheduledArguments()
		}
		fingerprint = fmt.Sprintf("%x", sha256.Sum256([]byte("fetch_url/v1")))
	case strings.HasPrefix(name, contractor.Prefix):
		if len(args) != 1 || (strings.TrimSpace(contractorArg(args, "prompt")) == "" && args["allow_dynamic_prompt"] != true) {
			return config.ScheduleToolGrant{}, invalidScheduledArguments()
		}
		p, ok := config.Contractor(name)
		if !ok {
			return config.ScheduleToolGrant{}, invalidScheduledArguments()
		}
		folder, err := scheduledContractorFolder(paths, p)
		if err != nil {
			return config.ScheduleToolGrant{}, err
		}
		fingerprint = p.Fingerprint(folder)
	case name == "send_team_dispatch":
		target, _ := args["target_team"].(string)
		instruction, _ := args["instruction"].(string)
		if len(args) != 2 || strings.TrimSpace(instruction) == "" {
			return config.ScheduleToolGrant{}, invalidScheduledArguments()
		}
		fingerprint, err = mesh.ScheduledDispatchFingerprint(paths, target)
		if err != nil {
			return config.ScheduleToolGrant{}, err
		}
	case strings.HasPrefix(name, scheduledSkillPrefix):
		lib := activeskill.Library{Team: paths.TeamDir(), Agent: agent}
		var err error
		fingerprint, err = lib.ScheduledFingerprint(ctx, strings.TrimPrefix(name, scheduledSkillPrefix))
		if err != nil {
			return config.ScheduleToolGrant{}, err
		}
	default:
		tool, pin, ok := manager.ScheduledTool(ctx, name)
		if !ok {
			return config.ScheduleToolGrant{}, invalidScheduledArguments()
		}
		raw, err := json.Marshal(tool.Parameters)
		if err != nil {
			return config.ScheduleToolGrant{}, err
		}
		var schema jsonschema.Schema
		if err := json.Unmarshal(raw, &schema); err != nil {
			return config.ScheduleToolGrant{}, err
		}
		resolved, err := schema.Resolve(nil)
		if err != nil || resolved.Validate(args) != nil {
			return config.ScheduleToolGrant{}, invalidScheduledArguments()
		}
		fingerprint = pin
	}
	canonical, err := json.Marshal(args)
	return config.ScheduleToolGrant{Fingerprint: fingerprint, Arguments: string(canonical)}, err
}

func decodeScheduledArguments(arguments string) (map[string]any, error) {
	if len(arguments) > 8192 || !json.Valid([]byte(arguments)) {
		return nil, invalidScheduledArguments()
	}
	decoder := json.NewDecoder(strings.NewReader(arguments))
	decoder.UseNumber()
	var args map[string]any
	if decoder.Decode(&args) != nil || args == nil {
		return nil, invalidScheduledArguments()
	}
	return args, nil
}

func invalidScheduledArguments() error {
	return errors.New(i18n.T("schedule_tool_invalid_args", "Enter a valid JSON object for this tool's approved arguments."))
}

func (r *Runner) permitsScheduledTool(ctx context.Context, name string) bool {
	if ctx.Err() != nil || !slices.Contains(r.scheduled.Tools, name) {
		return false
	}
	_, err := r.scheduledAgent()
	return err == nil
}

func (r *Runner) ForSchedule(schedule config.Schedule) *Runner {
	copy := *r
	copy.scheduled = &schedule
	return &copy
}

func (r *Runner) scheduledAgent() (config.AgentConfig, error) {
	denied := errors.New(i18n.T("schedule_permission_changed", "The scheduled job or its permissions changed."))
	saved, err := r.keystore.Schedules(r.paths.TeamDir())
	if err != nil {
		return config.AgentConfig{}, denied
	}
	current, ok := saved[r.scheduled.ID]
	if !ok || !current.Active || !current.SameDefinition(*r.scheduled) {
		return config.AgentConfig{}, denied
	}
	agent, ok := r.am.GetAgent(current.Agent)
	if !ok {
		return config.AgentConfig{}, denied
	}
	return agent, nil
}

func scheduleToolDefinition(name, description string, fields ...string) llm.ToolDefinition {
	props := make(map[string]any, len(fields))
	for _, field := range fields {
		props[field] = map[string]any{"type": "string"}
	}
	parameters := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	if len(fields) > 0 {
		parameters["required"] = fields
	}
	return llm.ToolDefinition{Type: "function", Function: llm.FunctionDefinition{
		Name: name, Description: description,
		Parameters: parameters,
	}}
}

func (r *Runner) scheduledRegistry() (*ToolRegistry, error) {
	agent, err := r.scheduledAgent()
	if err != nil {
		return nil, err
	}
	reg := &ToolRegistry{entries: map[string]ToolEntry{}, keystore: r.keystore, team: r.paths.TeamDir(), scheduled: true}
	var workers subagentGroup
	var toolSlot chan struct{}
	if slices.Contains(r.scheduled.Tools, subagentToolName) {
		toolSlot = make(chan struct{}, 1)
	}
	register := func(def llm.ToolDefinition, name string, exec func(context.Context, map[string]any) (string, error)) {
		reg.llmDefs = append(reg.llmDefs, def)
		reg.entries[def.Function.Name] = ToolEntry{Def: def, BoundToLLM: true, Execute: func(ctx context.Context, args map[string]any) string {
			if toolSlot != nil && name != subagentToolName {
				// Parallel workers share the job folder and its approval dialog.
				if !takeSubagentSlot(ctx, toolSlot) {
					return i18n.Tf("schedule_tool_failed", "Scheduled tool failed: %v", ctx.Err())
				}
				defer func() { <-toolSlot }()
			}
			if !r.permitsScheduledTool(ctx, name) {
				return i18n.T("schedule_permission_changed", "The scheduled job or its permissions changed.")
			}
			out, err := exec(ctx, args)
			if err != nil {
				return i18n.Tf("schedule_tool_failed", "Scheduled tool failed: %v", err)
			}
			return out
		}}
	}
	for _, name := range ScheduledToolNames() {
		if !slices.Contains(r.scheduled.Tools, name) {
			continue
		}
		var def llm.ToolDefinition
		var exec func(context.Context, map[string]any) (string, error)
		switch name {
		case subagentToolName:
			def = subagentDefinition()
			exec = func(ctx context.Context, args map[string]any) (string, error) {
				log := func(message string) {
					if r.hooks != nil {
						r.hooks.OnLog(agent.Name, message)
					}
				}
				return workers.dispatch(ctx, args, r.paths.WorkspaceDir(), agent, r.client, r.pacer, reg, r.hooks, log), nil
			}
		case "search_web":
			def = scheduleToolDefinition(name, i18n.T("schedule_tool_search", "Search the web using the given query."), "query")
			exec = func(ctx context.Context, args map[string]any) (string, error) {
				query, _ := args["query"].(string)
				return tools.SearchWeb(ctx, query, func(text string) {
					if r.hooks != nil {
						r.hooks.OnLog(agent.Name, text)
					}
				}), nil
			}
		case "fetch_url":
			if _, fixed := r.scheduled.ExternalTools[name]; fixed {
				continue
			}
			def = scheduleToolDefinition(name, i18n.T("schedule_tool_fetch_public", "Fetch a public HTTP or HTTPS URL without following redirects."), "url")
			exec = func(ctx context.Context, args map[string]any) (string, error) {
				target, ok := args["url"].(string)
				if !ok || len(args) != 1 || len(target) > 8192 {
					return "", invalidScheduledArguments()
				}
				return tools.FetchScheduledPublicURL(ctx, target), nil
			}
		case "read":
			def = scheduleToolDefinition(name, i18n.T("schedule_tool_read", "Read a UTF-8 text file using a relative path in the job folder."), "path")
			exec = func(_ context.Context, args map[string]any) (string, error) {
				path, _ := args["path"].(string)
				return r.paths.ScheduledTextFile(path, nil)
			}
		case "save_file":
			def = scheduleToolDefinition(name, i18n.T("schedule_tool_save", "Write text to a relative path in the job folder."), "filepath", "content")
			exec = func(_ context.Context, args map[string]any) (string, error) {
				path, _ := args["filepath"].(string)
				content, ok := args["content"].(string)
				if !ok {
					return "", errors.New(i18n.T("schedule_file_invalid", "The job requires a valid relative path and a regular text file."))
				}
				return r.paths.ScheduledTextFile(path, &content)
			}
		case "edit_file":
			def = scheduleToolDefinition(name, i18n.T("schedule_tool_edit", "Replace one exact text block in a file in the job folder."), "filepath", "search", "replace")
			exec = func(_ context.Context, args map[string]any) (string, error) {
				path, _ := args["filepath"].(string)
				search, _ := args["search"].(string)
				replacement, ok := args["replace"].(string)
				current, err := r.paths.ScheduledTextFile(path, nil)
				if err != nil {
					return "", err
				}
				if !ok || search == "" || strings.Count(current, search) != 1 {
					return "", errors.New(i18n.T("schedule_edit_match", "The edit must match exactly one block of text."))
				}
				current = strings.Replace(current, search, replacement, 1)
				return r.paths.ScheduledTextFile(path, &current)
			}
		case "renderpdf":
			def = scheduleToolDefinition(name, i18n.T("schedule_tool_pdf", "Render inline Markdown to a PDF in the job folder."), "markdown", "output_path")
			exec = r.renderScheduledPDF
		case "get_user_clarification":
			def = scheduleToolDefinition(name, i18n.T("schedule_tool_ask", "Ask the user a question in this scheduled chat."), "question")
			exec = func(ctx context.Context, args map[string]any) (string, error) {
				question, _ := args["question"].(string)
				if r.hooks == nil || strings.TrimSpace(question) == "" || len(question) > 8192 {
					return "", invalidScheduledArguments()
				}
				return r.hooks.RequestClarification(ctx, agent.Name, question, nil), ctx.Err()
			}
		case "list_skills":
			def = scheduleToolDefinition(name, i18n.T("list_active_and_passive_skills", "List the active agent's executable skills and playbooks"))
			exec = func(_ context.Context, _ map[string]any) (string, error) {
				return memory.AgentSkills(r.paths, agent), nil
			}
		case "read_skill":
			def = scheduleToolDefinition(name, i18n.T("schedule_tool_read_skill", "Read a named playbook or skill definition from this agent's library."), "skill_name")
			exec = func(_ context.Context, args map[string]any) (string, error) {
				name, _ := args["skill_name"].(string)
				if agent.LocalSkills && memory.IsLocalSkill(name) {
					return memory.ReadLocalSkill(r.paths, agent, name), nil
				}
				return r.readScheduledSkill(agent.Name, name)
			}
		case commonSkillsTool:
			def = commonSkillsDefinition()
			exec = func(ctx context.Context, args map[string]any) (string, error) {
				return searchCommonSkills(ctx, args), nil
			}
		default:
			continue // Fixed-argument tools are registered from approved grants below.
		}
		register(def, name, exec)
	}
	for _, name := range r.scheduled.Tools {
		grant, ok := r.scheduled.ExternalTools[name]
		if !ok || reg.entries[name].BoundToLLM {
			continue
		}
		if strings.HasPrefix(name, contractor.Prefix) {
			r.registerScheduledContractor(register, agent, name, grant)
			continue
		}
		if name != "fetch_url" && name != "send_team_dispatch" && !strings.HasPrefix(name, scheduledSkillPrefix) && !strings.HasPrefix(name, config.MCPToolPrefix) {
			continue
		}
		def := scheduleToolDefinition(scheduledToolModelName(name), name+" · "+i18n.T("schedule_tool_fixed", "Run this tool with the arguments approved for this scheduled job."))
		register(def, name, func(ctx context.Context, supplied map[string]any) (string, error) {
			if len(supplied) != 0 {
				return "", invalidScheduledArguments()
			}
			return r.runScheduledGrant(ctx, agent.Name, name, grant)
		})
	}
	return reg, nil
}

func scheduledToolModelName(name string) string {
	if len(name) <= 64 {
		return name
	}
	hash := sha256.Sum256([]byte(name))
	return fmt.Sprintf("%s_%x", name[:39], hash[:12])
}

func (r *Runner) runScheduledGrant(ctx context.Context, agent, name string, grant config.ScheduleToolGrant) (string, error) {
	args, err := decodeScheduledArguments(grant.Arguments)
	if err != nil {
		return "", err
	}
	switch {
	case name == "fetch_url":
		current, err := ScheduledGrant(ctx, r.paths, r.mcpMgr, agent, name, grant.Arguments)
		if err != nil || current != grant {
			return "", invalidScheduledArguments()
		}
		return tools.FetchScheduledURL(ctx, args["url"].(string)), nil
	case name == "send_team_dispatch":
		current, err := ScheduledGrant(ctx, r.paths, r.mcpMgr, agent, name, grant.Arguments)
		if err != nil || current != grant || !r.permitsScheduledTool(ctx, name) {
			return "", invalidScheduledArguments()
		}
		return mesh.SendScheduledDispatch(r.paths, r.keystore, args["target_team"].(string), args["instruction"].(string), grant.Fingerprint, func() bool {
			return r.permitsScheduledTool(ctx, name)
		}), nil
	case strings.HasPrefix(name, scheduledSkillPrefix):
		lib := activeskill.Library{Team: r.paths.TeamDir(), Workspace: r.paths.WorkspaceDir(), Agent: agent, Keys: r.keystore}
		skill := strings.TrimPrefix(name, scheduledSkillPrefix)
		return lib.ExecuteScheduled(ctx, skill, grant.Fingerprint, args, func() bool {
			return r.permitsScheduledTool(ctx, name)
		})
	default:
		tool, pin, ok := r.mcpMgr.ScheduledTool(ctx, name)
		if !ok || pin != grant.Fingerprint || !r.permitsScheduledTool(ctx, name) {
			return "", errors.New(i18n.T("schedule_external_changed", "The approved tool changed. Open the schedule and approve it again."))
		}
		return tool.Call(ctx, args), nil
	}
}

func (r *Runner) readScheduledSkill(agent, name string) (string, error) {
	if !filepath.IsLocal(name) || filepath.Base(name) != name || name == "." {
		return "", invalidScheduledArguments()
	}
	lib := activeskill.Library{Team: r.paths.TeamDir(), Agent: agent}
	if description, ok := lib.Describe(name); ok {
		return description, nil
	}
	root, err := os.OpenRoot(filepath.Join(r.paths.AgentsDir(), "skills", config.SafeAgentName(agent)))
	if err != nil {
		return "", err
	}
	defer root.Close()
	for _, ext := range []string{".md", ".json"} {
		filename := name + ext
		info, err := root.Lstat(filename)
		if err != nil || !info.Mode().IsRegular() || info.Size() > 65536 {
			continue
		}
		file, err := root.Open(filename)
		if err != nil {
			return "", err
		}
		defer file.Close()
		b, err := io.ReadAll(io.LimitReader(file, 65537))
		if err != nil || len(b) > 65536 {
			return "", invalidScheduledArguments()
		}
		return string(b), nil
	}
	return "", invalidScheduledArguments()
}

func (r *Runner) renderScheduledPDF(ctx context.Context, args map[string]any) (string, error) {
	return renderScheduledPDF(ctx, r.paths, args, func() bool { return r.permitsScheduledTool(ctx, "renderpdf") })
}

func renderScheduledPDF(ctx context.Context, paths *config.Paths, args map[string]any, authorized func() bool) (string, error) {
	markdown, _ := args["markdown"].(string)
	output, _ := args["output_path"].(string)
	if markdown == "" || len(markdown) > 65536 || !filepath.IsLocal(output) || !strings.EqualFold(filepath.Ext(output), ".pdf") {
		return "", invalidScheduledArguments()
	}
	temp, err := os.MkdirTemp("", "fedlite-schedule-pdf-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(temp)
	result := tools.RenderMarkdownToPDF(ctx, temp, markdown, "", "report.pdf", "", nil, nil)
	file, err := os.Open(filepath.Join(temp, "report.pdf"))
	if err != nil {
		return "", errors.New(result)
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, (8<<20)+1))
	if err != nil || ctx.Err() != nil {
		return "", errors.Join(err, ctx.Err())
	}
	if !authorized() {
		return "", errors.New(i18n.T("schedule_permission_changed", "The scheduled job or its permissions changed."))
	}
	return paths.SaveScheduledPDF(output, data)
}
