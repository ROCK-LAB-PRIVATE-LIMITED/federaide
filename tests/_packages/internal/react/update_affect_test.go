package react

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/rock-lab/fedlite/internal/affect"
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/llm"
	"github.com/rock-lab/fedlite/internal/mcp"
	"github.com/rock-lab/fedlite/internal/session"
	"github.com/rock-lab/fedlite/internal/store"
)

type testAffectHooks struct {
	mu        sync.Mutex
	logs      []string
	toolCalls []string
	toolErrs  []string
	deltas    []string
}

func (h *testAffectHooks) OnTurnStart(string) {}
func (h *testAffectHooks) OnTurnEnd(string)   {}
func (h *testAffectHooks) OnLog(_ string, msg string) {
	h.mu.Lock()
	h.logs = append(h.logs, msg)
	h.mu.Unlock()
}
func (h *testAffectHooks) OnAIMessageStart(string, string) {}
func (h *testAffectHooks) OnAIMessageDelta(_ string, full string) {
	h.mu.Lock()
	h.deltas = append(h.deltas, full)
	h.mu.Unlock()
}
func (h *testAffectHooks) OnAIMessageEnd(string)    {}
func (h *testAffectHooks) OnThought(string, string) {}
func (h *testAffectHooks) OnToolCall(_ string, _ string, tool string, _ map[string]any) {
	h.mu.Lock()
	h.toolCalls = append(h.toolCalls, tool)
	h.mu.Unlock()
}
func (h *testAffectHooks) OnToolResult(string, string, string, string) {}
func (h *testAffectHooks) OnToolError(_ string, _ string, tool string, _ string) {
	h.mu.Lock()
	h.toolErrs = append(h.toolErrs, tool)
	h.mu.Unlock()
}
func (h *testAffectHooks) ConfirmToolExecution(context.Context, string, string, map[string]any) (bool, string) {
	return true, ""
}
func (h *testAffectHooks) RequestClarification(context.Context, string, string, []string) string {
	return ""
}
func (h *testAffectHooks) RequestTerminalInput(context.Context, string, string, string, string, bool) (string, string) {
	return "abort", ""
}
func (h *testAffectHooks) ConfirmTeamDispatch(context.Context, string, string, []string) bool {
	return false
}

func setupAffectRunnerTest(t *testing.T, handler http.HandlerFunc, emotions bool, noMem bool) (*Runner, config.AgentConfig, *config.Paths, *config.Keystore, *store.DB, *session.SessionManager, *session.AgentManager, *mcp.Manager, *testAffectHooks) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	paths := config.NewPaths(t.TempDir())
	ks := config.NewKeystore(paths, false)
	if err := ks.Unlock("test-master-password"); err != nil {
		t.Fatalf("unlock keystore: %v", err)
	}
	db, err := store.Open(paths.DBPath())
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	am := session.NewAgentManager(paths, ks)
	agent := config.DefaultAgentConfig("Ada")
	agent.BaseURL = srv.URL
	agent.Model = "test-model"
	agent.EnableEmotions = emotions
	streaming := false
	agent.EnableStreaming = &streaming
	if err := am.AddAgent(agent, func() error { return ks.SetAgentAPIKey(agent.Name, false, "test-api-key") }); err != nil {
		t.Fatalf("add agent: %v", err)
	}

	sm := session.NewDetachedSession(paths, db, am, nil)
	if noMem {
		sm.ClearAllContexts(true)
	}
	sm.InitAgentSession(agent, am.AllAgents())
	sm.BroadcastMessage("User", "Hello", false, nil, nil, nil)

	mcpMgr := mcp.NewManager(paths, ks)
	t.Cleanup(mcpMgr.CloseAll)
	hooks := &testAffectHooks{}
	runner := NewRunner(paths, db, ks, llm.NewClient(ks, nil), llm.NewPacer(), mcpMgr, nil, sm, am, hooks)
	return runner, agent, paths, ks, db, sm, am, mcpMgr, hooks
}

