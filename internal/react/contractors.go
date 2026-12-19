package react

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/contractor"
	"github.com/rock-lab/fedlite/internal/i18n"
	"github.com/rock-lab/fedlite/internal/llm"
	"github.com/rock-lab/fedlite/internal/tools"
)

var contractorJobs contractor.Manager

func contractorOwner(owner tools.TerminalOwner) contractor.Owner {
	return contractor.Owner{Team: owner.Team, Chat: owner.Conversation, Agent: owner.Agent, Worker: owner.Worker}
}

func CloseContractors(team, chat string, includeBackground bool) {
	contractorJobs.Close(func(owner contractor.Owner, background bool) bool {
		return (team == "" || owner.Team == team) && (chat == "" || owner.Chat == chat) && (includeBackground || !background)
	})
}

func StopContractors(team, chat string, includeBackground bool) {
	contractorJobs.Stop(func(owner contractor.Owner, background bool) bool {
		return owner.Team == team && owner.Chat == chat && (includeBackground || !background)
	})
}

func CloseContractorWorker(owner tools.TerminalOwner) {
	contractorJobs.Close(func(current contractor.Owner, background bool) bool {
		return current == contractorOwner(owner) && !background
	})
}

func contractorDefinition(name string, fixed bool) llm.ToolDefinition {
	def := scheduleToolDefinition(name, i18n.T("contractor_tool_desc", "Start a named contractor with start or background. Its job ID belongs to this chat. Use wait or resume without a prompt to rejoin a live job, status to inspect it, and output to retrieve more text. If can_resume is true, resume with a prompt starts a follow-up in the same harness session. If can_interject is true, interject sends guidance to an active turn. Minimize interjections and use them when the user explicitly asks to change the running work. Use ask_user with the pending request ID for approvals, secrets, and questions that require the user. Use input only for ordinary input the agent is allowed to answer."), "action")
	props := def.Function.Parameters["properties"].(map[string]any)
	actions := []string{"start", "background", "wait", "resume", "status", "input", "ask_user", "stop", "output"}
	if !fixed {
		actions = append(actions, "interject")
	}
	props["action"] = map[string]any{"type": "string", "enum": actions}
	for _, name := range []string{"job_id", "request_id", "input"} {
		props[name] = map[string]string{"type": "string"}
	}
	if !fixed {
		for _, name := range []string{"prompt", "folder"} {
			props[name] = map[string]string{"type": "string"}
		}
	}
	props["offset"] = map[string]any{"type": "integer", "minimum": 0, "description": i18n.T("contractor_offset_desc", "Number of lines to skip from the selected end. Use page.next_offset to continue.")}
	props["from"] = map[string]any{"type": "string", "enum": []string{"head", "tail"}}
	props["stream"] = map[string]any{"type": "string", "enum": []string{"output", "diagnostic"}}
	props["timeout_seconds"] = map[string]any{"type": "integer", "minimum": 1, "maximum": 300, "description": i18n.T("contractor_wait_desc", "Seconds to wait before returning the current job state.")}
	return def
}

func contractorArg(args map[string]any, name string) string {
	value, _ := args[name].(string)
	return value
}

func contractorMutates(args map[string]any) bool {
	action := contractorArg(args, "action")
	return action != "wait" && action != "status" && action != "ask_user" && action != "output" &&
		(action != "resume" || contractorArg(args, "prompt") != "")
}

