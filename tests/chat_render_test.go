package tests

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/session"
	"github.com/rock-lab/fedlite/internal/tui"
	"github.com/rock-lab/fedlite/internal/voxfederaide"
)

type terminalCapture struct {
	mu      sync.Mutex
	data    bytes.Buffer
	changed chan struct{}
}

func (c *terminalCapture) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	n, err := c.data.Write(p)
	select {
	case c.changed <- struct{}{}:
	default:
	}
	return n, err
}

func (c *terminalCapture) contents() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.data.String()
}

func (c *terminalCapture) waitFor(t *testing.T, marker string) string {
	t.Helper()
	return c.waitForAfter(t, marker, 0)
}

func (c *terminalCapture) waitForAfter(t *testing.T, marker string, offset int) string {
	t.Helper()
	return c.waitForOutput(t, func(output string) bool { return strings.Contains(output, marker) }, offset)
}

func (c *terminalCapture) waitForOutput(t *testing.T, matches func(string) bool, offset int) string {
	t.Helper()
	timeout := time.NewTimer(3 * time.Second)
	defer timeout.Stop()
	for {
		if output := c.contents(); matches(ansi.Strip(output[offset:])) {
			return output
		}
		select {
		case <-c.changed:
		case <-timeout.C:
			tail := c.contents()[offset:]
			t.Fatalf("terminal output did not match (last output %q)", tail[max(0, len(tail)-1200):])
		}
	}
}

func TestLogFieldsKeepSeparatorsWithKeys(t *testing.T) {
	profile, widthPercent := lipgloss.ColorProfile(), tui.GetChatWidthPercent()
	lipgloss.SetColorProfile(termenv.TrueColor)
	tui.SetChatWidthPercent(100)
	t.Cleanup(func() {
		lipgloss.SetColorProfile(profile)
		tui.SetChatWidthPercent(widthPercent)
	})

	sty := tui.LoadTheme("tokyo-night")
	const url = "https://example.com/models/another-long-path"
	log := tui.SystemLogItem{
		Source: "Settings",
		Text: "  model                           = a long model identifier\n" +
			"  Provider (config -> resolved)   : local model running on device\n" +
			"  Endpoint: " + url,
	}
	const width = 27
	rendered := log.Render(sty, width, false)
	plain := ansi.Strip(rendered)
	for _, want := range []string{"model =\n    a long model", "resolved):\n    local model", "Endpoint:\n    https://"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("expected a wrap after %q in:\n%s", want, plain)
		}
	}
	key := lipgloss.NewStyle().Foreground(lipgloss.Color(sty.Palette.Keyword)).Bold(true).Render("model =")
	valuePrefix, _, _ := strings.Cut(lipgloss.NewStyle().Foreground(lipgloss.Color(sty.Palette.FgBase)).Render("value"), "value")
	if !strings.Contains(rendered, key+"\n    "+valuePrefix) ||
		!strings.Contains(rendered, "\n    "+valuePrefix+"identifier") {
		t.Fatalf("expected different theme colors for keys and values: %q", rendered)
	}
	if !strings.Contains(rendered, "\x1b]8;;"+url+"\x07") {
		t.Fatalf("wrapped URL lost its full link target: %q", rendered)
	}
	for _, line := range strings.Split(plain, "\n") {
		if ansi.StringWidth(line) > width {
			t.Fatalf("log line exceeded its width: %q", line)
		}
	}
}

