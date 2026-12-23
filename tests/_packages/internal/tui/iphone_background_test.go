package tui

import (
	"bytes"
	"os"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

func TestIPhoneBackgroundOptIn(t *testing.T) {
	for _, value := range []string{"", "0", "1"} {
		t.Setenv("FEDERAIDE_IOS_BACKGROUND", value)
		for _, inline := range []bool{false, true} {
			if bg := terminalBackground(false, inline); bg == nil || bg.primary != nil {
				t.Fatal("non-iOS background changed")
			}
			bg := terminalBackground(true, inline)
			if value == "1" {
				if bg == nil || (bg.primary != nil) != inline {
					t.Fatal("incorrect iOS background mode")
				}
			} else {
				bg.set("#ffffff")
				if bg != nil || bg.paint("chat", 80) != "chat" {
					t.Fatal("painted without opt-in")
				}
			}
		}
	}
}

func TestIPhonePrimarySurface(t *testing.T) {
	var s primarySurface
	const light = "\x1b[48;2;250;244;237m"
	s.resize(10, 7, light)
	check := func(frame string, row, blank int) {
		t.Helper()
		var out bytes.Buffer
		if n, err := s.write(&out, []byte(frame)); err != nil || n != len(frame) {
			t.Fatal(n, err)
		}
		got := out.String()
		if s.row != row || strings.Count(got, "\n") != strings.Count(frame, "\n") || strings.Contains(got, ansi.EraseScreenBelow) {
			t.Fatalf("row %d frame %q", s.row, got)
		}
		if strings.Count(got, strings.Repeat(" ", 10)) != blank {
			t.Fatalf("want %d blank rows, got %q", blank, got)
		}
		if blank > 0 && (!strings.HasSuffix(got, ansi.CursorPosition(1, row)) || !strings.Contains(got, s.frame.Load().fill+ansi.CursorPosition(1, row+1))) {
			t.Fatalf("bad fill or cursor %q", got)
		}
	}
	check("\rtitle\r\nchat\r\nfooter\r", 3, 4)
	check(ansi.CursorUp(2)+"\n\nfooter\r", 3, 0)
	check(ansi.CursorUp(2)+"\rhistory\r\nnext\r\nchat\r\nfooter\r", 4, 0)
	check(ansi.CursorUp(1)+"footer"+ansi.EraseScreenBelow+"\r", 3, 4)
	check(ansi.CursorHomePosition+"editor"+ansi.CursorPosition(1, 6), 3, 0)
	s.home()
	check(ansi.CursorUp(2)+"\rmodal\r\nfooter\r", 2, 5)
	s.resize(10, 7, "\x1b[40m")
	check(ansi.CursorUp(1)+"chat\r\nfooter\r", 2, 5)
	s.resize(10, 4, light)
	check(ansi.CursorUp(1)+"chat\r\nfooter\r", 2, 2)
	check(ansi.CursorUp(1)+"a\nb\nc\nd\ne\nf\r", 4, 0)
	check(ansi.CursorUp(2)+"footer"+ansi.EraseScreenBelow+"\r", 2, 2)
}

func TestIPhonePrimaryThemeReplay(t *testing.T) {
	old := iphoneMode.Swap(true)
	profile := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { iphoneMode.Store(old); lipgloss.SetColorProfile(profile) })
	m := regModel(t)
	f, err := os.CreateTemp(t.TempDir(), "terminal")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	bg := &screenBackground{out: f, primary: &primarySurface{}}
	m.background = bg
	m.applyTheme("tokyo-night")
	m.flushedCount = 1
	m.applyTheme("rose-pine-dawn")
	if !m.pendingClearBeforeFlush || m.flushedCount != 0 {
		t.Fatal("stale theme in archived rows")
	}
	m.View()
	out := altScreenKeyboardOutput{File: f, background: bg, inline: true}
	out.WriteString(ansi.SetAltScreenSaveCursorMode)
	out.WriteString(ansi.ResetAltScreenSaveCursorMode)
	out.WriteString(ansi.CursorHomePosition)
	out.Write([]byte("\rheader\r\nfooter\r"))
	data, err := os.ReadFile(f.Name())
	if err != nil || !strings.Contains(string(data), bg.fill+ansi.CursorPosition(1, 3)) || !strings.HasSuffix(string(data), ansi.CursorPosition(1, 2)) {
		t.Fatal("missing primary fill after return", err)
	}
	m.nativeChatScrollback = nativeChatScrollback{flushedCount: 1}
	m.updateInner(tea.WindowSizeMsg{Width: 48, Height: 24})
	m.View()
	if !m.pendingClearBeforeFlush || bg.primary.frame.Load().height != 24 {
		t.Fatal("keyboard resize did not repaint")
	}
}

type primaryRenderProbe struct {
	print tea.Cmd
	view  string
}

func (p primaryRenderProbe) Init() tea.Cmd                       { return tea.Sequence(p.print, tea.Quit) }
func (p primaryRenderProbe) Update(tea.Msg) (tea.Model, tea.Cmd) { return p, nil }
func (p primaryRenderProbe) View() string                        { return p.view }

func TestIPhonePrimaryRendererScrollback(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "frames")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	bg := &screenBackground{out: f, primary: &primarySurface{}, fill: "\x1b[48;2;250;244;237m"}
	bg.primary.resize(48, 24, bg.fill)
	m := regModel(t)
	m.background = bg
	m.chatViewport = nil
	m.width = 48
	m.nativeChatScrollback = nativeChatScrollback{}
	m.items = []ChatItem{&SystemLogItem{Source: "Test", Text: "history"}}
	print := m.flushFinalizedCmd()
	if print == nil {
		t.Fatal("missing history")
	}
	out := altScreenKeyboardOutput{File: f, background: bg, inline: true}
	p := tea.NewProgram(primaryRenderProbe{print, bg.paint("composer\nfooter", 48)}, tea.WithInput(nil), tea.WithOutput(out), tea.WithoutSignalHandler())
	if _, err := p.Run(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(f.Name())
	if err != nil {
		t.Fatal(err)
	}
	rendered := string(data)
	separator := bg.fill + strings.Repeat(" ", 48) + ansi.ResetStyle + "\r\n"
	if !strings.Contains(rendered, "history") || !strings.Contains(rendered, separator) || !strings.Contains(rendered, ansi.CursorPosition(1, 24)+strings.Repeat(" ", 48)) {
		t.Fatalf("missing history, separator or bottom fill: %q", rendered)
	}
}
