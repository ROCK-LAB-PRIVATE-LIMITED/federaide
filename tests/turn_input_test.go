package tests

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/llm"
	"github.com/rock-lab/fedlite/internal/orchestrator"
	"github.com/rock-lab/fedlite/internal/react"
	"github.com/rock-lab/fedlite/internal/session"
	"github.com/rock-lab/fedlite/internal/tui"
)

func promptQueueTestOrchestrator(t *testing.T, hooks react.Hooks, extra ...string) *orchestrator.Orchestrator {
	t.Helper()
	o := newChatTestOrchestratorWithHooks(t, hooks)
	if err := o.Keystore.Unlock("test passphrase"); err != nil {
		t.Fatal(err)
	}
	cache := map[string]session.BackstoryCacheEntry{}
	for _, name := range append([]string{"Rita", "Mira"}, extra...) {
		agent := config.DefaultAgentConfig(name)
		stream := false
		agent.EnableStreaming = &stream
		agent.EnableEmotions = false
		agent.Model = name
		agent.BaseURL = "http://127.0.0.1:9234/v1"
		if err := o.Agents.SaveAgent(agent); err != nil {
			t.Fatal(err)
		}
		if err := o.Keystore.SetAgentAPIKey(name, false, "test-key"); err != nil {
			t.Fatal(err)
		}
		cache[name] = session.BackstoryCacheEntry{Original: agent.Backstory, Translated: agent.Backstory}
	}
	if err := o.Agents.SaveTranslatedBackstories(cache); err != nil {
		t.Fatal(err)
	}
	o.SelectAgent("Rita")
	if err := o.Sessions.SaveSessionNameMap(map[string]string{o.Sessions.CurrentSessionID(): "Prompt queue test"}); err != nil {
		t.Fatal(err)
	}
	return o
}

func TestPromptQueueFollowsToolThenResponseThenQueuedAgent(t *testing.T) {
	hooks := tui.NewHooks()
	t.Cleanup(hooks.Close)
	o := promptQueueTestOrchestrator(t, hooks)
	o.SetMode(react.ModeFullAuto)

	const duringTool = "remark while the tool is active"
	const duringReply = "follow up while the answer is generated"
	const forQueued = "extra instructions for the queued agent"
	toolStarted := make(chan struct{}, 1)
	finishTool := make(chan struct{})
	finalRequest := make(chan []llm.Message, 1)
	followUp := make(chan []llm.Message, 2)
	queued := make(chan []llm.Message, 1)
	release := make(chan struct{})
	transport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = transport })
	t.Cleanup(o.Abort)
	http.DefaultTransport = embeddingTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host == "turn-input-fixture.invalid" {
			toolStarted <- struct{}{}
			select {
			case <-finishTool:
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("tool fixture content"))}, nil
			case <-req.Context().Done():
				return nil, req.Context().Err()
			}
		}
		var body struct {
			Model    string
			Messages []llm.Message
		}
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
			return nil, err
		}
		last := body.Messages[len(body.Messages)-1]
		switch {
		case body.Model == "Mira":
			queued <- body.Messages
			return chatResponse("Mira completed queued work.")
		case last.Role == llm.RoleUser && strings.Contains(last.Content, duringTool):
			finalRequest <- body.Messages
			select {
			case <-release:
				return chatResponse("Rita completed the first reply.")
			case <-req.Context().Done():
				return nil, req.Context().Err()
			}
		case strings.Contains(last.Content, duringReply):
			followUp <- body.Messages
			return chatResponse("Rita completed a follow-up.")
		default:
			return chatResponse("", llm.ToolCall{ID: "fetch-queued-input", Type: "function", Function: llm.FunctionCall{
				Name: "fetch_url", Arguments: `{"url":"https://turn-input-fixture.invalid/notes"}`,
			}}, llm.ToolCall{ID: "skip-this", Type: "function", Function: llm.FunctionCall{Name: "read", Arguments: `{"path":"obsolete.txt"}`}})
		}
	})
	send := func(text string) {
		t.Helper()
		if err := o.SubmitPrompt(text); err != nil {
			t.Fatal(err)
		}
	}
	send("@Rita @Mira initial task")
	receiveChatEvent(t, toolStarted)
	send("@Rita " + duringTool)
	send("@Mira " + forQueued)
	close(finishTool)
	messages := receiveChatEvent(t, finalRequest)
	last := messages[len(messages)-1]
	if last.Role != llm.RoleUser || session.StripUserPromptTime(last.Content) != "@Rita "+duringTool || session.StripUserPromptTime(last.Content) == last.Content {
		t.Fatalf("steering must be a user message: %+v", last)
	}
	first, skipped := messages[len(messages)-3], messages[len(messages)-2]
	if first.Role != llm.RoleTool || !strings.Contains(first.Content, "tool fixture content") || strings.Contains(first.Content, duringTool) || skipped.ToolCallID != "skip-this" || !strings.Contains(skipped.Content, "Skipped") {
		t.Fatal(first, skipped)
	}
	send(duringReply)
	send(duringReply)
	if _, pending, _, _ := o.AgentTurnStatus(); len(pending) != 1 || pending[0] != "Mira" {
		t.Fatalf("the queued turn was replaced: %v", pending)
	}
	close(release)
	for index := range 2 {
		messages = receiveChatEvent(t, followUp)
		count := 0
		for _, msg := range messages {
			if msg.Role == llm.RoleUser && strings.Contains(msg.Content, duringReply) {
				count++
			}
		}
		if count != index+1 {
			t.Fatalf("follow-up %d was not delivered exactly once: got %d matching messages", index+1, count)
		}
		assertChatMarkers(t, messages, []string{"Rita completed the first reply.", duringTool}, []string{forQueued})
	}
	assertChatMarkers(t, receiveChatEvent(t, queued), []string{"initial task", "The user also mentioned: @Mira " + forQueued}, []string{duringTool, duringReply})
	waitForChatIdle(t, o)
}

