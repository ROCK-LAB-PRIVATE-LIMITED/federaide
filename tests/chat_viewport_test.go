package tests

import (
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/huh"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/session"
	"github.com/rock-lab/fedlite/internal/tui"
)

func TestDesktopChatClickOpensVisibleMarkdownLink(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("uses a POSIX browser launcher fixture")
	}
	m, orch, _ := newChatTestModel(t)
	const label = "Open docs"
	const target = "https://example.com/docs;section=2"
	agent := orch.ActiveAgent()
	orch.Sessions.SetHistory(agent.Name, []session.HistoryMessage{
		{Role: "ai", Content: "前置 [" + label + "](" + target + ")"},
	})
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlK})
	m.ApplyResumeFlag(1)
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m.View()
	m.Update(tea.WindowSizeMsg{Width: 44, Height: 20})
	frame := m.View()
	x, y := -1, -1
	for row, line := range strings.Split(ansi.Strip(frame), "\n") {
		if index := strings.Index(line, label); index >= 0 {
			x, y = ansi.StringWidth(line[:index]), row
			break
		}
	}
	if y < 0 {
		t.Fatalf("link label was missing after resizing:\n%s", ansi.Strip(frame))
	}

	bin := t.TempDir()
	opened := filepath.Join(bin, "opened")
	opener := "xdg-open"
	if runtime.GOOS == "darwin" {
		opener = "open"
	}
	t.Setenv("PATH", bin)
	t.Setenv("FEDLITE_TEST_OPENED", opened)
	if err := os.WriteFile(filepath.Join(bin, opener),
		[]byte("#!/bin/sh\nprintf '%s' \"$1\" > \"$FEDLITE_TEST_OPENED\"\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	click := tea.MouseMsg{X: x, Y: y, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft}
	_, cmd := m.Update(click)
	if cmd == nil {
		t.Fatal("click did not schedule a browser launch")
	}
	if msg := cmd(); msg != nil {
		t.Fatalf("launch returned UI feedback: %v", msg)
	}
	if !waitForIDECondition(t.Context(), func() bool {
		got, err := os.ReadFile(opened)
		return err == nil && string(got) == target
	}) {
		got, err := os.ReadFile(opened)
		t.Fatalf("launcher received %q, want %q (read error: %v)", got, target, err)
	}
}

func TestComposerUsesAgentAccentAndTerminalBackground(t *testing.T) {
	profile := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(profile) })

	m, orch, _ := newChatTestModel(t)
	first := orch.ActiveAgent()
	first.Color = "#112233"
	second := config.DefaultAgentConfig("Second Agent")
	second.Color = "#445566"
	for _, agent := range []config.AgentConfig{first, second} {
		if err := orch.Agents.SaveAgent(agent); err != nil {
			t.Fatal(err)
		}
	}
	orch.SelectAgent(first.Name)
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})

	checkComposer := func(agentFG string, palette tui.ThemePalette) {
		t.Helper()
		lines := strings.Split(m.View(), "\n")
		for i, line := range lines {
			if !strings.HasPrefix(ansi.Strip(line), "╭") {
				continue
			}
			if i+5 >= len(lines) {
				t.Fatal("composer or buffer lines were clipped")
			}
			text := lipgloss.NewStyle().Foreground(lipgloss.Color(palette.FgBase))
			firstRow, secondRow := ansi.Strip(lines[i+2]), ansi.Strip(lines[i+3])
			if !strings.Contains(line, agentFG) ||
				!strings.Contains(lines[i+2], agentFG+"m>>> ") ||
				!strings.Contains(firstRow, ">>> Draft") || !strings.Contains(secondRow, "::: Continuation") ||
				!strings.Contains(lines[i+3], text.Render("Continuation")) {
				t.Fatalf("composer style or prompts did not match:\n%q", lines[i:i+6])
			}
			if strings.Trim(ansi.Strip(lines[i+1]), "│ ") != "" ||
				strings.Trim(ansi.Strip(lines[i+4]), "│ ") != "" || !strings.HasPrefix(ansi.Strip(lines[i+5]), "╰") {
				t.Fatal("expected one blank row above and below the text inside the composer")
			}
			if strings.Contains(strings.Join(lines[i:i+6], "\n"), "48;2;") {
				t.Fatal("the composer overrides the terminal background")
			}
			return
		}
		t.Fatal("no thin rounded composer border")
	}

	typeDraft := func() {
		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("Draft")})
		m.Update(tea.KeyMsg{Type: tea.KeyCtrlJ})
		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("Continuation")})
	}
	typeDraft()
	initial := tui.LoadTheme(orch.Paths.LoadTeamSettings().Theme).Palette
	checkComposer("38;2;17;34;51", initial)
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlT})
	checkComposer("38;2;17;34;51", initial)
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlG})
	checkComposer("38;2;68;85;102", initial)

	m.Update(tea.KeyMsg{Type: tea.KeyCtrlK})
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/theme kitt")})
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	typeDraft()
	checkComposer("38;2;68;85;102", tui.LoadTheme("kitt").Palette)
}

