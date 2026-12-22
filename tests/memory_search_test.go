package tests

import (
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/memory"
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
	if err := engine.Reconnect(filepath.Join(t.TempDir(), "other.db")); err != nil {
		t.Fatal(err)
	}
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