func TestPromptToIdleAgentWaitsForQueue(t *testing.T) {
	hooks := tui.NewHooks()
	t.Cleanup(hooks.Close)
	o := promptQueueTestOrchestrator(t, hooks)
	ritaStarted := make(chan struct{}, 1)
	releaseRita := make(chan struct{})
	mira := make(chan []llm.Message, 1)
	transport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = transport })
	t.Cleanup(o.Abort)
	http.DefaultTransport = embeddingTransport(func(req *http.Request) (*http.Response, error) {
		var body struct {
			Model    string
			Messages []llm.Message
		}
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
			return nil, err
		}
		switch body.Model {
		case "Rita":
			ritaStarted <- struct{}{}
			select {
			case <-req.Context().Done():
				return nil, req.Context().Err()
			case <-releaseRita:
				return chatResponse("Rita finished")
			}
		case "Mira":
			mira <- body.Messages
			return chatResponse("Mira answered the interruption.")
		default:
			return nil, fmt.Errorf("unexpected agent model %q", body.Model)
		}
	})
	if err := o.SubmitPrompt("original task for Rita"); err != nil {
		t.Fatal(err)
	}
	receiveChatEvent(t, ritaStarted)
	if err := o.SubmitPrompt("@Mira handle the new task"); err != nil {
		t.Fatal(err)
	}
	if n, _, name := o.SteeringStatus(); n != 1 || name != "Mira" {
		t.Fatal(n, name)
	}
	close(releaseRita)
	assertChatMarkers(t, receiveChatEvent(t, mira), []string{"@Mira handle the new task"}, nil)
	waitForChatIdle(t, o)
}

