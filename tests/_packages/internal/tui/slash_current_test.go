package tui

import (
	"strings"
	"testing"

	"github.com/rock-lab/fedlite/internal/config"
)

func TestSlashCurrentValues(t *testing.T) {
	m := regModel(t)
	ctx := m.completionContext()
	ctx.Global.InterruptMode = "immediate"
	ctx.Global.ImageSearchProvider = "google"
	ctx.Global.ChatWidthPercent = 77
	ctx.Global.Animation.ShortcutDirection = "right"
	ctx.Global.VoxFederaideServer = "https://user:PRIVATE@voice.test/private?key=PRIVATE"
	ctx.Global.VoxFederaideAccount = "PRIVATE"
	ctx.ActiveAgent = config.AgentConfig{Name: "Ada", BaseURL: "https://api.openai.com/v1", Backstory: "PRIVATE"}
	ctx.Theme = "moon"
	ctx.Themes = []string{"moon", "sun"}
	ctx.Mouse = true
	ctx.Mode = uiText("mode_full_auto")
	check := func(input, token, value string) {
		t.Helper()
		_, items := ComputeCompletions(input, ctx)
		found := false
		for _, item := range items {
			if strings.Contains(item.Desc, "PRIVATE") {
				t.Fatalf("private data shown in %s", input)
			}
			if strings.TrimSpace(item.Insert) == token {
				found = true
				if value == "✓" && !item.Current || value != "✓" && !strings.Contains(item.Desc, value) {
					t.Errorf("%s %s: expected %q in %q", input, token, value, item.Desc)
				}
			}
		}
		if !found {
			t.Errorf("missing %s in %s", token, input)
		}
	}
	check("/settings interrupt_mode", "interrupt_mode", "immediate")
	check("/settings interrupt_mode ", "immediate", "✓")
	ctx.Global.InterruptMode = "steer"
	check("/settings interrupt_mode ", "steer", "✓")
	check("/settings image_search_provider", "image_search_provider", "google")
	check("/animations shortcut_direction", "shortcut_direction", "right")
	check("/theme ", "moon", "✓")
	check("/width", "/width", "77%")
	check("/mouse", "/mouse", settingBoolText(true))
	check("/yolo", "/yolo", "✓")
	check("/edit ", "provider", "openai")
	check("/edit mood_duration", "mood_duration", "1×")
	ctx.ActiveAgent.MoodDuration = 2.5
	check("/edit mood_duration", "mood_duration", "2.5×")
	check("/edit provider ", "openai", "✓")
	if !iphoneMode.Load() {
		check("/voice ", "server", "voice.test")
		check("/voice vad ", "energy", "0.005")
	}
}
