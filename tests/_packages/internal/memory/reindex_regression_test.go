package memory

import (
	"context"
	"github.com/rock-lab/fedlite/internal/config"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestRegressionReindexResume(t *testing.T) {
	p := regPaths(t)
	g := config.LoadGlobalSettings()
	g.EmbeddingProvider = "openai"
	g.EmbeddingBaseURL = "http://127.0.0.1:9234"
	g.EmbeddingModel = "fixture"
	g.QuotaRetryDelay = 0.001
	g.APIRetryDelay = 0.001
	save := func() {
		if e := config.SaveGlobalSettings(g); e != nil {
			t.Fatal(e)
		}
	}
	save()
	ks := config.NewKeystore(p, false)
	if e := ks.Unlock("password"); e != nil {
		t.Fatal(e)
	}
	engine, e := NewEngine(filepath.Join(t.TempDir(), "index.db"), ks, nil)
	if e != nil {
		t.Fatal(e)
	}
	defer engine.Close()
	dir := t.TempDir()
	for file, s := range map[string]string{"ignored.txt": "text", "bad.json": "[]", "20260101_090000_malformed.json": "{", "20260101_090000_Rita.json": `[{"role":"human","content":"one"},{"role":"ai","content":"two"}]`} {
		if e := os.WriteFile(filepath.Join(dir, file), []byte(s), 0600); e != nil {
			t.Fatal(e)
		}
	}
	calls := 0
	vector := "[0,1]"
	engine.httpClient.Transport = regTransport(func(r *http.Request) (*http.Response, error) {
		r.Body.Close()
		calls++
		status := 200
		switch calls {
		case 1:
			status = 429
		case 2:
			status = 503
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(`{"data":[{"index":0,"embedding":` + vector + `}]}`))}, nil
	})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var notes []string
	res, e := engine.ReindexAllSessionsProgress(ctx, dir, "", false, func(s ReindexProgress) {
		if s.WaitSecs != 0 {
			if s.WaitSecs != 1 {
				t.Error(s)
			}
			notes = append(notes, s.WaitNote)
		}
		if s.Embedded == 1 {
			cancel()
		}
	})
	if e != context.Canceled || res.Embedded != 1 || res.Total != 2 || len(notes) != 2 || !strings.Contains(notes[0], "Rate") || !strings.Contains(notes[1], "Transient") {
		t.Fatal(res, e, notes)
	}
	res, e = engine.ReindexAllSessionsProgress(t.Context(), dir, "", false, nil)
	if e != nil || res.Skipped != 1 || res.Embedded != 1 {
		t.Fatal(res, e)
	}
	if _, e := engine.conn.Exec("DELETE FROM embedding_meta"); e != nil {
		t.Fatal(e)
	}
	vector = "[0,1,0]"
	res, e = engine.ReindexAllSessionsProgress(t.Context(), dir, "", false, nil)
	if e != nil || res.Skipped != 0 || res.Embedded != 2 {
		t.Fatal("legacy dimension change", res, e)
	}
	g.EmbeddingProvider = "disabled"
	save()
	if _, e := engine.ReindexAllSessionsProgress(t.Context(), dir, "different", true, nil); e == nil || !strings.Contains(e.Error(), "disabled") {
		t.Fatal(e)
	}
	if !engine.IsIndexed("Rita", "20260101_090000", 0) {
		t.Fatal("invalid request wiped index")
	}
	if got := splitOversizedTexts([]string{"αβγδε", "   ", "z"}, 2); !slices.Equal(got, []string{"αβ", "γδ", "ε", "z"}) {
		t.Fatal(got)
	}
}
