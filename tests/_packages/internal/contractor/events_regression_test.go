package contractor

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestRegressionStructuredOutcomes(t *testing.T) {
	for _, tc := range []struct{ kind, event, state, text string }{
		{"codex", `{"type":"item.completed","item":{"type":"agent_message","text":"draft"}}`, "running", "draft"},
		{"codex", `{"type":"turn.failed"}`, "failed", ""},
		{"codex", `{"type":"turn.completed"}`, "result", ""},
		{"claude", `{"type":"result","subtype":"success","result":"ok","structured_output":{"a":1}}`, "result", `{"a":1}`},
		{"claude", `{"type":"result","subtype":"success","result":"ok","structured_output":null}`, "result", "ok"},
		{"claude", `{"type":"result","subtype":"success","permission_denials":[{}]}`, "permission_unavailable", ""},
		{"claude", `{"type":"result","is_error":true}`, "failed", ""},
		{"claude", `{"type":"unknown"}`, "", ""},
		{"hermes", `{"type":"result"}`, "", ""},
		{"hermes", `{"type":"result","text":"done","exit_code":0}`, "result", "done"},
		{"hermes", `{"type":"result","text":"bad","exit_code":1,"error":"offline"}`, "failed", "bad"},
		{"json", `{"type":"progress","text":"working"}`, "running", "working"},
		{"json", `{"type":"permission_unavailable","text":"blocked"}`, "permission_unavailable", "blocked"},
		{"json", `{"type":"error","text":"failure"}`, "failed", "failure"},
	} {
		j := &Job{profile: Profile{Format: tc.kind}, state: "running", literalInput: true}
		e := j.accept([]byte(tc.event), nil)
		if (e != nil) != (tc.state == "") || e == nil && (j.state != tc.state || j.output.String() != tc.text) {
			t.Errorf("%s %s: %s %s %v", tc.kind, tc.event, j.state, j.output.String(), e)
		}
	}
}
func TestRegressionClaudeLifecycle(t *testing.T) {
	const init = `{"type":"control_response","response":{"request_id":"fedlite-setup","subtype":"success"}}`
	const ask = `{"type":"control_request","request_id":"query","request":{"subtype":"can_use_tool","tool_name":"AskUserQuestion","input":{"questions":["Which?"]}}}`
	const limited = `{"type":"rate_limit_event","rate_limit_info":{"status":"rejected","errorCode":"credits_required","resetsAt":123456}}`
	const success = `{"type":"result","subtype":"success","result":"complete"}`
	for _, tc := range []struct {
		events          []string
		state, decision string
	}{
		{[]string{init, ask, success}, "result", `"answers":{"Which?":"blue"}`},
		{[]string{limited}, "rate_limited", ""},
		{[]string{limited, `{"type":"rate_limit_event","rate_limit_info":{"status":"allowed"}}`, success}, "result", ""},
		{[]string{`{"type":"result","is_error":true,"result":"failed"}`}, "failed", ""},
		{[]string{`{"type":"result","permission_denials":[{}]}`}, "permission_unavailable", ""},
		{[]string{`{"type":"control_request","request":{"subtype":"unknown"}}`}, "", ""},
		{[]string{init}, "", ""},
		{[]string{"invalid"}, "", ""},
	} {
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		j := &Job{state: "running", seenRequests: map[string]bool{}, answer: make(chan reply, 1)}
		var sink strings.Builder
		e := j.claudeCLI(ctx, &sink, strings.NewReader(strings.Join(tc.events, "\n")), "fixture", func(evt Event) {
			if evt.State == "waiting" {
				if !j.request.UserOnly {
					t.Fatal("input not user-only")
				}
				if e := j.Reply(j.request.ID, `{"Which?":"blue"}`, false, true); e != nil {
					t.Fatal(e)
				}
			}
		})
		cancel()
		if (e != nil) != (tc.state == "") || e == nil && j.state != tc.state || !strings.Contains(sink.String(), tc.decision) {
			t.Error(tc.events, j.state, e, sink.String())
		}
		if tc.state == "rate_limited" && (!j.usageLimit.NeedsCredits || j.usageLimit.ResetAt.Unix() != 123456) {
			t.Fatal("credit reset lost")
		}
	}
}
