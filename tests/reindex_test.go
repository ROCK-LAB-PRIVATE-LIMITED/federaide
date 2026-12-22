package tests

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/session"
	"github.com/rock-lab/fedlite/internal/tui"
)

func TestReindexReportsActualProgress(t *testing.T) {
	allowResponse := make(chan struct{})
	const endpoint = "http://127.0.0.1:9234"
	transport := http.DefaultTransport
	http.DefaultTransport = embeddingTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != endpoint+"/embeddings" {
			return nil, fmt.Errorf("unexpected embedding endpoint %s", r.URL)
		}
		select {
		case <-allowResponse:
			body := `{"data":[{"index":0,"embedding":[1,2,3]}]}`
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
		case <-r.Context().Done():
			return nil, r.Context().Err()
		}
	})
	t.Cleanup(func() {
		close(allowResponse)
		http.DefaultTransport = transport
	})

	_, orch, hooks := newChatTestModel(t)
	gs := config.LoadGlobalSettings()
	gs.EmbeddingProvider = "openai"
	gs.EmbeddingBaseURL = endpoint
	gs.EmbeddingModel = "test-model"
	if err := config.SaveGlobalSettings(gs); err != nil {
		t.Fatal(err)
	}
	orch.Sessions.SetHistory(orch.ActiveAgent().Name, []session.HistoryMessage{
		{Role: "human", Content: "First sentence."},
		{Role: "ai", Content: "Second sentence."},
	})
	m := tui.NewModel(orch, hooks)
	p, capture := startChatRenderer(t, &m, hooks, false, 84)
	defer p.Quit()

	releaseEmbedding := func() {
		t.Helper()
		select {
		case allowResponse <- struct{}{}:
		case <-time.After(3 * time.Second):
			t.Fatal("embedding request did not arrive")
		}
	}
	sendChatCommand(p, "/reindex_memory")
	capture.waitFor(t, "Re-index 0/2")
	releaseEmbedding()
	capture.waitFor(t, "Re-index 1/2")
	releaseEmbedding()
	capture.waitFor(t, "Complete: 2/2 indexed")
}
