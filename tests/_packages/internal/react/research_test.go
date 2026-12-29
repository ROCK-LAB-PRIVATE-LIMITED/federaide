package react

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/tools"
)

func acceptCandidates(body string) string {
	var ids []string
	for i := 1; strings.Contains(body, fmt.Sprintf("\n%d. ", i)); i++ {
		ids = append(ids, fmt.Sprint(i))
	}
	return `{"keep":[` + strings.Join(ids, ",") + `]}`
}

func fixtureResearch(t *testing.T) *researchRun {
	t.Helper()
	r := &researchRun{workspace: t.TempDir(), agent: "Test", settings: config.DefaultGlobalSettings(), budget: subagentBudget{limit: 8000, bytesPerToken: 3}, allowed: func() bool { return true }}
	r.settings.ResearchMinLength = 256
	r.settings.MaxResearchAgents = 2
	r.settings.ResearchContextTokens = 2048
	r.search = func(ctx context.Context, q string, log func(string)) ([]tools.WebResult, string) {
		return []tools.WebResult{{Link: "file:///etc/passwd"}, {Title: "Study " + q, Link: "https://example.org/" + q}, {Link: "https://example.org/" + q + "#dup"}}, ""
	}
	r.fetch = func(ctx context.Context, u string) string {
		if !strings.HasPrefix(u, "https://example.org/") {
			t.Errorf("unexpected fetch %s", u)
		}
		if strings.HasSuffix(u, "offline") {
			return "Error fetching URL: offline"
		}
		return strings.Repeat("Evidence for "+u+" ", 220)
	}
	r.ask = func(ctx context.Context, system, body string, maxOutput int) (string, error) {
		if maxOutput <= 0 || r.budget.textTokens(system+body)+maxOutput > r.budget.limit {
			t.Error("budget overflow")
		}
		switch {
		case strings.HasPrefix(system, "Screen"):
			return acceptCandidates(body), nil
		case strings.HasPrefix(system, "Plan"):
			return `{"title":"../../My Report","tasks":[{"task_name":"First","search_prompt":"one"},{"task_name":"Second","search_prompt":"two"},{"task_name":"Missing","search_prompt":"offline"}]}`, nil
		case strings.HasPrefix(system, "Write"):
			if !strings.Contains(body, "Citation lookup") || !strings.Contains(body, "Evidence for") || strings.Contains(body, "#dup") {
				t.Error(body)
			}
			if strings.Contains(body, "ANNEXURE A") {
				return strings.Repeat("First finding [A1].", 45), nil
			}
			return strings.Repeat("Second finding [B1].", 45), nil
		case strings.HasPrefix(system, "Synthesize"):
			if !strings.Contains(body, `[A1] "Study one"`) || !strings.Contains(body, `[B1] "Study two"`) || strings.Contains(body, "https://") {
				t.Error("incorrect synthesis citation lookup", body)
			}
			if !strings.Contains(body, "First finding") || !strings.Contains(body, "Second finding") {
				t.Error("missing annexes")
			}
			return strings.Repeat("# Combined\n\nCompare [A1] and [B1].", 28), nil
		}
		return "", errors.New("unexpected call")
	}
	return r
}

