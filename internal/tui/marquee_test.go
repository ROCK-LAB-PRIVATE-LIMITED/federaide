package tui

import (
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
	"github.com/rock-lab/fedlite/internal/config"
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
	profile := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(profile) })
	var brand brandLine
	sty, start := LoadTheme("kitt"), time.Now()
	const width = 72
	idle := brand.render(sty, width, start)
	brand.flash("#123456", start)
	brand.flash("#FEDCBA", start)
	first := brand.render(sty, width, start.Add(brandFlairDuration/2))
	second := brand.render(sty, width, start.Add(brandFlairDuration+brandFlairDuration/2))
	for _, frame := range []struct{ output, color string }{{first, "18;52;86"}, {second, "254;220;186"}} {
		if !strings.Contains(frame.output, frame.color) || ansi.Strip(frame.output) != ansi.Strip(idle) {
			t.Fatalf("flair did not preserve the banner text and geometry: %q", frame.output)
		}
	}
	end := start.Add(2 * brandFlairDuration)
	if brand.flairActive(end) || brand.render(sty, width, end) != idle {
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