func writeChatResponse(t *testing.T, w http.ResponseWriter, content string, calls ...llm.ToolCall) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	payload := map[string]any{
		"choices": []map[string]any{{
			"finish_reason": "stop",
			"message": map[string]any{
				"content":    content,
				"tool_calls": calls,
			},
		}},
	}
	if err := json.NewEncoder(w).Encode(payload); err != nil {
		t.Fatalf("encode response: %v", err)
	}
}

func TestBuildToolRegistryUpdateAffectAndSubagentExclusion(t *testing.T) {
	runner, agent, paths, ks, db, sm, am, mcpMgr, hooks := setupAffectRunnerTest(t, func(w http.ResponseWriter, r *http.Request) {
		writeChatResponse(t, w, "ok")
	}, true, false)

	reg := BuildToolRegistry(paths, ks, runner.client, runner.pacer, nil, agent, ModeSafe, mcpMgr, db, sm, am, hooks)
	entry, ok := reg.Tool(affectToolName)
	if !ok || !entry.BoundToLLM || !entry.IsInternal {
		t.Fatalf("expected %s to be registered as bound internal tool, got ok=%v entry=%+v", affectToolName, ok, entry)
	}
	if !slices.ContainsFunc(reg.llmDefs, func(d llm.ToolDefinition) bool { return d.Function.Name == affectToolName }) {
		t.Fatalf("expected %s in llmDefs", affectToolName)
	}

	for _, scheduled := range []bool{false, true} {
		reg.scheduled = scheduled
		sub := reg.subagentTools()
		if _, has := sub.Tool(affectToolName); has {
			t.Fatalf("scheduled=%v: subagentTools should exclude %s", scheduled, affectToolName)
		}
		if slices.ContainsFunc(sub.llmDefs, func(d llm.ToolDefinition) bool { return d.Function.Name == affectToolName }) {
			t.Fatalf("scheduled=%v: subagent llmDefs should exclude %s", scheduled, affectToolName)
		}
	}

	noMemSM := session.NewDetachedSession(paths, db, am, nil)
	noMemSM.ClearAllContexts(true)
	noMemReg := BuildToolRegistry(paths, ks, runner.client, runner.pacer, nil, agent, ModeSafe, mcpMgr, db, noMemSM, am, hooks)
	if _, has := noMemReg.Tool(affectToolName); has {
		t.Fatalf("expected no-memory registry to exclude %s", affectToolName)
	}

	noEmotions := agent
	noEmotions.EnableEmotions = false
	noEmotionsReg := BuildToolRegistry(paths, ks, runner.client, runner.pacer, nil, noEmotions, ModeSafe, mcpMgr, db, sm, am, hooks)
	if _, has := noEmotionsReg.Tool(affectToolName); has {
		t.Fatalf("expected emotion-disabled registry to exclude %s", affectToolName)
	}

	bgAffect := session.NewBackgroundSession(paths, db, am, nil, config.BackgroundStatePermissions{Memory: false, Affect: true})
	bgReg := BuildToolRegistry(paths, ks, runner.client, runner.pacer, nil, agent, ModeSafe, mcpMgr, db, bgAffect, am, hooks)
	if _, has := bgReg.Tool(affectToolName); !has {
		t.Fatalf("expected background session with Affect=true to include %s", affectToolName)
	}
}

