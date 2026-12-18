package contractor

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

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
	scan := bufio.NewScanner(stdout)
	scan.Buffer(make([]byte, 4096), 2<<20)
	send := func(method string, id int, params any) error {
		message := map[string]any{"method": method}
		if id != 0 {
			message["id"] = id
		}
		if params != nil {
			message["params"] = params
		}
		return enc.Encode(message)
	}
	if err := send("initialize", 1, map[string]any{"clientInfo": map[string]string{"name": "fedlite", "title": "Fedlite Contractors", "version": "1"},
		"capabilities": map[string]bool{"experimentalApi": true}}); err != nil {
		return err
	}
	var threadID, turnID string
	for scan.Scan() {
		var event rpcMessage
		if err := json.Unmarshal(scan.Bytes(), &event); err != nil {
			return err
		}
		switch {
		case event.Method != "" && len(event.ID) != 0:
			if err := j.codexRequest(ctx, enc, event, threadID, turnID, notify); err != nil {
				return err
			}
		case len(event.ID) != 0:
			if len(event.Error) != 0 {
				return fmt.Errorf("Codex rejected the request: %s", event.Error)
			}
			switch string(event.ID) {
			case "1":
				if err := send("initialized", 0, nil); err != nil {
					return err
				}
				if err := send("thread/start", 2, map[string]any{"cwd": j.folder, "ephemeral": true}); err != nil {
					return err
				}
			case "2":
				var started struct{ Thread struct{ ID string } }
				if json.Unmarshal(event.Result, &started) != nil || started.Thread.ID == "" {
					return errors.New(i18n.T("contractor_error_codex_did_not_return_a_thread_id", "Codex did not return a thread ID"))
				}
				threadID = started.Thread.ID
				if err := send("turn/start", 3, map[string]any{"threadId": threadID, "input": []map[string]string{{"type": "text", "text": prompt}}}); err != nil {
					return err
				}
			case "3":
				var started struct{ Turn struct{ ID string } }
				if json.Unmarshal(event.Result, &started) == nil && turnID == "" {
					turnID = started.Turn.ID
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
				Item struct{ Type, Text string }
			}
			if json.Unmarshal(event.Params, &data) != nil || threadID == "" || data.ThreadID != threadID {
				continue
			}
			switch event.Method {
			case "turn/started":
				if turnID == "" {
					turnID = data.Turn.ID
				}
			case "item/completed":
				if data.TurnID == turnID && data.Item.Type == "agentMessage" {
					j.setResult(data.Item.Text, "running")
				}
			case "turn/completed":
				if turnID != "" && data.Turn.ID == turnID {
					if data.Turn.Status != "completed" {
						return fmt.Errorf("Codex turn ended with status %q: %s", data.Turn.Status, data.Turn.Error)
					}
					j.setResult("", "result")
					return nil
				}
			}
		}
	}
	if err := scan.Err(); err != nil {
		return err
	}
	return errors.New(i18n.T("contractor_error_codex_closed_the_stream_before_the_turn_completed", "Codex closed the stream before the turn completed"))
}

func (j *Job) codexRequest(ctx context.Context, enc *json.Encoder, event rpcMessage, threadID, turnID string, notify func(Event)) error {
	var data struct {
		ThreadID, TurnID string
		Permissions      json.RawMessage
		Questions        []struct {
			ID, Header, Question string
			IsSecret             bool
			Options              []struct{ Label, Description string }
		}
	}
	if json.Unmarshal(event.Params, &data) != nil || threadID == "" || turnID == "" || data.ThreadID != threadID || data.TurnID != turnID {
		return errPermissionUnavailable
	}
	send := func(result any) error { return enc.Encode(rpcMessage{ID: event.ID, Result: marshalResult(result)}) }
	requestID := string(event.ID)
	switch event.Method {
	case "item/commandExecution/requestApproval", "item/fileChange/requestApproval", "item/permissions/requestApproval":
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
		decision := "decline"
		if response.Approve {
			decision = "accept"
		}
		return send(map[string]string{"decision": decision})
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
			response, err := j.requestAnswer(ctx, Request{ID: requestID + "." + strconv.Itoa(n), Kind: "input", Prompt: body.String(), Secret: q.IsSecret}, notify)
			if err != nil {
				return err
			}
			answers[q.ID] = map[string][]string{"answers": {response.Input}}
		}
		return send(map[string]any{"answers": answers})
	default:
		return errPermissionUnavailable
	}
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
