package contractor

import (
	"io"
	"strings"
	"testing"
)

func TestRegressionCodexStreamScope(t *testing.T) {
	const start = `{"id":1,"result":{}}
{"id":2,"result":{"thread":{"id":"thread"}}}
{"method":"turn/started","params":{"threadId":"thread","turn":{"id":"turn"}}}
{"method":"item/agentMessage/delta","params":{"threadId":"other","turnId":"turn","delta":"unrelated"}}
{"method":"item/agentMessage/delta","params":{"threadId":"thread","turnId":"turn","delta":"current"}}
`
	const quota = `{"method":"error","params":{"threadId":"thread","turnId":"turn","willRetry":false,"error":{"codexErrorInfo":"usageLimitExceeded"}}}`
	const failure = `{"method":"turn/completed","params":{"threadId":"thread","turn":{"id":"turn","status":"failed","error":{"message":"stopped"}}}}`
	const done = `{"method":"turn/completed","params":{"threadId":"thread","turn":{"id":"turn","status":"completed"}}}`
	for _, tc := range []struct{ stream, state string }{
		{start + done, "result"}, {start + quota, "rate_limited"}, {start + quota + "\n" + failure, "rate_limited"},
		{start + failure, ""}, {start, ""}, {"broken", ""}, {`{"id":2,"result":{}}`, ""}, {`{"id":1,"error":{"message":"rejected"}}`, ""}, {`{"id":1,"error":{"data":{"codexErrorInfo":"usageLimitExceeded"}}}`, "rate_limited"},
	} {
		j := &Job{state: "running"}
		e := j.codexServer(t.Context(), io.Discard, strings.NewReader(tc.stream), "task", nil)
		if (e != nil) != (tc.state == "") || e == nil && j.state != tc.state {
			t.Error(tc.state, j.state, e)
		}
		if j.state == "result" && j.output.String() != "current" {
			t.Fatal("mixed threads", j.output.String())
		}
	}
}