func TestComposerHighlightCanBeUsedWithOrWithoutBorder(t *testing.T) {
	profile := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(profile) })
	m, orch, hooks := newChatTestModel(t)
	size := tea.WindowSizeMsg{Width: 80, Height: 24}
	m.Update(size)
	submit := func(raw string) {
		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(raw)})
		m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	}
	check := func(t *testing.T, model *tui.Model, border, highlight bool) {
		t.Helper()
		lines := strings.Split(model.View(), "\n")
		for i, line := range lines {
			plain := ansi.Strip(line)
			if !strings.Contains(plain, ">>> Message,") {
				continue
			}
			if got := strings.HasPrefix(plain, "│"); got != border {
				t.Fatalf("composer border = %t, want %t in %q", got, border, plain)
			}
			if got := strings.Contains(line, "48;2;"); got != highlight {
				t.Fatalf("composer highlight = %t, want %t in %q", got, highlight, line)
			}
			if highlight {
				p := tui.LoadTheme(orch.Paths.LoadTeamSettings().Theme).Palette
				bg, _, _ := strings.Cut(lipgloss.NewStyle().Background(lipgloss.Color(p.BgLessVisible)).Render(" "), " ")
				if !strings.Contains(line, bg) || ansi.StringWidth(line) != size.Width {
					t.Fatalf("highlight did not fill the composer with the theme color: %q", line)
				}
				checkPanelBackground(t, strings.Join(lines[i-1:i+2], "\n"), "")
			}
			return
		}
		t.Fatalf("missing composer in:\n%s", model.View())
	}

	check(t, &m, true, false)
	submit("/settings input_highlight yes")
	check(t, &m, true, true)
	submit("/settings input_highlight no")
	check(t, &m, true, false)
	submit("/settings input_border none")
	check(t, &m, false, true)
	submit("/settings input_highlight no")
	check(t, &m, false, true)
	if got := config.LoadGlobalSettings(); got.InputBorder != config.InputBorderNone || !got.InputHighlight {
		t.Fatalf("borderless style did not save with highlight enabled: %+v", got)
	}
	submit("/theme kitt")
	check(t, &m, false, true)
	t.Run("iPhone reload", func(t *testing.T) {
		if err := orch.Keystore.SetAgentAPIKey(orch.ActiveAgent().Name, false, "test-key"); err != nil {
			t.Fatal(err)
		}
		tui.SetIPhoneMode(true)
		t.Cleanup(func() { tui.SetIPhoneMode(false) })
		restarted := tui.NewModel(orch, hooks)
		restarted.Update(size)
		check(t, &restarted, false, true)
	})

	submit("/settings input_border rounded")
	check(t, &m, true, true)
	submit("/settings input_highlight no")
	check(t, &m, true, false)
}

