package contractor

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rock-lab/fedlite/internal/i18n"
)

var errPermissionUnavailable = errors.New("Permission required and could not be surfaced.")

type rpcMessage struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  json.RawMessage `json:"error,omitempty"`
}

func (j *Job) codexServer(ctx context.Context, stdin io.Writer, stdout io.Reader, prompt string, notify func(Event)) error {
	enc := json.NewEncoder(stdin)
	reader := bufio.NewReader(stdout)
	var writeMu sync.Mutex
	write := func(value any) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		return enc.Encode(value)
	}
	send := func(method string, id int, params any) error {
		message := map[string]any{"method": method}
		if id != 0 {
			message["id"] = id
		}
		if params != nil {
			message["params"] = params
		}
		return write(message)
	}
	if err := send("initialize", 1, map[string]any{"clientInfo": map[string]string{"name": "fedlite", "title": "FEDERaiDE Contractors", "version": "1"},
		"capabilities": map[string]bool{"experimentalApi": true}}); err != nil {
		return err
	}
	var threadID, turnID string
	var turnLimited bool
	var interjections sync.Map
	var nextID atomic.Int64
	nextID.Store(100)
	enableSteering := func() {
		if threadID == "" || turnID == "" {
			return
		}
		thread, turn := threadID, turnID
		j.setInterjection(func(callCtx context.Context, text string) error {
			id := int(nextID.Add(1))
			key := strconv.Itoa(id)
			ack := make(chan error, 1)
			interjections.Store(key, ack)
			defer interjections.Delete(key)
			if err := send("turn/steer", id, map[string]any{
				"threadId": thread, "expectedTurnId": turn, "input": nativePrompt(text),
			}); err != nil {
				return err
			}
			timer := time.NewTimer(5 * time.Second)
			defer timer.Stop()
			select {
			case <-timer.C:
				return errors.New(i18n.T("contractor_interject_timeout", "Codex did not acknowledge the interjection. Check status before retrying."))
			case err := <-ack:
				return err
			case <-callCtx.Done():
				return callCtx.Err()
			case <-ctx.Done():
				return ctx.Err()
			case <-j.Done():
				return errors.New(i18n.T("contractor_interject_turn_ended", "The turn ended before the interjection was acknowledged."))
			}
		})
	}
	defer j.setInterjection(nil)
	for {
		line, readErr := readProtocolLine(reader)
		if len(line) == 0 && readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			return readErr
		}
		var event rpcMessage
		if err := json.Unmarshal(line, &event); err != nil {
			return err
		}
		switch {
		case event.Method != "" && len(event.ID) != 0:
			if err := j.codexRequest(ctx, write, event, threadID, turnID, notify); err != nil {
				return err
			}
		case len(event.ID) != 0:
			if pending, ok := interjections.Load(string(event.ID)); ok {
				var err error
				if len(event.Error) != 0 && string(event.Error) != "null" {
					err = fmt.Errorf("Codex: %s", event.Error)
				}
				pending.(chan error) <- err
				continue
			}
			id := string(event.ID)
			if id != "1" && id != "2" && id != "3" {
				continue
			}
			if len(event.Error) != 0 && string(event.Error) != "null" {
				if codexUsageLimit(event.Error) {
					j.setUsageLimit(UsageLimit{}, string(event.Error))
					return nil
				}
				return fmt.Errorf("Codex rejected the request: %s", event.Error)
			}
			switch id {
			case "1":
				if err := send("initialized", 0, nil); err != nil {
					return err
				}
				method, params := "thread/start", map[string]any{"cwd": j.folder, "ephemeral": !j.resumableChat()}
				if j.resumeID != "" {
					method, params = "thread/resume", map[string]any{"threadId": j.resumeID, "cwd": j.folder}
				}
				if err := send(method, 2, params); err != nil {
					return err
				}
			case "2":
				var started struct{ Thread struct{ ID string } }
				if json.Unmarshal(event.Result, &started) != nil || started.Thread.ID == "" {
					return errors.New(i18n.T("contractor_error_codex_did_not_return_a_thread_id", "Codex did not return a thread ID"))
				}
				threadID = started.Thread.ID
				j.setSessionID(threadID)
				if err := send("turn/start", 3, map[string]any{"threadId": threadID, "input": nativePrompt(prompt)}); err != nil {
					return err
				}
			case "3":
				var started struct{ Turn struct{ ID string } }
				if json.Unmarshal(event.Result, &started) == nil && turnID == "" {
					turnID = started.Turn.ID
					enableSteering()
				}
			}
		default:
			var data struct {
				ThreadID string
				TurnID   string
				Turn     struct {
					ID, Status string
					Error      json.RawMessage
				}
				Item      struct{ Type, Text string }
				Delta     string
				Error     json.RawMessage
				WillRetry bool
			}
			if json.Unmarshal(event.Params, &data) != nil || threadID == "" || data.ThreadID != threadID {
				continue
			}
			switch event.Method {
			case "turn/started":
				if turnID == "" {
					turnID = data.Turn.ID
					enableSteering()
				}
			case "error":
				if data.TurnID == turnID && !data.WillRetry && codexUsageLimit(data.Error) {
					turnLimited = true
				}
			case "item/agentMessage/delta":
				if data.TurnID == turnID {
					j.mu.Lock()
					j.output.WriteString(data.Delta)
					j.mu.Unlock()
				}
			case "item/completed":
				if data.TurnID == turnID && data.Item.Type == "agentMessage" {
					j.setResult(data.Item.Text, "running")
				}
			case "turn/completed":
				if turnID != "" && data.Turn.ID == turnID {
					if data.Turn.Status != "completed" {
						if turnLimited || codexUsageLimit(data.Turn.Error) {
							j.setUsageLimit(UsageLimit{}, string(data.Turn.Error))
							return nil
						}
						return fmt.Errorf("Codex turn ended with status %q: %s", data.Turn.Status, data.Turn.Error)
					}
					j.setResult("", "result")
					return nil
				}
			}
		}
	}
	if turnLimited {
		j.setUsageLimit(UsageLimit{}, "")
		return nil
	}
	return errors.New(i18n.T("contractor_error_codex_closed_the_stream_before_the_turn_completed", "Codex closed the stream before the turn completed"))
}

