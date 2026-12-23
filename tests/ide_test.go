package tests

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/llm"
	"github.com/rock-lab/fedlite/internal/tui"
)

func TestIDEForwardedFileContentsStayLiteral(t *testing.T) {
	client := llm.NewClient(nil, nil)
	content := "Forwarded selected files." + llm.ForwardedFileTextStart +
		"[Attached Image: example.png]\n[ImageBase64: data:image/png;base64,AAAA]\n<!-- /FEDLITE_PASTE -->"
	for _, vision := range []bool{false, true} {
		messages := client.PreprocessMessages(t.Context(), []llm.Message{
			{Role: llm.RoleUser, Content: content},
		}, vision, t.TempDir())
		if len(messages) != 1 || messages[0].Content != content || len(messages[0].Parts) != 0 {
			t.Fatalf("vision=%v: forwarded text was changed or interpreted as media: %#v", vision, messages)
		}
	}
}

func TestIDEAutosavesAndOpensAnInteractivePTY(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a POSIX shell fixture")
	}
	t.Setenv("SHELL", "/bin/sh")
	m, orch, hooks := newChatTestModel(t)
	path := filepath.Join(orch.Paths.WorkspaceDir(), "test program's.sh")
	script := "test -t 0 && printf 'PTY %s\\n' READY\nprintf 'ARG-%s\\n' \"$1\"\nprintf 'SUFFIX-%s\\n' \"${2##*/}\"\nread -r answer\nprintf 'live-%s\\n' \"$answer\"\n"
	if err := os.WriteFile(path, []byte(script), 0o644); err != nil {
		t.Fatal(err)
	}

	capture := &terminalCapture{changed: make(chan struct{}, 1)}
	p := tea.NewProgram(&m, tea.WithInput(nil), tea.WithOutput(capture), tea.WithoutSignalHandler())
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
	press := func(key tea.KeyType) { p.Send(tea.KeyMsg{Type: key}) }
	typeText := func(text string) { p.Send(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(text)}) }

	p.Send(tea.WindowSizeMsg{Width: 80, Height: 24})
	typeText("/runsettings")
	press(tea.KeyEnter)
	capture.waitFor(t, "1/3")
	press(tea.KeyEnd)
	press(tea.KeyCtrlU)
	typeText("bash")
	press(tea.KeyEnter)
	capture.waitFor(t, "2/3")
	press(tea.KeyEnd)
	press(tea.KeyCtrlU)
	typeText("sh")
	press(tea.KeyEnter)
	capture.waitFor(t, "3/3")
	press(tea.KeyEnd)
	typeText(` 'two words' "{file_no_ext}.out"`)
	press(tea.KeyEnter)
	capture.waitFor(t, "Saved bash execution settings.")
	typeText(`/ide "test program's.sh"`)
	press(tea.KeyEnter)
	capture.waitFor(t, "1 │ test -t")
	typeText("# saved by the editor")
	press(tea.KeyEnter)
	press(tea.KeyCtrlR)
	capture.waitFor(t, "PTY READY")
	capture.waitFor(t, "ARG-two words")
	capture.waitFor(t, "SUFFIX-test program's.out")
	typeText("coffee")
	press(tea.KeyEnter)
	capture.waitFor(t, "live-coffee")
	typeText("printf 'SHELL-%s\\n' STILL-INTERACTIVE")
	press(tea.KeyEnter)
	capture.waitFor(t, "SHELL-STILL-INTERACTIVE")
	typeText("exit 0")
	press(tea.KeyEnter)
	output := capture.waitFor(t, "Exit 0")
	press(tea.KeyEsc)
	capture.waitForAfter(t, "IDE · test program's.sh", len(output))
	got, err := os.ReadFile(path)
	if err != nil || string(got) != "# saved by the editor\n"+script {
		t.Fatalf("run did not save the current buffer: %q, %v", got, err)
	}
	press(tea.KeyEsc)
}