func TestInterruptModeAndSendNow(t *testing.T) {
	for _, mode := range []string{"steer", "immediate"} {
		for _, tool := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/tool=%v", mode, tool), func(t *testing.T) {
				hooks := tui.NewHooks()
				t.Cleanup(hooks.Close)
				o := promptQueueTestOrchestrator(t, hooks)
				o.SetMode(react.ModeFullAuto)
				m := tui.NewModel(o, hooks)
				m.Update(tea.WindowSizeMsg{Width: 110, Height: 30})
				submit := func(text string) {
					m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(text)})
					m.Update(tea.KeyMsg{Type: tea.KeyEnter})
				}
				if config.LoadGlobalSettings().InterruptMode != "steer" {
					t.Fatal("wrong default")
				}
				submit("/settings interrupt_mode " + mode)
				submit("/settings interrupt_mode invalid")
				if config.LoadGlobalSettings().InterruptMode != mode {
					t.Fatal("setting not saved")
				}
				started := make(chan struct{}, 1)
				cancelled := make(chan struct{}, 1)
				// The replacement request must start even if the old transport
				// takes time to unwind after observing cancellation.
				releaseOld := make(chan struct{})
				defer close(releaseOld)
				staleHandoff := make(chan struct{}, 1)
				delivered := make(chan []llm.Message, 2)
				old := http.DefaultTransport
				t.Cleanup(func() { http.DefaultTransport = old })
				t.Cleanup(o.Abort)
				const correction = "Use the other example"
				const extra = "Include the units"
				http.DefaultTransport = embeddingTransport(func(req *http.Request) (*http.Response, error) {
					if req.URL.Host != "turn-input-fixture.invalid" {
						var body struct {
							Model    string
							Messages []llm.Message
						}
						if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
							return nil, err
						}
						if body.Model == "Mira" {
							staleHandoff <- struct{}{}
							return chatResponse("unexpected handoff")
						}
						last := body.Messages[len(body.Messages)-1]
						if last.Role == llm.RoleUser && (strings.Contains(last.Content, correction) || strings.Contains(last.Content, extra)) {
							delivered <- body.Messages
							return chatResponse("Updated example.")
						}
						if tool {
							return chatResponse("", llm.ToolCall{ID: "blocked", Type: "function", Function: llm.FunctionCall{Name: "fetch_url", Arguments: `{"url":"https://turn-input-fixture.invalid/blocked"}`}})
						}
					}
					started <- struct{}{}
					<-req.Context().Done()
					cancelled <- struct{}{}
					<-releaseOld
					return nil, req.Context().Err()
				})
				submit("@Rita @Mira original example")
				receiveChatEvent(t, started)
				submit(correction)
				if mode == "steer" {
					if n, waiting := o.PendingSteering(); n != 1 || waiting != tool {
						t.Fatal(n, waiting)
					}
					view := ansi.Strip(m.View())
					want := "Waiting for agent response"
					if tool {
						want = "Waiting for tool result"
					}
					if !strings.Contains(view, "Ctrl+S send now") || !strings.Contains(view, want) {
						t.Fatal(view)
					}
					submit(extra)
					m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("Unsent draft")})
					m.Update(tea.KeyMsg{Type: tea.KeyCtrlS})
					if !strings.Contains(ansi.Strip(m.View()), "Unsent draft") {
						t.Fatal("override changed draft")
					}
				}
				receiveChatEvent(t, cancelled)
				messages := receiveChatEvent(t, delivered)
				waitForChatIdle(t, o)
				if mode == "steer" {
					assertChatMarkers(t, messages, []string{correction, extra}, []string{"Unsent draft"})
				}
				if len(staleHandoff) != 0 {
					t.Fatal("old turn queue survived hard interruption")
				}
				if len(delivered) != 0 || o.SendSteeringNow() {
					t.Fatal("duplicate prompt")
				}
				count := 0
				for _, msg := range messages {
					if msg.Role == llm.RoleUser && strings.Contains(msg.Content, correction) {
						count++
					}
				}
				if count != 1 {
					t.Fatal(messages)
				}
				if n, _ := o.PendingSteering(); n != 0 {
					t.Fatal("stale pending input")
				}
			})
		}
	}
}