func TestMessageHighlightSettings(t *testing.T) {
	profile := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(profile) })
	m, orch, hooks := newChatTestModel(t)
	const userText, agentText = "Saved user message", "Saved agent reply"
	agentName := orch.ActiveAgent().Name
	orch.Sessions.SetHistory(agentName, []session.HistoryMessage{
		{Role: "human", Content: userText},
		{Role: "ai", Content: agentText},
	})
	saved := filepath.Join(orch.Paths.SessionsDir(), orch.Sessions.CurrentSessionID()+"_"+agentName+".json")
	size := tea.WindowSizeMsg{Width: 80, Height: 24}
	m.Update(size)

	submit := func(model *tui.Model, raw string) {
		model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(raw)})
		model.Update(tea.KeyMsg{Type: tea.KeyEnter})
	}
	submit(&m, "/load "+saved)
	check := func(model *tui.Model, userColor, agentColor string) {
		t.Helper()
		var user, agent, input string
		for line := range strings.SplitSeq(model.View(), "\n") {
			plain := ansi.Strip(line)
			switch {
			case strings.Contains(plain, userText):
				user = line
			case strings.Contains(plain, agentText):
				agent = line
			case strings.Contains(plain, ">>> Message,"):
				input = line
			}
		}
		if user == "" || agent == "" || input == "" {
			t.Fatalf("missing user message, agent reply or input:\n%s", model.View())
		}
		for _, sample := range []struct{ line, color string }{{user, userColor}, {agent, agentColor}, {input, ""}} {
			if sample.color == "" {
				if strings.Contains(sample.line, "48;2;") {
					t.Fatalf("unexpected message highlight in %q", sample.line)
				}
				continue
			}
			bg, _, _ := strings.Cut(lipgloss.NewStyle().Background(lipgloss.Color(sample.color)).Render(" "), " ")
			if !strings.Contains(sample.line, bg) {
				t.Fatalf("expected %s highlight on %q", sample.color, sample.line)
			}
		}
	}
	themeColor := func() string {
		return tui.LoadTheme(orch.Paths.LoadTeamSettings().Theme).Palette.BgLessVisible
	}

	check(&m, "", "")
	submit(&m, "/settings user_message_highlight_color theme")
	check(&m, themeColor(), "")
	submit(&m, "/theme kitt")
	check(&m, themeColor(), "")
	submit(&m, "/settings user_message_highlight_color #cef")
	check(&m, "#cceeff", "")
	submit(&m, "/settings user_message_highlight_color #xyz")
	check(&m, "#cceeff", "")
	if got := config.LoadGlobalSettings().UserMessageHighlightColor; got != "#cceeff" {
		t.Fatalf("unexpected saved highlight color %q", got)
	}

	restarted := tui.NewModel(orch, hooks)
	restarted.Update(size)
	submit(&restarted, "/load "+saved)
	check(&restarted, "#cceeff", "")

	submit(&m, "/theme tokyo-night")
	check(&m, "#cceeff", "")
	submit(&m, "/settings user_message_highlight_color theme")
	check(&m, themeColor(), "")
	submit(&m, "/settings user_message_highlight_color off")
	check(&m, "", "")

	submit(&m, "/settings agent_message_highlight_color")
	if frame := ansi.Strip(m.View()); !strings.Contains(frame, "Agent Response Highlight") ||
		!strings.Contains(frame, "RGB picker") || !strings.Contains(frame, "Off") {
		t.Fatalf("missing agent highlight options:\n%s", frame)
	}
	for _, key := range []tea.KeyType{tea.KeyDown, tea.KeyEnter, tea.KeyRight, tea.KeyEnter} {
		m.Update(tea.KeyMsg{Type: key})
	}
	agentColor := config.LoadGlobalSettings().AgentMessageHighlightColor
	if !strings.HasPrefix(agentColor, "#") || agentColor == themeColor() {
		t.Fatalf("RGB edit did not change and save the agent color: %q", agentColor)
	}
	check(&m, "", agentColor)
	submit(&m, "/settings user_message_highlight_color")
	m.Update(tea.KeyMsg{Type: tea.KeyDown})
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	check(&m, themeColor(), agentColor)
	submit(&m, "/settings agent_message_highlight_color off")
	check(&m, themeColor(), "")
	submit(&m, "/settings user_message_highlight_color off")
	check(&m, "", "")

	submit(&m, "/settings")
	for range 4 {
		m.Update(huh.NextField())
	}
	for _, key := range []tea.KeyType{tea.KeyDown, tea.KeyDown, tea.KeyEnter} {
		m.Update(tea.KeyMsg{Type: key})
	}
	if frame := ansi.Strip(m.View()); !strings.Contains(frame, "User Message Highlight") || !strings.Contains(frame, "Preview") {
		t.Fatalf("the settings form did not open the RGB picker:\n%s", frame)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	check(&m, "", "")

	t.Run("iPhone scrollback", func(t *testing.T) {
		if err := orch.Keystore.SetAgentAPIKey(agentName, false, "test-key"); err != nil {
			t.Fatal(err)
		}
		tui.SetIPhoneMode(true)
		t.Cleanup(func() { tui.SetIPhoneMode(false) })
		phone := tui.NewModel(orch, hooks)
		p, capture := startIDEWorkspaceTest(t, &phone, hooks)
		sendIDEWorkspaceText(p, "/load "+saved)
		p.Send(tea.KeyMsg{Type: tea.KeyEnter})
		before := capture.waitFor(t, userText)
		sendIDEWorkspaceText(p, "/settings user_message_highlight_color theme")
		p.Send(tea.KeyMsg{Type: tea.KeyEnter})
		after := capture.waitForAfter(t, userText, len(before))
		bg, _, _ := strings.Cut(lipgloss.NewStyle().Background(lipgloss.Color(themeColor())).Render(" "), " ")
		for line := range strings.SplitSeq(after[len(before):], "\n") {
			if strings.Contains(ansi.Strip(line), userText) && strings.Contains(line, bg) {
				return
			}
		}
		t.Fatal("enabling user highlight did not repaint the saved message in iPhone scrollback")
	})
}

