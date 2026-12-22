package tui

import (
	"errors"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/rock-lab/fedlite/internal/config"
	"strings"
	"testing"
)

func TestRegressionContractorWizard(t *testing.T) {
	m := regModel(t)
	m.handleSlashCommand("/contractors")
	regPress(m, "a")
	p := m.contractorPanel
	for i, preset := range contractorPresets {
		if preset.Format == "text" {
			break
		}
		regPress(m, tea.KeyDown)
		if p.cursor != i+1 {
			t.Fatal("preset navigation")
		}
	}
	enter := func() { regPress(m, tea.KeyEnter) }
	invalid := func(text string) {
		t.Helper()
		step := p.step
		p.input.SetValue(text)
		enter()
		if p.step != step || p.err == "" || m.renderContractors(100, 35) == "" {
			t.Fatal("accepted invalid", step, text)
		}
	}
	advance := func(text string) {
		t.Helper()
		step := p.step
		p.input.SetValue(text)
		enter()
		if p.step <= step || p.err != "" || m.renderContractors(90, 25) == "" {
			t.Fatal("blocked", step, p.err)
		}
	}
	advance("")
	invalid("bad name!")
	advance("reviewer")
	invalid(" ")
	advance("fixture")
	enter()
	p.input.SetValue("first")
	enter()
	regPress(m, tea.KeyUp)
	enter()
	p.input.SetValue("changed")
	enter()
	if len(p.draft.Arguments) != 1 || p.draft.Arguments[0] != "changed" {
		t.Fatal(p.draft)
	}
	regPress(m, tea.KeyUp, "d")
	if len(p.draft.Arguments) != 0 {
		t.Fatal("argument not deleted")
	}
	regPress(m, tea.KeyDown)
	advance("")
	advance("")
	invalid("86401")
	advance("120")
	invalid("256")
	advance("11")
	advance("")
	regPress(m, tea.KeyDown)
	advance("")
	if p.step == contractorAllowReply {
		advance("yes")
		advance("no")
	}
	if p.step != contractorReview || !strings.Contains(m.renderContractors(120, 40), "reviewer") {
		t.Fatal("review missing")
	}
	enter()
	if p.cancel == nil {
		t.Fatal(p.err)
	}
	p.cancel()
	m.Update(contractorTestResult{p, errors.New("offline fixture")})
	if len(config.ConfiguredContractors()) != 0 || p.err == "" {
		t.Fatal("failed probe saved")
	}
	enter()
	if p.cancel == nil {
		t.Fatal(p.err)
	}
	p.cancel()
	m.Update(contractorTestResult{p, nil})
	saved := config.ConfiguredContractors()
	if len(saved) != 1 || saved[0].TimeoutSeconds != 120 || saved[0].PermissionExitCode != 11 {
		t.Fatal(saved, p.err)
	}
	m.handleSlashCommand("/contractors edit reviewer")
	if m.contractorPanel.original == "" {
		t.Fatal("missing edit fingerprint")
	}
	m.handleSlashCommand("/contractors delete")
	regPress(m, tea.KeyEnter)
	if !strings.Contains(m.renderContractors(100, 30), "reviewer") {
		t.Fatal("missing confirmation")
	}
	regPress(m, tea.KeyEsc)
	if len(config.ConfiguredContractors()) != 1 {
		t.Fatal("cancelled delete mutated settings")
	}
	regPress(m, tea.KeyEnter, tea.KeyDown, tea.KeyEnter)
	if len(config.ConfiguredContractors()) != 0 {
		t.Fatal("delete failed")
	}
}
func TestRegressionVoiceRoutes(t *testing.T) {
	m := regModel(t)
	stt := func(s string) { m.handleSlashCommand("/voice " + s) }
	for _, cmd := range []string{"stt-provider voxfederaide", "account reader", "cert /tmp/reader.pem", "model offline", "mic USB audio", "hotword no", "send yes", "vad energy 0.3", "vad energy NaN", "vad energy 2", "stt yes", "", "stt-provider elevenlabs", "model cloud", "hotword yes", ""} {
		stt(cmd)
	}
	g := config.LoadGlobalSettings()
	if g.VoxFederaideHotword || !g.VoxFederaideSTTEnabled || !g.VoxFederaideSend || g.VoxFederaideMicDevice != "USB audio" || micVAD(g, "energy") != .3 || g.ElevenLabsSTTModel != "cloud" || g.VoxFederaideSTTModel != "offline" || sttSettings(g).VoxFederaideAccount != "reader" {
		t.Fatal("STT settings lost")
	}
	stt("mic default")
	stt("cert default")
	stt("stop")
	if !m.mic.paused || config.LoadGlobalSettings().VoxFederaideMicDevice != "" {
		t.Fatal("mic reset")
	}
	edit := func(cmd string) config.AgentConfig {
		m.agentVoiceAction(m.orch.ActiveAgent(), strings.Fields(cmd))
		a, _ := m.orch.Agents.GetAgent("Rita")
		return a
	}
	edit("yes")
	edit("guidance yes")
	edit("chunk sentence")
	edit("server voice.invalid:8443")
	first := edit("account speaker")
	second := edit("provider elevenlabs")
	if second.VoiceTTSAccount != "" || second.VoiceTTSGuidance != nil {
		t.Fatal("route leaked")
	}
	edit("model alternate")
	edit("guidance no")
	restored := edit("provider voxfederaide")
	if restored.VoiceTTSAccount != "speaker" || restored.VoiceTTSGuidance == nil || !*restored.VoiceTTSGuidance || restored.VoiceProvider != first.VoiceProvider || !restored.VoiceTTSSentences {
		t.Fatal("route not restored", restored.VoiceTTSAccount)
	}
	other := edit("provider elevenlabs")
	if other.ElevenLabsSpeechModel != "alternate" || other.VoiceTTSGuidance == nil || *other.VoiceTTSGuidance {
		t.Fatal("alternate route lost")
	}
	if agentVoiceEnabled(edit("no"), g) {
		t.Fatal("TTS still enabled")
	}
}
func TestRegressionInspector(t *testing.T) {
	m := regModel(t)
	m.handleSlashCommand("/mood")
	before := m.orch.ActiveAgent()
	regPress(m, tea.KeyLeft)
	if m.ilAxisIdx == 0 {
		t.Fatal("left did not wrap")
	}
	regPress(m, tea.KeyRight, "t", tea.KeyEnd)
	out := m.renderInnerLifeOverlay(110, 25)
	if m.ilAxisIdx != 0 || m.ilScroll >= 999999 || out == "" {
		t.Fatal("invalid scroll bounds")
	}
	regPress(m, tea.KeyPgUp, tea.KeyPgDown, tea.KeyHome, "r", "v", "v", "v", "e")
	if a := m.orch.ActiveAgent(); a.EnableEmotions || a.EmotionalExpressiveness != before.EmotionalExpressiveness || m.ilScroll != 0 {
		t.Fatal("toggle or cycle failed")
	}
	regPress(m, "e", "q")
	if !m.orch.ActiveAgent().EnableEmotions || m.overlay != overlayNone {
		t.Fatal("not restored")
	}
}
func TestRegressionMarkdown(t *testing.T) {
	s := regModel(t).sty
	md := "# Heading\n\n> Quote\n\n1. Alpha\n2. Beta\n\n- [x] Done\n- [ ] Todo\n\n---\n\n**Bold** and *Italic* and ~~Delete~~ and `literal` [Link](https://example.invalid)\n\n| Key | Value | Label |\n|:---|---:|:---:|\n| red | 234 | sample |\n| blue | 321 | test |\n\n```go\nfunc hello() {}\n```\n\n$$\nx^2+y^2\n$$"
	for _, width := range []int{25, 100} {
		for _, render := range []func(Styles, string, int) string{RenderMarkdown, RenderQuietMarkdown} {
			out := render(s, md, width)
			for _, v := range strings.Fields("Heading Quote Alpha Beta Done Todo Bold Italic literal red blue 234 321 hello") {
				if !strings.Contains(out, v) {
					t.Errorf("missing %s at %d", v, width)
				}
			}
		}
	}
	for _, n := range []int{4, 230} {
		prefix := strings.Repeat("unchanged\r\n", n)
		out := RenderDiffWithPath(s, "main.go", prefix+"removed", prefix+"added", 80, true)
		if !strings.Contains(out, "removed") || !strings.Contains(out, "added") || strings.Contains(out, "\r") {
			t.Fatal("missing edit", n)
		}
		for _, expanded := range []bool{true, false} {
			preview := RenderCodePreview(s, "main.go", prefix+"tail", 80, 3, expanded)
			if strings.Contains(preview, "tail") != expanded {
				t.Fatal("wrong preview", n, expanded, preview)
			}
		}
	}
}