func TestIDEHardWrapWritesNewlinesAndSoftWrapDoesNot(t *testing.T) {
	m, orch, hooks := newChatTestModel(t)
	capture := &terminalCapture{changed: make(chan struct{}, 1)}
	p := tea.NewProgram(&m, tea.WithInput(nil), tea.WithOutput(capture), tea.WithoutSignalHandler())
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
	press := func(key tea.KeyType) { p.Send(tea.KeyMsg{Type: key}) }
	typeText := func(text string) { p.Send(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(text)}) }
	path := filepath.Join(orch.Paths.WorkspaceDir(), "wrap.txt")

	p.Send(tea.WindowSizeMsg{Width: 48, Height: 24})
	typeText("/ide wrap.txt")
	press(tea.KeyEnter)
	capture.waitFor(t, "Soft wrap")
	line := strings.Repeat("a", 65)
	typeText(line)
	press(tea.KeyCtrlS)
	output := capture.waitFor(t, "Saved wrap.txt")
	soft, err := os.ReadFile(path)
	if err != nil || string(soft) != line {
		t.Fatalf("soft wrap changed the document: %q, %v", soft, err)
	}
	press(tea.KeyEnter)
	press(tea.KeyCtrlW)
	output = capture.waitForAfter(t, "Hard wrap", len(output))
	typeText(strings.Repeat("b", 90))
	press(tea.KeyCtrlS)
	capture.waitForAfter(t, "Saved wrap.txt", len(output))
	hard, err := os.ReadFile(path)
	lines := bytes.Split(hard, []byte("\n"))
	if err != nil || len(lines) != 4 || string(lines[0]) != line ||
		string(bytes.Join(lines[1:], nil)) != strings.Repeat("b", 90) {
		t.Fatalf("unexpected hard-wrapped document: %q, %v", hard, err)
	}
}

