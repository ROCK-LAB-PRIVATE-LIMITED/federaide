package tui

import (
	"bytes"
	"errors"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/rock-lab/fedlite/tests/_fixtures"
	"strings"
	"testing"
	"time"
)

func TestRegressionIdleCleanup(t *testing.T) {
	m := regModel(t)
	m.Update(turnStartMsg{agent: "Rita", at: time.Now()})
	m.Update(toolCallMsg{agent: "Rita", toolName: "search_web"})
	search := m.activeTools["Rita::search_web"][0]
	m.Update(aiDeltaMsg{agent: "Ada", fullText: "partial"})
	m.wasBusy = true
	m.idleTicks = 0
	for i := 1; i <= 3; i++ {
		m.Update(animTickMsg(time.Now()))
		if (i < 3) != m.wasBusy {
			t.Fatal("idle debounce", i, m.idleTicks)
		}
	}
	if search.Status != ToolStatusCanceled || search.FinishedAt.IsZero() || len(m.agentTurns)+len(m.activeAI)+len(m.activeTools) > 0 {
		t.Fatal("idle left stale activity")
	}
	for _, tc := range []struct {
		event tea.Msg
		want  toastKind
	}{
		{oauthDoneMsg{err: errors.New("expired")}, toastError}, {oauthDoneMsg{}, toastSuccess},
		{setupVerifiedMsg{agentName: "Rita", err: errors.New("offline")}, toastWarn}, {setupVerifiedMsg{agentName: "Rita"}, toastSuccess},
		{logMsg{agent: "SECURITY", text: "safety warning"}, toastError}, {logMsg{agent: "Rita", text: "Stream interrupted by test"}, toastWarn}, {logMsg{agent: "Rita", text: "operation failed"}, toastError},
	} {
		m.toastText = ""
		m.Update(tc.event)
		if m.toastType != tc.want || m.toastText == "" {
			t.Error(tc, m.toastText)
		}
	}
	m.Update(logMsg{agent: "Files", text: "saved report"})
	if m.items[len(m.items)-1].(*SystemLogItem).Text != "saved report" {
		t.Fatal("file event lost")
	}
}
func TestRegressionProposalDetails(t *testing.T) {
	m := regModel(t)
	raw := `{"mcpServers":{"example":{"command":"fixture"}}}`
	m.activeReq = confirmReqMsg{agent: "Rita", toolName: "propose_mcp", args: map[string]any{"draft": raw}}
	n := len(m.items)
	regPress(m, tea.KeyCtrlE)
	if !m.activeReq.(confirmReqMsg).detailsShown || len(m.items) != n+1 || m.items[n].(*SystemLogItem).Text != raw {
		t.Fatal("proposal missing")
	}
	regPress(m, tea.KeyCtrlE)
	if len(m.items) != n+1 {
		t.Fatal("duplicate details")
	}
}
func TestRegressionCredentialForms(t *testing.T) {
	fixtures.PrivateGit(t)
	m := regModel(t)
	for _, kind := range []string{"git", "workspace"} {
		cmd := m.handleTeamCmd([]string{kind})
		batch := cmd().(tea.BatchMsg)
		m.Update(batch[len(batch)-1]())
		form := m.gitCredentials
		m.handleTeamGitCredentialKey(regKey(tea.KeyCtrlS))
		if m.gitCredentials == nil {
			t.Fatal("empty url submitted")
		}
		if kind == "git" {
			regPress(m, "file:///invalid", tea.KeyTab)
			if form.problem == "" || form.cursor != 0 {
				t.Fatal("invalid URL accepted")
			}
			regPress(m, tea.KeyCtrlU, "https://example.test/team.git")
		} else {
			regPress(m, "file:///invalid")
		}
		regPress(m, tea.KeyTab, "tester", tea.KeyTab, "token-fixture", "界", tea.KeyBackspace)
		if string(form.token) != "token-fixture" || strings.Contains(m.View(), "token-fixture") {
			t.Fatal("token entry or masking")
		}
		buf := form.token
		save := m.handleTeamGitCredentialKey(regKey(tea.KeyEnter))
		if save == nil || m.gitCredentials != nil {
			t.Fatal("form stuck")
		}
		result := save().(cmdOutputMsg)
		if len(result.text) == 0 || strings.Contains(result.text, "token-fixture") || !bytes.Equal(buf, make([]byte, len(buf))) {
			t.Fatal("save leaked token")
		}
	}
}