func validateContractorArgs(args map[string]any) string {
	action := contractorArg(args, "action")
	allowed := map[string]bool{"action": true}
	switch action {
	case "start", "background":
		allowed["prompt"], allowed["folder"] = true, true
		if action == "start" {
			allowed["timeout_seconds"] = true
		}
		if strings.TrimSpace(contractorArg(args, "prompt")) == "" {
			return invalidContractorArgs()
		}
	case "wait", "resume", "interject", "status", "input", "ask_user", "stop", "output":
		allowed["job_id"] = true
		if contractorArg(args, "job_id") == "" {
			return invalidContractorArgs()
		}
		if action == "input" || action == "ask_user" {
			allowed["request_id"], allowed["timeout_seconds"] = true, true
			if contractorArg(args, "request_id") == "" {
				return invalidContractorArgs()
			}
		}
		if action == "input" {
			allowed["input"] = true
			if _, ok := args["input"].(string); !ok {
				return invalidContractorArgs()
			}
		}
		if action == "output" {
			allowed["offset"], allowed["stream"], allowed["from"] = true, true, true
			stream := contractorArg(args, "stream")
			if _, ok := outputOffset(args); !ok || !validOutputDirection(args) || (stream != "" && stream != "output" && stream != "diagnostic") {
				return invalidContractorArgs()
			}
		}
		if action == "wait" || action == "resume" || action == "interject" {
			allowed["timeout_seconds"] = true
		}
		if action == "resume" || action == "interject" {
			allowed["prompt"] = true
			if value, present := args["prompt"]; present {
				if text, ok := value.(string); !ok || strings.TrimSpace(text) == "" {
					return invalidContractorArgs()
				}
			} else if action == "interject" {
				return invalidContractorArgs()
			}
		}
	default:
		return invalidContractorArgs()
	}
	for name, value := range args {
		if !allowed[name] {
			return invalidContractorArgs()
		}
		if name != "timeout_seconds" && name != "offset" {
			if _, ok := value.(string); !ok {
				return invalidContractorArgs()
			}
		}
	}
	if duration, err := parseArgTimeout(args, "timeout_seconds", 15); err != nil || duration > 300*time.Second {
		return invalidContractorArgs()
	}
	return ""
}

func invalidContractorArgs() string {
	return i18n.T("contractor_invalid_args", "Provide valid arguments for the selected contractor action.")
}

func runContractor(ctx context.Context, profile contractor.Profile, owner tools.TerminalOwner, workspace string, ks *config.Keystore, hooks Hooks,
	args map[string]any, permit func(context.Context) bool, callback func(string, contractor.Event), liveYOLO func() bool) string {
	deny := func() string {
		return i18n.T("contractor_denied", "Contractor permission changed or the action was cancelled.")
	}
	fail := func(err error) string {
		return i18n.Tf("contractor_failed", "Contractor failed: %s", ks.RedactManagedText(owner.Team, err.Error()))
	}
	if !permit(ctx) {
		return deny()
	}
	action := contractorArg(args, "action")
	wait, _ := parseArgTimeout(args, "timeout_seconds", 15)
	caller := contractorOwner(owner)
	caller.Worker = tools.TerminalOwnerFrom(ctx).Worker
	var j *contractor.Job
	switch action {
	case "start", "background":
		folder := contractorArg(args, "folder")
		scope := profile.Folder
		if scope == "" {
			scope = workspace
		}
		folder, err := contractor.ResolveFolder(scope, folder)
		if err != nil {
			return fail(err)
		}
		bg := action == "background"
		if bg && callback == nil {
			return i18n.T("contractor_callback_unavailable", "Background callbacks are unavailable for this conversation.")
		}
		if !permit(ctx) {
			return deny()
		}
		var notify func(contractor.Event)
		if bg {
			notify = func(event contractor.Event) { callback(profile.ToolName(), event) }
		}
		j, err = contractorJobs.Start(ctx, profile, caller, folder, contractorArg(args, "prompt"), bg, notify)
		if err != nil {
			return fail(err)
		}
		if bg {
			return contractorResult(ks, owner.Team, j.Snapshot())
		}
	default:
		j = contractorJobs.Find(contractorArg(args, "job_id"), caller, profile)
		if j == nil {
			return i18n.T("contractor_job_missing", "No contractor job with that ID is available in this conversation.")
		}
		switch action {
		case "resume":
			if prompt := contractorArg(args, "prompt"); prompt != "" {
				var notify func(contractor.Event)
				if callback != nil {
					notify = func(event contractor.Event) { callback(profile.ToolName(), event) }
				}
				var err error
				j, err = contractorJobs.Resume(ctx, j, prompt, notify)
				if err != nil {
					return fail(err)
				}
			}
		case "interject":
			if err := j.Interject(ctx, contractorArg(args, "prompt")); err != nil {
				return fail(err)
			}
			return contractorResult(ks, owner.Team, j.Snapshot())
		case "stop":
			j.Stop()
		case "status":
			return contractorResult(ks, owner.Team, j.Snapshot())
		case "output":
			offset, _ := outputOffset(args)
			snapshot := j.Snapshot()
			page := contractorOutputPage(authorizedContractorResult(ks, owner.Team, snapshot), contractorArg(args, "stream"), outputDirection(args), offset, outputLinesPerEnd())
			return encodeContractorResult(page)
		case "input", "ask_user":
			request := j.Snapshot().Request
			if request == nil || request.ID != contractorArg(args, "request_id") {
				return i18n.T("contractor_request_missing", "This contractor request is no longer pending.")
			}
			if action == "input" && !request.NeedsUserDecision() {
				if err := j.Reply(request.ID, contractorArg(args, "input"), false, false); err != nil {
					return fail(err)
				}
			} else {
				if !handleContractorRequest(ctx, j, profile, owner, ks, hooks, request, permit, liveYOLO) {
					return contractorResult(ks, owner.Team, j.Snapshot())
				}
			}
		}
	}
	approvalMode := profile.EffectiveApprovalMode()
	for {
		result := j.Wait(ctx, wait)
		if result.Request == nil || action == "stop" || (approvalMode != contractor.ApprovalAsk && approvalMode != contractor.ApprovalYOLO) {
			return contractorResult(ks, owner.Team, result)
		}
		if !handleContractorRequest(ctx, j, profile, owner, ks, hooks, result.Request, permit, liveYOLO) {
			return contractorResult(ks, owner.Team, j.Snapshot())
		}
	}
}