func TestSteeringMixedQueueReceipt(t *testing.T) {
	for _, override := range []bool{false, true} {
		t.Run(fmt.Sprintf("override=%v", override), func(t *testing.T) {
			o, calls := intercomFixture(t)
			if err := o.SubmitPrompt("@@Ada @@Ben then @Rita"); err != nil {
				t.Fatal(err)
			}
			pair := intercomGroup(t, calls, "Ada", "Ben")
			receipt, err := o.SubmitTrackedChatPrompt("new-guidance", nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			if n, _, target := o.SteeringStatus(); n != 1 || target != "Rita" {
				t.Fatal(n, target)
			}
			select {
			case <-receipt:
				t.Fatal("registered before delivery")
			default:
			}
			if override {
				if !o.SendSteeringNow() {
					t.Fatal("no override")
				}
			} else {
				pair["Ada"].reply <- "@Cal inspect"
				pair["Ben"].reply <- "Ben done"
				intercomGroup(t, calls, "Cal")["Cal"].reply <- "checked"
				review := intercomGroup(t, calls, "Ada")["Ada"]
				select {
				case <-receipt:
					t.Fatal("registered during nested review")
				default:
				}
				review.reply <- "Ada done"
			}
			r := intercomGroup(t, calls, "Rita")["Rita"]
			assertChatMarkers(t, r.Messages, []string{"new-guidance"}, nil)
			if stamp := receiveChatEvent(t, receipt); stamp.IsZero() {
				t.Fatal("no delivery time")
			}
			if n, _ := o.PendingSteering(); n != 0 {
				t.Fatal(n)
			}
			r.reply <- "ok"
			waitForChatIdle(t, o)
		})
	}
}

func TestSteeringPartialDelivery(t *testing.T) {
	o, calls := intercomFixture(t)
	if err := o.SubmitPrompt("@Ada then @Ben then @Cal"); err != nil {
		t.Fatal(err)
	}
	first := intercomGroup(t, calls, "Ada")["Ada"]
	receipt, err := o.SubmitTrackedChatPrompt("@Ada @Cal check-this", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	first.reply <- "first"
	second := intercomGroup(t, calls, "Ada")["Ada"]
	assertChatMarkers(t, second.Messages, []string{"check-this"}, nil)
	select {
	case <-receipt:
		t.Fatal("premature completion")
	default:
	}
	if !o.SendSteeringNow() {
		t.Fatal("partial delivery lost")
	}
	last := intercomGroup(t, calls, "Cal")["Cal"]
	assertChatMarkers(t, last.Messages, []string{"check-this"}, nil)
	if stamp := receiveChatEvent(t, receipt); stamp.IsZero() {
		t.Fatal("no receipt")
	}
	last.reply <- "done"
	waitForChatIdle(t, o)
}

func TestSteeringScheduledUI(t *testing.T) {
	hooks := tui.NewHooks()
	t.Cleanup(hooks.Close)
	o, calls := intercomWithHooks(t, hooks)
	m := tui.NewModel(o, hooks)
	m.Update(tea.WindowSizeMsg{Width: 110, Height: 30})
	submit := func(text string) {
		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(text)})
		m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	}
	submit("@@Ada @@Ben then @Rita")
	intercomGroup(t, calls, "Ada", "Ben")
	submit("change plans")
	view := ansi.Strip(m.View())
	if !strings.Contains(view, "Ctrl+S send now · Waiting for Rita") {
		t.Fatal(view)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlS})
	r := intercomGroup(t, calls, "Rita")["Rita"]
	assertChatMarkers(t, r.Messages, []string{"change plans"}, nil)
	r.reply <- "finished"
	waitForChatIdle(t, o)
}

func TestSteeringAbortAndSelection(t *testing.T) {
	for _, abort := range []bool{false, true} {
		t.Run(fmt.Sprintf("abort=%v", abort), func(t *testing.T) {
			o, calls := intercomFixture(t)
			if err := o.SubmitPrompt("@Ada then @Rita"); err != nil {
				t.Fatal(err)
			}
			intercomGroup(t, calls, "Ada")
			receipt, err := o.SubmitTrackedChatPrompt("Rita-only correction", nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			if !o.SelectAgent("Ben") {
				t.Fatal("missing Ben")
			}
			if abort {
				o.Abort()
				if stamp, ok := <-receipt; ok || !stamp.IsZero() {
					t.Fatalf("cancelled message was timestamped: %v", stamp)
				}
				if o.SendSteeringNow() {
					t.Fatal("aborted steering persisted")
				}
				return
			}
			if !o.SendSteeringNow() {
				t.Fatal("expected pending message")
			}
			r := intercomGroup(t, calls, "Rita")["Rita"]
			assertChatMarkers(t, r.Messages, []string{"Rita-only correction"}, nil)
			if stamp := receiveChatEvent(t, receipt); stamp.IsZero() {
				t.Fatal("no receipt")
			}
			r.reply <- "done"
			waitForChatIdle(t, o)
		})
	}
}
