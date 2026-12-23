package contractor

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/rock-lab/fedlite/internal/i18n"
)

func (j *Job) claudeCLI(ctx context.Context, stdin io.Writer, stdout io.Reader, prompt string, notify func(Event)) error {
	encoder := json.NewEncoder(stdin)
	const initialization = "fedlite-setup"
	if err := encoder.Encode(map[string]any{
		"type": "control_request", "request_id": initialization, "request": map[string]string{"subtype": "initialize"},
	}); err != nil {
		return err
	}
	reader := bufio.NewReader(stdout)
	var limit *UsageLimit
	for {
		line, err := readProtocolLine(reader)
		if len(line) == 0 {
			if errors.Is(err, io.EOF) {
				if limit != nil {
					j.setUsageLimit(*limit, "")
					return nil
				}
				return errors.New(i18n.T("contractor_claude_stream_closed", "Claude Code closed the stream before returning a result."))
			}
			return err
		}
		var event struct {
			Type, Subtype, Result string
			IsError               bool    `json:"is_error"`
			RequestID             string  `json:"request_id"`
			SessionID             string  `json:"session_id"`
			ParentToolUseID       *string `json:"parent_tool_use_id"`
			Event                 struct {
				Type  string
				Delta struct{ Type, Text string }
			}
			RateLimit struct {
				Status, ErrorCode string
				ResetsAt          int64
			} `json:"rate_limit_info"`
			Denied  []json.RawMessage `json:"permission_denials"`
			Request struct {
				Subtype, Description string
				ToolName             string          `json:"tool_name"`
				Input                json.RawMessage `json:"input"`
			}
			Response struct {
				Subtype, Error string
				RequestID      string `json:"request_id"`
			}
		}
		if err := json.Unmarshal(line, &event); err != nil {
			return err
		}
		if event.SessionID != "" {
			j.setSessionID(event.SessionID)
		}
		switch event.Type {
		case "control_response":
			if event.Response.RequestID != initialization {
				continue
			}
			if event.Response.Subtype != "success" {
				return fmt.Errorf("%s", event.Response.Error)
			}
			if err := encoder.Encode(map[string]any{
				"type": "user", "session_id": "", "parent_tool_use_id": nil,
				"message": map[string]any{"role": "user", "content": nativePrompt(prompt)},
			}); err != nil {
				return err
			}
		case "stream_event":
			if event.ParentToolUseID == nil && event.Event.Type == "content_block_delta" && event.Event.Delta.Type == "text_delta" {
				j.mu.Lock()
				j.output.WriteString(event.Event.Delta.Text)
				j.mu.Unlock()
			}
		case "control_request":
			request := event.Request
			if request.Subtype != "can_use_tool" || request.ToolName == "" || len(request.Input) == 0 {
				return fmt.Errorf("%w %s", errPermissionUnavailable, i18n.T("contractor_claude_request_unsupported", "Claude Code sent an unsupported request."))
			}
			decision := map[string]any{"behavior": "deny", "message": "Denied by user"}
			// AskUserQuestion is a form with answers, not a permission to run a tool.
			if request.ToolName == "AskUserQuestion" {
				answer, err := j.requestAnswer(ctx, Request{ID: event.RequestID, Kind: "input", UserOnly: true,
					Prompt: i18n.T("contractor_claude_answers_hint", "Enter a JSON object keyed by the exact question text, with each answer as a string. Send an empty answer to decline.") + "\n" + string(request.Input)}, notify)
				if err != nil {
					return err
				}
				var input map[string]any
				var answers map[string]string
				if json.Unmarshal(request.Input, &input) == nil && input != nil && json.Unmarshal([]byte(answer.Input), &answers) == nil && len(answers) > 0 {
					input["answers"] = answers
					decision = map[string]any{"behavior": "allow", "updatedInput": input}
				}
			} else {
				answer, err := j.requestAnswer(ctx, Request{ID: event.RequestID, Kind: "approval",
					Prompt: request.ToolName + "\n" + request.Description + "\n" + string(request.Input)}, notify)
				if err != nil {
					return err
				}
				if answer.Approve {
					decision = map[string]any{"behavior": "allow", "updatedInput": request.Input}
				}
			}
			if err := encoder.Encode(map[string]any{"type": "control_response", "response": map[string]any{
				"subtype": "success", "request_id": event.RequestID, "response": decision,
			}}); err != nil {
				return err
			}
		case "rate_limit_event":
			if event.RateLimit.Status == "rejected" {
				limit = &UsageLimit{NeedsCredits: event.RateLimit.ErrorCode == "credits_required"}
				if event.RateLimit.ResetsAt > 0 {
					reset := time.Unix(event.RateLimit.ResetsAt, 0)
					limit.ResetAt = &reset
				}
			} else if event.RateLimit.Status == "allowed" {
				limit = nil
			}
		case "result":
			if limit != nil && (event.IsError || event.Subtype != "success") {
				j.setUsageLimit(*limit, event.Result)
			} else if len(event.Denied) > 0 {
				j.setResult(event.Result, "permission_unavailable")
			} else if event.IsError || event.Subtype != "success" {
				j.setResult(event.Result, "failed")
			} else {
				j.setResult(event.Result, "result")
			}
			return nil
		}
	}
}

func nativePrompt(text string) []map[string]string {
	return []map[string]string{{"type": "text", "text": text}}
}