func TestDeepResearchReports(t *testing.T) {
	for _, target := range []int{256, 5000} {
		t.Run(fmt.Sprint(target), func(t *testing.T) { testResearchReports(t, target) })
	}
}
func testResearchReports(t *testing.T, target int) {
	t.Setenv("HOME", t.TempDir())
	r := fixtureResearch(t)
	r.settings.ResearchMinLength = target
	var mu sync.Mutex
	active := map[uint64]bool{}
	r.progress = func(e SubagentProgress) {
		mu.Lock()
		defer mu.Unlock()
		if e.Phase == SubagentDone {
			delete(active, e.ID)
		} else {
			active[e.ID] = true
		}
	}
	// Hold each search until both planned workers are in flight.
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	entered := make(chan struct{}, 2)
	both := make(chan struct{})
	var release sync.Once
	search := r.search
	r.search = func(ctx context.Context, q string, log func(string)) ([]tools.WebResult, string) {
		select {
		case entered <- struct{}{}:
		case <-ctx.Done():
			return nil, "timeout"
		}
		if len(entered) == 2 {
			release.Do(func() { close(both) })
		}
		select {
		case <-both:
			return search(ctx, q, log)
		case <-ctx.Done():
			return nil, "timeout"
		}
	}
	result, err := r.run(ctx, "Example", "Compare evidence")
	if err != nil || strings.Contains(result, "ANNEXURE C") || !strings.Contains(result, "https://example.org/one") {
		t.Fatal(result, err)
	}
	if len(active) != 0 {
		t.Fatal("progress left active")
	}
	md, _, _ := strings.Cut(result, "\n")
	if !filepath.IsLocal(md) || filepath.Base(md) != "My_Report.md" {
		t.Fatal(md)
	}
	dir := filepath.Join(r.workspace, filepath.Dir(md))
	if target == 5000 {
		log, err := os.ReadFile(filepath.Join(dir, "research_status.log"))
		if err != nil || strings.Count(string(log), "Accepted best cited draft after 10 attempts") != 3 {
			t.Fatal(err, string(log))
		}
	}
	for _, name := range []string{"My_Report", "ANNEXURE_A_First", "ANNEXURE_B_Second"} {
		for _, ext := range []string{".md", ".pdf"} {
			raw, err := os.ReadFile(filepath.Join(dir, name+ext))
			if name != "ANNEXURE_B_Second" {
				if ext == ".md" && strings.Count(string(raw), "[A1](https://example.org/one)") < 2 {
					t.Error("missing inline or bibliography link", name)
				}
				if ext == ".pdf" && strings.Count(string(raw), "https://example.org/one") < 2 {
					t.Error("missing PDF link annotations", name)
				}
			}
			if err != nil || len(raw) == 0 || ext == ".pdf" && !strings.HasPrefix(string(raw), "%PDF-") {
				t.Fatal(name, ext, err)
			}
		}
	}
}
func TestResearchFailureModes(t *testing.T) {
	r := fixtureResearch(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := r.run(ctx, "x", ""); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	r.allowed = func() bool { return false }
	if _, err := r.run(t.Context(), "x", ""); err == nil {
		t.Fatal("ignored permissions")
	}
	r = fixtureResearch(t)
	r.fetch = func(context.Context, string) string { return "" }
	if _, err := r.run(t.Context(), "x", ""); err == nil {
		t.Fatal("fabricated evidence")
	}
	r = fixtureResearch(t)
	r.ask = func(context.Context, string, string, int) (string, error) { return "fake [A99]", nil }
	if _, err := r.write(t.Context(), "", "", []researchSource{{id: "[A1]", link: "https://example.org"}}, 256); err == nil {
		t.Fatal("bad citation accepted")
	}
	if _, err := r.plan(t.Context(), "x"); err == nil {
		t.Fatal("invalid plan accepted")
	}
}
func TestResearchWorkspaceBoundary(t *testing.T) {
	r := fixtureResearch(t)
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(r.workspace, "research")); err != nil {
		t.Skip(err)
	}
	if _, err := r.run(t.Context(), "x", ""); err == nil {
		t.Fatal("wrote outside workspace")
	}
}

func TestResearchBucketEnforced(t *testing.T) {
	r := fixtureResearch(t)
	r.settings.MaxResearchAgents = 3
	ask := r.ask
	r.ask = func(ctx context.Context, system, body string, n int) (string, error) {
		if strings.HasPrefix(system, "Generate") {
			return "offline", nil
		}
		if strings.HasPrefix(system, "Synthesize") && !strings.Contains(body, "Missing: ANNEXURE C - Missing") {
			t.Error("missing coverage gap")
		}
		return ask(ctx, system, body, n)
	}
	result, err := r.run(t.Context(), "topic", "")
	if err != nil || !strings.Contains(result, "Partial research (2/3") {
		t.Fatal(result, err)
	}
	md, _, _ := strings.Cut(result, "\n")
	log, err := os.ReadFile(filepath.Join(r.workspace, filepath.Dir(md), "research_status.log"))
	if err != nil || !strings.Contains(string(log), "ANNEXURE C - Missing: evidence bucket incomplete (0/2048") {
		t.Fatal(string(log), err)
	}
}
func TestResearchFollowUp(t *testing.T) {
	r := fixtureResearch(t)
	r.settings.ResearchContextTokens = 10000
	searches, folds := 0, 0
	r.ask = func(ctx context.Context, system, body string, n int) (string, error) {
		switch {
		case strings.HasPrefix(system, "Screen"):
			return acceptCandidates(body), nil
		case strings.HasPrefix(system, "Generate"):
			searches++
			return "three\nfour\nfive", nil
		case strings.HasPrefix(system, "Condense"):
			folds++
			return "notes [A1]", nil
		case strings.HasPrefix(system, "Write"):
			return strings.Repeat("finding [A1] [A2] [A3] [A4]", 35), nil
		}
		return "", errors.New("unexpected request")
	}
	r.fetch = func(ctx context.Context, u string) string {
		if strings.HasSuffix(u, "two") {
			u = "https://example.org/one"
		}
		return u + strings.Repeat("x", 9000)
	}
	m := r.investigate(t.Context(), "test", researchTask{Queries: []string{"one", "two"}}, 0)
	if m.err != nil || m.tokens < 12000 || m.tokens > 15000 || searches != 1 || folds == 0 || len(m.sources) != 4 {
		t.Fatal(m, searches, folds)
	}
}

