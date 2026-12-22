package session

import (
	"strings"
	"testing"

	"github.com/rock-lab/fedlite/internal/config"
)

func TestBackgroundMemoryAndAffectAreIndependent(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	paths := config.NewPaths(dir)
	for _, state := range []config.BackgroundStatePermissions{{}, {Memory: true}, {Affect: true}, {Memory: true, Affect: true}} {
		sm := NewBackgroundSession(paths, nil, nil, nil, state).Scope()
		// Give the foreground profile the opposite preference so the test also
		// detects an accidental fallback to that profile.
		agent := sm.AgentWithBackgroundState(config.AgentConfig{Name: "Rita", EnableEmotions: !state.Affect})
		if sm.IsNoMemory() == state.Memory || sm.AffectDisabled() == state.Affect || agent.EnableEmotions != state.Affect {
			t.Fatalf("incorrect effective background settings for %+v", state)
		}
		prompt := buildSystemPrompt(paths, agent, nil, nil, sm.IsNoMemory(), sm.AffectDisabled())
		if strings.Contains(prompt, "--- CORE MEMORY (Facts) ---") != state.Memory {
			t.Fatalf("core memory prompt does not match %+v", state)
		}
		if strings.Contains(prompt, "INNER LIFE & EMOTIONAL AUTHENTICITY:") != state.Affect {
			t.Fatalf("affect prompt does not match %+v", state)
		}
	}
}
