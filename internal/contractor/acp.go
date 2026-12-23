package contractor

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/rock-lab/fedlite/internal/i18n"
)

// acp speaks v1 JSON-RPC over stdio. The client advertises no host tools.
func (j *Job) acp(ctx context.Context, stdin io.Writer, stdout io.Reader, prompt string, notify func(Event)) error {
	encoder := json.NewEncoder(stdin)
	send := func(id any, method string, value any) error {
		message := map[string]any{"jsonrpc": "2.0", "id": id}
		if method == "" {
			message["result"] = value
		} else {
			message["method"], message["params"] = method, value
		}
		return encoder.Encode(message)
	}
	if err := send(1, "initialize", map[string]any{"protocolVersion": 1, "clientCapabilities": map[string]any{}}); err != nil {
		return err
	}
	var sessionID string
	loadSession, prompting := false, false
	reader := bufio.NewReader(stdout)
	for {
		line, err := readProtocolLine(reader)
		if len(line) == 0 {
			if errors.Is(err, io.EOF) {
				return errors.New(i18n.T("contractor_acp_stream_closed", "The ACP contractor closed the stream before returning a result."))
			}
			return err
		}
		var event rpcMessage
		if err := json.Unmarshal(line, &event); err != nil {
			return err
		}
		if event.Method == "" {
			if len(event.Error) != 0 {
				return fmt.Errorf("ACP: %s", event.Error)
			}
			switch string(event.ID) {
			case "1":
				var response struct {
					ProtocolVersion   int
					AgentCapabilities struct{ LoadSession bool }
				}
				if err := json.Unmarshal(event.Result, &response); err != nil {
					return err
				}
				if response.ProtocolVersion != 1 {
					return errors.New(i18n.T("contractor_acp_version", "The contractor did not negotiate ACP version 1."))
				}
				loadSession = response.AgentCapabilities.LoadSession
				args := map[string]any{"cwd": j.folder, "mcpServers": []any{}}
				method := "session/new"
				if j.resumeID != "" {
					if !loadSession {
						return errors.New(i18n.T("contractor_acp_resume_unavailable", "This ACP contractor does not support session loading."))
					}
					sessionID = j.resumeID
					method, args["sessionId"] = "session/load", sessionID
				}
				if err := send(2, method, args); err != nil {
					return err
				}
			case "2":
				if sessionID == "" {
					var result struct{ SessionID string }
					if json.Unmarshal(event.Result, &result) != nil || result.SessionID == "" {
						return errors.New(i18n.T("contractor_acp_session_missing", "The ACP contractor did not return a session ID."))
					}
					sessionID = result.SessionID
				}
				if loadSession {
					j.setSessionID(sessionID)
				}
				prompting = true
				if err := send(3, "session/prompt", map[string]any{"sessionId": sessionID, "prompt": nativePrompt(prompt)}); err != nil {
					return err
				}
			case "3":
				var result struct{ StopReason string }
				if json.Unmarshal(event.Result, &result) != nil || result.StopReason == "" {
					return errors.New(i18n.T("contractor_acp_result_missing", "The ACP contractor returned no stop reason."))
				}
				if result.StopReason != "end_turn" {
					return fmt.Errorf("ACP: %s", result.StopReason)
				}
				j.setResult("", "result")
				return nil
			}
			continue
		}
		var params struct {
			SessionID string
			ToolCall  json.RawMessage
			Options   []struct{ OptionID, Kind string }
			Update    struct {
				SessionUpdate string
				Content       struct{ Type, Text string }
			}
		}
		if json.Unmarshal(event.Params, &params) != nil || sessionID == "" || params.SessionID != sessionID {
			if len(event.ID) != 0 {
				return errPermissionUnavailable
			}
			continue
		}
		switch event.Method {
		case "session/update":
			if prompting && params.Update.SessionUpdate == "agent_message_chunk" && params.Update.Content.Type == "text" {
				j.mu.Lock()
				j.output.WriteString(params.Update.Content.Text)
				j.mu.Unlock()
			}
		case "session/request_permission":
			var allow, deny string
			for _, option := range params.Options {
				switch option.Kind {
				case "allow_once":
					if allow == "" {
						allow = option.OptionID
					}
				case "reject_once":
					if deny == "" {
						deny = option.OptionID
					}
				}
			}
			if allow == "" || len(params.ToolCall) == 0 || string(params.ToolCall) == "null" {
				return errPermissionUnavailable
			}
			answer, err := j.requestAnswer(ctx, Request{ID: string(event.ID), Kind: "approval", Prompt: "ACP\n" + string(params.ToolCall)}, notify)
			if err != nil {
				return err
			}
			option := deny
			if answer.Approve {
				option = allow
			}
			outcome := map[string]string{"outcome": "cancelled"}
			if option != "" {
				outcome = map[string]string{"outcome": "selected", "optionId": option}
			}
			if err := send(event.ID, "", map[string]any{"outcome": outcome}); err != nil {
				return err
			}
		default:
			if len(event.ID) != 0 {
				return fmt.Errorf("%w: %s", errPermissionUnavailable, event.Method)
			}
		}
	}
}

func readProtocolLine(reader *bufio.Reader) ([]byte, error) {
	const maxLine = 16 << 20
	var line []byte
	for {
		part, err := reader.ReadSlice('\n')
		if len(line)+len(part) > maxLine {
			return nil, bufio.ErrTooLong
		}
		line = append(line, part...)
		if err != bufio.ErrBufferFull {
			return line, err
		}
	}
}
