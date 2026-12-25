package tui

import (
	"github.com/rock-lab/fedlite/internal/config"
	"slices"
	"strings"
	"testing"
)

func TestRegressionCommandSettings(t *testing.T) {
	m := regModel(t)
	run := func(cmd string) {
		t.Helper()
		m.toastText = ""
		if _, quit := m.handleSlashCommand(cmd); quit {
			t.Fatal(cmd)
		}
	}
	if _, quit := m.handleSlashCommand("/quit"); !quit {
		t.Fatal("/quit")
	}
	for _, alias := range []string{"/exit", "/edit_agent", "/edit_agents", "/select_agent", "/clear", "/clear_all", "/clear_nomem", "/reindex_memories"} {
		run(alias)
		if m.toastText != uiText("unknown_command")+alias {
			t.Errorf("accepted %s", alias)
		}
	}
	run("/copy")
	if m.toastText != uiText("no_ai_response_to_copy") {
		t.Fatal(m.toastText)
	}
	before := m.mouseOn
	run("/mouse")
	if m.mouseOn == before {
		t.Fatal("mouse")
	}
	run("/mouse")
	expanded := m.expanded
	run("/expand")
	if expanded == m.expanded {
		t.Fatal("expand")
	}
	run("/align user_right")
	for _, want := range []string{"agents_right", "both_left", "both_right", "user_right"} {
		run("/align")
		if config.LoadGlobalSettings().ChatAlignment != want {
			t.Fatal(want, m.toastText)
		}
	}
	run("/settings skill_repositories org/repo,org/repo,other/skills")
	if !slices.Equal(config.LoadGlobalSettings().SkillRepositories, []string{"org/repo", "other/skills"}) {
		t.Fatal(m.toastText)
	}
	run("/settings skill_repositories invalid")
	if m.toastType != toastError || len(config.LoadGlobalSettings().SkillRepositories) != 2 {
		t.Fatal("partial overwrite")
	}
	run("/settings skill_repositories none")
	if g := config.LoadGlobalSettings(); len(g.SkillRepositories) > 0 || !g.SkillRepositoriesOptedIn {
		t.Fatal("explicit opt-out lost")
	}
	run("/settings embedding_provider disabled")
	if m.items[len(m.items)-1].(*SystemLogItem).Source != uiText("memory") {
		t.Fatal("diagnostic missing")
	}
	for _, s := range []string{"/settings unknown", "/animations parameters list", "/memory", "/help"} {
		n := len(m.items)
		run(s)
		if len(m.items) <= n {
			t.Error(s, m.toastText)
		}
	}
	run("/mood")
	if m.overlay != overlayInnerLife {
		t.Fatal("inspector")
	}
	m.overlay = overlayNone
	run("/new_nomem")
	if !m.orch.Sessions.IsNoMemory() {
		t.Fatal("memory still active")
	}
	run("/new")
	if m.orch.Sessions.IsNoMemory() {
		t.Fatal("memory disabled")
	}
}
func TestRegressionSpeechSettings(t *testing.T) {
	m := regModel(t)
	run := func(s string) { m.toastText = ""; m.handleVoiceCommand(strings.Fields(s)) }
	before := config.LoadGlobalSettings()
	for _, s := range []string{"server http://127.0.0.1:8765", "account reader", "cert /tmp/fixture", "mic fixture", "triggers start hey computer", "vad energy 0.1", "send yes", "model local", "stt no", "hotword no"} {
		run(s)
		if m.toastType != toastSuccess {
			t.Error(s, m.toastText)
		}
	}
	run("")
	run("vad energy 5")
	g := config.LoadGlobalSettings()
	stt := sttSettings(g)
	if g.VoxFederaideServer != before.VoxFederaideServer || stt.VoxFederaideAccount != "reader" || stt.VoxFederaideCertificate != "/tmp/fixture" || stt.VoxFederaideVAD["energy"] != 0.1 || stt.VoxFederaideTriggers["start"] != "HEY COMPUTER" || !g.VoxFederaideSend {
		t.Fatal("speech routing or validation")
	}
	run("cert default")
	run("stt-provider elevenlabs")
	run("model scribe_v1")
	run("hotword yes")
	if m.toastText != uiText("voice_elevenlabs_hold_only") {
		t.Fatal(m.toastText)
	}
	run("")
	run("models")
	if !strings.Contains(m.toastText, "scribe_v2") {
		t.Fatal(m.toastText)
	}
	run("stt-provider voxfederaide")
	if g := sttSettings(config.LoadGlobalSettings()); g.VoxFederaideSTTModel != "local" || g.VoxFederaideCertificate != "" {
		t.Fatal("provider state")
	}
}
