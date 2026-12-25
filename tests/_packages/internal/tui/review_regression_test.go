package tui

import (
	"encoding/json"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/contractor"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type regBridge func(*http.Request) (*http.Response, error)

func (f regBridge) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func regRoute(t *testing.T, m *Model, answer string) chan string {
	previous := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = previous })
	payloads := make(chan string, 12)
	agent := m.orch.ActiveAgent()
	agent.BaseURL = "https://fixture.invalid/v1"
	agent.Model = "fixture"
	off := false
	agent.EnableStreaming = &off
	if err := m.orch.Agents.SaveAgent(agent); err != nil {
		t.Fatal(err)
	}
	m.orch.SelectAgent(agent.Name)
	if err := m.orch.Keystore.SetAgentAPIKey(agent.Name, false, "fixture-key"); err != nil {
		t.Fatal(err)
	}
	http.DefaultTransport = regBridge(func(r *http.Request) (*http.Response, error) {
		defer r.Body.Close()
		b, _ := io.ReadAll(r.Body)
		select {
		case payloads <- string(b):
		default:
			t.Error("excess requests")
		}
		value, _ := json.Marshal(answer)
		body := `{"choices":[{"message":{"role":"assistant","content":` + string(value) + `},"finish_reason":"stop"}]}`
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	return payloads
}
func TestRegressionSetupReview(t *testing.T) {
	m := regModel(t)
	mgr := m.orch.MCP
	if err := mgr.SaveConfigRaw(`{"mcpServers":{"private-local":{"command":"missing-private-fixture"}}}`); err != nil {
		t.Fatal(err)
	}
	sent := regRoute(t, m, `{"mcpServers":{"new-service":{"command":"missing-test-tool-example"}}}`)
	m.Update(m.openMCPPanel(true)())
	p := m.mcpPanel
	if p.setup == nil || strings.Contains(m.renderMCPSetup(100), "private-local") {
		t.Fatal("setup exposed config")
	}
	regPress(m, "{}", tea.KeyCtrlG)
	if p.cancel != nil || len(sent) != 0 {
		t.Fatal("sent JSON to helper")
	}
	regPress(m, tea.KeyCtrlA, "Add local service")
	cmd := m.draftMCPSetup()
	if cmd == nil {
		t.Fatal(p.status)
	}
	m.Update(cmd())
	if len(sent) != 1 {
		t.Fatal("missing draft request")
	}
	body := <-sent
	if !strings.Contains(body, "Add local service") || strings.Contains(body, "private-local") {
		t.Fatal("draft included unrelated config")
	}
	if p.setup.candidate == "" || !strings.Contains(m.renderMCPSetup(105), "new-service") {
		t.Fatal("draft not reviewable", p.status)
	}
	if raw, _ := mgr.LoadConfigRaw(); strings.Contains(raw, "new-service") {
		t.Fatal("premature save")
	}
	regPress(m, tea.KeyCtrlE, tea.KeyCtrlS)
	if p.setup.candidate == "" {
		t.Fatal("editing lost candidate")
	}
	apply, _ := m.handleMCPSetupKey(regKey(tea.KeyCtrlR))
	if apply == nil {
		t.Fatal("no apply")
	}
	m.Update(apply())
	raw, err := mgr.LoadConfigRaw()
	if err != nil || p.setup != nil || !strings.Contains(raw, "private-local") || !strings.Contains(raw, "new-service") || len(m.orch.ActiveAgent().AllowedMCPTools) != 0 {
		t.Fatal("failed merge or enabled new tools", err, p.status)
	}
}
func TestRegressionBrowserForward(t *testing.T) {
	m := regModel(t)
	// Keep background naming from borrowing this test's HTTP transport
	// after the foreground turn has finished and cleanup has restored it.
	sm := m.orch.Sessions
	if err := sm.SaveSessionNameMap(map[string]string{sm.CurrentSessionID(): "forward test"}); err != nil {
		t.Fatal(err)
	}
	requests := regRoute(t, m, "received")
	dir := m.orch.Paths.WorkspaceDir()
	for _, file := range []string{"include.txt", "omit.txt", "another.txt"} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte("payload-"+file), 0600); err != nil {
			t.Fatal(err)
		}
	}
	batch := m.openIDE("")().(tea.BatchMsg)
	m.Update(batch[len(batch)-1]())
	defer m.shutdownIDE()
	b := m.ide.browser
	b.toggleMark(dir)
	b.toggleMark(filepath.Join(dir, "omit.txt"))
	cmd := m.useIDEBrowserSelection(true)
	if cmd == nil {
		t.Fatal("nothing to forward")
	}
	msg := cmd().(ideBrowserActionMsg)
	if msg.err != nil {
		t.Fatal(msg.err)
	}
	m.Update(msg)
	select {
	case body := <-requests:
		if strings.Contains(body, "payload-omit.txt") || !strings.Contains(body, "payload-include.txt") || !strings.Contains(body, "payload-another.txt") {
			t.Fatal("incorrect file selection")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no request")
	}
	until := time.Now().Add(5 * time.Second)
	for m.orch.IsBusy() && time.Now().Before(until) {
		time.Sleep(10 * time.Millisecond)
	}
	if m.orch.IsBusy() {
		t.Fatal("forward did not finish")
	}
}
func TestRegressionReviewCards(t *testing.T) {
	m := regModel(t)
	for _, action := range strings.Fields("start background resume interject input stop") {
		req := confirmReqMsg{agent: "Rita", toolName: contractor.Prefix + "fixture", args: map[string]any{"action": action, "job_id": "job123", "input": "continue", "folder": "workspace", "prompt": "summarize"}}
		detail := contractorApprovalDetails(req)
		card := renderConfirmCard(m.sty, req, 100)
		if action == "start" || action == "background" {
			if !strings.Contains(detail, "workspace") || !strings.Contains(detail, "summarize") {
				t.Fatal(detail)
			}
		} else if !strings.Contains(detail, "job123") {
			t.Fatal(detail)
		}
		if !strings.Contains(card, "Rita") {
			t.Fatal(card)
		}
	}
	for name, args := range map[string]map[string]any{"propose_mcp": {"server": "reviewme", "review": "check", "draft": "{}"}, "save_file": {"filepath": "reviewme", "content": "new"}, "edit_file": {"filepath": "reviewme", "search": "old", "replace": "new"}, "read": {"path": "reviewme"}, "renderpdf": {"output_path": "reviewme.pdf"}, "run_terminal_command": {"command": "echo reviewme"}} {
		if card := renderConfirmCard(m.sty, confirmReqMsg{agent: "Rita", toolName: name, args: args}, 95); !strings.Contains(card, "reviewme") {
			t.Error(name, card)
		}
	}
	for _, bad := range []string{"{}", "{} {}", `{"unknown":1}`} {
		m.handleContractorSettings("set " + bad)
		if m.contractorPanel != nil {
			t.Fatal("unvalidated contractor")
		}
	}
	p := contractor.Profile{Name: "review", Executable: "fixture", Format: "text"}
	data, _ := json.Marshal(p)
	m.handleContractorSettings("set " + string(data))
	if m.contractorPanel == nil || m.contractorPanel.step != contractorReview || len(config.ConfiguredContractors()) != 0 {
		t.Fatal("bypassed review")
	}
}