func TestRunnerTerminalAffectOnlySingleRoundTrip(t *testing.T) {
	var requests atomic.Int32
	runner, agent, paths, _, db, sm, _, _, hooks := setupAffectRunnerTest(t, func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		writeChatResponse(t, w, "Happy to help!", llm.ToolCall{
			ID:   "call_affect_1",
			Type: "function",
			Function: llm.FunctionCall{
				Name:      affectToolName,
				Arguments: `{"deltas":{"joy":0.2},"target":"User","thought":"Smooth finish"}`,
			},
		})
	}, true, false)

	res, err := runner.RunWithToolInput(context.Background(), agent, ModeSafe, "", "Hello", nil)
	if err != nil {
		t.Fatalf("RunWithToolInput failed: %v", err)
	}
	if got := requests.Load(); got != 1 {
		t.Fatalf("expected 1 LLM request for terminal update_affect, got %d", got)
	}
	if res.FullAIResponse != "Happy to help!" {
		t.Fatalf("unexpected response: %q", res.FullAIResponse)
	}
	if len(res.ToolCalls) != 0 || len(res.ToolOutputs) != 0 {
		t.Fatalf("expected update_affect omitted from history records, got calls=%v outputs=%v", res.ToolCalls, res.ToolOutputs)
	}
	if len(hooks.toolCalls) != 0 || len(hooks.toolErrs) != 0 {
		t.Fatalf("expected no hook tool events for update_affect, got calls=%v errs=%v", hooks.toolCalls, hooks.toolErrs)
	}
	if res.AffectSnapshot == nil || res.AffectSnapshot.Thought != "Smooth finish" || res.AffectSnapshot.Mood["joy"] <= 0 {
		t.Fatalf("expected joy update and thought in snapshot, got %+v", res.AffectSnapshot)
	}
	cp, err := db.GetCheckpoint(sm.ToolSessionID() + "_" + agent.Name)
	if err != nil || cp == nil || len(cp.Messages) == 0 {
		t.Fatalf("expected saved checkpoint, got cp=%+v err=%v", cp, err)
	}
	last := cp.Messages[len(cp.Messages)-1]
	if last.Role != llm.RoleAssistant || len(last.ToolCalls) != 0 {
		t.Fatalf("expected final checkpoint message without dangling tool_calls, got %+v", last)
	}
	state := affect.LoadInnerState(paths, agent.Name, false, sm.CurrentSessionID())
	if state.Mood["joy"] <= 0 {
		t.Fatalf("expected persisted joy mood > 0, got %+v", state.Mood)
	}
}

func TestRunnerTerminalAffectMalformedLogsWarning(t *testing.T) {
	var requests atomic.Int32
	runner, agent, _, _, _, _, _, _, hooks := setupAffectRunnerTest(t, func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		writeChatResponse(t, w, "Final visible reply.", llm.ToolCall{
			ID:   "call_affect_bad",
			Type: "function",
			Function: llm.FunctionCall{
				Name:      affectToolName,
				Arguments: `{"deltas":{"joy":"bad"}}`,
			},
		})
	}, true, false)

	res, err := runner.RunWithToolInput(context.Background(), agent, ModeSafe, "", "Hello", nil)
	if err != nil {
		t.Fatalf("RunWithToolInput failed: %v", err)
	}
	if requests.Load() != 1 || res.FullAIResponse != "Final visible reply." {
		t.Fatalf("expected single-turn completion, reqs=%d resp=%q", requests.Load(), res.FullAIResponse)
	}
	if !slices.ContainsFunc(hooks.logs, func(msg string) bool {
		return strings.Contains(msg, "Affect update malformed")
	}) {
		t.Fatalf("expected malformed affect log entry, got %v", hooks.logs)
	}
}