func handleContractorRequest(ctx context.Context, j *contractor.Job, profile contractor.Profile, owner tools.TerminalOwner,
	ks *config.Keystore, hooks Hooks, request *contractor.Request, permit func(context.Context) bool, liveYOLO func() bool) bool {
	if !permit(ctx) {
		return false
	}
	release, ok := j.ClaimRequest(request.ID)
	if !ok {
		return false
	}
	defer release()

	if request.Kind == "approval" && !request.Secret && !request.UserOnly &&
		profile.EffectiveApprovalMode() == contractor.ApprovalYOLO && liveYOLO != nil && liveYOLO() {
		if err := j.Reply(request.ID, "", true, true); err != nil {
			return false
		}
		if hooks != nil {
			hooks.OnLog(owner.Agent, i18n.Tf("contractor_yolo_approved", "Approved contractor request %s in YOLO mode.", request.ID))
		}
		return true
	}
	if hooks == nil {
		return false
	}
	prompt := ks.RedactManagedText(owner.Team, cleanContractorText(request.Prompt))
	uiCtx, stop := context.WithCancel(ctx)
	defer stop()
	go func() {
		select {
		case <-j.Done():
			stop()
		case <-uiCtx.Done():
		}
	}()
	input, approve := "", false
	if request.Kind == "approval" {
		approve, _ = hooks.ConfirmToolExecution(uiCtx, owner.Agent, profile.ToolName(),
			map[string]any{"job_id": j.ID, "request": prompt, "approval_view": profile.EffectiveApprovalView()})
	} else {
		decision, text := hooks.RequestTerminalInput(uiCtx, owner.Agent, profile.Name, j.ID, prompt, request.Secret)
		if decision == "abort" && uiCtx.Err() == nil {
			j.Stop()
		}
		if decision != "send" {
			return false
		}
		input = text
	}
	return uiCtx.Err() == nil && permit(ctx) && j.Reply(request.ID, input, approve, true) == nil
}

func authorizedContractorResult(ks *config.Keystore, team string, result contractor.Snapshot) contractor.Snapshot {
	result.Output = ks.RedactManagedText(team, cleanContractorText(result.Output))
	result.Diagnostic = ks.RedactManagedText(team, cleanContractorText(result.Diagnostic))
	if result.Request != nil {
		req := *result.Request
		req.Prompt = ks.RedactManagedText(team, cleanContractorText(req.Prompt))
		if req.Kind == "approval" {
			req.Prompt = contractor.ApprovalPreview(req.Prompt)
		}

		result.Request = &req
	}
	return result
}