func TestIPhoneTerminalResultsDoNotRedrawScrollback(t *testing.T) {
	tui.SetIPhoneMode(true)
	t.Cleanup(func() { tui.SetIPhoneMode(false) })

	m, orch, hooks := newChatTestModel(t)
	capture := &terminalCapture{changed: make(chan struct{}, 1)}
	p := tea.NewProgram(&m, tea.WithInput(nil),
		tea.WithOutput(capture), tea.WithoutSignalHandler(), tea.WithFPS(60))
	hooks.SetProgram(p)

	done := make(chan error, 1)
	go func() {
		_, err := p.Run()
		done <- err
	}()
	t.Cleanup(func() {
		p.Quit()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	p.Send(tea.WindowSizeMsg{Width: 60, Height: 26})

	agent := orch.ActiveAgent()
	hooks.OnToolCall(agent.Name, agent.Color, "read", map[string]any{"path": "page.pdf"})
	hooks.OnToolResult(agent.Name, agent.Color, "read", "PDF attachment finished")
	initial := capture.waitFor(t, "PDF attachment finished")

	hooks.OnToolCall(agent.Name, agent.Color, "run_terminal_command", map[string]any{"command": "echo done"})
	hooks.OnTerminalFileChanges(agent.Name, "run_terminal_command", `Modified "main.go" (+1 / −1)`)
	hooks.OnToolResult(agent.Name, agent.Color, "run_terminal_command", "Terminal command finished")
	capture.waitFor(t, "Terminal command finished")

	hooks.OnToolCall(agent.Name, agent.Color, "resume_terminal_command", nil)
	hooks.OnToolError(agent.Name, agent.Color, "resume_terminal_command", "Error: Terminal command failed")
	output := capture.waitFor(t, "Terminal command failed")

	tail := output[len(initial):]
	if strings.Contains(tail, ansi.EraseEntireScreen) ||
		strings.Contains(ansi.Strip(tail), "PDF attachment finished") {
		t.Fatalf("terminal tool completion cleared or reprinted the chat (clears %d, repeated results %d)",
			strings.Count(tail, ansi.EraseEntireScreen), strings.Count(ansi.Strip(tail), "PDF attachment finished"))
	}
	if strings.Contains(ansi.Strip(tail), "main.go") {
		t.Fatal("compact mode showed the full change list")
	}
	p.Send(tea.KeyMsg{Type: tea.KeyCtrlE})
	capture.waitForAfter(t, `Modified "main.go" (+1 / −1)`, len(output))
}

func startChatRenderer(t *testing.T, m *tui.Model, hooks *tui.Hooks, phone bool, width int) (*tea.Program, *terminalCapture) {
	t.Helper()
	capture := &terminalCapture{changed: make(chan struct{}, 1)}
	opts := []tea.ProgramOption{tea.WithInput(nil), tea.WithOutput(capture), tea.WithoutSignalHandler(), tea.WithFPS(60)}
	if !phone {
		opts = append(opts, tea.WithAltScreen())
	}
	p := tea.NewProgram(m, opts...)
	hooks.SetProgram(p)
	done := make(chan error, 1)
	go func() {
		_, err := p.Run()
		done <- err
	}()
	t.Cleanup(func() {
		p.Quit()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	p.Send(tea.WindowSizeMsg{Width: width, Height: 28})
	return p, capture
}

func sendChatCommand(p *tea.Program, text string) {
	p.Send(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(text)})
	p.Send(tea.KeyMsg{Type: tea.KeyEnter})
}

func TestChatRedrawKeepsTranscript(t *testing.T) {
	for name, phone := range map[string]bool{"viewport": false, "inline": true} {
		t.Run(name, func(t *testing.T) {
			tui.SetIPhoneMode(phone)
			t.Cleanup(func() { tui.SetIPhoneMode(false) })
			m, orch, hooks := newChatTestModel(t)
			p, capture := startChatRenderer(t, &m, hooks, phone, 70)
			if phone {
				p.Send(tea.KeyMsg{Type: tea.KeyEsc}) // Close setup for the unconfigured test agent.
			}
			agent := orch.ActiveAgent()
			hooks.OnToolCall(agent.Name, agent.Color, "read", nil)
			hooks.OnToolResult(agent.Name, agent.Color, "read", "Keep this result")
			first := capture.waitFor(t, "Keep this result")

			sendChatCommand(p, "/redraw")
			second := capture.waitForAfter(t, "Keep this result", len(first))
			if tail := second[len(first):]; !strings.Contains(tail, ansi.EraseEntireScreen) {
				t.Fatalf("chat was repainted without clearing the screen: %q", tail)
			}
		})
	}
}

func TestChatOutputDoesNotPassTerminalControls(t *testing.T) {
	sty := tui.LoadTheme("tokyo-night")
	const output = "output\x1b[2J continues\rnext line\x1b]0;external title\a"
	log := &tui.SystemLogItem{Source: "Test", Text: output}
	tool := tui.NewToolCallItem(sty, "Rita", "#123456", "read", nil, false)
	tool.Status, tool.Summary = tui.ToolStatusSuccess, output
	for _, rendered := range []string{
		tool.Render(sty, 80, true),
		tui.RenderMarkdown(sty, output, 80),
		log.Render(sty, 80, false),
	} {
		if strings.Contains(rendered, ansi.EraseEntireScreen) || strings.ContainsAny(rendered, "\r\a") ||
			strings.Contains(rendered, "external title") {
			t.Fatalf("terminal controls survived in %q", rendered)
		}
		if plain := ansi.Strip(rendered); !strings.Contains(plain, "output continues") || !strings.Contains(plain, "next line") {
			t.Fatalf("visible text was lost: %q", plain)
		}
	}
}

func TestAgentFooterWrapsAtSecondDiamond(t *testing.T) {
	width, align := tui.GetChatWidthPercent(), tui.GetChatAlignment()
	tui.SetChatWidthPercent(100)
	tui.SetChatAlignment("both_left")
	t.Cleanup(func() {
		tui.SetChatWidthPercent(width)
		tui.SetChatAlignment(align)
	})

	sty := tui.LoadTheme("tokyo-night")
	item := tui.NewAIMsgItem(sty, "Rita", "#8844aa", "test-model")
	item.Streaming = false
	item.Content = "Tool result"
	item.FinishedAt = item.StartedAt.Add(3200 * time.Millisecond)
	item.ToolCount = 2
	item.ToolDuration = 1400 * time.Millisecond

	wide := ansi.Strip(item.Render(sty, 70, false))
	if !strings.Contains(wide, "◇ done in 3.2s  ◇ 2 tools in 1.4s") {
		t.Fatalf("wide response footer should stay on one row:\n%s", wide)
	}
	narrow := ansi.Strip(item.Render(sty, 31, false))
	if !strings.Contains(narrow, "◇ done in 3.2s\n┃ ◇ 2 tools in 1.4s") {
		t.Fatalf("response footer should break at the second diamond:\n%s", narrow)
	}
}

func TestAgentFooterScrollsIfWrappedLineStillOverflows(t *testing.T) {
	_, orch, hooks := newChatTestModel(t)
	gs := config.LoadGlobalSettings()
	gs.Animation.StartDelayMS = 0
	gs.Animation.StepMS = 10
	gs.Animation.RepeatDelayMS = 200
	if err := config.SaveGlobalSettings(gs); err != nil {
		t.Fatal(err)
	}
	m := tui.NewModel(orch, hooks)
	_, capture := startChatRenderer(t, &m, hooks, false, 17)
	agent := orch.ActiveAgent()

	hooks.OnTurnStart(agent.Name)
	for range 12 {
		hooks.OnToolCall(agent.Name, agent.Color, "clarify", nil)
		hooks.OnToolResult(agent.Name, agent.Color, "clarify", "Selected")
	}
	hooks.OnAIMessageStart(agent.Name, agent.Color)
	hooks.OnAIMessageDelta(agent.Name, "Finished")
	hooks.OnAIMessageEnd(agent.Name)
	hooks.OnTurnEnd(agent.Name)

	capture.waitFor(t, "◇ 12 tools in")
	scrolled := regexp.MustCompile(`◇ +(?:tools|ools|ols|ls|s) in [0-9]+(?:ms|\.[0-9]s)`)
	capture.waitForOutput(t, scrolled.MatchString, 0)
}

func TestToolArgumentsScrollAndExpandedExitError(t *testing.T) {
	_, orch, hooks := newChatTestModel(t)
	gs := config.LoadGlobalSettings()
	gs.Animation.StartDelayMS = 0
	gs.Animation.StepMS = 10
	gs.Animation.RepeatDelayMS = 200
	if err := config.SaveGlobalSettings(gs); err != nil {
		t.Fatal(err)
	}
	m := tui.NewModel(orch, hooks)
	p, capture := startChatRenderer(t, &m, hooks, false, 44)
	agent := orch.ActiveAgent()

	hooks.OnToolCall(agent.Name, agent.Color, "clarify", map[string]any{
		"options": []string{"Check the first candidate and inspect its status", "OPTION_TAIL"},
	})
	hooks.OnToolResult(agent.Name, agent.Color, "clarify", "Selected first option")
	capture.waitFor(t, "options=")
	capture.waitFor(t, "OPTION_TAIL")

	hooks.OnToolCall(agent.Name, agent.Color, "run_terminal_command", map[string]any{"command": "git status"})
	hooks.OnToolResult(agent.Name, agent.Color, "run_terminal_command",
		"OUTPUT:\noutput body stays static BODY_TAIL\n"+strings.Repeat("another output line\n", 14)+"EXIT_ERROR: exit details end with ERROR_TAIL")
	collapsed := capture.waitFor(t, "another output line")
	if text := ansi.Strip(collapsed); strings.Contains(text, "BODY_TAIL") || strings.Contains(text, "EXIT_ERROR:") {
		t.Fatal("compact terminal showed more than the final output line")
	}
	p.Send(tea.KeyMsg{Type: tea.KeyCtrlE})
	frame := capture.waitForAfter(t, "ERROR_TAIL", len(collapsed))
	plain := ansi.Strip(frame[len(collapsed):])
	for _, line := range strings.Split(plain, "\n") {
		if strings.Contains(line, "EXIT_ERROR: ") && strings.Contains(line, "ERROR_TAIL") &&
			!strings.ContainsAny(line, "│╰") {
			return
		}
	}
	t.Fatal("exit error suffix did not scroll outside the output bracket")
}

func TestIPhoneToolScrollbackStaysCompactUntilExpanded(t *testing.T) {
	tui.SetIPhoneMode(true)
	t.Cleanup(func() { tui.SetIPhoneMode(false) })
	m, orch, hooks := newChatTestModel(t)
	agent := orch.ActiveAgent()
	orch.Sessions.SetHistory(agent.Name, []session.HistoryMessage{
		{Role: "human", Content: "Show command output"},
	})
	p, capture := startChatRenderer(t, &m, hooks, true, 44)
	p.Send(tea.KeyMsg{Type: tea.KeyEsc})

	hooks.OnToolCall(agent.Name, agent.Color, "run_terminal_command", map[string]any{
		"options": []string{"Long parameter text with readable words and a final ARG_TAIL"},
	})
	hooks.OnToolResult(agent.Name, agent.Color, "run_terminal_command",
		"OUTPUT:\nFirst result contains ordinary words that should wrap cleanly before BODY_TAIL.\n"+
			strings.Repeat("another output line\n", 14)+"EXIT_ERROR: exit status 128")

	collapsed := capture.waitFor(t, "another output line")
	plain := ansi.Strip(collapsed)
	if strings.Contains(plain, "BODY_TAIL") || strings.Contains(plain, "ARG_TAIL") {
		t.Fatalf("collapsed result wrapped into extra rows:\n%s", plain)
	}
	if strings.Contains(plain, "exit status 128") {
		t.Fatal("exit detail shown before expansion")
	}

	p.Send(tea.KeyMsg{Type: tea.KeyCtrlE})
	expanded := capture.waitForAfter(t, "exit status 128", len(collapsed))
	plain = ansi.Strip(expanded[len(collapsed):])
	if !strings.Contains(plain, "ARG_TAIL") || !strings.Contains(expanded[len(collapsed):], ansi.EraseEntireScreen) {
		t.Fatalf("expanded scrollback lost the original tool or its arguments:\n%s", plain)
	}
	for _, line := range strings.Split(plain, "\n") {
		if strings.Contains(line, "BODY_TAIL") && strings.Contains(line, "│") {
			return
		}
	}
	t.Fatal("expanded output continuation lost the tool bracket")
}

func TestIPhoneToolRowsScrollBeforeEnteringScrollback(t *testing.T) {
	tui.SetIPhoneMode(true)
	t.Cleanup(func() { tui.SetIPhoneMode(false) })
	_, orch, hooks := newChatTestModel(t)
	gs := config.LoadGlobalSettings()
	gs.Animation.StartDelayMS = 0
	gs.Animation.IPhoneStepMS = 10
	if err := config.SaveGlobalSettings(gs); err != nil {
		t.Fatal(err)
	}
	m := tui.NewModel(orch, hooks)
	p, capture := startChatRenderer(t, &m, hooks, true, 44)
	p.Send(tea.KeyMsg{Type: tea.KeyEsc})
	agent := orch.ActiveAgent()

	hooks.OnToolCall(agent.Name, agent.Color, "run_terminal_command", map[string]any{
		"options": []string{"Long initial tool parameter text before OPTION_TAIL"},
	})
	hooks.OnToolResult(agent.Name, agent.Color, "run_terminal_command",
		"OUTPUT:\nBODY_START should remain still with clipped text hiding BODY_TAIL\n"+
			strings.Repeat("another output line\n", 14)+"EXIT_ERROR: terminal details ending with ERROR_TAIL")

	capture.waitFor(t, "OPTION_TAIL")
	output := capture.waitFor(t, "another output line")
	plain := ansi.Strip(output)
	if strings.Contains(plain, "BODY_TAIL") || strings.Contains(plain, "ERROR_TAIL") || strings.Contains(plain, "BODY_START") {
		t.Fatal("iPhone animated the clipped tool body")
	}
	if strings.Contains(output, ansi.EraseEntireScreen) {
		t.Fatal("archiving a tool result cleared the terminal")
	}
}

func TestAgentSpinnerRendersAboveNotification(t *testing.T) {
	for name, phone := range map[string]bool{"viewport": false, "inline": true} {
		t.Run(name, func(t *testing.T) {
			tui.SetIPhoneMode(phone)
			t.Cleanup(func() { tui.SetIPhoneMode(false) })
			transport := http.DefaultTransport
			requested := make(chan struct{}, 1)
			http.DefaultTransport = embeddingTransport(func(r *http.Request) (*http.Response, error) {
				select {
				case requested <- struct{}{}:
				default:
				}
				<-r.Context().Done()
				return nil, r.Context().Err()
			})
			t.Cleanup(func() { http.DefaultTransport = transport })

			_, orch, hooks := newChatTestModel(t)
			agent := orch.ActiveAgent()
			agent.BaseURL = "http://127.0.0.1:9234/v1"
			if err := orch.Agents.SaveAgent(agent); err != nil {
				t.Fatal(err)
			}
			if err := orch.Keystore.SetAgentAPIKey(agent.Name, false, "test-key"); err != nil {
				t.Fatal(err)
			}
			orch.SelectAgent(agent.Name)
			m := tui.NewModel(orch, hooks)
			p, capture := startChatRenderer(t, &m, hooks, phone, 80)
			defer orch.Abort()
			sendChatCommand(p, "Keep the spinner active")
			select {
			case <-requested:
			case <-time.After(3 * time.Second):
				t.Fatal("the mock agent did not receive a request")
			}

			hooks.OnLog(agent.Name, "Provider test notification")
			ordered := regexp.MustCompile(`ctrl\+a to abort *\r?\n *WARN +Provider test notification`)
			capture.waitForOutput(t, ordered.MatchString, 0)
		})
	}
}

func TestAttachmentWarningsAppearInChat(t *testing.T) {
	transport := http.DefaultTransport
	http.DefaultTransport = embeddingTransport(func(r *http.Request) (*http.Response, error) {
		<-r.Context().Done()
		return nil, r.Context().Err()
	})
	t.Cleanup(func() { http.DefaultTransport = transport })

	photo, err := os.ReadFile("testdata/progressive.jpeg")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, filename, warning string
		data                    []byte
		vision, phone           bool
	}{
		{"broken PDF", "broken.pdf", "Failed to attach broken.pdf", []byte("invalid PDF"), true, false},
		{"vision disabled in inline chat", "photo.jpg", "Visual attachments could not be sent", photo, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tui.SetIPhoneMode(tc.phone)
			t.Cleanup(func() { tui.SetIPhoneMode(false) })
			m, orch, hooks := newChatTestModel(t)
			agent := orch.ActiveAgent()
			agent.IsCapableVision = tc.vision
			agent.BaseURL = "http://127.0.0.1:9234/v1"
			if err := orch.Agents.SaveAgent(agent); err != nil {
				t.Fatal(err)
			}
			if err := orch.Keystore.SetAgentAPIKey(agent.Name, false, "test-key"); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(orch.Paths.WorkspaceDir(), tc.filename), tc.data, 0o600); err != nil {
				t.Fatal(err)
			}
			_, capture := startChatRenderer(t, &m, hooks, tc.phone, 100)
			defer orch.Abort()
			if err := orch.SubmitPrompt("Inspect &" + tc.filename); err != nil {
				t.Fatal(err)
			}
			warning := regexp.MustCompile(`WARN +Attachment warning: ` + regexp.QuoteMeta(tc.warning))
			capture.waitForOutput(t, warning.MatchString, 0)
		})
	}
}