func TestThemeDialogAndCompletionsHaveContinuousFill(t *testing.T) {
	profile := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(profile) })
	m, orch, hooks := newChatTestModel(t)
	m.Update(tea.WindowSizeMsg{Width: 44, Height: 24})
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/")})
	frame := m.View()
	composer := strings.LastIndex(frame, "╭")
	if composer < 0 {
		t.Fatal("no rounded composer border")
	}
	checkPanelBackground(t, frame[:strings.LastIndex(frame[:composer], "\n")+1], "╭│╰")
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m.Update(tea.KeyMsg{Type: tea.KeyBackspace})
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/theme")})
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	checkPanelBackground(t, m.View(), "╭│╰")

	tui.SetIPhoneMode(true)
	t.Cleanup(func() { tui.SetIPhoneMode(false) })
	if err := orch.Keystore.SetAgentAPIKey(orch.ActiveAgent().Name, false, "test-key"); err != nil {
		t.Fatal(err)
	}
	mobile := tui.NewModel(orch, hooks)
	mobile.Update(tea.WindowSizeMsg{Width: 44, Height: 24})
	mobile.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/")})
	lines := strings.Split(mobile.View(), "\n")
	for i, line := range lines {
		if strings.TrimSpace(ansi.Strip(line)) == "> /help" && i+3 < len(lines) && strings.TrimSpace(ansi.Strip(lines[i+2])) == "/theme" {
			checkPanelBackground(t, strings.Join(lines[i:i+4], "\n"), "")
			return
		}
	}
	t.Fatal("missing compact slash completions")
}