func TestRunnerNonTerminalAffectThenReply(t *testing.T) {
	var requests atomic.Int32
	runner, agent, _, _, _, _, _, _, hooks := setupAffectRunnerTest(t, func(w http.ResponseWriter, r *http.Request) {
		step := requests.Add(1)
		if step == 1 {
			writeChatResponse(t, w, "", llm.ToolCall{
				ID:   "call_affect_1",
				Type: "function",
				Function: llm.FunctionCall{
					Name:      affectToolName,
					Arguments: `{"deltas":{"interest":0.15},"thought":"Curious"}`,
				},
			})
			return
		}
		var req struct {
			Messages []struct {
				Role       string         `json:"role"`
				Name       string         `json:"name"`
				Content    string         `json:"content"`
				ToolCallID string         `json:"tool_call_id"`
				ToolCalls  []llm.ToolCall `json:"tool_calls"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatalf("decode request 2: %v", err)
		}
		var sawToolMsg bool
		for _, m := range req.Messages {
			if m.Role == "tool" && m.Name == affectToolName && m.ToolCallID == "call_affect_1" && m.Content == "Affect updated." {
				sawToolMsg = true
			}
		}
		if !sawToolMsg {
			t.Fatalf("expected tool confirmation for update_affect in request 2: %+v", req.Messages)
		}
		writeChatResponse(t, w, "All done!")
	}, true, false)

	res, err := runner.RunWithToolInput(context.Background(), agent, ModeSafe, "", "Hello", nil)
	if err != nil {
		t.Fatalf("RunWithToolInput failed: %v", err)
	}
	if requests.Load() != 2 {
		t.Fatalf("expected 2 requests, got %d", requests.Load())
	}
	if res.FullAIResponse != "All done!" {
		t.Fatalf("unexpected reply: %q", res.FullAIResponse)
	}
	if len(res.ToolCalls) != 0 || len(res.ToolOutputs) != 0 || len(hooks.toolCalls) != 0 {
		t.Fatalf("expected update_affect omitted from recorded calls/outputs/hooks")
	}
	if res.AffectSnapshot == nil || res.AffectSnapshot.Thought != "Curious" || res.AffectSnapshot.Mood["interest"] <= 0 {
		t.Fatalf("expected interest update in snapshot, got %+v", res.AffectSnapshot)
	}
}

func TestRunnerAffectAlongsideOtherToolAndInvalidArgs(t *testing.T) {
	var requests atomic.Int32
	runner, agent, _, _, _, _, _, _, hooks := setupAffectRunnerTest(t, func(w http.ResponseWriter, r *http.Request) {
		switch requests.Add(1) {
		case 1:
			writeChatResponse(t, w, "",
				llm.ToolCall{
					ID:       "call_bad_affect",
					Type:     "function",
					Function: llm.FunctionCall{Name: affectToolName, Arguments: `{"deltas":{"joy":"bad"}}`},
				},
				llm.ToolCall{
					ID:       "call_skills",
					Type:     "function",
					Function: llm.FunctionCall{Name: "list_skills", Arguments: `{}`},
				},
			)
		case 2:
			var req struct {
				Messages []struct {
					Role    string `json:"role"`
					Name    string `json:"name"`
					Content string `json:"content"`
				} `json:"messages"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Fatalf("decode request 2: %v", err)
			}
			var sawErr bool
			for _, m := range req.Messages {
				if m.Role == "tool" && m.Name == affectToolName && strings.HasPrefix(m.Content, "Error: Invalid arguments for 'update_affect'") {
					sawErr = true
				}
			}
			if !sawErr {
				t.Fatalf("expected invalid argument error returned for update_affect, got %+v", req.Messages)
			}
			writeChatResponse(t, w, "Checked skills.", llm.ToolCall{
				ID:       "call_good_affect",
				Type:     "function",
				Function: llm.FunctionCall{Name: affectToolName, Arguments: `{"deltas":{"pride":0.18},"thought":"Recovered"}`},
			})
		default:
			t.Fatalf("unexpected third LLM request")
		}
	}, true, false)

	res, err := runner.RunWithToolInput(context.Background(), agent, ModeSafe, "", "Hello", nil)
	if err != nil {
		t.Fatalf("RunWithToolInput failed: %v", err)
	}
	if len(res.ToolCalls) != 1 || res.ToolCalls[0].Name != "list_skills" {
		t.Fatalf("expected only list_skills in ToolCalls, got %+v", res.ToolCalls)
	}
	if len(res.ToolOutputs) != 1 || res.ToolOutputs[0].Name != "list_skills" {
		t.Fatalf("expected only list_skills in ToolOutputs, got %+v", res.ToolOutputs)
	}
	if !slices.Equal(hooks.toolCalls, []string{"list_skills"}) {
		t.Fatalf("expected only list_skills hook call, got %v", hooks.toolCalls)
	}
	if res.AffectSnapshot == nil || res.AffectSnapshot.Thought != "Recovered" || res.AffectSnapshot.Mood["pride"] <= 0 {
		t.Fatalf("expected pride update from final step, got %+v", res.AffectSnapshot)
	}
}

