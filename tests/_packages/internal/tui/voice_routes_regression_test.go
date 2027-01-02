package tui

import (
	"github.com/rock-lab/fedlite/internal/config"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func TestRegressionVoiceRouteIsolation(t *testing.T) {
	m := regModel(t)
	act := func(s string) config.AgentConfig {
		m.toastText = ""
		m.agentVoiceAction(m.orch.ActiveAgent(), strings.Fields(s))
		return m.orch.ActiveAgent()
	}
	act("account fixture")
	if m.toastText != uiText("agent_tts_set_server_first") {
		t.Fatal(m.toastText)
	}
	act("server http://127.0.0.1:9876")
	act("cert /tmp/fixture.pem")
	act("account reader")
	a := act("guidance yes")
	if a.VoiceTTSAccount != "reader" || a.VoiceTTSCertificate != "/tmp/fixture.pem" || a.VoiceTTSGuidance == nil || !*a.VoiceTTSGuidance {
		t.Fatal("route settings", m.toastText)
	}
	if act("provider elevenlabs").VoiceTTSCertificate != "" {
		t.Fatal("certificate leaked")
	}
	act("")
	msg := m.agentVoiceAction(m.orch.ActiveAgent(), []string{"list"})()
	if batch, ok := msg.(tea.BatchMsg); ok {
		for _, cmd := range batch {
			if cmd == nil {
				continue
			}
			if hook, ok := cmd().(sessionHookMsg); ok {
				msg = hook
				break
			}
		}
	}
	out := msg.(sessionHookMsg).msg.(voiceOutputMsg)
	if out.err == nil || out.text != "" {
		t.Fatal("expected missing key", out)
	}
	act("model speech_test")
	if v := act("use abcdefghijklmnopqrst"); v.ElevenLabsVoice != "abcdefghijklmnopqrst" || v.ElevenLabsSpeechModel != "speech_test" {
		t.Fatal(m.toastText)
	}
	if act("use default").ElevenLabsVoice != "" {
		t.Fatal("voice reset")
	}
	act("design test example")
	if m.toastText != uiText("voice_elevenlabs_design") {
		t.Fatal(m.toastText)
	}
	b := act("provider voxfederaide")
	if b.VoiceTTSAccount != a.VoiceTTSAccount || b.VoiceTTSEndpoint != a.VoiceTTSEndpoint {
		t.Fatal("route lost")
	}
	act("cert default")
	act("account default")
	if v := act("guidance default"); v.VoiceTTSGuidance != nil || v.VoiceTTSAccount != "" || v.VoiceTTSCertificate != "" {
		t.Fatal("defaults")
	}
	if !act("chunk sentence").VoiceTTSSentences || act("chunk whole").VoiceTTSSentences {
		t.Fatal("chunk")
	}
	if !*act("yes").VoxFederaideTTS || *act("no").VoxFederaideTTS {
		t.Fatal("enable")
	}
	act("stop")
	m.setVoiceDraft(&agentVoiceDraft{agent: "other", id: "draft", team: m.orch.Paths.TeamDir()})
	act("discard")
	if d := m.getVoiceDraft("other"); d == nil || d.id != "draft" {
		t.Fatal("discard crossed agents")
	}
	m.setVoiceDraft(&agentVoiceDraft{agent: b.Name, id: "draft", team: m.orch.Paths.TeamDir()})
	act("discard")
	if m.getVoiceDraft(b.Name) != nil {
		t.Fatal("discard ignored")
	}
}
