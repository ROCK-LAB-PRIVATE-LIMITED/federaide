package react

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"github.com/rock-lab/fedlite/internal/contractor"
	"github.com/rock-lab/fedlite/internal/tools"
	"os"
	"strings"
	"testing"
	"time"
)

func TestContractorLineFixture(t *testing.T) {
	if os.Args[len(os.Args)-1] != "line-fixture" {
		return
	}
	s := bufio.NewScanner(os.Stdin)
	if !s.Scan() {
		os.Exit(1)
	}
	fmt.Println("received-" + s.Text())
	os.Exit(0)
}

type regLineUI struct {
	Hooks
	decision string
	asked    bool
}

func (h *regLineUI) RequestTerminalInput(ctx context.Context, agent, command, id, prompt string, secret bool) (string, string) {
	h.asked = agent == "Rita" && prompt == "continue?" && id != "" && !secret
	return h.decision, "from-ui"
}
func TestRegressionContractorReplyBoundary(t *testing.T) {
	p, ks := regJobPaths(t)
	exe, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	profile := contractor.Profile{Name: "line", Executable: exe, Arguments: []string{"-test.run=^TestContractorLineFixture$", "--", "{prompt}"}, Format: "text", ApprovalReply: "accepted"}
	owner := tools.TerminalOwner{Team: p.TeamDir(), Agent: "Rita", Conversation: "notes"}
	for _, action := range []string{"ask_user", "approve", "input", "stop"} {
		t.Run(action, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			ui := &regLineUI{decision: "cancel"}
			yolo := false
			args := map[string]any{"prompt": "line-fixture", "timeout_seconds": 3}
			call := func(a string) string {
				args["action"] = a
				return runContractor(ctx, profile, owner, p.WorkspaceDir(), ks, ui, args, func(context.Context) bool { return true }, func(string, contractor.Event) {}, func() bool { return yolo })
			}
			var snap contractor.Snapshot
			raw := call("background")
			if json.Unmarshal([]byte(raw), &snap) != nil || !snap.CanInput {
				t.Fatal(raw)
			}
			args["job_id"] = snap.ID
			defer call("stop")
			args["prompt"] = "continue?"
			args["input"] = "agent"
			if got := call("input"); !strings.Contains(got, "YOLO") {
				t.Fatal(got)
			}
			if got := call("ask_user"); !ui.asked || !strings.Contains(got, "running") {
				t.Fatal(got)
			}
			yolo = true
			args["request_id"] = "obsolete"
			if got := call("approve"); !strings.Contains(got, "no longer pending") {
				t.Fatal(got)
			}
			delete(args, "request_id")
			args["input"] = "one\ntwo"
			if got := call("input"); !strings.Contains(got, "failed") {
				t.Fatal(got)
			}
			args["input"] = "agent"
			ui.decision = "send"
			raw = call(action)
			snap = contractor.Snapshot{}
			if json.Unmarshal([]byte(raw), &snap) != nil || snap.CanInput {
				t.Fatal(raw)
			}
			if action == "stop" {
				if snap.State != "cancelled" {
					t.Fatal(raw)
				}
				return
			}
			want := map[string]string{"ask_user": "from-ui", "input": "agent", "approve": "accepted"}[action]
			if snap.State != "completed" || !strings.Contains(snap.Output, "received-"+want) {
				t.Fatal(raw)
			}
			if got := call("input"); !strings.Contains(got, "cannot accept") {
				t.Fatal(got)
			}
		})
	}
}
