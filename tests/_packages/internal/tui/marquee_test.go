package tui

import (
	"math"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	fedlite "github.com/rock-lab/fedlite"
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
	// Keep the pulse midpoint on a stripe as the version label changes length.
	width := len(uiText("fed_lite")+fedlite.Version()) + 1 + 55
	const sweep = 900 * time.Millisecond
	linear := config.AnimationSettings{FlourishDurationMS: 900, FlourishStartSpeed: 1, FlourishEndSpeed: 1}
	idle := brand.render(sty, width, start, linear)
	brand.flash("#123456", start, linear)
	brand.flash("#FEDCBA", start, linear)
	brand.render(sty, width, start, linear)
	first := brand.render(sty, width, start.Add(sweep/2), linear)
	brand.render(sty, width, start.Add(sweep), linear)
	second := brand.render(sty, width, start.Add(sweep+sweep/2), linear)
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
	if brand.flairActive(end) || brand.render(sty, width, end, linear) != idle {
		t.Fatal("banner did not return to the base theme after the last color")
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

func TestBrandFlairUserSweepThenAlternatingActiveAgents(t *testing.T) {
	settings := config.AnimationSettings{FlourishDurationMS: 420, FlourishPauseMS: 60}
	sty, start := LoadTheme("kitt"), time.Now()
	const width = 72
	const sweep = 420 * time.Millisecond
	const cycle = 480 * time.Millisecond
	var brand brandLine
	idle := brand.render(sty, width, start, settings)
	brand.flash("#123456", start, settings)
	brand.startTurn(nil, "Rita", "#FEDCBA")
	remote := &backgroundChat{}
	brand.startTurn(remote, "Mateo", "#AB5678")

	brand.render(sty, width, start, settings)
	if frame := brand.render(sty, width, start.Add(sweep/2), settings); frame == idle || brand.agentFlair.sweep != 0 {
		t.Fatal("the agent sweep interrupted the user sweep")
	}
	agentStart := start.Add(sweep)
	for i, want := range []string{"Rita", "Mateo", "Rita", "Mateo"} {
		at := agentStart.Add(time.Duration(i) * cycle)
		brand.render(sty, width, at, settings)
		if brand.current.agent != want || len(brand.userFlairs) != 0 {
			t.Fatalf("expected agent %s after the single user sweep", want)
		}
		if frame := brand.render(sty, width, at.Add(sweep/2), settings); frame == idle {
			t.Fatalf("agent %s had no visible sweep", want)
		}
		if frame := brand.render(sty, width, at.Add(sweep), settings); frame != idle {
			t.Fatalf("missing pause after sweep for %s", want)
		}
	}
	brand.endTurns(remote, "Mateo")
	next := agentStart.Add(4 * cycle)
	brand.render(sty, width, next, settings)
	if brand.current.agent != "Rita" {
		t.Fatal("the remaining active agent did not continue sweeping")
	}
	brand.endTurns(nil, "Rita")
	if brand.flairActive(next) || brand.render(sty, width, next, settings) != idle {
		t.Fatal("the sweep continued after all turns finished")
	}
}

func TestBrandFlairTracksTurnEventsAndIgnoresToolCalls(t *testing.T) {
	m := Model{sty: LoadTheme("kitt"), orch: &orchestrator.Orchestrator{}, voice: voicePlayback{waiting: true},
		agentTurns: make(map[string]*agentTurnState), activeTools: make(map[string][]*ToolCallItem)}
	m.updateInner(turnStartMsg{agent: "Rita", at: time.Now()})
	m.updateInner(toolCallMsg{agent: "Rita", color: "#123456", toolName: "search_web"})
	if len(m.brand.turns) != 1 || len(m.brand.userFlairs) != 0 || !m.brand.flairActive(time.Now()) {
		t.Fatal("tool activity changed the turn-based sweep")
	}
	m.updateInner(turnEndMsg{agent: "Rita"})
	if m.brand.flairActive(time.Now()) {
		t.Fatal("the sweep continued into voice playback after the turn ended")
	}
}

func TestAgentFlairWaitsForTheIPhoneBannerToDraw(t *testing.T) {
	var brand brandLine
	const width = 72
	const sweep = 500 * time.Millisecond
	settings := config.AnimationSettings{FlourishDurationMS: 500}
	sty, now := LoadTheme("kitt"), time.Now()
	idle := brand.render(sty, width, now, settings)
	brand.startTurn(nil, "Rita", "#123456")
	for i := range 3 {
		start := now.Add(time.Duration(i+1) * 2 * time.Second)
		brand.render(sty, width, start, settings)
		if frame := brand.render(sty, width, start.Add(sweep/2), settings); frame == idle {
			t.Fatalf("missing visible sweep %d after the delayed redraw", i+1)
		}
	}
}

func TestBannerFlourishDecelerationSettings(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	m := Model{sty: LoadTheme("kitt"), animation: config.LoadGlobalSettings().Animation}
	if m.animation.FlourishCurve != config.FlourishCurveLogarithmic {
		t.Fatal("logarithmic deceleration should be the default")
	}
	m.flashBanner("#123456")
	logarithmic := m.brand.userFlairs[0]
	const distance = 10000
	step := logarithmic.sweep / 4
	previous, previousDistance := int64(0), int64(distance)
	for i := 1; i <= 4; i++ {
		position := logarithmic.distance(time.Duration(i)*step, distance)
		if moved := position - previous; moved <= 0 || moved >= previousDistance {
			t.Fatal("the default sweep did not decelerate throughout its run")
		} else {
			previousDistance = moved
		}
		previous = position
	}
	integral := func(t float64) float64 {
		return ((1+9*t)*math.Log1p(9*t) - 9*t) / (9 * math.Log(10))
	}
	expected := distance * (80 - 120*integral(0.5)) / (160 - 120*integral(1))
	if midpoint := logarithmic.distance(logarithmic.sweep/2, distance); math.Abs(float64(midpoint)-expected) > 2 {
		t.Fatalf("logarithmic midpoint = %d, want close to %f", midpoint, expected)
	}
	m.handleSlashCommand("/animations flourish_curve linear")
	if actual := config.LoadGlobalSettings().Animation.FlourishCurve; actual != config.FlourishCurveLinear {
		t.Fatalf("curve did not persist: %s", actual)
	}
	linear := newBrandFlair("#123456", m.animation)
	if midpoint := linear.distance(linear.sweep/2, distance); midpoint != 6500 {
		t.Fatalf("linear deceleration midpoint = %d, want 6500", midpoint)
	}
}

func TestQueueScrollSurvivesActiveTurnChange(t *testing.T) {
	m := Model{animation: config.DefaultGlobalSettings().Animation, rollNow: time.Now()}
	m.rollLine("agent-queue", "\x1b[31mAda\x1b[0m → Ben → Cal", 7, false)
	m.rollFrame++
	m.rollNow = m.rollNow.Add(time.Duration(m.animation.StartDelayMS)*time.Millisecond + 3*m.rollInterval())
	got := m.rollLine("agent-queue", "Ada → \x1b[32mBen\x1b[0m → Cal", 7, false)
	if ansi.Strip(got) != " → Ben " || !strings.Contains(got, "\x1b[32m") {
		t.Fatalf("queue rewound or lost color: %q", got)
	}
}
