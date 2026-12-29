package tests

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/llm"
	"github.com/rock-lab/fedlite/internal/orchestrator"
	"github.com/rock-lab/fedlite/internal/react"
	"github.com/rock-lab/fedlite/internal/session"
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
		if r.URL.Query().Get("service") == "git-upload-pack" {
			return old.RoundTrip(r)
		}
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
	if _, q, paused, _ := o.AgentTurnStatus(); !paused || !slices.Equal(q, []string{"Rita", "Ada", "Ben", "Rita"}) {
		t.Fatal(q, paused)
	}
	if err := o.SubmitPrompt("@resume proceed-fixture"); err != nil {
		t.Fatal(err)
	}
	resumed := intercomGroup(t, calls, "Rita")["Rita"]
	assertChatMarkers(t, resumed.Messages, []string{"proceed-fixture"}, nil)
	resumed.reply <- "proceed"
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
	if _, pending, _, _ := o.AgentTurnStatus(); !slices.Equal(pending, []string{"Cal", "Ben", "Cal"}) {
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

func TestIntercomNestedBranches(t *testing.T) {
	for _, early := range []string{"Ben", "Ada"} {
		t.Run(early, func(t *testing.T) {
			o, calls := intercomFixture(t)
			if err := o.SubmitPrompt("@@Ada @@Ben independently check, @Rita finish"); err != nil {
				t.Fatal(err)
			}
			pair := intercomGroup(t, calls, "Ada", "Ben")
			responses := map[string]string{"Ada": "ada-private @@Cal @@Dan examine @Ada review", "Ben": "ben-private @Cal examine"}
			late := "Ada"
			if early == "Ada" {
				late = "Ben"
			}
			pair[early].reply <- responses[early]
			waitIntercomRunning(t, o, late)
			_, q, _, _ := o.QueueStatus()
			if len(q) != 3 || !slices.Equal(q[0].Path, []string{early}) || q[0].Parallel != (early == "Ada") || !q[1].Review || q[1].Names[0] != early {
				t.Fatalf("nested queue %+v", q)
			}
			pair[late].reply <- responses[late]
			children := intercomGroup(t, calls, "Cal", "Dan")
			for _, v := range children {
				assertChatMarkers(t, v.Messages, []string{"ada-private"}, []string{"ben-private"})
			}
			children["Dan"].reply <- "dan-private @Ben blocked"
			children["Cal"].reply <- "cal-private @Eve deeper"
			eve := intercomGroup(t, calls, "Eve")["Eve"]
			assertChatMarkers(t, eve.Messages, []string{"ada-private", "cal-private"}, []string{"ben-private", "dan-private"})
			eve.reply <- "eve-private"
			cal := intercomGroup(t, calls, "Cal")["Cal"]
			assertChatMarkers(t, cal.Messages, []string{"eve-private"}, []string{"dan-private", "ben-private"})
			cal.reply <- "cal-conclusion"
			ada := intercomGroup(t, calls, "Ada")["Ada"]
			assertChatMarkers(t, ada.Messages, []string{"dan-private", "cal-conclusion"}, []string{"ben-private"})
			ada.reply <- "ada-conclusion"
			cal = intercomGroup(t, calls, "Cal")["Cal"]
			assertChatMarkers(t, cal.Messages, []string{"ben-private"}, []string{"ada-private", "cal-private", "eve-private", "ada-conclusion"})
			cal.reply <- "second-cal"
			ben := intercomGroup(t, calls, "Ben")["Ben"]
			assertChatMarkers(t, ben.Messages, []string{"second-cal"}, []string{"ada-conclusion"})
			ben.reply <- "ben-conclusion"
			final := intercomGroup(t, calls, "Rita")["Rita"]
			assertChatMarkers(t, final.Messages, []string{"ben-conclusion", "ada-conclusion", "cal-conclusion"}, nil)
			final.reply <- "complete"
			waitForChatIdle(t, o)
		})
	}
}

func TestIntercomNestedBrake(t *testing.T) {
	o, calls := intercomFixture(t)
	if err := o.SubmitPrompt("@@Ada @@Ben then @Rita"); err != nil {
		t.Fatal(err)
	}
	pair := intercomGroup(t, calls, "Ada", "Ben")
	pair["Ada"].reply <- "@@Cal @@Dan @@Eve investigate"
	pair["Ben"].reply <- "ben-only"
	children := intercomGroup(t, calls, "Cal", "Dan", "Eve")
	children["Dan"].reply <- "already-finished"
	waitIntercomRunning(t, o, "Cal", "Eve")
	children["Cal"].reply <- "@user need an answer"
	waitForChatIdle(t, o)
	if _, q, paused, _ := o.AgentTurnStatus(); !paused || !slices.Equal(q, []string{"Cal", "Eve", "Ada", "Rita"}) {
		t.Fatal(q, paused)
	}
	if err := o.SubmitPrompt("@resume blue-answer"); err != nil {
		t.Fatal(err)
	}
	resumed := intercomGroup(t, calls, "Cal", "Eve")
	assertChatMarkers(t, resumed["Cal"].Messages, []string{"blue-answer"}, []string{"already-finished", "ben-only"})
	resumed["Cal"].reply <- "cal-resolved"
	resumed["Eve"].reply <- "eve-resolved"
	a := intercomGroup(t, calls, "Ada")["Ada"]
	assertChatMarkers(t, a.Messages, []string{"already-finished", "cal-resolved", "eve-resolved"}, []string{"ben-only"})
	a.reply <- "ada-resolved"
	final := intercomGroup(t, calls, "Rita")["Rita"]
	assertChatMarkers(t, final.Messages, []string{"ben-only", "ada-resolved"}, nil)
	final.reply <- "done"
	waitForChatIdle(t, o)
}

func TestIntercomBranchToolResults(t *testing.T) {
	o, _ := intercomFixture(t)
	root := o.Sessions.Scope()
	root.InitAgentSession(o.ActiveAgent(), o.Agents.AllAgents())
	left, right := root.Fork("Rita"), root.Fork("Rita")
	left.BroadcastMessage("Rita", "private finding", true, []session.ToolOutputRecord{{Name: "read_file", Content: "left-output"}}, nil, nil)
	h := left.GetHistory("Rita")
	id := h[len(h)-1].ToolOutputs[0].GlobalID
	if id == 0 {
		t.Fatal("missing tool ID")
	}
	check := func(sm *session.SessionManager, want bool) {
		t.Helper()
		rec, ok, err := sm.LookupToolResult(o.DB, id)
		if err != nil || ok != want || ok && rec.Output != "left-output" {
			t.Fatalf("result visible %v, want %v (%v)", ok, want, err)
		}
	}
	check(left, true)
	check(left.Fork("Rita"), true)
	check(right, false)
	check(right.Fork("Rita"), false)
	check(root, false)
	if err := left.JoinBranch(); err != nil {
		t.Fatal(err)
	}
	check(root, true)
}

func TestIntercomSequentialRepeatedAssignments(t *testing.T) {
	o, calls := intercomFixture(t)
	if err := o.SubmitPrompt("@Ada draft @Ada refine @Ben publish"); err != nil {
		t.Fatal(err)
	}
	intercomGroup(t, calls, "Ada")["Ada"].reply <- "@Cal fact-check"
	intercomGroup(t, calls, "Cal")["Cal"].reply <- "facts"
	second := intercomGroup(t, calls, "Ada")["Ada"]
	assertChatMarkers(t, second.Messages, []string{"facts"}, nil)
	second.reply <- "refined"
	intercomGroup(t, calls, "Ben")["Ben"].reply <- "done"
	waitForChatIdle(t, o)
}

func TestIntercomLiveNestedQueue(t *testing.T) {
	hooks := tui.NewHooks()
	t.Cleanup(hooks.Close)
	o, calls := intercomWithHooks(t, hooks)
	m := tui.NewModel(o, hooks)
	p, capture := startChatRenderer(t, &m, hooks, false, 110)
	defer o.Abort()
	sendChatCommand(p, "@@Ada @@Ben then @Rita")
	pair := intercomGroup(t, calls, "Ada", "Ben")
	capture.waitFor(t, "Queue: [Ada ∥ Ben] → Rita")
	pair["Ada"].reply <- "@@Cal @@Dan compare"
	capture.waitFor(t, "Queue: [Ada → [Cal ∥ Dan] → Ada ∥ Ben] → Rita")
	pair["Ben"].reply <- "finished"
	nested := intercomGroup(t, calls, "Cal", "Dan")
	check := func(want ...bool) {
		t.Helper()
		_, steps, _, _ := o.QueueTimeline()
		var got []bool
		for _, step := range steps {
			for _, member := range step.Members {
				got = append(got, member.Active)
			}
		}
		if !slices.Equal(got, want) {
			t.Fatalf("activity %v, want %v", got, want)
		}
	}
	check(false, false, true, true, false, false)
	nested["Dan"].reply <- "complete"
	nested["Cal"].reply <- "complete"
	review := intercomGroup(t, calls, "Ada")["Ada"]
	check(false, false, false, false, true, false)
	review.reply <- "combined"
	rita := intercomGroup(t, calls, "Rita")["Rita"]
	check(false, false, false, false, false, true)
	rita.reply <- "done"
	waitForChatIdle(t, o)
}

func TestIntercomFreshPromptAfterBrake(t *testing.T) {
	o, calls := intercomFixture(t)
	if err := o.SubmitPrompt("@@Ada @@Ben then @Cal"); err != nil {
		t.Fatal(err)
	}
	pair := intercomGroup(t, calls, "Ada", "Ben")
	pair["Ada"].reply <- "already-delivered @Eve next"
	waitIntercomRunning(t, o, "Ben")
	pair["Ben"].reply <- "@user stop-here"
	waitForChatIdle(t, o)
	if err := o.SubmitPrompt("@Ada new-request"); err != nil {
		t.Fatal(err)
	}
	fresh := intercomGroup(t, calls, "Ada")["Ada"]
	assertChatMarkers(t, fresh.Messages, []string{"already-delivered", "stop-here", "new-request"}, nil)
	fresh.reply <- "done"
	waitForChatIdle(t, o)
	if err := o.SubmitPrompt("@resume"); err == nil {
		t.Fatal("discarded queue resumed")
	}
}

func TestIntercomReturnCanDelegateAgain(t *testing.T) {
	o, calls := intercomFixture(t)
	if err := o.SubmitPrompt("@@Ada @@Ben then @Rita"); err != nil {
		t.Fatal(err)
	}
	pair := intercomGroup(t, calls, "Ada", "Ben")
	pair["Ada"].reply <- "@Cal first"
	pair["Ben"].reply <- "ben-secret"
	intercomGroup(t, calls, "Cal")["Cal"].reply <- "cal-one"
	intercomGroup(t, calls, "Ada")["Ada"].reply <- "@Cal again @Ada finish"
	second := intercomGroup(t, calls, "Cal")["Cal"]
	_, steps, _, _ := o.QueueDisplay()
	if len(steps) != 3 || !steps[0].Active || !slices.Equal(steps[0].Path, []string{"Ada"}) || !steps[1].Review || !slices.Equal(steps[1].Path, []string{"Ada"}) {
		t.Fatalf("review nested inside itself: %+v", steps)
	}
	assertChatMarkers(t, second.Messages, []string{"cal-one"}, []string{"ben-secret"})
	second.reply <- "cal-two"
	review := intercomGroup(t, calls, "Ada")["Ada"]
	assertChatMarkers(t, review.Messages, []string{"cal-two"}, []string{"ben-secret"})
	review.reply <- "finally-done"
	final := intercomGroup(t, calls, "Rita")["Rita"]
	assertChatMarkers(t, final.Messages, []string{"finally-done", "ben-secret"}, nil)
	final.reply <- "done"
	waitForChatIdle(t, o)
}

func TestIntercomWaitingDispatcher(t *testing.T) {
	o, calls := intercomFixture(t)
	if err := o.SubmitPrompt("demonstrate hybrid work"); err != nil {
		t.Fatal(err)
	}
	intercomGroup(t, calls, "Rita")["Rita"].reply <- "@@Ada @@Ben then @Rita synthesize"
	pair := intercomGroup(t, calls, "Ada", "Ben")
	pair["Ada"].reply <- "<AGENT_INTERCOM sender=\"Ben\">\n@Rita ada-complete\n</AGENT_INTERCOM>"
	pair["Ben"].reply <- "@@rita thanks @Cal independent check"
	cal := intercomGroup(t, calls, "Cal")["Cal"]
	assertChatMarkers(t, cal.Messages, nil, []string{"ada-complete"})
	cal.reply <- "@Rita @Ben @Ada check-complete"
	review := intercomGroup(t, calls, "Ben")["Ben"]
	assertChatMarkers(t, review.Messages, []string{"check-complete"}, []string{"ada-complete"})
	review.reply <- "@Rita ben-complete"
	final := intercomGroup(t, calls, "Rita")["Rita"]
	assertChatMarkers(t, final.Messages, []string{"ada-complete", "ben-complete", "check-complete"}, nil)
	final.reply <- "done"
	waitForChatIdle(t, o)
}

func TestIntercomNoMemoryReviewBrake(t *testing.T) {
	o, calls := intercomFixture(t)
	o.ClearAllContexts(true)
	if err := o.Sessions.SaveSessionNameMap(map[string]string{o.Sessions.CurrentSessionID(): "review brake"}); err != nil {
		t.Fatal(err)
	}
	if err := o.SubmitPrompt("delegate and synthesize"); err != nil {
		t.Fatal(err)
	}
	intercomGroup(t, calls, "Rita")["Rita"].reply <- "@@Ada @@Ben independently then @Rita synthesize"
	pair := intercomGroup(t, calls, "Ada", "Ben")
	pair["Ben"].reply <- "ben-private"
	pair["Ada"].reply <- "@Cal check"
	intercomGroup(t, calls, "Cal")["Cal"].reply <- "cal-result"
	intercomGroup(t, calls, "Ada")["Ada"].reply <- "@user clarify"
	waitForChatIdle(t, o)
	if _, steps, paused, _ := o.QueueDisplay(); !paused || len(steps) != 2 || !steps[0].Review || !slices.Equal(steps[0].Path, []string{"Rita", "Ada"}) {
		t.Fatal(steps, paused)
	}
	if err := o.SubmitPrompt("@resume proceed-fixture"); err != nil {
		t.Fatal(err)
	}
	review := intercomGroup(t, calls, "Ada")["Ada"]
	assertChatMarkers(t, review.Messages, []string{"proceed-fixture", "cal-result"}, []string{"ben-private"})
	review.reply <- "@Rita review-finished"
	final := intercomGroup(t, calls, "Rita")["Rita"]
	assertChatMarkers(t, final.Messages, []string{"ben-private", "review-finished", "cal-result"}, nil)
	final.reply <- "done"
	waitForChatIdle(t, o)
}

func TestIntercomNestedSerialDispatcher(t *testing.T) {
	o, calls := intercomFixture(t)
	if err := o.SubmitPrompt("start"); err != nil {
		t.Fatal(err)
	}
	intercomGroup(t, calls, "Rita")["Rita"].reply <- "@Ada lead @Rita conclude"
	intercomGroup(t, calls, "Ada")["Ada"].reply <- "@Cal investigate"
	intercomGroup(t, calls, "Cal")["Cal"].reply <- "@Ada @Rita reporting @Dan verify"
	// These are live serial assignments. The final Rita review must still
	// happen after Dan, separately from the return explicitly requested here.
	intercomGroup(t, calls, "Ada")["Ada"].reply <- "ada-response"
	intercomGroup(t, calls, "Rita")["Rita"].reply <- "rita-response"
	intercomGroup(t, calls, "Dan")["Dan"].reply <- "verified-result"
	final := intercomGroup(t, calls, "Rita")["Rita"]
	assertChatMarkers(t, final.Messages, []string{"verified-result"}, nil)
	final.reply <- "done"
	waitForChatIdle(t, o)
}

func TestIntercomReviewRoundsStayFlat(t *testing.T) {
	o, calls := intercomFixture(t)
	if err := o.SubmitPrompt("parallel review"); err != nil {
		t.Fatal(err)
	}
	intercomGroup(t, calls, "Rita")["Rita"].reply <- "@@Ada @@Ben then @Rita synthesize"
	pair := intercomGroup(t, calls, "Ada", "Ben")
	pair["Ben"].reply <- "other-branch"
	current := pair["Ada"]
	for i := range 10 {
		current.reply <- "@Cal verify"
		delegate := intercomGroup(t, calls, "Cal")["Cal"]
		_, steps, _, _ := o.QueueDisplay()
		if len(steps) != 3 || !steps[0].Active || !slices.Equal(steps[0].Path, []string{"Rita", "Ada"}) || !steps[1].Review || !slices.Equal(steps[1].Path, []string{"Rita", "Ada"}) {
			t.Fatalf("round %d: %+v", i, steps)
		}
		delegate.reply <- "@Rita checked"
		current = intercomGroup(t, calls, "Ada")["Ada"]
		assertChatMarkers(t, current.Messages, nil, []string{"other-branch"})
	}
	current.reply <- "@Rita final-check"
	final := intercomGroup(t, calls, "Rita")["Rita"]
	assertChatMarkers(t, final.Messages, []string{"other-branch", "final-check"}, nil)
	final.reply <- "done"
	waitForChatIdle(t, o)
}

func TestIntercomParallelThenSelfQueue(t *testing.T) {
	hooks := tui.NewHooks()
	t.Cleanup(hooks.Close)
	o, calls := intercomWithHooks(t, hooks)
	m := tui.NewModel(o, hooks)
	p, capture := startChatRenderer(t, &m, hooks, false, 110)
	defer o.Abort()
	sendChatCommand(p, "Delegate the investigation")
	intercomGroup(t, calls, "Rita")["Rita"].reply <- "@@Ada @@Ben investigate then @Rita synthesize"
	pair := intercomGroup(t, calls, "Ada", "Ben")
	capture.waitFor(t, "Queue: Rita → [Ada ∥ Ben] → Rita")
	pair["Ada"].reply <- "one"
	pair["Ben"].reply <- "two"
	intercomGroup(t, calls, "Rita")["Rita"].reply <- "combined"
	waitForChatIdle(t, o)
}

func TestIntercomSerialConversation(t *testing.T) {
	o, calls := intercomFixture(t)
	if err := o.SubmitPrompt("@Rita discuss then @Fox conclude"); err != nil {
		t.Fatal(err)
	}
	current := intercomGroup(t, calls, "Rita")["Rita"]
	for i := range 6 {
		current.reply <- "@Ada what do you think?"
		ada := intercomGroup(t, calls, "Ada")["Ada"]
		assertChatMarkers(t, ada.Messages, nil, []string{"unavailable for nested dispatch"})
		if i%2 == 0 {
			ada.reply <- "@Ben another view?"
			intercomGroup(t, calls, "Ben")["Ben"].reply <- "@Rita here's my take"
		} else {
			ada.reply <- "@Rita here's mine"
		}
		current = intercomGroup(t, calls, "Rita")["Rita"]
		_, steps, _, _ := o.QueueDisplay()
		if len(steps) != 2 || !steps[0].Active || len(steps[0].Path) != 0 || steps[1].Names[0] != "Fox" {
			t.Fatalf("round %d: %+v", i, steps)
		}
	}
	current.reply <- "discussion-complete"
	fox := intercomGroup(t, calls, "Fox")["Fox"]
	assertChatMarkers(t, fox.Messages, []string{"discussion-complete", "here's my take", "here's mine"}, nil)
	fox.reply <- "done"
	waitForChatIdle(t, o)
}

func TestIntercomSerialReturnResume(t *testing.T) {
	o, calls := intercomFixture(t)
	if err := o.SubmitPrompt("start"); err != nil {
		t.Fatal(err)
	}
	intercomGroup(t, calls, "Rita")["Rita"].reply <- "@Ada check @Rita review @Ben close"
	intercomGroup(t, calls, "Ada")["Ada"].reply <- "@Cal take a look"
	intercomGroup(t, calls, "Cal")["Cal"].reply <- "@Rita ready"
	review := intercomGroup(t, calls, "Rita")["Rita"]
	_, timeline, _, _ := o.QueueTimeline()
	if len(timeline) != 5 || !timeline[3].Members[0].Active {
		t.Fatalf("duplicate scheduled return: %+v", timeline)
	}
	review.reply <- "@askuser need approval"
	waitForChatIdle(t, o)
	if _, pending, paused, _ := o.AgentTurnStatus(); !paused || !slices.Equal(pending, []string{"Rita", "Ben"}) {
		t.Fatal(pending, paused)
	}
	if err := o.SubmitPrompt("@resume approved-fixture"); err != nil {
		t.Fatal(err)
	}
	resumed := intercomGroup(t, calls, "Rita")["Rita"]
	assertChatMarkers(t, resumed.Messages, []string{"approved-fixture"}, nil)
	resumed.reply <- "approved"
	intercomGroup(t, calls, "Ben")["Ben"].reply <- "done"
	waitForChatIdle(t, o)
}

func TestIntercomSerialToParallelProtection(t *testing.T) {
	o, calls := intercomFixture(t)
	if err := o.SubmitPrompt("@Rita start @Fox finish"); err != nil {
		t.Fatal(err)
	}
	intercomGroup(t, calls, "Rita")["Rita"].reply <- "@Ada lead"
	intercomGroup(t, calls, "Ada")["Ada"].reply <- "@@Ben @@Cal independent checks @Rita summarize"
	pair := intercomGroup(t, calls, "Ben", "Cal")
	pair["Ben"].reply <- "@Dan check"
	pair["Cal"].reply <- "cal-private @Rita"
	intercomGroup(t, calls, "Dan")["Dan"].reply <- "@Eve verify"
	eve := intercomGroup(t, calls, "Eve")["Eve"]
	assertChatMarkers(t, eve.Messages, nil, []string{"cal-private"})
	eve.reply <- "@Dan @Ben @Ada @Rita @Cal @@Rita attempted callbacks"
	review := intercomGroup(t, calls, "Ben")["Ben"]
	assertChatMarkers(t, review.Messages, []string{"attempted callbacks"}, []string{"cal-private"})
	review.reply <- "ben-final @Rita"
	rita := intercomGroup(t, calls, "Rita")["Rita"]
	assertChatMarkers(t, rita.Messages, []string{"cal-private", "ben-final"}, nil)
	rita.reply <- "@Ada continue"
	intercomGroup(t, calls, "Ada")["Ada"].reply <- "@Rita serial again"
	intercomGroup(t, calls, "Rita")["Rita"].reply <- "done"
	intercomGroup(t, calls, "Fox")["Fox"].reply <- "finished"
	waitForChatIdle(t, o)
}

func TestIntercomUserCheckIn(t *testing.T) {
	o, calls := intercomFixture(t)
	const prompt = "oh nothing just checking in @Ada @Rita"
	if err := o.SubmitPrompt(prompt); err != nil {
		t.Fatal(err)
	}
	intercomGroup(t, calls, "Ada")["Ada"].reply <- "Hi! Nice to hear from you."
	second := intercomGroup(t, calls, "Rita")["Rita"]
	var inputs []string
	for _, msg := range second.Messages {
		if msg.Role == llm.RoleUser {
			inputs = append(inputs, msg.Content)
		}
	}
	got := strings.Join(inputs, "\n")
	request := strings.Index(got, prompt)
	reply := strings.Index(got, `<AGENT_INTERCOM sender="Ada"`)
	note := strings.LastIndex(got, "<DISPATCH_NOTE>")
	if request < 0 || reply <= request || note <= reply ||
		!strings.Contains(got[reply:note], "Hi! Nice to hear from you.") ||
		!strings.Contains(got[note:], "stage 2 of the user’s original dispatch") ||
		!strings.Contains(got[note:], "Address the user") {
		t.Fatalf("ambiguous user dispatch: %s", got)
	}
	second.reply <- "Hello!"
	waitForChatIdle(t, o)
}
