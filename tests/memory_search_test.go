package tests

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/memory"
	"github.com/rock-lab/fedlite/internal/session"
	"github.com/rock-lab/fedlite/internal/store"
)

func TestEpisodicSearchRespectsAgentSessionAndTeamBoundaries(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	p := config.NewPaths(t.TempDir())
	gs := config.LoadGlobalSettings()
	gs.EmbeddingProvider = "openai"
	gs.EmbeddingBaseURL = "http://127.0.0.1:9234"
	gs.EmbeddingModel = "test-model"
	if err := config.SaveGlobalSettings(gs); err != nil {
		t.Fatal(err)
	}
	transport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = transport })
	http.DefaultTransport = embeddingTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path != "/embeddings" {
			return nil, fmt.Errorf("unexpected endpoint %s", req.URL)
		}
		raw, err := io.ReadAll(req.Body)
		if err != nil {
			return nil, err
		}
		text := string(raw)
		if strings.Contains(text, "confidential") {
			t.Error("no-memory content reached embedding provider")
		}
		vector := "[1,0,0]"
		if strings.Contains(text, "oranges") {
			vector = "[0,1,0]"
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"data":[{"index":0,"embedding":` + vector + `}]}`))}, nil
	})
	first := filepath.Join(p.TeamDir(), "recall.db")
	engine, err := memory.NewEngine(first, config.NewKeystore(p, false), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	engine.IndexMessage("Rita", "sess_nomem_1", 1, "confidential", "", nil)
	engine.IndexMessage("Bob", "sess_2", 1, "apples for Bob.", "", nil)
	engine.IndexMessage("Rita", "sess_3", 1, "oranges.", "", nil)
	engine.IndexMessage("Rita", "sess_4", 1, "apples.", "", nil)
	if engine.IsIndexed("Rita", "sess_nomem_1", 1) || !engine.IsIndexed("Rita", "sess_4", 1) {
		t.Fatal("unexpected indexed sessions")
	}
	search := func(exclude string, limit int) []memory.SearchMatch {
		t.Helper()
		result, err := engine.Search(t.Context(), "Rita", "apples", limit, exclude, nil)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	if hits := search("", 1); len(hits) != 1 || hits[0].SessionID != "sess_4" || hits[0].SemanticScore < 0.99 {
		t.Fatalf("ranking %+v", hits)
	}
	if hits := search("sess_4", 5); len(hits) != 1 || hits[0].SessionID != "sess_3" {
		t.Fatalf("exclusion %+v", hits)
	}
	oldTeam := engine.HistoryIndexer()
	if err := engine.Reconnect(filepath.Join(t.TempDir(), "other.db")); err != nil {
		t.Fatal(err)
	}
	oldTeam.IndexHistoryMessage("Rita", "sess_5", 1, "ai", "apples.", "", nil)
	if hits := search("", 5); len(hits) != 0 {
		t.Fatalf("team switch leaked %+v", hits)
	}
	if err := engine.Reconnect(first); err != nil {
		t.Fatal(err)
	}
	if hits := search("", 5); len(hits) != 2 {
		t.Fatalf("reopen lost messages %+v", hits)
	}
}

func TestEpisodicLiveSpeakers(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	p := config.NewPaths(t.TempDir())
	gs := config.LoadGlobalSettings()
	gs.EmbeddingProvider = "openai"
	gs.EmbeddingBaseURL = "http://127.0.0.1:9234"
	gs.EmbeddingModel = "test-model"
	gs.ToolResultVisibility = "public"
	if err := config.SaveGlobalSettings(gs); err != nil {
		t.Fatal(err)
	}
	transport := http.DefaultTransport
	defer func() { http.DefaultTransport = transport }()
	http.DefaultTransport = embeddingTransport(func(req *http.Request) (*http.Response, error) {
		var body struct{ Input []string }
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
			return nil, err
		}
		var rows []string
		for i := range body.Input {
			rows = append(rows, fmt.Sprintf(`{"index":%d,"embedding":[1,0]}`, i))
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"data":[` + strings.Join(rows, ",") + `]}`))}, nil
	})
	keys := config.NewKeystore(p, false)
	e, err := memory.NewEngine(filepath.Join(home, "memory.db"), keys, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	db, err := store.Open(filepath.Join(home, "store.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	sm := session.NewDetachedSession(p, db, session.NewAgentManager(p, keys), e)
	const sid = "sess_100"
	sm.SetCurrentSession(sid, map[string][]session.HistoryMessage{"Rita": {}, "Leo": {}})
	sm.BroadcastMessage("User", "Find apples.", false, nil, nil, nil)
	sm.BroadcastMessage("Rita", "I searched. Apples grow here. Pears too.", true, []session.ToolOutputRecord{{Name: "search", Content: "Three orchards."}}, nil, nil)
	sm.JoinConversation("Leo", config.DefaultAgentConfig("Ada"), nil)
	for _, name := range []string{"Rita", "Leo", "Ada"} {
		for i := range sm.GetHistory(name) {
			if name == "Ada" && i == 0 {
				continue
			}
			until := time.Now().Add(4 * time.Second)
			for !e.IsIndexed(name, sid, i) {
				if time.Now().After(until) {
					t.Fatalf("%s message %d missing", name, i)
				}
				time.Sleep(time.Millisecond * 10)
			}
		}
	}
	check := func(name string) int {
		hits, err := e.Search(t.Context(), name, "apples", 40, "", nil)
		if err != nil {
			t.Fatal(err)
		}
		sources := map[string]string{}
		for _, hit := range hits {
			if strings.Contains(hit.Text, "Apples grow here") && !strings.Contains(hit.Text, "sender=") {
				sources["reply"] = hit.Speaker
			}
			if strings.Contains(hit.Text, "Three orchards") {
				sources["tool"] = hit.Speaker
			}
			if strings.Contains(hit.Text, "Find apples") {
				sources["request"] = hit.Speaker
			}
		}
		want := "Rita (teammate)"
		if name == "Rita" {
			want = "Rita (self)"
		} else if sources["tool"] != "Tool search via Rita" {
			t.Fatalf("%s tool: %+v", name, hits)
		}
		if sources["reply"] != want || sources["request"] != "User" {
			t.Fatalf("%s labels: %+v", name, hits)
		}
		return len(hits)
	}
	check("Rita")
	n := check("Leo")
	check("Ada")
	sm.SyncAllSessions()
	if check("Leo") != n {
		t.Fatal("startup duplicated live memories")
	}
}
