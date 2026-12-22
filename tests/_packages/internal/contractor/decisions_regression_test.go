package contractor

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestRegressionContractorDecisions(t *testing.T) {
	const elicit = "mcpServer/elicitation/request"
	const input = "item/tool/requestUserInput"
	const permissions = "item/permissions/requestApproval"
	for _, tc := range []struct {
		method, params, answer string
		approve                bool
		want                   string
	}{
		{"execCommandApproval", "", "", true, `"approved"`}, {"applyPatchApproval", "", "", false, `"denied"`},
		{"item/fileChange/requestApproval", "", "", true, `"accept"`},
		{permissions, `,"permissions":{"network":true}`, "", false, `"permissions":{}`},
		{permissions, `,"permissions":{"network":true}`, "", true, `"network":true`},
		{elicit, `,"mode":"form","requestedSchema":{"type":"object"}`, `{"name":"Ada"}`, false, `"name":"Ada"`},
		{elicit, `,"mode":"openai/form","requestedSchema":{}`, "invalid", false, `"decline"`},
		{elicit, `,"mode":"url","url":"https://example.invalid/"`, "", true, `"accept"`},
		{elicit, `,"mode":"url","url":"http://example.invalid/"`, "", false, ""},
		{elicit, `,"mode":"form"`, "", false, ""},
		{input, `,"questions":[{"id":"q","question":"Choose?","options":[{"label":"blue"},{"label":"green"}]}]`, "blue", false, `"blue"`},
		{input, `,"questions":[{"id":"q","question":"Type value","isSecret":true}]`, "fixture", false, `"fixture"`},
		{input, `,"questions":[]`, "", false, ""},
		{input, `,"questions":[{}]`, "", false, ""},
		{"unsupported", "", "", false, ""},
	} {
		t.Run(tc.method, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			j := &Job{state: "running", seenRequests: map[string]bool{}, answer: make(chan reply, 1)}
			event := rpcMessage{ID: json.RawMessage("42"), Method: tc.method, Params: json.RawMessage(`{"threadId":"thread","turnId":"turn","conversationId":"thread"` + tc.params + `}`)}
			var result string
			write := func(v any) error {
				r := v.(rpcMessage)
				if string(r.ID) != "42" {
					t.Fatal("wrong id")
				}
				result = string(r.Result)
				return nil
			}
			if err := j.codexRequest(ctx, write, event, "other", "turn", nil); err == nil || j.request != nil {
				t.Fatal("wrong thread accepted")
			}
			err := j.codexRequest(ctx, write, event, "thread", "turn", func(e Event) {
				if e.State != "waiting" {
					return
				}
				if tc.want == "" {
					t.Fatal("invalid prompt displayed")
				}
				id := j.request.ID
				if j.Reply(id, tc.answer, tc.approve, false) == nil {
					t.Fatal("agent answered user-only question")
				}
				if e := j.Reply(id, tc.answer, tc.approve, true); e != nil {
					t.Fatal(e)
				}
			})
			if tc.want == "" {
				if err == nil || result != "" {
					t.Fatal("invalid request accepted", result)
				}
				return
			}
			if err != nil || !strings.Contains(result, tc.want) || tc.method == permissions && !strings.Contains(result, `"scope":"turn"`) {
				t.Fatal(result, err)
			}
		})
	}
}