func contractorResult(ks *config.Keystore, team string, result contractor.Snapshot) string {
	return encodeContractorResult(authorizedContractorResult(ks, team, result))
}

func contractorOutputPage(s contractor.Snapshot, stream, from string, offset, n int) contractor.Snapshot {
	text := s.Output
	if stream == "diagnostic" {
		text = s.Diagnostic
	} else {
		stream = "output"
	}
	s.Output, s.Diagnostic, s.Request = "", "", nil
	page, start, next := outputLinePage(text, from, offset, n)
	s.Page = &contractor.OutputPage{Direction: from, Stream: stream, Offset: start, NextOffset: next}
	if stream == "diagnostic" {
		s.Diagnostic = page
	} else {
		s.Output = page
	}
	return s
}

func contractorModelResult(name, raw string) string {
	if !strings.HasPrefix(name, contractor.Prefix) {
		return raw
	}
	var result contractor.Snapshot
	if json.Unmarshal([]byte(raw), &result) != nil || result.ID == "" || result.State == "" || result.Page != nil {
		return raw
	}
	n := outputLinesPerEnd()
	result.Output = excerptOutputLines(result.Output, n)
	result.Diagnostic = excerptOutputLines(result.Diagnostic, n)
	if result.Request != nil {
		result.Request.Prompt = excerptOutputLines(result.Request.Prompt, n)
	}
	return encodeContractorResult(result)
}

func encodeContractorResult(result contractor.Snapshot) string {
	var data strings.Builder
	encoder := json.NewEncoder(&data)
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode(result)
	return strings.TrimSuffix(data.String(), "\n")
}

func cleanContractorText(text string) string {
	return strings.Map(func(r rune) rune {
		if r < 32 && r != '\n' && r != '\t' {
			return -1
		}
		if r >= 127 && r <= 159 {
			return -1
		}
		return r
	}, text)
}

func scheduledContractorFolder(paths *config.Paths, profile contractor.Profile) (string, error) {
	return contractor.ResolveFolder(paths.WorkspaceDir(), profile.Folder)
}

func (r *Runner) registerScheduledContractor(register func(llm.ToolDefinition, string, func(context.Context, map[string]any) (string, error)),
	agent config.AgentConfig, name string, grant config.ScheduleToolGrant) {
	profile, ok := config.Contractor(name)
	if !ok {
		return
	}
	folder, err := scheduledContractorFolder(r.paths, profile)
	if err != nil || profile.Fingerprint(folder) != grant.Fingerprint {
		return
	}
	fixed, err := decodeScheduledArguments(grant.Arguments)
	if err != nil {
		return
	}
	owner := tools.TerminalOwner{Team: r.paths.TeamDir(), Conversation: r.sm.CurrentSessionID(), Agent: agent.Name}
	permit := func(ctx context.Context) bool {
		current, err := ScheduledGrant(ctx, r.paths, r.mcpMgr, agent.Name, name, grant.Arguments)
		return err == nil && current == grant && r.sm.IsCurrent() && r.permitsScheduledTool(ctx, name)
	}
	dynamic := fixed["allow_dynamic_prompt"] == true
	def := contractorDefinition(name, !dynamic)
	delete(def.Function.Parameters["properties"].(map[string]any), "folder")
	register(def, name, func(ctx context.Context, args map[string]any) (string, error) {
		if _, ok := args["prompt"]; ok && !dynamic {
			return invalidContractorArgs(), nil
		}
		if _, ok := args["folder"]; ok {
			return invalidContractorArgs(), nil
		}
		action := contractorArg(args, "action")
		if action == "start" || action == "background" {
			clone := make(map[string]any, len(args)+2)
			for k, v := range args {
				clone[k] = v
			}
			if !dynamic {
				clone["prompt"] = fixed["prompt"]
			}
			clone["folder"] = folder
			args = clone
		}
		if reason := validateContractorArgs(args); reason != "" {
			return reason, nil
		}
		return runContractor(ctx, profile, owner, r.paths.WorkspaceDir(), r.keystore, r.hooks, args, permit, r.terminalRuntime.ContractorNotify, nil), nil
	})
}