func TestLongErrorBannerClearsWhenUserSendsPrompt(t *testing.T) {
	transport := http.DefaultTransport
	http.DefaultTransport = embeddingTransport(func(r *http.Request) (*http.Response, error) {
		<-r.Context().Done()
		return nil, r.Context().Err()
	})
	t.Cleanup(func() { http.DefaultTransport = transport })

	m, orch, hooks := newChatTestModel(t)
	agent := orch.ActiveAgent()
	if err := orch.Keystore.SetAgentAPIKey(agent.Name, false, "test-key"); err != nil {
		t.Fatal(err)
	}
	p, capture := startChatRenderer(t, &m, hooks, false, 64)
	defer orch.Abort()
	hooks.OnLog(agent.Name, "Execution Error ("+agent.Name+"): terminal launch failed "+strings.Repeat("details ", 60))
	capture.waitForOutput(t, regexp.MustCompile(`ERROR +Execution Error`).MatchString, 0)

	notice := regexp.MustCompile(`WARN +Provider connection notice`)
	hooks.OnLog(agent.Name, "Provider connection notice")
	sendChatCommand(p, "/help")
	sendChatCommand(p, "@resume")
	time.Sleep(2200 * time.Millisecond)
	if notice.MatchString(ansi.Strip(capture.contents())) {
		t.Fatal("error banner was replaced before the user sent a prompt")
	}
	sendChatCommand(p, "My next prompt")
	capture.waitForOutput(t, notice.MatchString, 0)
}