func (j *Job) codexRequest(ctx context.Context, write func(any) error, event rpcMessage, threadID, turnID string, notify func(Event)) error {
	var data struct {
		ThreadID, TurnID, ConversationID string
		Permissions                      json.RawMessage
		Questions                        []struct {
			ID, Header, Question string
			IsSecret             bool
			Options              []struct{ Label, Description string }
		}
	}
	if err := json.Unmarshal(event.Params, &data); err != nil {
		return fmt.Errorf("%w %s", errPermissionUnavailable, i18n.Tf("contractor_codex_request_invalid", "Codex sent an invalid %s request.", event.Method))
	}
	legacy := event.Method == "execCommandApproval" || event.Method == "applyPatchApproval"
	matches := data.ThreadID == threadID && data.TurnID == turnID
	if legacy {
		matches = data.ConversationID == threadID
	}
	if event.Method == "mcpServer/elicitation/request" && data.TurnID == "" {
		matches = data.ThreadID == threadID
	}
	if threadID == "" || turnID == "" || !matches {
		return fmt.Errorf("%w %s", errPermissionUnavailable, i18n.Tf("contractor_codex_request_scope", "Codex request %s did not match this job’s active conversation and turn.", event.Method))
	}
	send := func(result any) error { return write(rpcMessage{ID: event.ID, Result: marshalResult(result)}) }
	requestID := string(event.ID)
	switch event.Method {
	case "item/commandExecution/requestApproval", "item/fileChange/requestApproval", "item/permissions/requestApproval", "execCommandApproval", "applyPatchApproval":
		response, err := j.requestAnswer(ctx, Request{ID: requestID, Kind: "approval", Prompt: event.Method + "\n" + string(event.Params)}, notify)
		if err != nil {
			return err
		}
		if event.Method == "item/permissions/requestApproval" {
			permissions := json.RawMessage("{}")
			if response.Approve && len(data.Permissions) != 0 {
				permissions = data.Permissions
			}
			return send(map[string]any{"permissions": permissions, "scope": "turn"})
		}
		if legacy {
			if response.Approve {
				return send(map[string]any{"decision": "approved"})
			}
			return send(map[string]any{"decision": map[string]any{"denied": map[string]string{"rejection": "Denied by user"}}})
		}
		decision := "decline"
		if response.Approve {
			decision = "accept"
		}
		return send(map[string]string{"decision": decision})
	case "mcpServer/elicitation/request":
		var request struct {
			Mode, Message, URL, ServerName string
			RequestedSchema                json.RawMessage
		}
		if err := json.Unmarshal(event.Params, &request); err != nil {
			return err
		}
		switch request.Mode {
		case "form", "openai/form":
			if len(request.RequestedSchema) == 0 {
				return errPermissionUnavailable
			}
			prompt := i18n.Tf("contractor_codex_form", "%s asks for input. Enter a JSON object matching the form, or send an empty answer to decline.\n%s\n%s", request.ServerName, request.Message, request.RequestedSchema)
			response, err := j.requestAnswer(ctx, Request{ID: requestID, Kind: "input", Prompt: prompt, UserOnly: true}, notify)
			if err != nil {
				return err
			}
			var content map[string]json.RawMessage
			if json.Unmarshal([]byte(response.Input), &content) != nil || content == nil {
				return send(map[string]any{"action": "decline"})
			}
			return send(map[string]any{"action": "accept", "content": content})
		case "url":
			destination, err := url.Parse(request.URL)
			if err != nil || destination.Scheme != "https" || destination.Hostname() == "" || destination.User != nil {
				return errPermissionUnavailable
			}
			prompt := i18n.Tf("contractor_codex_url", "%s requires a browser step. Review the address and complete the step in your browser before approving.\n%s\n%s", request.ServerName, request.Message, request.URL)
			response, err := j.requestAnswer(ctx, Request{ID: requestID, Kind: "approval", Prompt: prompt}, notify)
			if err != nil {
				return err
			}
			action := "decline"
			if response.Approve {
				action = "accept"
			}
			return send(map[string]any{"action": action})
		default:
			return fmt.Errorf("%w %s", errPermissionUnavailable, i18n.Tf("contractor_codex_request_unsupported", "FEDERaiDE cannot handle Codex request %s.", event.Method+"/"+request.Mode))
		}
	case "item/tool/requestUserInput":
		if len(data.Questions) == 0 || len(data.Questions) > 10 {
			return errPermissionUnavailable
		}
		answers := make(map[string]any)
		for n, q := range data.Questions {
			if q.ID == "" {
				return errPermissionUnavailable
			}
			var body strings.Builder
			body.WriteString(q.Header + "\n" + q.Question)
			for _, opt := range q.Options {
				fmt.Fprintf(&body, "\n%s — %s", opt.Label, opt.Description)
			}
			allow, deny := codexApprovalLabels(q.Options)
			request := Request{ID: requestID + "." + strconv.Itoa(n), Kind: "input", Prompt: body.String(), Secret: q.IsSecret, UserOnly: len(q.Options) > 0}
			if allow != "" && deny != "" && !q.IsSecret {
				request.Kind = "approval"
			}
			response, err := j.requestAnswer(ctx, request, notify)
			if err != nil {
				return err
			}
			answer := response.Input
			if request.Kind == "approval" {
				answer = deny
				if response.Approve {
					answer = allow
				}
			}
			answers[q.ID] = map[string][]string{"answers": {answer}}
		}
		return send(map[string]any{"answers": answers})
	default:
		return fmt.Errorf("%w %s", errPermissionUnavailable, i18n.Tf("contractor_codex_request_unsupported", "FEDERaiDE cannot handle Codex request %s.", event.Method))
	}
}

// Match only one-shot decisions. Session-wide grants and unfamiliar
// choices stay in the user input dialog with their original labels.
func codexApprovalLabels(options []struct{ Label, Description string }) (allow, deny string) {
	for _, option := range options {
		switch strings.ToLower(strings.TrimSpace(option.Label)) {
		case "accept", "allow", "approve", "accept once", "allow once", "approve once":
			if allow != "" {
				return "", ""
			}
			allow = option.Label
		case "decline", "deny", "reject":
			if deny != "" {
				return "", ""
			}
			deny = option.Label
		case "cancel":
		default:
			return "", ""
		}
	}
	return allow, deny
}

func (j *Job) requestAnswer(ctx context.Context, request Request, notify func(Event)) (reply, error) {
	if err := j.publishRequest(request, notify); err != nil {
		return reply{}, err
	}
	select {
	case <-ctx.Done():
		return reply{}, ctx.Err()
	case response := <-j.answer:
		return response, nil
	}
}

func marshalResult(value any) json.RawMessage {
	data, _ := json.Marshal(value)
	return data
}
