package llm

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/rock-lab/fedlite/internal/config"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestRegressionCodexMultimodal(t *testing.T) {
	var req map[string]any
	if err := json.Unmarshal([]byte(`{"messages":[null,{"role":"system","content":"custom instructions"},{"role":"user","content":[null,{"type":"text","text":"compare"},{"type":"image_url","image_url":{"url":"data:image/png;base64,AA=="}}]},{"role":"assistant","content":"checking","tool_calls":[null,{"function":{"name":"check"}}]},{"role":"tool","tool_call_id":"call_check","content":""},{"role":"user","content":[]}]}`), &req); err != nil {
		t.Fatal(err)
	}
	raw, e := buildCodexResponsesBody(req)
	if e != nil {
		t.Fatal(e)
	}
	var body struct {
		Store        bool
		Instructions string
		Input        []map[string]any
	}
	if e = json.Unmarshal(raw, &body); e != nil || body.Store || body.Instructions != "custom instructions" || len(body.Input) != 5 {
		t.Fatal(e, string(raw))
	}
	blocks := body.Input[0]["content"].([]any)
	if len(blocks) != 2 || blocks[0].(map[string]any)["text"] != "compare" || blocks[1].(map[string]any)["image_url"] != "data:image/png;base64,AA==" {
		t.Fatal(blocks)
	}
	if body.Input[2]["call_id"] != body.Input[3]["call_id"] || body.Input[2]["arguments"] != "{}" || body.Input[3]["output"] != "(no tool output)" {
		t.Fatal(body.Input)
	}
}
func TestRegressionInterleavedCodexCalls(t *testing.T) {
	var b strings.Builder
	for _, line := range []string{
		`{"type":"response.output_item.added","output_index":1,"item":{"type":"function_call","id":"a","call_id":"first","name":"read"}}`,
		`{"type":"response.output_item.added","output_index":3,"item":{"type":"function_call","id":"b","call_id":"second","name":"save"}}`,
		`{"type":"response.function_call_arguments.done","output_index":3,"arguments":"[2]"}`,
		`{"type":"response.function_call_arguments.delta","item_id":"a","delta":"["}`,
		`{"type":"response.function_call_arguments.delta","call_id":"first","delta":"1]"}`,
		`{"type":"response.output_item.done","item":{"type":"function_call","call_id":"first","name":"read","arguments":"[1]"}}`,
		`{"type":"response.output_item.done","item":{"type":"function_call","call_id":"third","name":"list","arguments":"{}"}}`,
		`{"type":"response.completed","response":{"status":"completed"}}`,
	} {
		b.WriteString("data: " + line + "\n\n")
	}
	var buf strings.Builder
	if err := translateCodexResponseToChatCompletions(strings.NewReader(b.String()), &buf, "fixture", false); err != nil {
		t.Fatal(err)
	}
	raw := []byte(buf.String())
	var resp struct {
		Choices []struct {
			Message struct {
				Calls []ToolCall `json:"tool_calls"`
			}
		}
	}
	if e := json.Unmarshal(raw, &resp); e != nil || len(resp.Choices) != 1 {
		t.Fatal(string(raw), e)
	}
	calls := resp.Choices[0].Message.Calls
	if len(calls) != 3 {
		t.Fatal(string(raw))
	}
	for i, id := range []string{"first", "second", "third"} {
		if calls[i].ID != id || calls[i].Function.Arguments != []string{"[1]", "[2]", "{}"}[i] {
			t.Fatal(string(raw))
		}
	}
}
func TestRegressionDeviceAuthCancellation(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	ks := config.NewKeystore(config.NewPaths(t.TempDir()), false)
	store := NewOAuthTokenStore(ks)
	prior := http.DefaultTransport
	defer func() { http.DefaultTransport = prior }()
	prefer := preferDeviceOAuth.Load()
	SetPreferDeviceOAuth(true)
	defer SetPreferDeviceOAuth(prefer)
	payload := ""
	status := 200
	http.DefaultTransport = regHTTP(func(r *http.Request) (*http.Response, error) {
		defer r.Body.Close()
		if r.URL.String() != ChatGPTDeviceCodeURL {
			t.Fatal("unexpected token exchange")
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(payload))}, nil
	})
	for _, s := range []string{`{"device_auth_id":"abc","user_code":"test","interval":2}`, `{"device_auth_id":"abc","user_code":"test","verification_url":"https://fixture.invalid"}`} {
		payload = s
		ctx, cancel := context.WithCancel(t.Context())
		e := store.RunAuth(ctx, "", func(url, code string) {
			cancel()
			if code != "test" || !strings.HasPrefix(url, "https://") {
				t.Fatal(url, code)
			}
		})
		cancel()
		if !errors.Is(e, context.Canceled) {
			t.Fatal(e)
		}
	}
	payload = "malformed"
	for _, status = range []int{200, 403} {
		if e := store.RunAuth(t.Context(), "device", nil); e == nil {
			t.Fatal("invalid device response accepted")
		}
	}
}

func TestCodexLiveChunkBeforeCompletion(t *testing.T) {
	upstream, send := io.Pipe()
	defer send.Close()
	stream := codexStream(upstream, "fixture")
	defer stream.Close()
	go io.WriteString(send, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"hello\"}\n\n")
	received := make(chan string, 1)
	go func() { b := make([]byte, 4096); n, _ := stream.Read(b); received <- string(b[:n]) }()
	select {
	case chunk := <-received:
		if !strings.Contains(chunk, "\"model\":\"fixture\"") || !strings.Contains(chunk, "hello") {
			t.Fatal(chunk)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("response was buffered")
	}
}