func TestProviderRetryCountdown(t *testing.T) {
	transport := http.DefaultTransport
	http.DefaultTransport = embeddingTransport(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusTooManyRequests,
			Body: io.NopCloser(strings.NewReader(`{"error":{"code":429,"message":"fixture quota"}}`))}, nil
	})
	t.Cleanup(func() { http.DefaultTransport = transport })

	m, orch, hooks := newChatTestModel(t)
	gs := config.LoadGlobalSettings()
	gs.QuotaRetryDelay = 4
	if err := config.SaveGlobalSettings(gs); err != nil {
		t.Fatal(err)
	}
	agent := orch.ActiveAgent()
	if err := orch.Keystore.SetAgentAPIKey(agent.Name, false, "test-key"); err != nil {
		t.Fatal(err)
	}
	p, capture := startChatRenderer(t, &m, hooks, false, 48)
	defer orch.Abort()
	sendChatCommand(p, "Trigger the test rate limit")
	first := capture.waitForOutput(t, regexp.MustCompile(`0:04 +[⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏] +Rita · Provider rate`).MatchString, 0)
	hooks.OnLog("SECURITY", "An error while waiting")
	capture.waitForOutput(t, regexp.MustCompile(`ERROR +An error while waiting`).MatchString, 0)
	capture.waitForOutput(t, regexp.MustCompile(`0:03 +[⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏] +Rita · Provider rate`).MatchString, len(first))
	p.Send(tea.KeyMsg{Type: tea.KeyCtrlA})
	offset := len(capture.contents())
	p.Send(tea.ClearScreen())
	output := capture.waitForOutput(t, func(frame string) bool {
		return strings.Contains(frame, "An error while waiting") && strings.Contains(frame, ">>")
	}, offset)
	if regexp.MustCompile(`0:[0-9]{2} +[⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏] +Rita`).MatchString(ansi.Strip(output[offset:])) {
		t.Fatal("retry countdown remained after cancellation")
	}
}

