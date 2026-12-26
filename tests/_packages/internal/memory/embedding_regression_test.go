package memory

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/nlpodyssey/cybertron/pkg/tasks/textencoding"
	"github.com/nlpodyssey/spago/mat"
	"github.com/rock-lab/fedlite/internal/config"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type regEncoder struct{}

func (regEncoder) Encode(_ context.Context, s string, _ int) (textencoding.Response, error) {
	if strings.HasPrefix(s, "Skip") {
		return textencoding.Response{}, errors.New("unsupported")
	}
	if strings.HasPrefix(s, "Broken") {
		panic("fixture encoder panic")
	}
	return textencoding.Response{Vector: mat.NewDense[float64](mat.WithShape(2), mat.WithBacking([]float64{1, 2}))}, nil
}
func TestRegressionEmbeddingModes(t *testing.T) {
	p := regPaths(t)
	ctx := t.Context()
	ks := config.NewKeystore(p, false)
	if err := ks.Unlock("password"); err != nil {
		t.Fatal(err)
	}
	e, err := NewEngine(filepath.Join(t.TempDir(), "memory.db"), ks, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	prev := LocalEmbeddingsDisabled()
	defer SetLocalEmbeddingsDisabled(prev)
	SetLocalEmbeddingsDisabled(true)
	for _, env := range []string{"OPENAI_API_KEY", "GOOGLE_API_KEY", "GEMINI_API_KEY"} {
		t.Setenv(env, "must-not-be-used")
	}
	settings := config.LoadGlobalSettings()
	for _, tc := range []struct {
		model, url, provider string
		ready, disabled      bool
	}{
		{"local-fixture", "", "local", false, true}, {"gemini-embedding-2", "", "gemini", false, false}, {"text-embedding-3-small", "", "openai", false, false}, {"model", "https://generativelanguage.googleapis.com", "gemini", false, false}, {"local-api", "http://localhost:1234", "openai", true, false}} {
		settings.EmbeddingProvider = "auto"
		settings.EmbeddingModel = tc.model
		settings.EmbeddingBaseURL = tc.url
		if err = config.SaveGlobalSettings(settings); err != nil {
			t.Fatal(err)
		}
		st := e.DiagnosticStatus()
		if st.ResolvedProvider != tc.provider || st.Ready != tc.ready || st.Disabled != tc.disabled || !st.Ready && st.MissingReason == "" {
			t.Fatal(st.Format())
		}
		if !st.Ready {
			if _, err = e.ReindexAllSessionsProgress(ctx, t.TempDir(), "", false, nil); err == nil {
				t.Fatal("unavailable model accepted")
			}
		}
	}
	settings.EmbeddingProvider = "local"
	settings.EmbeddingBaseURL = ""
	settings.EmbeddingModel = "fixture"
	if err = config.SaveGlobalSettings(settings); err != nil {
		t.Fatal(err)
	}
	e.encoders["fixture"] = regEncoder{}
	if _, err = e.EmbedText(ctx, "sample", "fixture"); err == nil {
		t.Fatal("local model used in restricted mode")
	}
	SetLocalEmbeddingsDisabled(false)
	vectors, err := e.EmbedText(ctx, "Skip this. Broken sentence. Keep this.", "fixture")
	if err != nil || len(vectors) != 1 || vectors[0].Text != "Keep this." || vectors[0].Vector[1] != 2 {
		t.Fatal(vectors, err)
	}
	cancelCtx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err = e.EmbedText(cancelCtx, "sample", "fixture"); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for _, name := range []string{"20260101_010203_Rita.json", "20260101_010203_Ada.json", "20260102_010203_Rita.json"} {
		if err = os.WriteFile(filepath.Join(dir, name), []byte(`[{"role":"user","content":"Keep this."}]`), 0600); err != nil {
			t.Fatal(err)
		}
	}
	result, err := e.ReindexAllSessionsProgress(ctx, dir, "fixture", false, nil)
	if err != nil || result.Embedded != 3 || result.Total != 3 {
		t.Fatal(result, err)
	}
	hits, err := e.Search(ctx, "Rita", "sample", 3, "20260101_010203", nil)
	if err != nil || len(hits) != 1 {
		t.Fatal(hits, err)
	}
	settings.EmbeddingProvider = "disabled"
	if err = config.SaveGlobalSettings(settings); err != nil {
		t.Fatal(err)
	}
	if _, err = e.EmbedText(ctx, "sample", ""); err == nil || err.Error() != "embeddings are disabled" {
		t.Fatal("expected disabled embeddings error", err)
	}
}
func TestRegressionRetryCancellation(t *testing.T) {
	p := regPaths(t)
	keys := config.NewKeystore(p, false)
	if err := keys.Unlock("password"); err != nil {
		t.Fatal(err)
	}
	for _, status := range []int{429, 503, 400} {
		calls := 0
		e := Engine{keystore: keys, httpClient: &http.Client{Transport: regTransport(func(r *http.Request) (*http.Response, error) {
			calls++
			r.Body.Close()
			return &http.Response{StatusCode: status, Header: http.Header{"Retry-After": {"900"}}, Body: io.NopCloser(strings.NewReader("fixture"))}, nil
		})}}
		ctx, cancel := context.WithCancel(t.Context())
		var wait time.Duration
		_, err := e.embedBatchOnlineWithRetry(ctx, []string{"test"}, "openai", "m", "https://fixture.invalid", "example", 2, func(attempt, max int, delay time.Duration, reason string) { wait = delay; cancel() })
		cancel()
		if err == nil || calls != 1 || status == 400 && wait != 0 || status == 429 && wait < 900*time.Second || status == 503 && wait <= 0 {
			t.Fatal(status, calls, err, wait)
		}
	}
}
func TestRegressionModelCache(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "test")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "tokenizer_config.json")
	raw := []byte(`{"mask_token":{"content":"[MASK]"},"unk_token":"unknown","extra":true}`)
	if err := os.WriteFile(file, raw, 0600); err != nil {
		t.Fatal(err)
	}
	patchTokenizerConfig(root, "test")
	updated, err := os.ReadFile(file)
	var cfg map[string]any
	if err != nil || json.Unmarshal(updated, &cfg) != nil || cfg["mask_token"] != "[MASK]" || cfg["extra"] != true {
		t.Fatal(err, cfg)
	}
	dst := filepath.Join(dir, "config.json")
	if err = os.WriteFile(dst, []byte("previous"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = stageEmbeddingInput(t.Context(), file, dst); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(dst); err != nil || string(got) != string(updated) {
		t.Fatal("copy fallback lost data", err)
	}
	if err = prepareEmbeddingConversion(t.Context(), dir); err == nil {
		t.Fatal("incomplete model accepted")
	}
	if matches, err := filepath.Glob(filepath.Join(dir, ".convert-*")); err != nil || len(matches) != 0 {
		t.Fatal("staging leaked", matches, err)
	}
}
