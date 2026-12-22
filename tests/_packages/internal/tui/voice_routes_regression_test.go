package tui

import (
	"github.com/rock-lab/fedlite/internal/config"
	"strings"
	"testing"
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
	out := m.agentVoiceAction(m.orch.ActiveAgent(), []string{"list"})().(sessionHookMsg).msg.(voiceOutputMsg)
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
	m.voiceDraft = agentVoiceDraft{agent: "other", id: "draft"}
	act("discard")
	if m.voiceDraft.id != "draft" {
		t.Fatal("discard crossed agents")
	}
	m.voiceDraft.agent = b.Name
	act("discard")
	if m.voiceDraft.id != "" {
		t.Fatal("discard ignored")
	}
}
