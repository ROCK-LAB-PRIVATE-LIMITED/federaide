package tests

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/llm"
	"github.com/rock-lab/fedlite/internal/memory"
	"github.com/rock-lab/fedlite/internal/react"
	"github.com/rock-lab/fedlite/internal/session"
)

const commonSkillsToolName = "searchcommonsweskills"

func skillsHTTPResponse(status int, body string) (*http.Response, error) {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
}

func TestCommonSkillExpiresAfterTurn(t *testing.T) {
	_, o, _ := newChatTestModel(t)
	settings := config.LoadGlobalSettings()
	settings.SkillRepositories = []string{"example/playbooks"}
	settings.SkillRepositoriesOptedIn = true
	if err := config.SaveGlobalSettings(settings); err != nil {
		t.Fatal(err)
	}
	agent := o.ActiveAgent()
	stream := false
	agent.EnableStreaming = &stream
	agent.EnableEmotions = false
	agent.BaseURL = "http://127.0.0.1:9234/v1"
	if err := o.Keystore.SetAgentAPIKey(agent.Name, false, "test-key"); err != nil {
		t.Fatal(err)
	}

	const marker = "current-turn-only playbook"
	const thread = "common-skills-turn-test"
	history := []session.HistoryMessage{{Role: "system", Content: "Test system rules."}, {Role: "human", Content: "Find a test-first skill."}}
	o.Sessions.SetHistory(agent.Name, history)
	prev := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = prev })
	providerCalls := 0
	http.DefaultTransport = embeddingTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host == "api.github.com" && req.URL.Path == "/repos/example/playbooks/git/trees/HEAD" {
			return skillsHTTPResponse(http.StatusOK, `{"tree":[{"path":"engineering/test-first/SKILL.md","type":"blob","mode":"100644"}]}`)
		}
		if req.URL.Host == "raw.githubusercontent.com" {
			switch req.URL.Path {
			case "/example/playbooks/HEAD/engineering/test-first/SKILL.md":
				return skillsHTTPResponse(http.StatusOK, "# TDD\n"+marker)
			default:
				return nil, fmt.Errorf("unexpected skill file %s", req.URL)
			}
		}

		var body struct {
			Messages []llm.Message
			Tools    []llm.ToolDefinition
		}
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
			return nil, err
		}
		call := func(id, name, args string) llm.ToolCall {
			return llm.ToolCall{ID: id, Type: "function", Function: llm.FunctionCall{Name: name, Arguments: args}}
		}
		var reply any
		providerCalls++
		switch providerCalls {
		case 1:
			if !slices.ContainsFunc(body.Tools, func(def llm.ToolDefinition) bool { return def.Function.Name == commonSkillsToolName }) {
				t.Fatal("skill search unavailable in PLAN mode")
			}
			reply = map[string]any{"tool_calls": []llm.ToolCall{
				call("catalog", commonSkillsToolName, "{\"query\":\"test-first\"}"),
			}}
		case 2:
			last := body.Messages[len(body.Messages)-1]
			if last.Role != llm.RoleTool || !strings.Contains(last.Content, "engineering/test-first") {
				t.Fatalf("agent received the wrong catalog: %+v", last)
			}
			reply = map[string]any{"tool_calls": []llm.ToolCall{
				call("selected", commonSkillsToolName, "{\"skill\":\"engineering/test-first\"}"),
				call("library", "list_skills", "{}"),
			}}
		case 3:
			if !slices.ContainsFunc(body.Messages, func(m llm.Message) bool {
				return m.Role == llm.RoleTool && m.ToolCallID == "selected" && strings.Contains(m.Content, marker)
			}) {
				t.Fatal("first turn did not receive the selected playbook")
			}
			reply = map[string]string{"content": "First turn done."}
		case 4:
			assertCommonSkillAbsent(t, body.Messages, marker)
			if !slices.ContainsFunc(body.Messages, func(m llm.Message) bool {
				return m.Role == llm.RoleTool && m.ToolCallID == "library"
			}) || !strings.Contains(body.Messages[len(body.Messages)-1].Content, "follow-up") {
				t.Fatal("removing the temporary skill also removed ordinary context")
			}
			reply = map[string]string{"content": "Second turn done."}
		default:
			return nil, fmt.Errorf("unexpected provider call %d", providerCalls)
		}
		raw, err := json.Marshal(map[string]any{"choices": []any{map[string]any{"message": reply}}})
		if err != nil {
			return nil, err
		}
		return skillsHTTPResponse(http.StatusOK, string(raw))
	})

	first, err := o.Runner.RunWithToolInput(t.Context(), agent, react.ModeSafe, thread, "Find a test-first skill.", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(first.ToolCalls) != 1 || len(first.ToolOutputs) != 1 || first.ToolOutputs[0].Name != "list_skills" {
		t.Fatalf("wrong calls or outputs queued for transcript: %+v", first)
	}
	state, err := o.DB.GetCheckpoint(thread)
	if err != nil || state == nil {
		t.Fatalf("checkpoint: %v, %v", state, err)
	}
	assertCommonSkillAbsent(t, state.Messages, marker)
	if len(memory.ListPassiveSkillNames(o.Paths, agent.Name)) != 0 {
		t.Fatal("the remote skill was saved to the library")
	}
	o.Sessions.SetHistory(agent.Name, append(history, session.HistoryMessage{Role: "human", Content: "A follow-up."}))
	if _, err := o.Runner.RunWithToolInput(t.Context(), agent, react.ModeSafe, thread, "A follow-up.", nil); err != nil {
		t.Fatal(err)
	}
	if providerCalls != 4 {
		t.Fatalf("provider calls = %d, want 4", providerCalls)
	}
}

