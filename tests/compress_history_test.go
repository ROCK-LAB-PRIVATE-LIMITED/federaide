package tests

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/rock-lab/fedlite/internal/compress"
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/llm"
	"github.com/rock-lab/fedlite/internal/session"
	"github.com/rock-lab/fedlite/internal/store"
)

func summaryProvider(t *testing.T, answer func(string) string) (*config.Paths, *llm.Client, config.AgentConfig) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	p := config.NewPaths(t.TempDir())
	keys := config.NewKeystore(p, false)
	if err := keys.Unlock("test-only"); err != nil {
		t.Fatal(err)
	}
	if err := keys.SetAgentAPIKey("Rita", false, "fixture"); err != nil {
		t.Fatal(err)
	}
	old := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = old })
	http.DefaultTransport = embeddingTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "summary.invalid" {
			return nil, fmt.Errorf("unexpected request %s", r.URL)
		}
		var req struct{ Messages []struct{ Content string } }
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Messages) != 1 {
			t.Fatalf("invalid request %v", err)
		}
		text := answer(req.Messages[0].Content)
		reason := "stop"
		if text == "partial-summary" {
			reason = "length"
		}
		body := fmt.Sprintf(`{"choices":[{"message":{"content":%q},"finish_reason":%q}]}`, text, reason)
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	return p, llm.NewClient(keys, nil), config.AgentConfig{Name: "Rita", Model: "fixture", BaseURL: "https://summary.invalid/v1", MaxTokens: 512, TokenEquivalentCharNumber: 1}
}

