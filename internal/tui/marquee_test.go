package tui

import (
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/orchestrator"
)

func TestShortcutsScrollAcrossTheWrapWithoutPausing(t *testing.T) {
	start := time.Now()
	m := Model{sty: LoadTheme("kitt"), animation: config.DefaultGlobalSettings().Animation, rollNow: start}
	interval := m.rollInterval()
	for _, frame := range []struct {
		offset, width int
		want          string
	}{
		{0, 4, "abcd"},
		{4, 4, "ef ·"},
		{5, 4, "f · "},
		{6, 5, " · ab"},
		{8, 4, " abc"},
		{9, 4, "abcd"},
		{10, 4, "bcde"},
	} {
		m.rollNow = start.Add(time.Duration(frame.offset) * interval)
		if got := ansi.Strip(m.rollShortcuts("abcdef", frame.width)); got != frame.want {
			t.Fatalf("offset %d at width %d: got %q, want %q", frame.offset, frame.width, got, frame.want)
		}
	}
}

func TestBrandFlairUsesEachColorAndRestoresTheTheme(t *testing.T) {
	var brand brandLine
	sty, start := LoadTheme("kitt"), time.Now()
	const width = 72
	const sweep = 900 * time.Millisecond
	idle := brand.render(sty, width, start)
	linear := config.AnimationSettings{FlourishDurationMS: 900, FlourishStartSpeed: 1, FlourishEndSpeed: 1}
	brand.flash("#123456", start, linear)
	brand.flash("#FEDCBA", start, linear)
	brand.render(sty, width, start)
	first := brand.render(sty, width, start.Add(sweep/2))
	brand.render(sty, width, start.Add(sweep))
	second := brand.render(sty, width, start.Add(sweep+sweep/2))
	for _, frame := range []struct{ output, color string }{{first, "18;52;86"}, {second, "254;220;186"}} {
		if !strings.Contains(frame.output, frame.color) || ansi.Strip(frame.output) != ansi.Strip(idle) {
			t.Fatalf("flair did not preserve the banner text and geometry: %q", frame.output)
		}
	}
	rgb := regexp.MustCompile("\\x1b\\[38;2;[0-9;]+m╱")
	base, animated := rgb.FindAllString(idle, -1), rgb.FindAllString(first, -1)
	if len(base) == 0 || len(base) != len(animated) {
		t.Fatal("flair changed the number of gradient stripes")
	}
	changed := make(map[string]bool)
	for i, color := range animated {
		if color != base[i] {
			changed[color] = true
		}
	}
	if len(changed) < 5 {
		t.Fatal("the pulse did not blend through intermediate colors")
	}
	end := start.Add(2 * sweep)
	if brand.flairActive(end) || brand.render(sty, width, end) != idle {
		t.Fatal("banner did not return to the base theme after the last color")
	}
}

func TestBrandFlairStartsOnTurnEndWhileVoiceIsPending(t *testing.T) {
	m := Model{sty: LoadTheme("kitt"), voice: voicePlayback{waiting: true},
		activeAI: map[string]*AIMsgItem{"Rita": {AgentColor: "#123456", Streaming: true}}}
	m.updateInner(turnEndMsg{agent: "Rita"})
	if len(m.brand.flairs) != 1 || m.brand.flairs[0].color != "#123456" || !m.brand.flairActive(time.Now()) {
		t.Fatal("a completed turn did not start its colored pulse during voice playback")
	}
}

func TestShortcutDirectionSettingScrollsLeftToRightAndPersists(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	start := time.Now()
	m := Model{sty: LoadTheme("kitt"), animation: config.LoadGlobalSettings().Animation, rollNow: start}
	if m.animation.ShortcutDirection != config.ShortcutScrollRightToLeft {
		t.Fatal("default direction changed")
	}
	m.handleAnimationSettings([]string{shortcutDirectionKey, config.ShortcutScrollLeftToRight})
	if actual := config.LoadGlobalSettings().Animation.ShortcutDirection; actual != config.ShortcutScrollLeftToRight {
		t.Fatalf("direction did not persist: %s", actual)
	}
	step := m.rollInterval()
	for offset, want := range []string{"abcd", " abc", "· ab", " · a", "f · ", "ef ·", "def ", "cdef", "bcde", "abcd"} {
		m.rollNow = start.Add(time.Duration(offset) * step)
		if got := ansi.Strip(m.rollShortcuts("abcdef", 4)); got != want {
			t.Fatalf("offset %d: got %q, want %q", offset, got, want)
		}
	}
	var form settingsFormState
	form.animationGroup(m.animation, "")
	form.shortcutDirection = config.ShortcutScrollRightToLeft
	if err := form.applyAnimationValues(&m.animation); err != nil || m.animation.ShortcutDirection != config.ShortcutScrollRightToLeft {
		t.Fatalf("animation form did not apply direction: %v", err)
	}
}