func assertCommonSkillAbsent(t *testing.T, messages []llm.Message, marker string) {
	t.Helper()
	for _, m := range messages {
		if m.Name == commonSkillsToolName || strings.Contains(m.Content, marker) ||
			slices.ContainsFunc(m.ToolCalls, func(call llm.ToolCall) bool { return call.Function.Name == commonSkillsToolName }) {
			t.Fatalf("temporary skill persisted: %+v", m)
		}
	}
}

func TestCommonSkillRepositoriesCanBeConfigured(t *testing.T) {
	m, o, _ := newChatTestModel(t)
	submit := func(s string) {
		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)})
		m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	}
	catalogTool := func() (react.ToolEntry, bool) {
		reg := react.BuildToolRegistry(o.Paths, o.Keystore, o.LLMClient, o.Pacer, o.Memory, o.ActiveAgent(), react.ModeSafe, o.MCP, o.DB, o.Sessions, o.Agents, o.Hooks)
		return reg.Tool(commonSkillsToolName)
	}
	if _, ok := catalogTool(); ok {
		t.Fatal("skill catalog tool was available without configured repositories")
	}
	legacy := config.LoadGlobalSettings()
	legacy.SkillRepositories = []string{"mattpocock/skills", "example/old-playbooks"}
	if err := config.SaveGlobalSettings(legacy); err != nil {
		t.Fatal(err)
	}
	if _, ok := catalogTool(); ok {
		t.Fatal("old bundled repository still enables the tool")
	}

	submit("/settings skill_repositories mattpocock/skills, https://github.com/example/playbooks.git")
	if got := config.LoadGlobalSettings().SkillRepositories; !slices.Equal(got, []string{"mattpocock/skills", "example/playbooks"}) {
		t.Fatalf("configured skill repositories: %v", got)
	}
	tool, ok := catalogTool()
	if !ok || !tool.BoundToLLM {
		t.Fatal("missing skill catalog tool")
	}

	prev := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = prev })
	requests := 0
	http.DefaultTransport = embeddingTransport(func(req *http.Request) (*http.Response, error) {
		requests++
		switch req.URL.String() {
		case "https://api.github.com/repos/mattpocock/skills/git/trees/HEAD?recursive=1":
			return skillsHTTPResponse(http.StatusOK, `{"tree":[{"path":"skills/engineering/tdd/SKILL.md","type":"blob","mode":"100644"}]}`)
		case "https://api.github.com/repos/example/playbooks/git/trees/HEAD?recursive=1":
			return skillsHTTPResponse(http.StatusOK, "{\"tree\":[{\"path\":\"lib/deep-testing/SKILL.md\",\"type\":\"blob\",\"mode\":\"100644\"}]}")
		case "https://raw.githubusercontent.com/example/playbooks/HEAD/lib/deep-testing/tests.md":
			return skillsHTTPResponse(http.StatusOK, "Companion testing reference.")
		default:
			return nil, fmt.Errorf("unrecognized request %s", req.URL)
		}
	})

	catalog := tool.Execute(t.Context(), nil)
	for _, expected := range []string{"mattpocock/skills", "tdd", "example/playbooks", "lib/deep-testing"} {
		if !strings.Contains(catalog, expected) {
			t.Fatalf("catalog missing %q: %s", expected, catalog)
		}
	}
	args := map[string]any{"repository": "example/playbooks", "skill": "lib/deep-testing", "reference": "./tests.md"}
	if got := tool.Execute(t.Context(), args); !strings.Contains(got, "Companion testing reference.") {
		t.Fatalf("could not load skill reference: %s", got)
	}
	networkCalls := requests
	args["reference"] = "../tests.md"
	if got := tool.Execute(t.Context(), args); !strings.HasPrefix(got, "Error:") {
		t.Fatalf("accepted reference outside the skill: %s", got)
	}
	if got := tool.Execute(t.Context(), map[string]any{"repository": "other/repo"}); !strings.HasPrefix(got, "Error:") {
		t.Fatalf("accepted an unconfigured repository: %s", got)
	}
	submit("/settings skill_repositories none")
	if _, ok := catalogTool(); ok {
		t.Fatal("skill catalog tool was still available after clearing repositories")
	}
	if got := tool.Execute(t.Context(), nil); !strings.HasPrefix(got, "Error:") || requests != networkCalls {
		t.Fatalf("tool contacted the network after the catalog was disabled: %s", got)
	}
}