func TestParallelAgentStatusQueueAndSeparateErrors(t *testing.T) {
	transport, profile := http.DefaultTransport, lipgloss.ColorProfile()
	http.DefaultTransport = embeddingTransport(func(r *http.Request) (*http.Response, error) {
		<-r.Context().Done()
		return nil, r.Context().Err()
	})
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() {
		http.DefaultTransport = transport
		lipgloss.SetColorProfile(profile)
	})

	m, orch, hooks := newChatTestModel(t)
	for _, entry := range []struct{ name, color string }{
		{"Rita", "#FF0000"}, {"Peer", "#00FF00"}, {"Later", "#3333FF"},
	} {
		agent := config.DefaultAgentConfig(entry.name)
		agent.Color = entry.color
		if err := orch.Agents.SaveAgent(agent); err != nil {
			t.Fatal(err)
		}
		if err := orch.Keystore.SetAgentAPIKey(agent.Name, false, "test-key"); err != nil {
			t.Fatal(err)
		}
	}
	p, capture := startChatRenderer(t, &m, hooks, false, 100)
	defer orch.Abort()
	hooks.OnLog("SECURITY", "First persistent error")
	hooks.OnLog("SECURITY", "Second persistent error")
	errors := regexp.MustCompile(`ERROR +First persistent error[^\r\n]*\r?\n +ERROR +Second persistent error`)
	capture.waitForOutput(t, errors.MatchString, 0)

	sendChatCommand(p, "@@Rita @@Peer @Later Check the fixture")
	active := regexp.MustCompile(`[⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏] Peer[^\r\n]*\r?\n[⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏] Rita[^\r\n]*\r?\nQueue: \[Rita ∥ Peer\] → Later`)
	output := capture.waitForOutput(t, active.MatchString, 0)
	_, row, _ := strings.Cut(output, "Queue:")
	row, _, _ = strings.Cut(row, "Later")
	if strings.Contains(row, "38;2;51;51;255") {
		t.Fatal("pending turn colored")
	}
	for _, color := range []string{"38;2;0;255;0", "38;2;255;0;0"} {
		if !strings.Contains(row, color) {
			t.Fatalf("status did not render agent color %s", color)
		}
	}
	offset := len(capture.contents())
	p.Send(tea.ClearScreen())
	redrawn := capture.waitForOutput(t, active.MatchString, offset)
	frame := ansi.Strip(redrawn[offset:])
	if strings.Contains(frame, "First persistent error") || strings.Contains(frame, "Second persistent error") {
		t.Fatalf("accepted prompt retained one or more error banners")
	}

	hooks.OnLog("SECURITY", "New error while working")
	offset = len(capture.waitFor(t, "New error while working"))
	p.Send(tea.ClearScreen())
	capture.waitForOutput(t, regexp.MustCompile(active.String()+`[^\r\n]*\r?\n +ERROR +New error while working`).MatchString, offset)
}

