package tui

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

func TestModalInputLayout(t *testing.T) {
	previous := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(previous) })
	m := regModel(t)
	check := func(input *textinput.Model) {
		t.Helper()
		value := input.Value()
		if input.Position() != utf8.RuneCountInString(value) {
			t.Fatalf("cursor inside %q at %d", value, input.Position())
		}
		for _, w := range []int{54, 46, 38, 80, 54} {
			var baseline string
			for _, blink := range []bool{false, true} {
				input.Cursor.Blink = blink
				frame := ansi.Strip(m.renderActiveOverlay(w, 26))
				if !strings.Contains(frame, "> "+value+" ") {
					t.Fatalf("split input at %d columns: %q\n%s", w, value, frame)
				}
				if blink && baseline != frame {
					t.Fatalf("blink moved the field at %d columns\n%s\n%s", w, baseline, frame)
				}
				baseline = frame
				for _, line := range strings.Split(frame, "\n") {
					if ansi.StringWidth(line) > w {
						t.Fatalf("overflow at %d: %q", w, line)
					}
				}
			}
		}
	}
	regPress(m, tea.KeyF1, "n")
	check(&m.teamPicker.name)
	regPress(m, "Team 東京")
	check(&m.teamPicker.name)
	regPress(m, tea.KeyEsc, tea.KeyEsc, tea.KeyF9, tea.KeyUp)
	check(&m.ideRunSetup.input)
	regPress(m, tea.KeyDown)
	shortcutStep(t, m, tea.KeyEnter)
	check(&m.ideRunSetup.input)
	regPress(m, tea.KeyEnter)
	check(&m.ideRunSetup.input)
	regPress(m, tea.KeyCtrlP)
	check(&m.ideRunSetup.input)
	regPress(m, tea.KeyEsc, tea.KeyF10, tea.KeyDown, tea.KeyEnter)
	check(&m.ideRunSetup.input)
	regPress(m, tea.KeyLeft, tea.KeyLeft)
	for _, w := range []int{60, 36, 80} {
		m.renderActiveOverlay(w, 26)
		if m.ideRunSetup.input.Position() != 3 {
			t.Fatal("resize moved the editing cursor")
		}
	}
}

func TestModalLongFieldScroll(t *testing.T) {
	m := regModel(t)
	regPress(m, tea.KeyF10, tea.KeyEnter)
	s := m.ideRunSetup
	s.prefill(strings.Repeat("long folder/", 10) + "end")
	for _, width := range []int{54, 32, 95, 42} {
		view := ansi.Strip(m.modalInputView(&s.input, width))
		if !strings.HasSuffix(view, "end ") || !strings.HasPrefix(view, "> ") {
			t.Fatalf("cursor not visible at %d: %q", width, view)
		}
	}
	regPress(m, tea.KeyHome)
	if !strings.Contains(ansi.Strip(m.renderActiveOverlay(42, 24)), "> long folder/") {
		t.Fatal("Home did not restore start of input")
	}
}

func TestWizardBlinkDoesNotReflow(t *testing.T) {
	previous := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(previous) })
	m := regModel(t)
	regPress(m, tea.KeyF10, tea.KeyDown, tea.KeyEnter)
	s := m.ideRunSetup
	for _, value := range []string{".venv", "", "python3", `-u "{file}"`, strings.Repeat("path/", 20)} {
		s.input.SetValue(value)
		s.input.CursorEnd()
		for _, w := range []int{54, 56, 42, 80} {
			var first string
			for i := 0; i < 6; i++ {
				s.input.Cursor.Blink = i%2 != 0
				frame := ansi.Strip(m.renderRunWizard(w, 26))
				if i == 0 {
					first = frame
					continue
				}
				if frame != first {
					t.Fatalf("blink changed geometry at width %d for %q (%d vs %d lines)\n%s\n%s", w, value, strings.Count(first, "\n")+1, strings.Count(frame, "\n")+1, first, frame)
				}
			}
		}
	}
}