func TestSlashCompletionsKeepCommandVisibleWhileDescriptionScrolls(t *testing.T) {
	for name, iphone := range map[string]bool{"desktop": false, "iPhone": true} {
		t.Run(name, func(t *testing.T) {
			_, orch, hooks := newChatTestModel(t)
			if err := orch.Keystore.SetAgentAPIKey(orch.ActiveAgent().Name, false, "test-key"); err != nil {
				t.Fatal(err)
			}
			tui.SetIPhoneMode(iphone)
			t.Cleanup(func() { tui.SetIPhoneMode(false) })
			m := tui.NewModel(orch, hooks)
			synctest.Test(t, func(t *testing.T) {
				m.Update(tea.WindowSizeMsg{Width: 26, Height: 20})
				m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/")})
				marker := "› "
				if iphone {
					marker = "> "
				}
				description := func(command string) string {
					t.Helper()
					frame := ansi.Strip(m.View())
					lines := strings.Split(frame, "\n")
					for i, line := range lines[:len(lines)-1] {
						if strings.Trim(line, " │") == marker+command {
							return strings.Trim(lines[i+1], " │")
						}
					}
					t.Fatalf("missing fixed command line for %s in:\n%s", command, frame)
					return ""
				}
				first := description("/help")
				if !strings.HasPrefix(first, "Show all commands") {
					t.Fatalf("unexpected first description: %q", first)
				}
				time.Sleep(900 * time.Millisecond)
				if got := description("/help"); got != first {
					t.Fatalf("description moved before the default delay: %q", got)
				}
				time.Sleep(600 * time.Millisecond)
				if got := description("/help"); got == first {
					t.Fatalf("description did not scroll: %q", got)
				}
				m.Update(tea.KeyMsg{Type: tea.KeyDown})
				if got := description("/theme"); !strings.HasPrefix(got, "Interactive theme") {
					t.Fatalf("Down did not select the next command and description: %q", got)
				}
				m.Update(tea.KeyMsg{Type: tea.KeyUp})
				if got := description("/help"); got != first {
					t.Fatalf("returning to a command did not restart its description: %q", got)
				}

				m.Update(tea.KeyMsg{Type: tea.KeyBackspace})
				submit := func(raw string) {
					m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(raw)})
					m.Update(tea.KeyMsg{Type: tea.KeyEnter})
				}
				if !iphone {
					m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
					submit("/settings animation")
					if frame := ansi.Strip(m.View()); !strings.Contains(frame, "Animation Parameters") ||
						!strings.Contains(frame, "Delay before scrolling (ms)") {
						t.Fatalf("animation settings did not open the timing form:\n%s", frame)
					}
					m.Update(tea.KeyMsg{Type: tea.KeyEsc})
					m.Update(tea.WindowSizeMsg{Width: 26, Height: 20})
				}
				want := config.LoadGlobalSettings().Animation
				submit("/settings animation start_delay_ms 900")
				submit("/settings animation step_ms 100")
				submit("/settings animation iphone_step_ms 100")
				submit("/settings animation repeat_delay_ms 0")
				submit("/settings animation step_ms 0") // Zero is valid for a pause only.
				if got := config.LoadGlobalSettings().Animation.ComposerPauseMS; got != 5000 {
					t.Fatalf("composer pause defaults to %d ms, want 5000", got)
				}
				submit("/settings animation composer_pause_ms 3500")
				want.StartDelayMS, want.StepMS, want.IPhoneStepMS = 900, 100, 100
				want.RepeatDelayMS, want.ComposerPauseMS = 0, 3500
				if got := config.LoadGlobalSettings().Animation; got != want {
					t.Fatalf("saved timing is %+v, want %+v", got, want)
				}
				m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/")})
				first = description("/help")
				time.Sleep(800 * time.Millisecond)
				if got := description("/help"); got != first {
					t.Fatalf("description moved during the configured start delay: %q", got)
				}
				time.Sleep(300 * time.Millisecond)
				if got := description("/help"); got == first {
					t.Fatalf("description did not use the new timing: %q", got)
				}

			})
		})
	}
}

// Check the actual terminal background at each cell between the panel's
// borders, including the spaces after a wrapped or differently styled label.
func checkPanelBackground(t *testing.T, frame, borders string) {
	t.Helper()
	rows := 0
	for _, line := range strings.Split(frame, "\n") {
		plain := ansi.Strip(line)
		start, end := 0, ansi.StringWidth(plain)
		if borders != "" {
			start = strings.IndexAny(plain, borders)
			if start < 0 || plain[:start] != strings.Repeat(" ", start) {
				continue
			}
			end = ansi.StringWidth(strings.TrimRight(plain, " "))
		}
		rows++
		filled, column, state := false, 0, ansi.NormalState
		for rest := line; rest != ""; {
			seq, width, size, next := ansi.DecodeSequence(rest, state, nil)
			rest, state = rest[size:], next
			if strings.HasPrefix(seq, "\x1b[") && strings.HasSuffix(seq, "m") {
				params := strings.Split(seq[2:len(seq)-1], ";")
				for i := 0; i < len(params); i++ {
					switch params[i] {
					case "", "0", "49":
						filled = false
					case "38", "48":
						filled = filled || params[i] == "48"
						i += 4 // TrueColor mode and the three RGB components.
					}
				}
			}
			if width > 0 && column >= start && column < end && !filled {
				t.Fatalf("terminal background at cell %d in %q", column, line)
			}
			column += width
		}
	}
	if rows == 0 {
		t.Fatal("no panel rows found")
	}
}

