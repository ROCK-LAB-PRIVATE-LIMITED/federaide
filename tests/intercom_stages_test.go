package tests

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/llm"
	"github.com/rock-lab/fedlite/internal/orchestrator"
	"github.com/rock-lab/fedlite/internal/react"
	"github.com/rock-lab/fedlite/internal/tui"
)

// Each provider call waits for an explicit test reply. A stage cannot pass
// merely by starting its members serially or getting lucky with request order.
type intercomCall struct {
	Model    string
	Messages []llm.Message
	reply    chan string
}

func intercomFixture(t *testing.T) (*orchestrator.Orchestrator, chan intercomCall) {
	t.Helper()
	hooks := tui.NewHooks()
	t.Cleanup(hooks.Close)
	return intercomWithHooks(t, hooks)
}

func intercomWithHooks(t *testing.T, hooks react.Hooks) (*orchestrator.Orchestrator, chan intercomCall) {
	t.Helper()
	old := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = old })
	o := promptQueueTestOrchestrator(t, hooks, "Ada", "Ben", "Cal", "Dan", "Eve", "Fox")
	t.Cleanup(o.Abort)
	settings := config.LoadGlobalSettings()
	settings.APIRetryDelay = .01
	if err := config.SaveGlobalSettings(settings); err != nil {
		t.Fatal(err)
	}
	calls := make(chan intercomCall, 24)
	http.DefaultTransport = embeddingTransport(func(r *http.Request) (*http.Response, error) {
		c := intercomCall{reply: make(chan string, 1)}
		if err := json.NewDecoder(r.Body).Decode(&c); err != nil {
			return nil, err
		}
		select {
		case calls <- c:
		case <-r.Context().Done():
			return nil, r.Context().Err()
		}
		select {
		case text := <-c.reply:
			if text == "" {
				return nil, errors.New("fixture connection timeout")
			}
			return chatResponse(text)
		case <-r.Context().Done():
			return nil, r.Context().Err()
		}
	})
	return o, calls
}

func intercomGroup(t *testing.T, calls chan intercomCall, names ...string) map[string]intercomCall {
	t.Helper()
	group := map[string]intercomCall{}
	for range names {
		c := receiveChatEvent(t, calls)
		if !slices.Contains(names, c.Model) || group[c.Model].reply != nil {
			t.Fatalf("unexpected or repeated %s, want %v", c.Model, names)
		}
		group[c.Model] = c
	}
	return group
}

