package tui

import (
	"errors"
	"net/http"
	"strings"
	"testing"
)

func TestRegressionOfflineCommands(t *testing.T) {
	m := regModel(t)
	for _, s := range []string{"/skills", "/memory", "/team psk"} {
		n := len(m.items)
		m.handleSlashCommand(s)
		if len(m.items) != n+1 || m.items[n].(*SystemLogItem).Text == "" {
			t.Fatal(s, m.toastText)
		}
	}
	for _, s := range []string{"/rollback nonexistent", "/load nonexistent.json", "/send_team missing", "/team unknown", "/unknown"} {
		m.toastText = ""
		if _, quit := m.handleSlashCommand(s); quit || m.toastText == "" || m.toastType != toastWarn && m.toastType != toastError {
			t.Fatal(s, m.toastText)
		}
	}
	cmd, _ := m.handleSlashCommand("/send_team missing check &notes.txt for typos")
	out := cmd().(cmdOutputMsg)
	if out.title != "Mesh" || !strings.Contains(out.text, "Could not sync with relay repo") {
		t.Fatal(out)
	}
	old := http.DefaultTransport
	defer func() { http.DefaultTransport = old }()
	http.DefaultTransport = regBridge(func(r *http.Request) (*http.Response, error) { return nil, errors.New("offline fixture") })
	cmd, _ = m.handleSlashCommand("/oauth device")
	done := cmd().(oauthDoneMsg)
	if done.err == nil || !strings.Contains(done.err.Error(), "offline fixture") {
		t.Fatal(done.err)
	}
	m.Update(done)
	m.handleSlashCommand("/load")
	if m.overlay != overlaySessions || m.overlayCursor != 0 {
		t.Fatal(m.overlay)
	}
}
