package tests

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/memory"
)

type embeddingTransport func(*http.Request) (*http.Response, error)

func (f embeddingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestEmbeddingDownloadProgressAndPartialCache(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	gs := config.LoadGlobalSettings()
	gs.EmbeddingProvider = "local"
	if err := config.SaveGlobalSettings(gs); err != nil {
		t.Fatal(err)
	}

	previousClient := http.DefaultClient
	t.Cleanup(func() { http.DefaultClient = previousClient })
	configRequests, modelRequests, vocabRequests := 0, 0, 0
	http.DefaultClient = &http.Client{Transport: embeddingTransport(func(req *http.Request) (*http.Response, error) {
		deadline, ok := req.Context().Deadline()
		if left := time.Until(deadline); !ok || left < 59*time.Minute || left > time.Hour {
			t.Errorf("embedding download deadline should allow one hour, got %v (deadline present: %t)", left, ok)
		}
		var body string
		var length int64
		status := http.StatusOK
		switch req.URL.Path {
		case "/fixture/encoder/resolve/main/config.json":
			configRequests++
			body = `{"model_type":"bert"}`
			length = int64(len(body))
		case "/fixture/encoder/resolve/main/pytorch_model.bin":
			modelRequests++
			body = "example model bytes"
			length = int64(len(body))
			if modelRequests == 1 {
				length++
			}
		case "/fixture/encoder/resolve/main/vocab.txt":
			vocabRequests++
			status = http.StatusServiceUnavailable
		default:
			return nil, fmt.Errorf("unexpected download %s", req.URL)
		}
		return &http.Response{
			Status: http.StatusText(status), StatusCode: status, ContentLength: length,
			Body: io.NopCloser(strings.NewReader(body)),
		}, nil
	})}

	var events []memory.EmbeddingDownload
	e, err := memory.NewEngine(filepath.Join(home, "memory.db"), nil, func(p memory.EmbeddingDownload) {
		events = append(events, p)
	})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()

	const model = "fixture/encoder"
	dir := filepath.Join(config.SysDir(), "models", model)
	path := filepath.Join(dir, "pytorch_model.bin")
	if _, err := e.EmbedText(t.Context(), "Test local embedding.", model); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("expected incomplete download error, got %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("partial download appeared in the model cache: %v", err)
	}
	if len(events) == 0 {
		t.Fatal("download emitted no progress")
	}
	if last := events[len(events)-1]; !last.Done || !errors.Is(last.Err, io.ErrUnexpectedEOF) {
		t.Fatalf("unexpected failure event: %+v", last)
	}
	if _, err := e.EmbedText(t.Context(), "Retry local embedding.", model); err == nil || !strings.Contains(err.Error(), "Service Unavailable") {
		t.Fatalf("expected vocab download failure, got %v", err)
	}
	if contents, err := os.ReadFile(path); err != nil || string(contents) != "example model bytes" {
		t.Fatalf("retry did not commit the completed file: %q, %v", contents, err)
	}
	if configRequests != 1 || modelRequests != 2 {
		t.Fatalf("unexpected cache reuse, config requests %d, model requests %d", configRequests, modelRequests)
	}
	e.IndexMessage("Agent", "sess_fixture", 0, "Background indexing.", model, nil)
	if vocabRequests != 2 {
		t.Fatalf("background indexing did not attempt the missing model file, vocab requests %d", vocabRequests)
	}
	for _, event := range events {
		if event.File == "pytorch_model.bin" && event.Index == 2 && event.Files == 4 &&
			event.Bytes > 0 && event.Bytes == event.Total && !event.Done {
			return
		}
	}
	t.Fatal("download did not report completed file bytes")
}

func TestEmbeddingProgressAndRollingNotification(t *testing.T) {
	m, _, hooks := newChatTestModel(t)
	p, capture := startIDEWorkspaceTest(t, &m, hooks)
	const first = "fixture/model-ending-in-FIRST-NOTICE-END"
	hooks.OnEmbeddingDownload(memory.EmbeddingDownload{
		Model: first, File: "pytorch_model.bin", Index: 2, Files: 4, Bytes: 4 << 20, Total: 8 << 20,
	})
	capture.waitFor(t, "50%  4.0 MiB/8.0 MiB")

	p.Send(tea.WindowSizeMsg{Width: 60, Height: 20})
	before := len(capture.contents())
	hooks.OnEmbeddingDownload(memory.EmbeddingDownload{Model: first, Done: true})
	hooks.OnEmbeddingDownload(memory.EmbeddingDownload{Model: "SECOND-NOTICE", Done: true})

	timeout := time.NewTimer(8 * time.Second)
	defer timeout.Stop()
	for {
		output := ansi.Strip(capture.contents()[before:])
		end, next := strings.Index(output, "FIRST-NOTICE-END"), strings.Index(output, "SECOND-NOTICE")
		if next >= 0 {
			if end < 0 || next < end {
				t.Fatal("the second notification replaced the first before its tail was displayed")
			}
			return
		}
		select {
		case <-capture.changed:
		case <-timeout.C:
			t.Fatal("the notifications did not finish rolling")
		}
	}
}