func TestRunnerBrakeAndSteeringWithUpdateAffect(t *testing.T) {
	var brakeHits int
	var reqs atomic.Int32
	runner, agent, _, _, _, _, _, _, hooks := setupAffectRunnerTest(t, func(w http.ResponseWriter, r *http.Request) {
		reqs.Add(1)
		writeChatResponse(t, w, "Hold on @user",
			llm.ToolCall{
				ID:       "call_affect",
				Type:     "function",
				Function: llm.FunctionCall{Name: affectToolName, Arguments: `{"deltas":{"caution":0.15},"thought":"Braking"}`},
			},
			llm.ToolCall{
				ID:       "call_skills",
				Type:     "function",
				Function: llm.FunctionCall{Name: "list_skills", Arguments: `{}`},
			},
		)
	}, true, false)
	runner = runner.WithIntercomBrake(func() { brakeHits++ })

	res, err := runner.RunWithToolInput(context.Background(), agent, ModeSafe, "", "Hello", nil)
	if err != nil {
		t.Fatalf("brake run failed: %v", err)
	}
	if brakeHits != 1 || reqs.Load() != 1 || len(hooks.toolCalls) != 0 {
		t.Fatalf("expected single-turn brake without running non-affect tools; brakeHits=%d reqs=%d hooks=%v", brakeHits, reqs.Load(), hooks.toolCalls)
	}
	if res.AffectSnapshot == nil || res.AffectSnapshot.Thought != "Braking" || res.AffectSnapshot.Mood["caution"] <= 0 {
		t.Fatalf("expected caution affect update on brake, got %+v", res.AffectSnapshot)
	}

	var steerReqs atomic.Int32
	runner2, agent2, _, _, _, _, _, _, hooks2 := setupAffectRunnerTest(t, func(w http.ResponseWriter, r *http.Request) {
		if steerReqs.Add(1) == 1 {
			writeChatResponse(t, w, "",
				llm.ToolCall{ID: "c1", Type: "function", Function: llm.FunctionCall{Name: "list_skills", Arguments: `{}`}},
				llm.ToolCall{ID: "c2", Type: "function", Function: llm.FunctionCall{Name: affectToolName, Arguments: `{"deltas":{"joy":0.2}}`}},
			)
			return
		}
		writeChatResponse(t, w, "Steered reply.")
	}, true, false)

	steered := false
	res2, err := runner2.RunWithToolInput(context.Background(), agent2, ModeSafe, "", "Hello", func(before bool) ([]string, func()) {
		if before && !steered {
			steered = true
			return []string{"Stop and do X instead"}, func() {}
		}
		return nil, nil
	})
	if err != nil {
		t.Fatalf("steered run failed: %v", err)
	}
	if res2.FullAIResponse != "Steered reply." {
		t.Fatalf("unexpected steered reply: %q", res2.FullAIResponse)
	}
	if len(res2.ToolOutputs) != 1 || res2.ToolOutputs[0].Name != "list_skills" {
		t.Fatalf("expected only list_skills in steered ToolOutputs, got %+v", res2.ToolOutputs)
	}
	if !slices.Equal(hooks2.toolErrs, []string{"list_skills"}) {
		t.Fatalf("expected only list_skills in OnToolError, got %v", hooks2.toolErrs)
	}
}