func TestPastedMediaPathsChangeChatLabelAfterConversion(t *testing.T) {
	m, orch, hooks := newChatTestModel(t)
	photo, err := os.ReadFile("testdata/progressive.jpeg")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(orch.Paths.WorkspaceDir(), "photo.jpeg"), photo, 0o600); err != nil {
		t.Fatal(err)
	}

	p, capture := startChatRenderer(t, &m, hooks, false, 100)
	defer orch.Abort()
	p.Send(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("photo.jpeg\nmissing.png"), Paste: true})
	capture.waitFor(t, "characters pasted")
	p.Send(tea.KeyMsg{Type: tea.KeyEnter})
	capture.waitFor(t, "[image pasted]")
	capture.waitFor(t, "missing.png")
}

func TestVoxFederaideSpeaksFinalReplyWithAssignedVoice(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a POSIX playback fixture")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "ffplay"), []byte("#!/bin/sh\ncat > /dev/null\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	requests := make(chan voxfederaide.Speech, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path != "/v1/audio/speech" || req.Header.Get("Authorization") != "Bearer test-voice-key" {
			t.Error("speech request used the wrong endpoint or account")
		}
		var speech voxfederaide.Speech
		if err := json.NewDecoder(req.Body).Decode(&speech); err != nil {
			t.Error(err)
		}
		requests <- speech
		w.Header().Set("Content-Type", "audio/wav")
		_, _ = io.WriteString(w, "RIFF test voice")
	}))
	defer server.Close()

	transport := http.DefaultTransport
	http.DefaultTransport = embeddingTransport(func(*http.Request) (*http.Response, error) {
		return chatResponse("A finished response.")
	})
	t.Cleanup(func() { http.DefaultTransport = transport })

	m, orch, hooks := newChatTestModel(t)
	settings := config.LoadGlobalSettings()
	settings.VoxFederaideServer, settings.VoxFederaideEnabled = server.URL, true
	if err := config.SaveGlobalSettings(settings); err != nil {
		t.Fatal(err)
	}
	if err := orch.Keystore.Set(voxfederaide.TokenKey(server.URL), "test-voice-key"); err != nil {
		t.Fatal(err)
	}
	agent := orch.ActiveAgent()
	agent.VoxFederaide = "account-voice"
	agent.BaseURL = "http://127.0.0.1:9234/v1"
	streaming := false
	agent.EnableStreaming = &streaming
	if err := orch.Agents.SaveAgent(agent); err != nil {
		t.Fatal(err)
	}
	if err := orch.Keystore.SetAgentAPIKey(agent.Name, false, "fake-model-key"); err != nil {
		t.Fatal(err)
	}
	startChatRenderer(t, &m, hooks, false, 100)
	if err := orch.SubmitPrompt("Reply to this."); err != nil {
		t.Fatal(err)
	}
	speech := receiveChatEvent(t, requests)
	if !speech.Stream || speech.Voice != "account-voice" || speech.Input != "A finished response." {
		t.Fatalf("unexpected speech request: %+v", speech)
	}
	waitForChatIdle(t, orch)
}