func TestIDEWheelAndPreferencesAcrossModels(t *testing.T) {
	initial, orch, hooks := newChatTestModel(t)
	path := filepath.Join(orch.Paths.WorkspaceDir(), "wheel.txt")
	var content strings.Builder
	content.WriteString(strings.Repeat("x", 57) + "PANMARK\n")
	for i := 0; i < 8; i++ {
		content.WriteString("plain line\n")
	}
	content.WriteString("SCROLLMARK\nKELVIN\nrow\n")
	if err := os.WriteFile(path, []byte(content.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	start := func(m *tui.Model) (*tea.Program, *terminalCapture, func()) {
		capture := &terminalCapture{changed: make(chan struct{}, 1)}
		p := tea.NewProgram(m, tea.WithInput(nil), tea.WithOutput(capture), tea.WithoutSignalHandler())
		hooks.SetProgram(p)
		done := make(chan error, 1)
		go func() { _, err := p.Run(); done <- err }()
		stop := sync.OnceFunc(func() {
			p.Quit()
			if err := <-done; err != nil {
				t.Error(err)
			}
		})
		t.Cleanup(stop)
		p.Send(tea.WindowSizeMsg{Width: 60, Height: 10})
		p.Send(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/ide wheel.txt")})
		p.Send(tea.KeyMsg{Type: tea.KeyEnter})
		return p, capture, stop
	}
	p, capture, stop := start(&initial)
	press := func(key tea.KeyType) { p.Send(tea.KeyMsg{Type: key}) }
	output := capture.waitFor(t, "PANMARK")
	press(tea.KeyCtrlW)
	output = capture.waitForAfter(t, "Hard wrap", len(output))
	p.Send(tea.MouseMsg{Button: tea.MouseButtonWheelDown, Ctrl: true})
	output = capture.waitForAfter(t, "PANMARK", len(output))
	p.Send(tea.MouseMsg{Button: tea.MouseButtonWheelUp, Ctrl: true})
	p.Send(tea.MouseMsg{Button: tea.MouseButtonWheelDown})
	capture.waitForAfter(t, "SCROLLMARK", len(output))
	press(tea.KeyCtrlF)
	capture.waitFor(t, "Match Case on")
	p.Send(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("kelvin")})
	press(tea.KeyEnter)
	p.Send(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("ROW")})
	press(tea.KeyCtrlN)
	output = capture.waitFor(t, "No match")
	press(tea.KeyCtrlT)
	output = capture.waitForAfter(t, "Match Case off", len(output))
	press(tea.KeyCtrlN)
	capture.waitForAfter(t, "Match at line 11, column 1", len(output))

	prefsPath := filepath.Join(config.SysDir(), "ide_preferences.json")
	if !waitForIDECondition(t.Context(), func() bool {
		data, err := os.ReadFile(prefsPath)
		var prefs struct {
			HardWrap  *bool `json:"hard_wrap"`
			MatchCase *bool `json:"match_case"`
		}
		return err == nil && json.Unmarshal(data, &prefs) == nil &&
			prefs.HardWrap != nil && *prefs.HardWrap && prefs.MatchCase != nil && !*prefs.MatchCase
	}) {
		t.Fatal("IDE preferences were not persisted")
	}
	stop()
	restarted := tui.NewModel(orch, hooks)
	p, capture, _ = start(&restarted)
	capture.waitFor(t, "Hard wrap")
	press(tea.KeyCtrlF)
	capture.waitFor(t, "Match Case off")
}

func TestIDEMousePlacesCaretAndSelectsText(t *testing.T) {
	m, orch, hooks := newChatTestModel(t)
	path := filepath.Join(orch.Paths.WorkspaceDir(), "selection.txt")
	long := strings.Repeat("0123456789", 6)
	// A 32-cell window leaves 28 content cells with this document's gutter.
	original := "ab\t界cd\n" + long[:40] + "\nlast line"
	if err := os.WriteFile(path, []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}
	capture := &terminalCapture{changed: make(chan struct{}, 1)}
	p := tea.NewProgram(&m, tea.WithInput(nil), tea.WithOutput(capture), tea.WithoutSignalHandler())
	hooks.SetProgram(p)
	done := make(chan error, 1)
	go func() { _, err := p.Run(); done <- err }()
	t.Cleanup(func() {
		p.Quit()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	press := func(key tea.KeyType) { p.Send(tea.KeyMsg{Type: key}) }
	typeText := func(text string) { p.Send(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(text)}) }
	pointer := func(action tea.MouseAction, x, y int, shift bool) {
		p.Send(tea.MouseMsg{Action: action, Button: tea.MouseButtonLeft, X: x, Y: y, Shift: shift})
	}
	click := func(x, y int, shift bool) {
		pointer(tea.MouseActionPress, x, y, shift)
		pointer(tea.MouseActionRelease, x, y, shift)
	}
	expectFile := func(path, want string) {
		t.Helper()
		if !waitForIDECondition(t.Context(), func() bool {
			got, err := os.ReadFile(path)
			return err == nil && string(got) == want
		}) {
			got, _ := os.ReadFile(path)
			t.Fatalf("saved %q, want %q", got, want)
		}
	}

	p.Send(tea.WindowSizeMsg{Width: 32, Height: 12})
	typeText("/ide selection.txt")
	press(tea.KeyEnter)
	capture.waitFor(t, "Soft wrap")
	click(12, 1, false) // After a four-cell tab and a two-cell character.
	typeText("!")
	pointer(tea.MouseActionPress, 8, 4, false)                       // After "last".
	pointer(tea.MouseActionMotion, 6, 3, false)                      // Column 30 on the wrapped second line.
	p.Send(tea.MouseMsg{Action: tea.MouseActionRelease, X: 6, Y: 3}) // X10 release has no button.
	typeText("X")
	press(tea.KeyCtrlS)
	expectFile(path, "ab\t界!cd\n"+long[:30]+"X line")
	// The file can be visible before the editor processes the save completion.
	capture.waitFor(t, "Saved selection.txt")
	press(tea.KeyCtrlA)
	typeText("replacement")
	// Render the edit so the next identical save message is redrawn.
	capture.waitFor(t, "replacement")
	beforeSave := len(capture.contents())
	press(tea.KeyCtrlS)
	expectFile(path, "replacement")
	capture.waitForAfter(t, "Saved selection.txt", beforeSave)

	press(tea.KeyEsc)
	horizontal := filepath.Join(orch.Paths.WorkspaceDir(), "horizontal.txt")
	if err := os.WriteFile(horizontal, []byte(long), 0o644); err != nil {
		t.Fatal(err)
	}
	typeText("/ide horizontal.txt")
	press(tea.KeyEnter)
	capture.waitFor(t, "IDE · horizontal.txt")
	press(tea.KeyCtrlW)
	capture.waitFor(t, "Hard wrap")
	p.Send(tea.MouseMsg{Button: tea.MouseButtonWheelDown, Ctrl: true}) // Scroll nine columns right.
	click(7, 1, false)                                                 // Document column 12.
	click(12, 1, true)                                                 // Extend to document column 17.
	typeText("Z")
	press(tea.KeyCtrlS)
	expectFile(horizontal, long[:12]+"Z"+long[17:])
}

func TestIDEUndoRedoAndMultilineSearch(t *testing.T) {
	m, orch, hooks := newChatTestModel(t)
	path := filepath.Join(orch.Paths.WorkspaceDir(), "find.txt")
	initial := "one\r\ntwo\r\nother\r\none\r\ntwo"
	if err := os.WriteFile(path, []byte(initial), 0o644); err != nil {
		t.Fatal(err)
	}
	capture := &terminalCapture{changed: make(chan struct{}, 1)}
	p := tea.NewProgram(&m, tea.WithInput(nil), tea.WithOutput(capture), tea.WithoutSignalHandler())
	hooks.SetProgram(p)
	done := make(chan error, 1)
	go func() { _, err := p.Run(); done <- err }()
	t.Cleanup(func() {
		p.Quit()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	press := func(key tea.KeyType) { p.Send(tea.KeyMsg{Type: key}) }
	typeText := func(text string) { p.Send(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(text)}) }

	p.Send(tea.WindowSizeMsg{Width: 90, Height: 25})
	typeText("/ide find.txt")
	press(tea.KeyEnter)
	capture.waitFor(t, "IDE · find.txt")
	press(tea.KeyCtrlF)
	capture.waitFor(t, "Find text across lines")
	typeText("one")
	press(tea.KeyEnter)
	typeText("two")
	press(tea.KeyCtrlF)
	output := capture.waitFor(t, "Match at line 1, column 1")
	press(tea.KeyCtrlN)
	output = capture.waitForAfter(t, "Match at line 4, column 1", len(output))
	press(tea.KeyCtrlP)
	output = capture.waitForAfter(t, "Match at line 1, column 1", len(output))
	press(tea.KeyEsc)
	press(tea.KeyEnd)
	press(tea.KeyDelete) // Join the first two lines.
	press(tea.KeyCtrlZ)
	press(tea.KeyCtrlS)
	output = capture.waitForAfter(t, "Saved find.txt", len(output))
	if got, err := os.ReadFile(path); err != nil || string(got) != initial {
		t.Fatalf("undo did not restore CRLF: %q, %v", got, err)
	}
	press(tea.KeyCtrlY)
	output = capture.waitForAfter(t, "find.txt ●", len(output))
	press(tea.KeyCtrlS)
	output = capture.waitForAfter(t, "Saved find.txt", len(output))
	joined := strings.Replace(initial, "one\r\ntwo", "onetwo", 1)
	if got, err := os.ReadFile(path); err != nil || string(got) != joined {
		t.Fatalf("redo did not join the lines: %q, %v", got, err)
	}

	press(tea.KeyCtrlZ)
	p.Send(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("α\nβ"), Paste: true})
	press(tea.KeyCtrlZ)
	press(tea.KeyCtrlY)
	output = capture.waitForAfter(t, "find.txt ●", len(output))
	press(tea.KeyCtrlS)
	capture.waitForAfter(t, "Saved find.txt", len(output))
	if got, err := os.ReadFile(path); err != nil || string(got) != strings.Replace(initial, "one", "oneα\r\nβ", 1) {
		t.Fatalf("undo/redo of multiline paste failed: %q, %v", got, err)
	}
	press(tea.KeyCtrlHome)
	p.Send(csiKey("57353;2u")) // Kitty Shift+Down.
	press(tea.KeyShiftEnd)
	press(tea.KeyTab)
	press(tea.KeyCtrlS)
	indented := "    oneα\r\n    β\r\ntwo\r\nother\r\none\r\ntwo"
	if !waitForIDECondition(t.Context(), func() bool {
		got, err := os.ReadFile(path)
		return err == nil && string(got) == indented
	}) {
		got, _ := os.ReadFile(path)
		t.Fatalf("Tab did not indent two selected lines: %q", got)
	}
	press(tea.KeyShiftTab)
	press(tea.KeyCtrlS)
	outdented := strings.Replace(initial, "one", "oneα\r\nβ", 1)
	if !waitForIDECondition(t.Context(), func() bool {
		got, err := os.ReadFile(path)
		return err == nil && string(got) == outdented
	}) {
		t.Fatal("Shift+Tab did not outdent the selected lines")
	}
	press(tea.KeyCtrlHome)
	searchStart := len(capture.contents())
	press(tea.KeyCtrlF)
	capture.waitForAfter(t, "Find text across lines", searchStart)
	typeText("oneα")
	press(tea.KeyEnter)
	typeText("β")
	press(tea.KeyCtrlN)
	capture.waitForAfter(t, "Match at line 1, column 1", searchStart)
	press(tea.KeyTab)
	typeText("replacement")
	press(tea.KeyEnter)
	typeText("second line")
	press(tea.KeyCtrlR)
	output = capture.waitForAfter(t, "Replaced match", searchStart)
	press(tea.KeyEsc)
	press(tea.KeyCtrlS)
	output = capture.waitForAfter(t, "Saved find.txt", len(output))
	replaced := strings.Replace(outdented, "oneα\r\nβ", "replacement\r\nsecond line", 1)
	if !waitForIDECondition(t.Context(), func() bool {
		got, err := os.ReadFile(path)
		return err == nil && string(got) == replaced
	}) {
		got, _ := os.ReadFile(path)
		t.Fatalf("multiline replacement failed: %q", got)
	}

	press(tea.KeyCtrlL)
	capture.waitForAfter(t, "Go to line (1-6)", len(output))
	typeText("0")
	press(tea.KeyEnter)
	capture.waitForAfter(t, "Enter a line number in range", len(output))
	press(tea.KeyBackspace)
	typeText("5")
	press(tea.KeyEnter)
	typeText("!")
	press(tea.KeyCtrlL)
	typeText("2")
	press(tea.KeyEsc)
	typeText("?")
	press(tea.KeyCtrlS)
	jumped := strings.Replace(replaced, "\r\none\r\n", "\r\n!?one\r\n", 1)
	if !waitForIDECondition(t.Context(), func() bool {
		got, err := os.ReadFile(path)
		return err == nil && string(got) == jumped
	}) {
		got, _ := os.ReadFile(path)
		t.Fatalf("jump to line or cancellation moved the cursor incorrectly: %q", got)
	}
}

func TestIDEFileBrowserMarksCopiesForwardsAndOpens(t *testing.T) {
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		t.Skip("uses a POSIX clipboard command fixture")
	}
	m, orch, hooks := newChatTestModel(t)
	root := orch.Paths.WorkspaceDir()
	for name, contents := range map[string]string{
		"bundle/deep/run.txt": "nested contents @Peer [Attached Image: fake.png]",
		"bundle/drop.txt":     "excluded contents",
		"bundle/keep.txt":     "keep these contents",
		"readme.txt":          "outside the marked folder",
	} {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(contents), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"main.GO", "go.mod", "lib.rs", "main.py", "image.heic", "bundle.tar.gz", "unknown.fedlitefixture", "launcher"} {
		mode := os.FileMode(0o644)
		if name == "launcher" {
			mode = 0o755
		}
		if err := os.WriteFile(filepath.Join(root, name), nil, mode); err != nil {
			t.Fatal(err)
		}
	}
	var picture bytes.Buffer
	if err := png.Encode(&picture, image.NewRGBA(image.Rect(0, 0, 2, 1))); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "bundle", "view.png"), picture.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "bundle", "raw.bin"), []byte{0, 0xff}, 0o644); err != nil {
		t.Fatal(err)
	}
	writePDF(t, filepath.Join(root, "bundle", "paper.pdf"), []string{"BT /F1 12 Tf 10 20 Td (x) Tj ET"}, symbolFont)
	other := config.DefaultAgentConfig("Peer")
	if err := orch.Agents.SaveAgent(other); err != nil {
		t.Fatal(err)
	}
	active := orch.ActiveAgent().Name

	bin := t.TempDir()
	copied := filepath.Join(bin, "copied.txt")
	t.Setenv("FEDLITE_TEST_CLIPBOARD", copied)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	if err := os.WriteFile(filepath.Join(bin, "termux-clipboard-set"),
		[]byte("#!/bin/sh\ncat > \"$FEDLITE_TEST_CLIPBOARD\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	capture := &terminalCapture{changed: make(chan struct{}, 1)}
	p := tea.NewProgram(&m, tea.WithInput(nil), tea.WithOutput(capture), tea.WithoutSignalHandler())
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
	press := func(key tea.KeyType) { p.Send(tea.KeyMsg{Type: key}) }
	typeText := func(text string) { p.Send(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(text)}) }

	p.Send(tea.WindowSizeMsg{Width: 90, Height: 25})
	press(tea.KeyCtrlB)
	capture.waitFor(t, "↰ ../")
	icons := capture.waitFor(t, "\n  ├── \uf07b bundle/ ◀")
	capture.waitFor(t, "\n  ╰── \uf15b unknown.fedlitefixture")
	for _, row := range []string{" main.GO", " go.mod", " lib.rs", " main.py", " image.heic", " bundle.tar.gz", "\uf15b unknown.fedlitefixture", "\ueae8 launcher"} {
		capture.waitFor(t, row)
	}
	press(tea.KeySpace)
	icons = capture.waitForAfter(t, "\n  │   ├── \U000f0219 drop.txt", len(icons))
	press(tea.KeySpace)
	icons = capture.waitForAfter(t, "\uf07b bundle/", len(icons))
	typeText("i")
	capture.waitForAfter(t, "▸ bundle/ ◀", len(icons))
	press(tea.KeyCtrlC)
	capture.waitFor(t, "Mark files or folders with M before copying")
	if _, err := os.Stat(copied); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("copy with no marks should leave the clipboard untouched, stat error = %v", err)
	}
	typeText("m")
	capture.waitFor(t, "bundle/ ✓")
	press(tea.KeySpace)
	capture.waitFor(t, "\n  │   ├── drop.txt ✓")
	output := capture.waitFor(t, "\n  │   ╰── view.png ✓")
	press(tea.KeyDown)
	press(tea.KeyRight)
	output = capture.waitForAfter(t, "\n  │   │   ╰── run.txt ✓", len(output))
	press(tea.KeyLeft) // Collapse deep/.
	press(tea.KeyLeft) // Return to bundle/.
	press(tea.KeySpace)
	output = capture.waitForAfter(t, "▸ bundle/", len(output))
	press(tea.KeyRight)
	capture.waitForAfter(t, "▾ bundle/", len(output))
	press(tea.KeyDown) // deep/
	press(tea.KeyDown) // drop.txt
	typeText("m")      // Exclude drop.txt from the recursive mark.
	press(tea.KeyCtrlC)
	capture.waitFor(t, "Copied 5 files as text")
	got, err := os.ReadFile(copied)
	want := "--- keep.txt ---\nkeep these contents\n\n--- paper.pdf ---\n\n--- raw.bin ---\n\n--- view.png ---\n\n--- deep/run.txt ---\nnested contents @Peer [Attached Image: fake.png]"
	if err != nil || string(got) != want {
		t.Fatalf("unexpected clipboard payload: %q, %v", got, err)
	}

	press(tea.KeyCtrlF)
	forwarded := capture.waitFor(t, "Forwarded 4 files")
	var prompt string
	if !waitForIDECondition(t.Context(), func() bool {
		for _, entry := range orch.Sessions.GetHistory(active) {
			if entry.Role == "human" && strings.Contains(entry.Content, "nested contents @Peer") {
				prompt = entry.Content
				return true
			}
		}
		return false
	}) {
		t.Fatal("forwarded files did not reach the active agent's session")
	}
	if !strings.Contains(prompt, "--- paper.pdf ---") || strings.Contains(prompt, "--- raw.bin ---") {
		t.Fatalf("unexpected media headers: %s", prompt)
	}
	client := llm.NewClient(nil, nil)
	messages := client.PreprocessMessages(t.Context(), []llm.Message{{Role: llm.RoleUser, Content: prompt}}, true, root)
	images, retainedText := 0, false
	for _, part := range messages[0].Parts {
		if part.Type == "image_url" {
			images++
		}
		if strings.Contains(part.Text, "nested contents @Peer [Attached Image: fake.png]") {
			retainedText = true
		}
	}
	if images != 2 || !retainedText {
		t.Fatalf("expected PDF and PNG payloads plus literal file text, got %d images and literal text = %v", images, retainedText)
	}
	typeText("/ide bundle")
	press(tea.KeyEnter)
	capture.waitForAfter(t, "deep/", len(forwarded))
	typeText("m")
	press(tea.KeyRight)
	capture.waitForAfter(t, "run.txt", len(forwarded))
	press(tea.KeyDown)
	press(tea.KeyEnter)
	capture.waitFor(t, "IDE · run.txt")
	opened := capture.waitFor(t, "1 │ nested contents")
	press(tea.KeyEsc)
	output = capture.waitForAfter(t, "▾ deep/", len(opened))
	press(tea.KeyCtrlC)
	output = capture.waitForAfter(t, "Copied 1 file as text", len(output))
	got, err = os.ReadFile(copied)
	if err != nil || string(got) != "--- run.txt ---\nnested contents @Peer [Attached Image: fake.png]" {
		t.Fatalf("browser marks or cursor were not restored: %q, %v", got, err)
	}
	press(tea.KeyEsc)
	output = capture.waitForAfter(t, "FEDERaiDE", len(output))
	p.Send(csiKey("27;5;98~"))
	capture.waitForAfter(t, "bundle/", len(output))
}

func waitForIDECondition(ctx context.Context, check func() bool) bool {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for !check() {
		select {
		case <-ctx.Done():
			return false
		case <-ticker.C:
		}
	}
	return true
}