func TestBrandFlairRepeatsAtConfiguredSpeedAndInterval(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	m := Model{sty: LoadTheme("kitt"), animation: config.LoadGlobalSettings().Animation}
	if m.animation.FlourishRepeats != 1 {
		t.Fatal("expected one sweep by default")
	}
	m.handleSlashCommand("/animations flourish_duration_ms 420")
	m.handleSlashCommand("/animations flourish_pause_ms 60")
	m.handleSlashCommand("/animations flourish_repeats 4")
	if duration, pause, repeats := config.LoadGlobalSettings().Animation.Flourish(); duration != 420 || pause != 60 || repeats != 4 {
		t.Fatalf("unexpected persisted flourish settings: %d %d %d", duration, pause, repeats)
	}
	m.flashBanner("#123456")
	const sweep = 420 * time.Millisecond
	const cycle = 480 * time.Millisecond
	const width = 72
	start := time.Now()
	idle := m.brand.render(m.sty, width, start)
	for repeat := time.Duration(0); repeat < 4; repeat++ {
		m.brand.render(m.sty, width, start.Add(repeat*cycle))
		if frame := m.brand.render(m.sty, width, start.Add(repeat*cycle+sweep/2)); frame == idle {
			t.Fatalf("missing sweep %d", repeat+1)
		}
		if frame := m.brand.render(m.sty, width, start.Add(repeat*cycle+sweep)); frame != idle {
			t.Fatalf("missing pause after sweep %d", repeat+1)
		}
	}
	if m.brand.flairActive(start.Add(3*cycle + sweep)) {
		t.Fatal("flourish kept running past its final sweep")
	}
}

func TestToolCallBannerUsesCallingAgentsColor(t *testing.T) {
	m := Model{sty: LoadTheme("kitt"), orch: &orchestrator.Orchestrator{}, activeTools: make(map[string][]*ToolCallItem),
		activeAI: map[string]*AIMsgItem{"Rita": {AgentColor: "#AABBCC", Streaming: true}}}
	m.updateInner(toolCallMsg{agent: "Rita", color: "#123456", toolName: "search_web"})
	if len(m.brand.flairs) != 1 || m.brand.flairs[0].color != "#123456" {
		t.Fatalf("tool call did not use its own agent color: %+v", m.brand.flairs)
	}
	m.updateInner(toolCallMsg{agent: "Rita", color: "#123456", toolName: "fetch_url"})
	if len(m.brand.flairs) != 1 {
		t.Fatal("a rapid same-color tool call queued a duplicate sweep sequence")
	}
	m.updateInner(turnEndMsg{agent: "Rita"})
	if len(m.brand.flairs) != 2 {
		t.Fatal("a tool sweep suppressed the end-of-turn sweep")
	}
}

func TestAgentFlairWaitsForTheIPhoneBannerToDraw(t *testing.T) {
	var brand brandLine
	const width = 72
	const sweep = 500 * time.Millisecond
	sty, eventTime := LoadTheme("kitt"), time.Now()
	brand.flash("#123456", eventTime, config.AnimationSettings{FlourishDurationMS: 500, FlourishRepeats: 3})
	later := eventTime.Add(8 * time.Second)
	if !brand.flairActive(later) {
		t.Fatal("the undrawn flourish expired while the banner was hidden")
	}
	idle := brand.render(sty, width, later)
	for i := range 3 {
		// Leave more than a whole sweep between repaint opportunities.
		start := later.Add(time.Duration(i) * 2 * time.Second)
		brand.render(sty, width, start)
		frame := start.Add(sweep / 2)
		if brand.render(sty, width, frame) == idle {
			t.Fatalf("missing visible sweep %d after the delayed redraw", i+1)
		}
	}
}

func TestBannerFlourishEasesOutAndPersistsSpeedSettings(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	m := Model{sty: LoadTheme("kitt"), animation: config.LoadGlobalSettings().Animation}
	m.flashBanner("#123456")
	flair := m.brand.flairs[0]
	const distance = 1000
	step := flair.sweep / 4
	previous, previousDistance := int64(0), int64(distance)
	for i := 1; i <= 4; i++ {
		position := flair.distance(time.Duration(i)*step, distance)
		if moved := position - previous; moved <= 0 || moved >= previousDistance {
			t.Fatal("the default sweep did not decelerate throughout its run")
		} else {
			previousDistance = moved
		}
		previous = position
	}
	if previous != distance || flair.remaining != 1 {
		t.Fatal("the default flourish did not finish one full sweep")
	}
	m.handleSlashCommand("/animations flourish_start_speed 100")
	m.handleSlashCommand("/animations flourish_end_speed 100")
	start, end := config.LoadGlobalSettings().Animation.FlourishSpeeds()
	if start != 100 || end != 100 {
		t.Fatal("relative speeds did not persist")
	}
	m.flashBanner("#123456")
	linear := m.brand.flairs[len(m.brand.flairs)-1]
	if midpoint := linear.distance(linear.sweep/2, distance); midpoint != distance/2 {
		t.Fatalf("equal speeds should be linear, got midpoint %d", midpoint)
	}
}