func TestResearchRetriesInPlace(t *testing.T) {
	r := fixtureResearch(t)
	r.settings.QuotaRetryDelay = 0
	r.settings.APIRetryDelay = 0
	search, fetch, ask := r.search, r.fetch, r.ask
	searches, reads, writes := 0, 0, 0
	waits := 0
	r.progress = func(ev SubagentProgress) {
		if ev.Phase == SubagentRetrying {
			waits++
			if ev.Detail == "" || ev.EvidenceTarget != 2048 {
				t.Fatal(ev)
			}
		}
		if ev.Phase == SubagentReporting && (ev.EvidenceTokens != 3072 || ev.RemainingPct != 0) {
			t.Fatal(ev)
		}
	}
	r.search = func(ctx context.Context, q string, log func(string)) ([]tools.WebResult, string) {
		searches++
		if searches == 1 {
			return nil, "Search failed: HTTP 429"
		}
		return search(ctx, q, log)
	}
	r.fetch = func(ctx context.Context, url string) string {
		reads++
		if reads == 1 {
			return "Error fetching URL: HTTP 503"
		}
		return strings.Repeat(fetch(ctx, url), 2)
	}
	r.ask = func(ctx context.Context, system, body string, n int) (string, error) {
		if strings.HasPrefix(system, "Screen") {
			return acceptCandidates(body), nil
		}
		writes++
		switch writes {
		case 1:
			return "", errors.New("HTTP 400: context_length_exceeded")
		case 2:
			return "", nil
		case 3:
			return "bad citation [A99]", nil
		case 4:
			return "too short [A1]", nil
		}
		return ask(ctx, system, body, n)
	}
	m := r.investigate(t.Context(), "test", researchTask{Prompt: "one"}, 0)
	if waits != 2 || m.err != nil || searches != 2 || reads != 2 || writes != 5 || m.tokens != 3072 {
		t.Fatal(m.err, searches, reads, writes, m.tokens)
	}
	ctx, cancel := context.WithCancel(t.Context())
	r.settings.QuotaRetryDelay = 120
	err := r.retryWeb(ctx, func() string { cancel(); return "HTTP 429" }, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestResearchRejectsUnrelatedLeadsAndPivots(t *testing.T) {
	r := fixtureResearch(t)
	queries := 0
	r.search = func(ctx context.Context, q string, log func(string)) ([]tools.WebResult, string) {
		queries++
		if q == "specific" {
			return []tools.WebResult{{Title: "Relevant study", Link: "https://example.org/study"}}, ""
		}
		return []tools.WebResult{{Title: "Robotics", Snippet: "knowledge distillation", Link: "https://example.org/robot"}, {Title: "Relevant title", Link: "https://example.org/misleading"}}, ""
	}
	r.fetch = func(ctx context.Context, link string) string {
		switch link {
		case "https://example.org/robot":
			t.Fatal("fetched rejected lead")
		case "https://example.org/misleading":
			return strings.Repeat("wrong domain ", 600)
		}
		return strings.Repeat("relevant evidence ", 400)
	}
	r.ask = func(ctx context.Context, system, body string, n int) (string, error) {
		switch {
		case strings.HasPrefix(system, "Screen search"):
			if strings.Contains(body, "Robotics") {
				return `{"keep":[2],"reason":"wrong sense"}`, nil
			}
			return `{"keep":[1]}`, nil
		case strings.HasPrefix(system, "Screen source"):
			if strings.Contains(body, "wrong domain") {
				return `{"keep":[],"reason":"unrelated page"}`, nil
			}
			return acceptCandidates(body), nil
		case strings.HasPrefix(system, "Generate"):
			if !strings.Contains(body, "unrelated page") {
				t.Fatal("missing rejection feedback")
			}
			return "specific", nil
		case strings.HasPrefix(system, "Write"):
			if strings.Contains(body, "wrong domain") || !strings.Contains(body, "relevant evidence") {
				t.Fatal("contaminated notes")
			}
			return strings.Repeat("Supported conclusion [A1]. ", 40), nil
		}
		return "", errors.New("unexpected step")
	}
	m := r.investigate(t.Context(), "Chemical separation", researchTask{Prompt: "distillation"}, 0)
	if m.err != nil || queries != 2 || m.tokens < 2400 || m.tokens > 2410 || len(m.sources) != 1 || m.sources[0].id != "[A1]" || m.sources[0].link != "https://example.org/study" {
		t.Fatal(m.err, queries, m.tokens, m.sources)
	}
}

func TestResearchScreenFailsClosed(t *testing.T) {
	r := fixtureResearch(t)
	r.ask = func(context.Context, string, string, int) (string, error) { return `{"keep":[1,99]}`, nil }
	if _, _, err := r.screen(t.Context(), "scope", "search results", []string{"one"}); err == nil {
		t.Fatal("accepted invalid indices")
	}
	r.ask = func(context.Context, string, string, int) (string, error) { return `{"keep":[2]}`, nil }
	got, _, err := r.selectEvidence(t.Context(), "scope", strings.Repeat("x", 768)+"accepted", 2048)
	if err != nil || got != "accepted" {
		t.Fatal(err, got)
	}
	if sources := citedSources("only [A2]", []researchSource{{id: "[A1]", title: "rejected"}, {id: "[A2]", title: "used"}}); len(sources) != 1 || sources[0].title != "used" {
		t.Fatal(sources)
	}
}

func TestResearchShortReportFallback(t *testing.T) {
	r := fixtureResearch(t)
	r.settings.ResearchReportAttempts = 12
	best := strings.Repeat("short [A1]. ", 12)
	calls := 0
	r.ask = func(_ context.Context, system, _ string, _ int) (string, error) {
		calls++
		switch calls {
		case 1:
			return best, nil
		case 2:
			want := fmt.Sprintf("%d tokens short", 256-r.budget.textTokens(best))
			if !strings.Contains(system, want) {
				t.Fatalf("missing %q in %s", want, system)
			}
			return "", nil
		case 3:
			return strings.Repeat("invalid [Z1]. ", 100), nil
		case 4:
			return strings.Repeat("partial [A1] incomplete", 100), nil
		}
		return "tiny [A1].", nil
	}
	if got, err := r.write(t.Context(), "", "", []researchSource{{id: "[A1]", link: "link"}}, 256); err != nil || got != strings.TrimSpace(best) || calls != 12 {
		t.Fatal(got, err, calls)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	calls = 0
	ask := r.ask
	r.ask = func(ctx context.Context, sys, body string, n int) (string, error) {
		if calls == 1 {
			cancel()
		}
		return ask(ctx, sys, body, n)
	}
	if _, err := r.write(ctx, "", "", []researchSource{{id: "[A1]", link: "link"}}, 256); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestResearchPartialSynthesis(t *testing.T) {
	r := fixtureResearch(t)
	ask := r.ask
	r.ask = func(ctx context.Context, system, body string, output int) (string, error) {
		if strings.HasPrefix(system, "Write") && strings.Contains(body, "ANNEXURE A") {
			return "Unsupported claim [A99].", nil
		}
		if strings.HasPrefix(system, "Synthesize") {
			if !strings.Contains(body, "Missing: ANNEXURE A - First") || !strings.Contains(body, "Second finding") || strings.Contains(body, "Unsupported claim") {
				t.Fatal(body)
			}
			return strings.Repeat("Second finding [B1].", 45), nil
		}
		return ask(ctx, system, body, output)
	}
	result, err := r.run(t.Context(), "Example", "")
	if err != nil || !strings.Contains(result, "Partial research (1/2") || strings.Contains(result, "https://example.org/one") {
		t.Fatal(result, err)
	}
	md, _, _ := strings.Cut(result, "\n")
	data, err := os.ReadFile(filepath.Join(r.workspace, md))
	if err != nil || !strings.Contains(string(data), "Missing: ANNEXURE A - First") || !strings.Contains(string(data), "https://example.org/two") {
		t.Fatal(string(data), err)
	}
}

func TestResearchCitationDestinations(t *testing.T) {
	sources := []researchSource{
		{"[A1]", "One", "https://example.org/a_(study)?v=1&b=2"},
		{"[B1]", "Two", "https://example.org/b"},
	}
	got := renderResearchCitations("Check [B1] and [A1].", sources)
	if !strings.HasPrefix(got, "Check [B1](https://example.org/b) and [A1](https://example.org/a_%28study%29?v=1&b=2).") ||
		!strings.Contains(got, "## Sources") || !strings.Contains(got, ") One") || !strings.Contains(got, ") Two") {
		t.Fatal(got)
	}
}
