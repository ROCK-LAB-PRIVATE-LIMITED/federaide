package tui

import (
	"encoding/json"
	"fmt"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/rock-lab/fedlite/internal/mesh"
	"github.com/rock-lab/fedlite/internal/session"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRegressionReplay(t *testing.T) {
	m := regModel(t)
	o := m.orch
	const private = "private-local-example"
	if err := o.Keystore.UpdateManagedSecret(o.Paths.TeamDir(), "sample", []byte(private)); err != nil {
		t.Fatal(err)
	}
	history := []session.HistoryMessage{
		{Role: "system", Content: "hidden system"},
		{Role: "human", Content: "question " + private},
		{Role: "ai", Content: "answer " + private, ToolCalls: []session.ToolCallRecord{{ID: "1", Name: "read"}, {ID: "2", Name: "read"}}, ToolOutputs: []session.ToolOutputRecord{{ToolCallID: "2", Name: "read", Content: "second"}, {ToolCallID: "1", Name: "read", Content: "first " + private, UserRemarks: []string{"request " + private}}, {Name: "save_file", CompressedContent: "orphan"}}},
		{Role: "human", Content: `<AGENT_INTERCOM sender="Ada">report</AGENT_INTERCOM>`},
		{Role: "human", Content: `<AGENT_INTERCOM_TOOL_RESPONSE agent="Ada" tool="read">external</AGENT_INTERCOM_TOOL_RESPONSE>`},
		{Role: "human", Content: `<AGENT_INTERCOM_TOOL_RESPONSE agent="Bob" tool="read">separate</AGENT_INTERCOM_TOOL_RESPONSE>`}}
	o.Sessions.SetHistory("Rita", history)
	for range 2 {
		m.replayChat()
		var tools, users, replies []string
		for _, item := range m.items {
			switch v := item.(type) {
			case *ToolCallItem:
				tools = append(tools, v.AgentName+" "+v.Summary)
			case *AIMsgItem:
				if v.Streaming {
					t.Fatal("live replay")
				}
				replies = append(replies, v.AgentName+" "+v.Content)
			case *UserMsgItem:
				users = append(users, v.Text)
			}
		}
		all := fmt.Sprint(tools, users, replies)
		if strings.Contains(all, private) || strings.Contains(all, "hidden system") || len(tools) != 5 || !strings.Contains(tools[0], "first") || !strings.Contains(tools[1], "second") || !strings.Contains(all, "Ada report") || !strings.Contains(all, "Bob separate") || !strings.Contains(all, "request %sample%") {
			t.Fatal(all)
		}
	}
}
func TestRegressionPeerPolicy(t *testing.T) {
	m := regModel(t)
	paths := m.orch.Paths
	ks := m.orch.Keystore
	if err := mesh.SaveRelayRemote(paths, ks, "https://fixture.invalid/repo", "", nil, ""); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(mesh.RelayLocalDir(paths, ""), "teams", "Review")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	identity := func(seed string) {
		_, _, pub, err := mesh.DeriveSigningKey(seed)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal(map[string]string{"pubkey": pub})
		if err = os.WriteFile(filepath.Join(dir, "identity.json"), b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	identity("fixture one")
	peers := m.handleTeamCmd([]string{"peers"})().(cmdOutputMsg)
	if !strings.Contains(peers.text, "Review") {
		t.Fatal(peers)
	}
	open := func() *dispatchPolicyPanel {
		m.Update(m.openDispatchPolicy()())
		cmd := m.dispatchPolicyKey(regKey(tea.KeyEnter))
		if cmd == nil {
			t.Fatal("no peer")
		}
		m.Update(cmd())
		p := m.dispatchPolicy
		if p.peer != "Review" || len(p.tools) == 0 || !strings.Contains(m.renderDispatchPolicy(100, 30), "Review") {
			t.Fatal(p.err)
		}
		return p
	}
	p := open()
	regPress(m, tea.KeyEnter, tea.KeyDown, tea.KeyEnter, tea.KeyDown, tea.KeyEnter, tea.KeyCtrlS)
	save := func() {
		regPress(m, "test password")
		cmd := m.dispatchPolicyKey(regKey(tea.KeyEnter))
		if cmd == nil {
			t.Fatal(p.err)
		}
		m.Update(cmd())
	}
	save()
	if p.peer != "" {
		t.Fatal(p.err)
	}
	p = open()
	if !p.state.Memory || !p.state.Affect || len(p.allowed) != 1 {
		t.Fatal("policy lost")
	}
	regPress(m, tea.KeyEnter, tea.KeyCtrlS)
	identity("fixture two")
	save()
	if p.err == "" {
		t.Fatal("changed peer accepted")
	}
	p = open()
	if p.state.Memory || p.state.Affect || len(p.allowed) != 0 {
		t.Fatal("new peer inherited policy")
	}
}

func TestCredentialSettingsSkipHistory(t *testing.T) {
	m := regModel(t)
	for _, cmd := range []string{"/edit_agent Rita api_key fixture", "/edit_agents Rita backup_api_key fixture", "/edit Rita api_key fixture", "/edit Rita backup_api_key fixture", "/settings embedding_api_key fixture"} {
		before := len(m.history)
		m.handleChatSubmit(cmd, nil)
		if len(m.history) != before {
			t.Fatal("credential added to history")
		}
	}
}

func TestCredentialPasteRejectedBeforeHistory(t *testing.T) {
	for _, test := range []struct{ input, block string }{
		{"/edit Rita api_key one\ntwo", ""},
		{"/edit_agent Rita backup_api_key one\r\ntwo", ""},
		{"/settings embedding_api_key one\n", ""},
		{"/edit_agents Rita api_key %s", "one\ntwo"},
		{"/settings embedding_api_key %s", "one\r"},
		{"%s", "/edit Rita api_key one\ntwo"},
		{"%s", "/settings embedding_api_key one"},
		{"%s", "/voice key one"},
		{"%s", "/team git one"},
		{"/edit Rita api_key\n%s", "one"},
	} {
		m := regModel(t)
		raw := test.input
		var blocks []pasteBlock
		if test.block != "" {
			n := len(test.block)
			raw = fmt.Sprintf(raw, fmt.Sprintf("[%d characters pasted]", n))
			blocks = []pasteBlock{{count: n, content: test.block}}
		}
		history, items := len(m.history), len(m.items)
		m.handleChatSubmit(raw, blocks)
		if m.toastType != toastError || len(m.history) != history || len(m.items) != items {
			t.Fatal("unsafe credential paste reached chat or history")
		}
	}
}

func TestCredentialValuePasteStillWorks(t *testing.T) {
	m := regModel(t)
	before := len(m.history)
	m.handleChatSubmit("/edit Rita api_key [7 characters pasted]", []pasteBlock{{count: 7, content: "fixture"}})
	if len(m.history) != before || m.orch.Keystore.GetAgentAPIKey("Rita", false) != "fixture" {
		t.Fatal("single-line value paste failed or entered history")
	}
	m.handleChatSubmit("[7 characters pasted]", []pasteBlock{{count: 7, content: "one\ntwo"}})
	if len(m.history) != before+1 {
		t.Fatal("ordinary multiline chat was blocked")
	}
}
