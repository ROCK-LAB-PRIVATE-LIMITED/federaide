package memory

import (
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/llm"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRegressionRecallSummaries(t *testing.T) {
	p := regPaths(t)
	ks := config.NewKeystore(p, false)
	if e := ks.Unlock("test password"); e != nil {
		t.Fatal(e)
	}
	a := config.DefaultAgentConfig("Rita")
	a.Model = "fixture"
	a.BaseURL = "https://provider.invalid/v1"
	a.EnableEmotions = true
	if e := os.MkdirAll(p.SessionsDir(), 0700); e != nil {
		t.Fatal(e)
	}
	write := func(raw string) {
		if e := os.WriteFile(filepath.Join(p.SessionsDir(), "day_Rita.json"), []byte(raw), 0600); e != nil {
			t.Fatal(e)
		}
	}
	old := http.DefaultTransport
	defer func() { http.DefaultTransport = old }()
	var requests []string
	http.DefaultTransport = regTransport(func(r *http.Request) (*http.Response, error) {
		defer r.Body.Close()
		data, e := io.ReadAll(r.Body)
		if e != nil || r.URL.Host != "provider.invalid" {
			t.Fatal("unexpected request")
		}
		requests = append(requests, string(data))
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"choices":[{"message":{"role":"assistant","content":"summary fixture"},"finish_reason":"stop"}]}`))}, nil
	})
	recall := func(q string) string {
		return RetrieveEpisodicMemory(t.Context(), p, llm.NewClient(ks, nil), llm.NewPacer(), a, "day", q, func(s string) { t.Log(s) })
	}
	if !strings.Contains(recall(""), "not found") {
		t.Fatal("missing history")
	}
	write("[]")
	if !strings.Contains(recall(""), "no recorded history") {
		t.Fatal("empty session")
	}
	write(`[{"role":"system","content":"never forward"},{"role":"human","content":"hello"}]`)
	if s := recall(""); !strings.Contains(s, "[User]: hello") || strings.Contains(s, "never forward") {
		t.Fatal(s)
	}
	write(`[{"role":"system","content":"never forward"},{"role":"assistant","content":"history fixture","affect_snapshot":{"label":"cheerful","salience":0.7,"thought":"remember"},"tool_outputs":[{"content":"` + strings.Repeat("x", 1050) + `tail-marker"}]}]`)
	if s := recall(""); !strings.Contains(s, "VERBATIM") || !strings.Contains(s, "[truncated]") || len(requests) > 0 {
		t.Fatal("missing offline fallback", s)
	}
	if e := ks.SetAgentAPIKey(a.Name, false, "fixture"); e != nil {
		t.Fatal(e)
	}
	for _, q := range []string{"", "piano lesson"} {
		if s := recall(q); !strings.HasSuffix(s, "summary fixture") {
			t.Fatal("summary missing", s)
		}
		raw := requests[len(requests)-1]
		if strings.Contains(raw, "tail-marker") || strings.Contains(raw, "never forward") || !strings.Contains(raw, "Tool Unknown Output") || strings.Contains(raw, "piano lesson") != (q != "") {
			t.Fatal("incorrect history or focus")
		}
	}
}