func TestCompressionCommitsOnlyCompleteSummary(t *testing.T) {
	for _, answer := range []string{"new-summary", "partial-summary", "  ", "### [SYSTEM HISTORICAL RECALL SUMMARY]"} {
		t.Run(answer, func(t *testing.T) {
			p, client, a := summaryProvider(t, func(prompt string) string {
				for _, text := range []string{"previous-summary", "user-goal", "short-result", "urgent-remark", "next-task"} {
					if !strings.Contains(prompt, text) {
						t.Errorf("missing %s", text)
					}
				}
				if strings.Contains(prompt, "raw-result") {
					t.Error("ignored previously compressed output")
				}
				return answer
			})
			db, err := store.Open(filepath.Join(t.TempDir(), "history.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			sm := session.NewDetachedSession(p, db, nil, nil)
			original := []session.HistoryMessage{
				{Role: "system", Content: "permanent"},
				{Role: "ai", Content: "### [SYSTEM HISTORICAL RECALL SUMMARY]\nprevious-summary"},
				{Role: "human", Content: "user-goal [Attached Image: diagram.png]"},
				{Role: "ai", Content: "completed", ToolOutputs: []session.ToolOutputRecord{{Name: "read", GlobalID: 42, Content: "raw-result", CompressedContent: "short-result", UserRemarks: []string{"urgent-remark"}}}},
			}
			sm.SetHistory(a.Name, original)
			thread := sm.CurrentSessionID() + "_" + a.Name
			if err := db.PutCheckpoint(thread, 2, []llm.Message{{Role: llm.RoleUser, Content: "resume"}}); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			compress.CompressHistory(ctx, p, db, sm, client, nil, a, true, "next-task", nil, func(s string) { t.Log(s) })
			got := sm.GetHistory(a.Name)
			cp, err := db.GetCheckpoint(thread)
			if err != nil {
				t.Fatal(err)
			}
			if answer != "new-summary" {
				if !reflect.DeepEqual(got, original) || cp == nil {
					t.Fatal("incomplete summary destroyed history or resume checkpoint")
				}
				return
			}
			if cp != nil || len(got) < 2 || got[0].Content != "permanent" || !strings.Contains(got[1].Content, answer) || !strings.Contains(got[1].Content, session.CutoffHash(session.NormalizeMsgContent("completed"))) {
				t.Fatalf("invalid replacement %+v", got)
			}
			var tail string
			for _, m := range got[2:] {
				tail += m.Content
			}
			if strings.Count(tail, `id="42"`) != 1 || strings.Count(tail, "diagram.png") != 1 {
				t.Errorf("lost or duplicated references %q", tail)
			}
		})
	}
}

func TestMinicompressPreservesRawOutputAndRollsForward(t *testing.T) {
	for _, last := range []string{"final-summary", ""} {
		t.Run("last="+last, func(t *testing.T) {
			_, client, a := summaryProvider(t, func(prompt string) string {
				if strings.Contains(prompt, "tail-marker") {
					if !strings.Contains(prompt, "first-summary") {
						t.Error("lost preceding summary")
					}
					return last
				}
				if !strings.Contains(prompt, "first-marker") {
					t.Error("missing first chunk")
				}
				return "first-summary"
			})
			input := "first-marker" + strings.Repeat("x", 1000) + "tail-marker"
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			got, raw := compress.ApplyMinicompressIfNeeded(ctx, client, nil, "read", nil, input, a, nil)
			if raw != input || last == "" && got != input || last != "" && !strings.HasSuffix(got, last) {
				t.Errorf("incorrect summary or raw fallback: %.150s", got)
			}
		})
	}
}

func TestCompressionBudgetAndVerbatimBoundary(t *testing.T) {
	for _, mode := range []string{"pre", "post", "manual", "incomplete"} {
		t.Run(mode, func(t *testing.T) {
			calls := 0
			p, client, a := summaryProvider(t, func(prompt string) string {
				calls++
				if strings.Contains(prompt, "keep-exact") {
					t.Error("verbatim tail was sent for summarization")
				}
				if calls == 1 {
					if !strings.Contains(prompt, "first-piece") {
						t.Error("missing start of history")
					}
					return "first-pass"
				}
				if !strings.Contains(prompt, "last-piece") || !strings.Contains(prompt, "first-pass") {
					t.Error("missing final chunk or previous summary")
				}
				if mode == "incomplete" {
					return ""
				}
				return "all-pieces"
			})
			gs := config.LoadGlobalSettings()
			gs.KeepVerbatimCount = 1
			gs.PrecompressMode = "self"
			if err := config.SaveGlobalSettings(gs); err != nil {
				t.Fatal(err)
			}
			db, err := store.Open(filepath.Join(t.TempDir(), "chat.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			sm := session.NewDetachedSession(p, db, nil, nil)
			original := []session.HistoryMessage{{Role: "system", Content: "instructions"}, {Role: "human", Content: "first-piece" + strings.Repeat("x", 2200) + "last-piece"}}
			if mode == "manual" {
				original = append(original, session.HistoryMessage{Role: "ai", Content: "keep-exact"})
			}
			sm.SetHistory(a.Name, original)
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			log := func(s string) { t.Log(s) }
			switch mode {
			case "manual":
				compress.CompressHistory(ctx, p, db, sm, client, nil, a, false, "", nil, log)
			case "pre":
				a.MaxTokens = int(compress.EstimateHistoryTokens(original, a))
				compress.CheckAndRunPrecompress(ctx, p, db, sm, nil, client, nil, a, "", log)
				if calls != 0 {
					t.Fatal("compressed at exact budget")
				}
				compress.CheckAndRunPrecompress(ctx, p, db, sm, nil, client, nil, a, "x", log)
			default:
				compress.CheckAndRunAutocompress(ctx, p, db, sm, client, nil, a, log)
			}
			got := sm.GetHistory(a.Name)
			if calls != 2 {
				t.Fatalf("expected two requests, got %d", calls)
			}
			if mode == "incomplete" {
				if !reflect.DeepEqual(got, original) {
					t.Error("partial summary replaced history")
				}
				return
			}
			if len(got) != len(original) || !strings.Contains(got[1].Content, "all-pieces") || mode == "manual" && !reflect.DeepEqual(got[2], original[2]) {
				t.Fatalf("wrong summary or tail %+v", got)
			}
		})
	}
}

func TestCompressionUsesOnlyEligiblePeer(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	p := config.NewPaths(t.TempDir())
	ks := config.NewKeystore(p, false)
	if err := ks.Unlock("fixture"); err != nil {
		t.Fatal(err)
	}
	am := session.NewAgentManager(p, ks)
	for _, name := range []string{"Ada", "Bob"} {
		if err := am.SaveAgent(config.DefaultAgentConfig(name)); err != nil {
			t.Fatal(err)
		}
	}
	if err := ks.SetAgentAPIKey("Ada", false, "test-only"); err != nil {
		t.Fatal(err)
	}
	sm := session.NewDetachedSession(p, nil, am, nil)
	client := llm.NewClient(ks, nil)
	for _, tag := range []string{`<AGENT_INTERCOM sender="Ada">`, `<AGENT_INTERCOM_TOOL_RESPONSE agent="Ada">`} {
		sm.SetHistory("Rita", []session.HistoryMessage{{Role: "human", Content: tag}, {Role: "human", Content: `<AGENT_INTERCOM sender="Bob">`}})
		if peer := compress.GetLastResponderAgent(sm, am, client, "Rita"); peer == nil || peer.Name != "Ada" {
			t.Errorf("failed to skip keyless responder: %+v", peer)
		}
	}
	sm.SetHistory("Rita", []session.HistoryMessage{{Role: "human", Content: `<AGENT_INTERCOM sender="Ada">`}, {Role: "ai", Content: "done"}})
	if peer := compress.GetLastResponderAgent(sm, am, client, "Rita"); peer != nil {
		t.Fatal("borrowed stale responder")
	}
	sm.SetHistory("Ada", []session.HistoryMessage{{Role: "ai", Content: "reply"}})
	if peer := compress.GetLastResponderAgent(sm, am, client, "Rita"); peer == nil || peer.Name != "Ada" {
		t.Error("missed active fallback")
	}
}

func TestDelegatedCompressionPreservesMediaAndUniqueStubs(t *testing.T) {
	const image = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII="
	calls := 0
	p, client, a := summaryProvider(t, func(prompt string) string {
		calls++
		if strings.Contains(prompt, image) {
			t.Error("sent encoded bytes to text-only model")
		}
		if calls == 1 {
			return "partial-summary"
		}
		return "recovered-summary"
	})
	db, err := store.Open(p.DBPath())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	sm := session.NewDetachedSession(p, db, nil, nil)
	const stub = `<AGENT_INTERCOM_TOOL_RESPONSE agent="Bob" id="3">original</AGENT_INTERCOM_TOOL_RESPONSE>`
	sm.SetHistory(a.Name, []session.HistoryMessage{{Role: "system", Content: "system"}, {Role: "human", Content: stub + stub + " [ImageBase64: data:image/png;base64," + image + "] [ImageBase64: data:image/png;base64,?] [ImageBase64: data:image/png;base64,{placeholder}]"}})
	borrowed := a
	borrowed.Model = "backup"
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	compress.CompressHistory(ctx, p, db, sm, client, nil, a, true, "", &borrowed, nil)
	got := sm.GetHistory(a.Name)
	if calls != 2 || len(got) != 4 || !strings.Contains(got[1].Content, "recovered-summary") || got[3].Content != stub {
		t.Fatalf("failed fallback or duplicated references: %+v", got)
	}
	_, path, ok := strings.Cut(got[2].Content, "[Attached Image: ")
	data, err := os.ReadFile(strings.TrimSuffix(path, "]"))
	if !ok || err != nil || base64.StdEncoding.EncodeToString(data) != image {
		t.Errorf("inline image not preserved %v", err)
	}
}

func TestMinicompressCancellationAndTokenBudget(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	calls := 0
	_, client, a := summaryProvider(t, func(string) string { calls++; cancel(); return "first-pass" })
	for _, size := range []int{0, 512, 2048} {
		text := strings.Repeat("x", size)
		short, raw := compress.ApplyMinicompressIfNeeded(ctx, client, nil, "read", nil, text, a, func(s string) { t.Log(s) })
		if short != text || raw != text || size <= 512 && calls != 0 {
			t.Fatalf("incorrect fallback at %d bytes", size)
		}
	}
	if calls != 1 {
		t.Fatalf("continued after cancellation: %d requests", calls)
	}
}

func TestHistoryBudgetAccountsForToolCallsAndRemarks(t *testing.T) {
	a := config.AgentConfig{TokenEquivalentCharNumber: 1}
	calls := []session.ToolCallRecord{{Name: "read", Args: map[string]any{"path": "notes.md"}}}
	wire, err := json.Marshal(calls)
	if err != nil {
		t.Fatal(err)
	}
	history := []session.HistoryMessage{{Content: "ask", ToolCalls: calls, ToolOutputs: []session.ToolOutputRecord{
		{Content: "large original", CompressedContent: "short", UserRemarks: []string{"more", "please"}},
		{Content: "raw"},
	}}}
	want := float64(len(wire) + len("askshortmorepleaseraw"))
	if got := compress.EstimateHistoryTokens(history, a); got != want {
		t.Fatalf("charged %v, want %v", got, want)
	}
	if got := compress.EstimateHistoryTokens(history, config.AgentConfig{}); got != want/3.9 {
		t.Fatalf("default token budget %v", got)
	}
}

func TestCompressionWithMissingCredentialsDoesNotSendOrRewrite(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	p := config.NewPaths(t.TempDir())
	ks := config.NewKeystore(p, false)
	if err := ks.Unlock("fixture"); err != nil {
		t.Fatal(err)
	}
	client := llm.NewClient(ks, nil)
	a := config.AgentConfig{Name: "Rita", MaxTokens: 1}
	sm := session.NewDetachedSession(p, nil, nil, nil)
	original := []session.HistoryMessage{{Role: "system", Content: "setup"}, {Role: "human", Content: "private"}}
	sm.SetHistory(a.Name, original)
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	log := func(s string) { t.Log(s) }
	compress.CompressHistory(ctx, p, nil, sm, client, nil, a, true, "", nil, log)
	if !reflect.DeepEqual(sm.GetHistory(a.Name), original) {
		t.Error("rewrote history without credentials")
	}
	const raw = "long private output"
	if short, full := compress.ApplyMinicompressIfNeeded(ctx, client, nil, "read", nil, raw, a, log); short != raw || full != raw {
		t.Error("missing original tool output")
	}
}
