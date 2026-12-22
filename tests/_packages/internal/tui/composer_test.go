package tui

import (
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/orchestrator"
)

func TestIdleComposerMovesOneThemeColoredChevron(t *testing.T) {
	profile := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(profile) })

	m := Model{orch: &orchestrator.Orchestrator{}, sty: LoadTheme("kitt"), input: textarea.New()}
	accent := m.sty.ComposerPrompt.Foreground(lipgloss.Color(m.sty.Palette.Primary)).Render(">")
	agent := m.sty.ComposerPrompt.Foreground(lipgloss.Color("#123456"))
	static := agent.Render(">>> ")
	start := time.Unix(0, 0)
	m.composerIdleSince = start
	pause := config.DefaultComposerPauseMillis * time.Millisecond
	for frame, want := range []int{0, 1, 2, 0, 1, 2} {
		m.rollNow = start.Add(time.Duration(frame) * composerWaveInterval)
		prompt := m.renderComposerPrompt("#123456")
		before, _, found := strings.Cut(prompt, accent)
		if ansi.Strip(prompt) != ">>> " || !found || strings.Count(prompt, accent) != 1 || lipgloss.Width(before) != want {
			t.Fatalf("frame %d should highlight chevron %d in a four-column prompt, got %q", frame, want, prompt)
		}
		chevrons := ">>>"
		if expected := agent.Render(chevrons[:want]) + accent + agent.Render(chevrons[want+1:]) + " "; prompt != expected {
			t.Fatalf("frame %d should use the agent color for the other chevrons, got %q", frame, prompt)
		}
	}
	end := start.Add(composerWaveFrames * composerWaveInterval)
	m.rollNow = end.Add(pause - time.Millisecond)
	if got := m.renderComposerPrompt("#123456"); got != static {
		t.Fatalf("expected an idle pause after two sweeps, got %q", got)
	}
	if active, _ := m.composerWave(end.Add(pause)); active != 0 {
		t.Fatalf("default pause did not restart the sweeps, got %d", active)
	}
	m.animation.ComposerPauseMS = 750
	m.rollNow = end.Add(750 * time.Millisecond)
	if active, _ := m.composerWave(m.rollNow); active != 0 {
		t.Fatalf("configured pause did not advance to the first chevron, got %d", active)
	}

	m.input.SetValue("draft")
	if got := m.renderComposerPrompt("#123456"); got != static || m.idleComposer() {
		t.Fatalf("expected a static prompt while typing, got %q", got)
	}
}
