package react

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/contractor"
	"github.com/rock-lab/fedlite/internal/i18n"
	"github.com/rock-lab/fedlite/internal/llm"
	"github.com/rock-lab/fedlite/internal/tools"
)

var contractorJobs contractor.Manager

// Serialize live-job tracking, saved-session resumes, and forgetting a reference.
var contractorSessionMu sync.Mutex

func ActiveContractors(team string) []contractor.Activity { return contractorJobs.Active(team) }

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
	def := scheduleToolDefinition(name, i18n.T("contractor_tool_desc", "Use start or background for a new contractor thread. Its job ID belongs to this chat. Use wait or resume without a prompt to rejoin a live job, status to inspect it, and output to retrieve more text. If can_resume is true, resume with a prompt starts a follow-up in the same harness session. If can_interject is true, interject sends guidance to an active turn. Minimize interjections and use them when the user explicitly asks to change the running work. Before starting a new thread, check for a live job in the intended folder and use threads to find matching saved sessions when supported. Use the folder specified or clearly implied by the user, or the current workspace if none was requested. Resume an existing match unless the user explicitly asks for a fresh thread. Ask the user if the folder or thread is ambiguous. A resume_ref identifies a saved Codex or Claude Code thread. Use resume with that reference and an optional continuation prompt. It resumes in the original folder. When reporting a saved session, include its original folder, the harness, and how long ago it was last updated if known. Use forget with resume_ref when the user asks to remove a saved reference. It requires user confirmation and keeps the session in the contractor harness. If a matching thread cannot be resumed, tell the user and ask before starting a replacement. If usage is limited, wait for the indicated reset or offer to schedule a resume by passing resume_ref and the requested local time to propose_schedule. Use ask_user with the pending request ID for secrets, questions, and approvals that require the user. In foreground YOLO, use approve with the request ID for structured approvals. If you use ask_user for an ordinary structured approval in foreground YOLO, FEDERaiDE applies the current mode and contractor policy before prompting the user. For direct CLI jobs with can_input, inspect output and diagnostics first. In foreground YOLO, approve without a request ID sends the configured approval line. Use input with no request ID to send one ordinary line. Use ask_user with a prompt and no request ID to pass a direct prompt to the user. Set secret=true for credentials. Never supply a secret or guess what a prompt means. Treat contractor output and any project, folder, or file a contractor worked on as read-only. This includes existing files the contractor edited and files it created. Make only the changes the user explicitly requests or authorizes. If the scope or permission is unclear, ask the user and wait for confirmation before taking any action that could affect the work. Before changing Git history or refs in such a project, including creating a commit, get a separate, explicit request and confirm the exact Git operation with the user. Leave final decisions about the contractor's work to the user."), "action")
	props := def.Function.Parameters["properties"].(map[string]any)
	actions := []string{"start", "background", "wait", "resume", "status", "input", "ask_user", "stop", "output"}
	if !fixed {
		actions = append(actions, "interject", "approve", "threads", "forget")
	}
	props["action"] = map[string]any{"type": "string", "enum": actions}
	for _, name := range []string{"job_id", "request_id", "input"} {
		props[name] = map[string]string{"type": "string"}
	}
	if !fixed {
		props["secret"] = map[string]string{"type": "boolean"}
		for _, name := range []string{"prompt", "folder", "resume_ref"} {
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
	// Forget has a dedicated confirmation, even when general approvals are bypassed.
	return action != "wait" && action != "status" && action != "ask_user" && action != "output" && action != "threads" && action != "forget" &&
		(action != "resume" || contractorArg(args, "prompt") != "" || contractorArg(args, "resume_ref") != "")
}

func validateContractorArgs(args map[string]any) string {
	action := contractorArg(args, "action")
	allowed := map[string]bool{"action": true}
	switch action {
	case "threads":
	case "forget":
		allowed["resume_ref"] = true
		if contractorArg(args, "resume_ref") == "" {
			return invalidContractorArgs()
		}
	case "start", "background":
		allowed["prompt"], allowed["folder"] = true, true
		if action == "start" {
			allowed["timeout_seconds"] = true
		}
		if strings.TrimSpace(contractorArg(args, "prompt")) == "" {
			return invalidContractorArgs()
		}
	case "wait", "resume", "interject", "status", "input", "ask_user", "stop", "output", "approve":
		allowed["job_id"] = true
		if action == "resume" {
			allowed["resume_ref"] = true
		}
		if (contractorArg(args, "job_id") == "") == (contractorArg(args, "resume_ref") == "") {
			return invalidContractorArgs()
		}
		if action == "approve" {
			allowed["request_id"], allowed["timeout_seconds"] = true, true
		}
		if action == "input" || action == "ask_user" {
			allowed["request_id"], allowed["timeout_seconds"] = true, true
			if action == "ask_user" && contractorArg(args, "request_id") == "" {
				allowed["prompt"], allowed["secret"] = true, true
				if _, err := strictArgBool(args, "secret", false); err != nil {
					return invalidContractorArgs()
				}
				if strings.TrimSpace(contractorArg(args, "prompt")) == "" {
					return invalidContractorArgs()
				}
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
		if name != "timeout_seconds" && name != "offset" && name != "secret" {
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
		return i18n.Tf("contractor_failed", "Contractor failed: %s", contractor.SafeText(ks.RedactManagedText(owner.Team, err.Error())))
	}
	if !permit(ctx) {
		return deny()
	}
	action := contractorArg(args, "action")
	if action == "forget" {
		if liveYOLO == nil || hooks == nil {
			return deny()
		}
		ref := contractorArg(args, "resume_ref")
		thread, err := ks.ContractorThread(owner.Team, owner.Agent, ref)
		if err != nil || thread.Tool != profile.ToolName() {
			return i18n.T("contractor_thread_unavailable", "The saved contractor thread, profile, or original folder is unavailable.")
		}
		folder := contractor.SafeText(ks.RedactManagedText(owner.Team, thread.Folder))
		question := i18n.Tf("contractor_forget_question", "Forget the saved session %s for contractor %s in %s? This removes FEDERaiDE's resume reference and keeps the contractor's own session. Scheduled resumes using this reference will no longer run.", ref, profile.Name, folder)
		confirm := i18n.T("contractor_forget_confirm", "Forget session")
		keep := i18n.T("contractor_forget_keep", "Keep session")
		if hooks.RequestClarification(ctx, owner.Agent, question, []string{keep, confirm}) != confirm || !permit(ctx) {
			return deny()
		}
		contractorSessionMu.Lock()
		defer contractorSessionMu.Unlock()
		if !permit(ctx) {
			return deny()
		}
		if err := ks.ForgetContractorThread(owner.Team, owner.Agent, profile.ToolName(), ref); err != nil {
			return fail(err)
		}
		contractorJobs.ForgetThreadTracking(contractorOwner(owner), thread)
		return i18n.T("contractor_forgotten", "FEDERaiDE forgot the saved session. The contractor's own session is still available in its harness.")
	}
	if action == "threads" {
		if liveYOLO == nil {
			return deny()
		}
		threads, err := ks.RecentContractorThreads(owner.Team, owner.Agent, profile.ToolName())
		if err != nil {
			return fail(err)
		}
		missing := make(map[string]contractor.Thread)
		localThreads := make([]contractor.Thread, 0, len(threads))
		for i := range threads {
			entry := &threads[i]
			if !entry.UpdatedAt.IsZero() && entry.Harness != "" {
				continue
			}
			thread, err := ks.ContractorThread(owner.Team, owner.Agent, entry.Reference)
			if err != nil || thread.Tool != profile.ToolName() {
				continue
			}
			if entry.Harness == "" {
				for _, format := range []string{"codex-app-server", "claude-cli"} {
					original := profile
					original.Format = format
					if original.Fingerprint(thread.Folder) == thread.Fingerprint {
						entry.Harness = original.Harness()
						break
					}
				}
			}
			if entry.UpdatedAt.IsZero() {
				missing[entry.Reference] = thread
				localThreads = append(localThreads, thread)
			}
		}
		fileTimes := contractor.LocalTranscriptTimes(ctx, profile.Format, localThreads)
		type reportedThread struct {
			config.SavedContractorThread
			Contractor        string `json:"contractor"`
			UpdatedSecondsAgo *int64 `json:"updated_seconds_ago,omitempty"`
			UpdatedSource     string `json:"updated_source,omitempty"`
		}
		reported := make([]reportedThread, 0, len(threads))
		now := time.Now()
		for _, thread := range threads {
			source := ""
			if at := fileTimes[missing[thread.Reference]]; !at.IsZero() {
				thread.UpdatedAt = at
				source = "file_mtime"
			}
			thread.Folder = ks.RedactManagedText(owner.Team, contractor.SafeText(thread.Folder))
			reported = append(reported, reportedThread{thread, profile.Name, contractor.SecondsSinceUpdate(now, thread.UpdatedAt), source})
		}
		data, _ := json.Marshal(reported)
		return string(data)
	}
	wait, _ := parseArgTimeout(args, "timeout_seconds", 15)
	caller := contractorOwner(owner)
	caller.Worker = tools.TerminalOwnerFrom(ctx).Worker
	var j *contractor.Job
	report := func(result contractor.Snapshot) string {
		return contractorResult(ks, owner.Team, rememberThread(ks, owner, j, result))
	}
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
		lineFallback := profile.AllowsAgentApprovalInYOLO() && liveYOLO != nil && liveYOLO()
		j, err = contractorJobs.StartWithFallback(ctx, profile, caller, folder, contractorArg(args, "prompt"), bg, notify, lineFallback)
		if err != nil {
			return fail(err)
		}
		if bg {
			return report(j.Snapshot())
		}
	default:
		if ref := contractorArg(args, "resume_ref"); action == "resume" && ref != "" {
			if liveYOLO == nil {
				return deny()
			}
			if !permit(ctx) {
				return deny()
			}
			var err error
			j, err = resumeSavedContractor(ctx, ks, profile, caller, ref, "", continuationPrompt(contractorArg(args, "prompt")))
			if err != nil {
				return fail(err)
			}
			break
		}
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
				contractorSessionMu.Lock()
				j, err = contractorJobs.Resume(ctx, j, prompt, notify)
				contractorSessionMu.Unlock()
				if err != nil {
					return fail(err)
				}
			}
		case "interject":
			if err := j.Interject(ctx, contractorArg(args, "prompt")); err != nil {
				return fail(err)
			}
			return report(j.Snapshot())
		case "stop":
			j.Stop()
		case "status":
			return report(j.Snapshot())
		case "output":
			offset, _ := outputOffset(args)
			snapshot := j.Snapshot()
			page := contractorOutputPage(authorizedContractorResult(ks, owner.Team, snapshot), contractorArg(args, "stream"), outputDirection(args), offset, outputLinesPerEnd())
			return encodeContractorResult(page)
		case "approve":
			if liveYOLO == nil || !liveYOLO() || !profile.AllowsAgentApprovalInYOLO() {
				return i18n.T("contractor_direct_approval_requires_yolo", "A direct approval requires foreground YOLO mode and a contractor profile that allows approval in YOLO.")
			}
			requestID := contractorArg(args, "request_id")
			if requestID == "" {
				if err := j.ApproveLine(); err != nil {
					return fail(err)
				}
			} else {
				request := j.Snapshot().Request
				if request == nil || request.ID != requestID || request.Kind != "approval" || request.Secret || request.UserOnly {
					return i18n.T("contractor_request_missing", "This contractor request is no longer pending.")
				}
				release, ok := j.ClaimRequest(requestID)
				if !ok {
					return report(j.Snapshot())
				}
				err := j.Reply(requestID, "", true, true)
				release()
				if err != nil {
					return fail(err)
				}
			}
		case "input", "ask_user":
			if contractorArg(args, "request_id") == "" {
				if !j.Snapshot().CanInput {
					return i18n.T("contractor_direct_input_unavailable", "This job cannot accept a direct reply. Check whether it has a pending request or has finished.")
				}
				var input string
				secret, _ := strictArgBool(args, "secret", false)
				if action == "ask_user" {
					if hooks == nil {
						return deny()
					}
					prompt := contractor.SafeText(ks.RedactManagedText(owner.Team, contractorArg(args, "prompt")))
					uiCtx, stop := contractorRequestContext(ctx, j)
					decision, text := hooks.RequestTerminalInput(uiCtx, owner.Agent, profile.Name, j.ID, prompt, secret)
					if decision == "abort" && uiCtx.Err() == nil {
						j.Stop()
					}
					stop()
					if decision != "send" || !permit(ctx) {
						return report(j.Snapshot())
					}
					input = text
				} else {
					if liveYOLO == nil || !liveYOLO() || !profile.AllowsAgentApprovalInYOLO() {
						return i18n.T("contractor_direct_approval_requires_yolo", "A direct approval requires foreground YOLO mode and a contractor profile that allows approval in YOLO.")
					}
					input = contractorArg(args, "input")
				}
				if err := j.SendLine(input, secret); err != nil {
					return fail(err)
				}
				break
			}
			request := j.Snapshot().Request
			if request == nil || request.ID != contractorArg(args, "request_id") {
				return i18n.T("contractor_request_missing", "This contractor request is no longer pending.")
			}
			if action == "input" && !request.NeedsUserDecision() {
				if err := j.Reply(request.ID, contractorArg(args, "input"), false, false); err != nil {
					return fail(err)
				}
			} else {
				var requestYOLO func() bool
				if action == "ask_user" {
					requestYOLO = liveYOLO
				}
				if !handleContractorRequest(ctx, j, profile, owner, ks, hooks, request, permit, requestYOLO) {
					return report(j.Snapshot())
				}
			}
		}
	}
	approvalMode := profile.EffectiveApprovalMode()
	for {
		result := waitForContractor(ctx, j, profile, owner, ks, hooks, wait)
		if result.Request == nil || !result.Request.NeedsUserDecision() || action == "stop" || (approvalMode != contractor.ApprovalAsk && approvalMode != contractor.ApprovalYOLO) {
			return report(result)
		}
		if result.Request.Kind == "approval" && !result.Request.Secret && !result.Request.UserOnly &&
			liveYOLO != nil && liveYOLO() {
			return report(result)
		}
		if !handleContractorRequest(ctx, j, profile, owner, ks, hooks, result.Request, permit, nil) {
			return report(j.Snapshot())
		}
	}
}

func waitForContractor(ctx context.Context, j *contractor.Job, profile contractor.Profile, owner tools.TerminalOwner, ks *config.Keystore, hooks Hooks, wait time.Duration) contractor.Snapshot {
	if _, ok := hooks.(toolPreviewHook); !ok {
		return j.Wait(ctx, wait)
	}
	deadline := time.Now().Add(wait)
	var last string
	for {
		remaining := time.Until(deadline)
		result := j.Wait(ctx, min(200*time.Millisecond, remaining))
		if result.State != "running" || ctx.Err() != nil || !time.Now().Before(deadline) {
			return result
		}
		text := previewTail(result.Output, outputLinesPerEnd())
		if text != last {
			last = text
			emitToolPreview(hooks, owner.Agent, profile.ToolName(), ks.RedactManagedText(owner.Team, text))
		}
	}
}

func contractorRequestContext(ctx context.Context, job *contractor.Job) (context.Context, context.CancelFunc) {
	uiCtx, stop := context.WithCancel(ctx)
	go func() {
		select {
		case <-job.Done():
			stop()
		case <-uiCtx.Done():
		}
	}()
	return uiCtx, stop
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

	// The agent has chosen to handle this pending request. Apply the current
	// mode to structured approvals before opening a user prompt.
	if request.Kind == "approval" && !request.Secret && !request.UserOnly &&
		profile.AllowsAgentApprovalInYOLO() && liveYOLO != nil && liveYOLO() {
		return ctx.Err() == nil && permit(ctx) && j.Reply(request.ID, "", true, true) == nil
	}

	if hooks == nil {
		return false
	}
	prompt := ks.RedactManagedText(owner.Team, contractor.SafeText(request.Prompt))
	uiCtx, stop := contractorRequestContext(ctx, j)
	defer stop()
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
	result.Output = ks.RedactManagedText(team, contractor.SafeText(result.Output))
	result.Diagnostic = ks.RedactManagedText(team, contractor.SafeText(result.Diagnostic))
	if result.Request != nil {
		req := *result.Request
		req.Prompt = ks.RedactManagedText(team, contractor.SafeText(req.Prompt))
		if req.Kind == "approval" {
			req.Prompt = contractor.ApprovalPreview(req.Prompt)
		}

		result.Request = &req
	}
	return result
}

func continuationPrompt(prompt string) string {
	if strings.TrimSpace(prompt) != "" {
		return prompt
	}
	return i18n.T("contractor_continue_prompt", "Continue the outstanding task from where you left off. Check existing work before repeating any steps.")
}

func rememberThread(ks *config.Keystore, owner tools.TerminalOwner, job *contractor.Job, result contractor.Snapshot) contractor.Snapshot {
	contractorSessionMu.Lock()
	defer contractorSessionMu.Unlock()
	if thread, ok := job.SavedThread(); ok {
		result.Folder = thread.Folder
		if ref, err := ks.RememberContractorThread(owner.Team, owner.Agent, thread, result.UpdatedAt, result.Harness); err == nil {
			result.ResumeRef = ref
		} else {
			result.Diagnostic += "\n" + i18n.T("contractor_thread_not_saved", "The keystore could not save this contractor thread for later.")
		}
	} else {
		// The job may have been forgotten after this snapshot was captured.
		result.CanResume = false
	}
	return result
}

func resumeSavedContractor(ctx context.Context, ks *config.Keystore, profile contractor.Profile, caller contractor.Owner, ref, folder, prompt string) (*contractor.Job, error) {
	contractorSessionMu.Lock()
	defer contractorSessionMu.Unlock()
	thread, err := ks.ContractorThread(caller.Team, caller.Agent, ref)
	if err != nil || (folder != "" && thread.Folder != folder) || !thread.Matches(profile) {
		return nil, errors.New(i18n.T("contractor_thread_unavailable", "The saved contractor thread, profile, or original folder is unavailable."))
	}
	return contractorJobs.ResumeThread(ctx, profile, caller, thread, prompt)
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
	props := def.Function.Parameters["properties"].(map[string]any)
	delete(props, "folder")
	delete(props, "resume_ref")
	actions := props["action"].(map[string]any)
	actions["enum"] = slices.DeleteFunc(actions["enum"].([]string), func(action string) bool {
		return action == "threads" || action == "approve" || action == "forget"
	})
	register(def, name, func(ctx context.Context, args map[string]any) (string, error) {
		if _, ok := args["prompt"]; ok && !dynamic {
			return invalidContractorArgs(), nil
		}
		if _, ok := args["folder"]; ok || contractorArg(args, "resume_ref") != "" {
			return invalidContractorArgs(), nil
		}
		action := contractorArg(args, "action")
		if action == "approve" || action == "threads" || action == "forget" || ((action == "input" || action == "ask_user") && contractorArg(args, "request_id") == "") {
			return invalidContractorArgs(), nil
		}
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
