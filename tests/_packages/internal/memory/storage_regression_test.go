package memory

import (
	"context"
	"errors"
	"github.com/rock-lab/fedlite/internal/config"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func regPaths(t *testing.T) *config.Paths {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	return config.NewPaths(t.TempDir())
}
func TestRegressionMemoryLifecycle(t *testing.T) {
	p := regPaths(t)
	a := config.DefaultAgentConfig("Rita")
	for _, sec := range []string{"USER", "MEMORY"} {
		edit := func(id, text string) string { return UpdateCoreMemory(p, a, nil, false, "s", sec, "music", text, id) }
		for _, tc := range [][3]string{{"none", "piano", "saved"}, {"1", "guitar", "updated"}, {"123", "drums", "not found"}, {"123", "", "not found"}, {"1", "", "deleted"}} {
			if out := edit(tc[0], tc[1]); !strings.Contains(out, tc[2]) {
				t.Fatal(out)
			}
			prompt := FormatPromptSections(p, a.Name, false)
			if strings.Contains(prompt, "drums") || strings.Contains(prompt, "guitar") != (tc[2] == "updated" || tc[2] == "not found") {
				t.Fatal(prompt)
			}
			if strings.Contains(FormatPromptSections(p, a.Name, true), "guitar") {
				t.Fatal("private mode leak")
			}
		}
	}
	SaveSkill(p, a.Name, "setup", "install locally")
	if !strings.Contains(ReadSkill(p, a.Name, "setup"), "install locally") || strings.Contains(ReadSkill(p, "Ada", "setup"), "install locally") {
		t.Fatal("skill ownership")
	}
	DistillJourney(p, a, nil, false, "s", "journey", "compile it", "run build")
	if !strings.Contains(ListSkills(p, a.Name), "journey") {
		t.Fatal(ListSkills(p, a.Name))
	}
	DeletePassiveSkill(p, a.Name, "setup")
	if !strings.Contains(ReadSkill(p, a.Name, "setup"), "not found") {
		t.Fatal("undeleted skill")
	}
	if out := MarkQuagmire(p, a.Name, "timeout", "hang", "set deadline"); !strings.Contains(out, "Success") {
		t.Fatal(out)
	}
}

type regTransport func(*http.Request) (*http.Response, error)

func (f regTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestRegressionIndex(t *testing.T) {
	p := regPaths(t)
	g := config.LoadGlobalSettings()
	g.EmbeddingProvider = "openai"
	g.EmbeddingBaseURL = "http://127.0.0.1:9234"
	g.EmbeddingModel = "test-model"
	if err := config.SaveGlobalSettings(g); err != nil {
		t.Fatal(err)
	}
	ks := config.NewKeystore(p, false)
	if err := ks.Unlock("test password"); err != nil {
		t.Fatal(err)
	}
	e, err := NewEngine(filepath.Join(t.TempDir(), "index.db"), ks, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	ctx := context.Background()
	calls := 0
	status := 200
	response := ""
	path := "/embeddings"
	e.httpClient.Transport = regTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		body, _ := io.ReadAll(r.Body)
		r.Body.Close()
		if r.Method != "POST" || r.URL.Path != path || strings.Contains(string(body), "skip-system") {
			t.Fatalf("unexpected %s %s %s", r.Method, r.URL, string(body))
		}
		return &http.Response{StatusCode: status, Header: http.Header{"Retry-After": {"1"}}, Body: io.NopCloser(strings.NewReader(response))}, nil
	})
	for _, tc := range []struct {
		provider, endpoint, body string
		n                        int
	}{
		{"gemini", "/models/test:embedContent", `{"embedding":{"values":[1,0]}}`, 1},
		{"gemini", "/models/test:batchEmbedContents", `{"embeddings":[{"values":[1,0]},{"values":[2,0]}]}`, 2},
		{"openai", "/embeddings", `{"data":[{"index":1,"embedding":[2,0]},{"index":0,"embedding":[1,0]}]}`, 2}} {
		path = tc.endpoint
		request := func() ([][]float64, error) {
			return e.embedBatchOnline(ctx, []string{"one", "two"}[:tc.n], tc.provider, "test", "https://fixture.invalid", "fixture")
		}
		for _, bad := range []string{"{", "{}"} {
			response = bad
			if _, err = request(); err == nil {
				t.Error("accepted invalid payload", path, bad)
			}
		}
		status = 429
		_, err = request()
		var rate *embedHTTPError
		if !errors.As(err, &rate) || rate.retryAfter != time.Second {
			t.Fatal(err)
		}
		status = 200
		response = tc.body
		vectors, err := request()
		if err != nil || len(vectors) != tc.n {
			t.Fatal(err, vectors)
		}
		for i, v := range vectors {
			if len(v) != 2 || v[0] != float64(i+1) {
				t.Fatal(vectors)
			}
		}
	}
	response = `{"data":[{"index":0,"embedding":[1,0]}]}`
	dir := p.SessionsDir()
	if err = os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	hist := `[{"role":"system","content":"skip-system"},{"role":"user","content":"Play piano."},{"role":"assistant","content":"Try chords.","tool_outputs":[{"name":"notes","content":"major scale"}]},{"role":"user","content":""}]`
	if err = os.WriteFile(filepath.Join(dir, "20260302_010203_Rita.json"), []byte(hist), 0600); err != nil {
		t.Fatal(err)
	}
	recall := RetrieveEpisodicMemory(ctx, p, nil, nil, config.DefaultAgentConfig("Rita"), "20260302_010203", "", nil)
	if !strings.Contains(recall, "major scale") || !strings.Contains(recall, "[User]: Play piano") || !strings.Contains(recall, "[Rita (self)]: Try chords") {
		t.Fatal(recall)
	}
	for i, fresh := range []bool{false, false, true} {
		if i == 1 {
			if _, err := e.conn.Exec("UPDATE embeddings SET speaker=NULL"); err != nil {
				t.Fatal(err)
			}
		}
		calls = 0
		var last ReindexProgress
		res, err := e.ReindexAllSessionsProgress(ctx, dir, "", fresh, func(p ReindexProgress) { last = p })
		want := 2
		if i == 1 {
			want = 0
		}
		var labeled int
		if err := e.conn.QueryRow("SELECT count(*) FROM embeddings WHERE (message_idx=1 AND speaker='User') OR (message_idx=2 AND speaker='Rita (self)')").Scan(&labeled); err != nil || labeled != 2 {
			t.Fatalf("pass %d labels %d err %v", i, labeled, err)
		}
		if err != nil || res.Embedded != want || res.Skipped != 2-want || last.Done != 2 || calls != want {
			t.Fatalf("pass %d %+v %+v calls %d err %v", i, res, last, calls, err)
		}
	}
	if !e.IsIndexed("Rita", "20260302_010203", 1) || e.IsIndexed("Rita", "20260302_010203", 0) {
		t.Fatal("wrong message indexed")
	}
	out := e.SearchToolOutput(ctx, "Rita", "piano", "other", nil)
	if !strings.Contains(out, "piano") || !strings.Contains(out, "[Speaker: Rita (self)]") || !strings.Contains(out, "[Speaker: User]") {
		t.Fatal(out)
	}
}

func TestLegacySpeakerMigration(t *testing.T) {
	p := regPaths(t)
	path := filepath.Join(t.TempDir(), "legacy.db")
	e, err := NewEngine(path, config.NewKeystore(p, false), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	for _, q := range []string{
		"ALTER TABLE embeddings DROP COLUMN speaker",
		"INSERT INTO embeddings (agent_name,session_id,message_idx,sentence_idx,text,vector) VALUES ('Leo','sess_1',2,1,'Second sentence.',x'1234'), ('Leo','sess_1',2,2,'Unrelated.',x'5678')",
	} {
		if _, err := e.conn.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.Reconnect(path); err != nil {
		t.Fatal(err)
	}
	text := `<AGENT_INTERCOM sender="Rita" mood="calm">First sentence. Second sentence.</AGENT_INTERCOM>`
	e.HistoryIndexer().SyncHistoryMessage("Leo", "sess_1", 2, "human", text, nil)
	var count int
	if err := e.conn.QueryRow("SELECT COUNT(*) FROM embeddings WHERE (speaker='Rita (teammate)' AND vector=x'1234') OR (speaker IS NULL AND vector=x'5678')").Scan(&count); err != nil || count != 2 {
		t.Fatalf("backfilled %d, err %v", count, err)
	}
	if messageSpeaker("Leo", "ai", text) != "Leo (self)" {
		t.Fatal("assistant's quoted intercom changed its speaker")
	}
}

func TestCanceledPullDoesNotWaitForLocalEncoder(t *testing.T) {
	regPaths(t)
	g := config.LoadGlobalSettings()
	g.EmbeddingProvider = "local"
	if err := config.SaveGlobalSettings(g); err != nil {
		t.Fatal(err)
	}
	e, err := NewEngine(filepath.Join(t.TempDir(), "memory.db"), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	if !e.CanEmbed() {
		t.Skip("local embeddings unavailable")
	}
	// Simulate another scan already preparing the local model.
	e.encoderLoad <- struct{}{}
	defer func() { <-e.encoderLoad }()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		e.HistoryIndexer().SyncHistoryMessageContext(ctx, "Maya", "sess_123", 0, "user", "Hello", nil)
	}()
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("canceled pull still waiting on local encoder")
	}
}