func TestDesktopArrowEscapeSequences(t *testing.T) {
	m, _, hooks := newChatTestModel(t)
	input, keys := io.Pipe()
	capture := &terminalCapture{changed: make(chan struct{}, 1)}
	p := tea.NewProgram(&m, tea.WithInput(input), tea.WithOutput(capture), tea.WithoutSignalHandler())
	hooks.SetProgram(p)
	done := make(chan error, 1)
	go func() {
		_, err := p.Run()
		done <- err
	}()
	t.Cleanup(func() {
		p.Quit()
		_ = keys.Close()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})

	p.Send(tea.WindowSizeMsg{Width: 80, Height: 25})
	p.Send(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/help terminal-arrow-history")})
	p.Send(tea.KeyMsg{Type: tea.KeyEnter})
	offset := len(capture.waitFor(t, "Purge checkpoints and exit"))
	for _, pair := range [][2]string{{"\x1b[A", "\x1b[B"}, {"\x1bOA", "\x1bOB"}, {"\x1b[1;1A", "\x1b[1;1:1B"}, {"\x1b[57352u", "\x1b[57353u"}} {
		if _, err := io.WriteString(keys, pair[0]); err != nil {
			t.Fatal(err)
		}
		offset = len(capture.waitForAfter(t, "terminal-arrow-history", offset))
		if _, err := io.WriteString(keys, pair[1]); err != nil {
			t.Fatal(err)
		}
		offset = len(capture.waitForAfter(t, "Message, &file", offset))
	}
}

func TestDesktopChatViewportResizesAndScrolls(t *testing.T) {
	m, _, _ := newChatTestModel(t)
	m.Update(tea.WindowSizeMsg{Width: 88, Height: 21})
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/help")})
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})

	checkFrame := func(width, height int) string {
		t.Helper()
		raw := m.View()
		lines := strings.Split(raw, "\n")
		if len(lines) != height {
			t.Fatalf("frame height %d, want %d", len(lines), height)
		}
		for _, line := range lines {
			if n := ansi.StringWidth(line); n > width {
				t.Fatalf("line width %d exceeds terminal width %d", n, width)
			}
		}
		if !strings.Contains(ansi.Strip(lines[0]), "FEDERaiDE") {
			t.Fatal("header is not pinned above the transcript")
		}
		return ansi.Strip(raw)
	}

	tail := checkFrame(88, 21)
	m.Update(tea.KeyMsg{Type: tea.KeyPgUp})
	scrolled := checkFrame(88, 21)
	if !strings.Contains(scrolled, "Jump to latest") || scrolled == tail {
		t.Fatal("Page Up did not scroll away from the chat tail")
	}

	// Simulate Termux changing its font size, then typing a completion.
	m.Update(tea.WindowSizeMsg{Width: 38, Height: 15})
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/agen")})
	resized := checkFrame(38, 15)
	if !strings.Contains(resized, "Jump to latest (Esc)") || !strings.Contains(resized, "/agen") {
		t.Fatalf("resize lost the scrolling state or the draft:\n%s", resized)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if got := checkFrame(38, 15); strings.Contains(got, "Jump to latest") || !strings.Contains(got, "/agen") {
		t.Fatalf("Esc did not go back to the tail with the draft intact:\n%s", got)
	}
	for range len("/agen") {
		m.Update(tea.KeyMsg{Type: tea.KeyBackspace})
	}
	m.Update(tea.MouseMsg{Action: tea.MouseActionPress, Button: tea.MouseButtonWheelUp})
	if got := checkFrame(38, 15); !strings.Contains(got, "Jump to latest") {
		t.Fatal("mouse wheel did not scroll the viewport")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlK})
	m.Update(tea.WindowSizeMsg{Width: 88, Height: 23})
	if got := checkFrame(88, 23); strings.Contains(got, "Jump to latest") {
		t.Fatal("fresh chat inherited the viewport's scroll position")
	}
}

func TestDesktopCyclesWrappedPromptHistory(t *testing.T) {
	m, _, _ := newChatTestModel(t)
	m.Update(tea.WindowSizeMsg{Width: 46, Height: 28})
	for _, command := range []string{"/help", "/help " + strings.Repeat("word ", 22) + "previous-prompt"} {
		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(command)})
		m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	}
	checkComposer := func(want string) {
		t.Helper()
		frame := ansi.Strip(m.View())
		start, end := strings.LastIndex(frame, "╭"), strings.LastIndex(frame, "╰")
		if start < 0 || end < start || !strings.Contains(frame[start:end], want) {
			t.Fatalf("composer does not contain %q:\n%s", want, frame)
		}
	}
	m.Update(tea.KeyMsg{Type: tea.KeyUp})
	checkComposer("previous-prompt")
	m.Update(tea.KeyMsg{Type: tea.KeyUp})
	checkComposer("/help")
	// A non-key update while a slash command is recalled must not reopen completions.
	m.Update(struct{}{})
	m.Update(tea.KeyMsg{Type: tea.KeyDown})
	checkComposer("previous-prompt")
	m.Update(tea.KeyMsg{Type: tea.KeyDown})
	checkComposer("Message, &file")
}