func waitIntercomRunning(t *testing.T, o *orchestrator.Orchestrator, want ...string) {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	slices.Sort(want)
	for {
		running, queued, _, _ := o.AgentTurnStatus()
		slices.Sort(running)
		if slices.Equal(running, want) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("running %v, queued %v, want %v", running, queued, want)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestIntercomMixedStages(t *testing.T) {
	for _, origin := range []string{"user", "agent"} {
		t.Run(origin, func(t *testing.T) {
			o, calls := intercomFixture(t)
			const plan = "Please have @@Ada, @@Ben and @@ada investigate, then @Cal review.\n@@Dan,@@Eve and @@Fox vote, then @Rita synthesize."
			if origin == "user" {
				if err := o.SubmitPrompt(plan); err != nil {
					t.Fatal(err)
				}
			} else {
				if err := o.SubmitPrompt("Delegate the investigation"); err != nil {
					t.Fatal(err)
				}
				intercomGroup(t, calls, "Rita")["Rita"].reply <- plan
			}
			investigators := intercomGroup(t, calls, "Ada", "Ben")
			_, pending, _, _ := o.AgentTurnStatus()
			if !slices.Equal(pending, []string{"Cal", "Dan", "Eve", "Fox", "Rita"}) {
				t.Fatal(pending)
			}
			investigators["Ada"].reply <- "finding-ada"
			waitIntercomRunning(t, o, "Ben")
			investigators["Ben"].reply <- "finding-ben"
			review := intercomGroup(t, calls, "Cal")["Cal"]
			assertChatMarkers(t, review.Messages, []string{"finding-ada", "finding-ben"}, nil)
			review.reply <- "review-cal"
			votes := intercomGroup(t, calls, "Dan", "Eve", "Fox")
			for _, v := range votes {
				assertChatMarkers(t, v.Messages, []string{"review-cal"}, []string{"vote-Dan", "vote-Fox", "vote-Eve"})
			}
			votes["Fox"].reply <- "vote-Fox"
			votes["Eve"].reply <- "vote-Eve"
			waitIntercomRunning(t, o, "Dan")
			votes["Dan"].reply <- "vote-Dan"
			final := intercomGroup(t, calls, "Rita")["Rita"]
			assertChatMarkers(t, final.Messages, []string{"vote-Dan", "vote-Fox", "vote-Eve"}, nil)
			final.reply <- "finished"
			waitForChatIdle(t, o)
		})
	}
}

func TestIntercomFiveVotersTwoTimeouts(t *testing.T) {
	o, calls := intercomFixture(t)
	if err := o.SubmitPrompt("@@Ada @@Ben @@Cal @@Dan @@Eve vote, @Rita review"); err != nil {
		t.Fatal(err)
	}
	group := intercomGroup(t, calls, "Ada", "Ben", "Cal", "Dan", "Eve")
	for _, name := range []string{"Ada", "Ben", "Cal"} {
		group[name].reply <- "ballot-" + name
	}
	waitIntercomRunning(t, o, "Dan", "Eve")
	for _, name := range []string{"Dan", "Eve"} {
		attempt := group[name]
		for range 4 {
			attempt.reply <- ""
			attempt = intercomGroup(t, calls, name)[name]
		}
		if name == "Eve" {
			waitIntercomRunning(t, o, "Eve")
		}
		attempt.reply <- ""
	}
	reviewer := intercomGroup(t, calls, "Rita")["Rita"]
	assertChatMarkers(t, reviewer.Messages, []string{"ballot-Ada", "ballot-Ben", "ballot-Cal"}, nil)
	reviewer.reply <- "reviewed available votes"
	waitForChatIdle(t, o)
}

func TestIntercomRepeatPauseResume(t *testing.T) {
	o, calls := intercomFixture(t)
	if err := o.SubmitPrompt("@Rita start @@Ada @@Ben compare @Rita finish"); err != nil {
		t.Fatal(err)
	}
	intercomGroup(t, calls, "Rita")["Rita"].reply <- "wait @askuser"
	waitForChatIdle(t, o)
	if _, q, paused, _ := o.AgentTurnStatus(); !paused || !slices.Equal(q, []string{"Ada", "Ben", "Rita"}) {
		t.Fatal(q, paused)
	}
	if err := o.SubmitPrompt("@resume"); err != nil {
		t.Fatal(err)
	}
	pair := intercomGroup(t, calls, "Ada", "Ben")
	pair["Ada"].reply <- "alpha-value"
	pair["Ben"].reply <- "beta-value"
	last := intercomGroup(t, calls, "Rita")["Rita"]
	assertChatMarkers(t, last.Messages, []string{"alpha-value", "beta-value"}, nil)
	last.reply <- "@Rita done"
	waitForChatIdle(t, o)
}

type delayedIntercomHooks struct {
	react.Hooks
	release, finished chan struct{}
}

func (h *delayedIntercomHooks) OnTurnStart(name string) {
	if name == "Ben" {
		<-h.release
	}
	h.Hooks.OnTurnStart(name)
}
func (h *delayedIntercomHooks) OnTurnEnd(name string) {
	h.Hooks.OnTurnEnd(name)
	if name == "Ada" {
		close(h.finished)
	}
}

func TestIntercomDelayedHistory(t *testing.T) {
	base := tui.NewHooks()
	t.Cleanup(base.Close)
	hooks := &delayedIntercomHooks{base, make(chan struct{}), make(chan struct{})}
	o, calls := intercomWithHooks(t, hooks)
	t.Cleanup(func() {
		select {
		case <-hooks.release:
		default:
			close(hooks.release)
		}
	})
	if err := o.SubmitPrompt("@@Ada @@Ben vote @Cal review"); err != nil {
		t.Fatal(err)
	}
	intercomGroup(t, calls, "Ada")["Ada"].reply <- "early-ballot"
	receiveChatEvent(t, hooks.finished)
	close(hooks.release)
	late := intercomGroup(t, calls, "Ben")["Ben"]
	assertChatMarkers(t, late.Messages, nil, []string{"early-ballot"})
	late.reply <- "late-ballot"
	review := intercomGroup(t, calls, "Cal")["Cal"]
	assertChatMarkers(t, review.Messages, []string{"early-ballot", "late-ballot"}, nil)
	review.reply <- "review complete"
	waitForChatIdle(t, o)
}

func TestIntercomAbortAndDuplicateHandoffs(t *testing.T) {
	o, calls := intercomFixture(t)
	if err := o.SubmitPrompt("@@Ada @@Ben investigate @Cal review"); err != nil {
		t.Fatal(err)
	}
	group := intercomGroup(t, calls, "Ada", "Ben")
	group["Ben"].reply <- "@Cal review"
	waitIntercomRunning(t, o, "Ada")
	if _, pending, _, _ := o.AgentTurnStatus(); !slices.Equal(pending, []string{"Cal"}) {
		t.Fatal(pending)
	}
	o.Abort()
	if err := o.SubmitPrompt("@Rita new job"); err != nil {
		t.Fatal(err)
	}
	intercomGroup(t, calls, "Rita")["Rita"].reply <- "@Ada investigate then @Rita finish"
	intercomGroup(t, calls, "Ada")["Ada"].reply <- "new-result"
	last := intercomGroup(t, calls, "Rita")["Rita"]
	assertChatMarkers(t, last.Messages, []string{"new-result"}, nil)
	last.reply <- "finished"
	waitForChatIdle(t, o)
}
