package tests

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
	"github.com/rock-lab/fedlite/internal/tui"
)

func startIDEWorkspaceTest(t *testing.T, m *tui.Model, hooks *tui.Hooks) (*tea.Program, *terminalCapture) {
	t.Helper()
	capture := &terminalCapture{changed: make(chan struct{}, 1)}
	p := tea.NewProgram(m, tea.WithInput(nil), tea.WithOutput(capture), tea.WithoutSignalHandler())
	hooks.SetProgram(p)
	done := make(chan error, 1)
	go func() { _, err := p.Run(); done <- err }()
	t.Cleanup(func() {
		p.Quit()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	p.Send(tea.WindowSizeMsg{Width: 110, Height: 24})
	return p, capture
}

func sendIDEWorkspaceText(p *tea.Program, text string) {
	p.Send(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(text)})
}

func TestIDEWorkspaceCSVSelectionAndChatToggle(t *testing.T) {
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		t.Skip("uses a POSIX clipboard fixture")
	}
	profile := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(profile) })
	m, orch, hooks := newChatTestModel(t)
	root := orch.Paths.WorkspaceDir()
	if err := os.WriteFile(filepath.Join(root, "notes.txt"), []byte("draft note\n"), 0600); err != nil {
		t.Fatal(err)
	}
	const csvText = "name,count,tag\n\"Ada, L\",2,alpha\nBea,3\n"
	csvPath := filepath.Join(root, "table.csv")
	if err := os.WriteFile(csvPath, []byte(csvText), 0600); err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	copied := filepath.Join(bin, "clipboard")
	t.Setenv("FEDLITE_TEST_CLIPBOARD", copied)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	if err := os.WriteFile(filepath.Join(bin, "termux-clipboard-set"),
		[]byte("#!/bin/sh\ncat > \"$FEDLITE_TEST_CLIPBOARD\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	p, capture := startIDEWorkspaceTest(t, &m, hooks)
	press := func(key tea.KeyType) { p.Send(tea.KeyMsg{Type: key}) }
	copyIs := func(want string) {
		t.Helper()
		press(tea.KeyCtrlC)
		if !waitForIDECondition(t.Context(), func() bool {
			got, err := os.ReadFile(copied)
			return err == nil && string(got) == want
		}) {
			got, _ := os.ReadFile(copied)
			t.Fatalf("clipboard = %q, want %q", got, want)
		}
	}
	sendIDEWorkspaceText(p, "/ide notes.txt")
	press(tea.KeyEnter)
	capture.waitFor(t, "draft note")
	press(tea.KeyCtrlA)
	press(tea.KeyEsc) // Clears the selection but keeps the file open.
	press(tea.KeyCtrlHome)
	press(tea.KeyEnd)
	sendIDEWorkspaceText(p, " retained")
	output := capture.waitFor(t, "draft note retained")
	p.Send(csiKey("98;5u"))
	output = capture.waitForAfter(t, "Message, &file", len(output))

	sendIDEWorkspaceText(p, "/ide table.csv")
	press(tea.KeyEnter)
	capture.waitForAfter(t, "CSV · table.csv", len(output))
	press(tea.KeyDown)
	copyIs("Ada, L")
	sendIDEWorkspaceText(p, "r")
	copyIs("\"Ada, L\",2,alpha\n")
	press(tea.KeyEsc) // Clears the row selection, without leaving the table.
	press(tea.KeyRight)
	sendIDEWorkspaceText(p, "c")
	copyIs("count\n2\n3\n")
	press(tea.KeyEsc)
	press(tea.KeyShiftDown)
	press(tea.KeyShiftRight)
	copyIs("2,alpha\n3,\n")
	beforeBorders := len(capture.contents())
	sendIDEWorkspaceText(p, "b")
	output = capture.waitForAfter(t, "│", beforeBorders)
	press(tea.KeyCtrlB)
	output = capture.waitForAfter(t, "Message, &file", len(output))
	p.Send(csiKey("98;5u"))
	start := len(output)
	output = capture.waitForAfter(t, "▸ table.csv", start)
	strip := ansi.Strip(output[start:])
	visible := false
	for _, line := range strings.Split(strip, "\n") {
		visible = visible || strings.Contains(line, "notes.txt") && strings.Contains(line, "▸ table.csv")
	}
	if !visible {
		t.Fatalf("tab strip did not show both files and the active tab: %q", strip)
	}
	p.Send(tea.MouseMsg{Action: tea.MouseActionPress, Button: tea.MouseButtonLeft, X: 5, Y: 1})
	output = capture.waitForAfter(t, "draft note retained", len(output))
	p.Send(tea.KeyMsg{Type: tea.KeyRight, Alt: true})
	output = capture.waitForAfter(t, "CSV · table.csv", len(output))
	agent := orch.ActiveAgent()
	hooks.OnToolCall(agent.Name, agent.Color, "run_terminal_command", nil)
	const newCSV = "name,team,count,tag\n\"Ada, L\",QA,2,beta\nBea,Ops,3,\n"
	if err := os.WriteFile(csvPath, []byte(newCSV), 0600); err != nil {
		t.Fatal(err)
	}
	hooks.OnToolResult(agent.Name, agent.Color, "run_terminal_command", "OUTPUT:\n")
	start = len(output)
	output = capture.waitForAfter(t, "Columns +1 / −0 · Rows +0 / −0", start)
	output = capture.waitForAfter(t, "+ B", start)
	output = capture.waitForAfter(t, "beta", start)
	diffFrame := ansi.Strip(output[start:])
	var oldRow, newRow string
	for _, line := range strings.Split(diffFrame, "\n") {
		if strings.Contains(line, "alpha") {
			oldRow = line
		}
		if strings.Contains(line, "beta") {
			newRow = line
		}
	}
	oldPrefix, _, _ := strings.Cut(oldRow, "alpha")
	newPrefix, _, _ := strings.Cut(newRow, "beta")
	if !strings.HasPrefix(oldRow, "−2 ") || !strings.HasPrefix(newRow, "+2 ") ||
		ansi.StringWidth(oldPrefix) != ansi.StringWidth(newPrefix) ||
		strings.Contains(oldRow, "Ada, L") || !strings.Contains(newRow, "Ada, L") {
		t.Fatalf("expected old and new cell values on separate aligned rows: %q, %q", oldRow, newRow)
	}
	var oldStyle, newStyle string
	for _, line := range strings.Split(output[start:], "\n") {
		for _, cell := range []struct {
			value string
			style *string
		}{{"alpha", &oldStyle}, {"beta", &newStyle}} {
			before, _, found := strings.Cut(line, cell.value)
			if found {
				if pos := strings.LastIndex(before, "\x1b["); pos >= 0 {
					*cell.style = before[pos:]
				}
			}
		}
	}
	if oldStyle == newStyle || !strings.Contains(oldStyle, "48;2;") || !strings.Contains(newStyle, "48;2;") {
		t.Fatalf("previous and replacement cells should both have distinct highlights: %q, %q", oldStyle, newStyle)
	}
	hooks.OnToolCall(agent.Name, agent.Color, "run_terminal_command", nil)
	if err := os.WriteFile(csvPath, []byte(strings.Replace(newCSV, "name,team,count,tag", "name,team,count,tag,extra", 1)), 0600); err != nil {
		t.Fatal(err)
	}
	hooks.OnToolResult(agent.Name, agent.Color, "run_terminal_command", "OUTPUT:\n")
	output = capture.waitForAfter(t, "Columns +2 / −0", len(output))
	press(tea.KeyCtrlZ)
	output = capture.waitForAfter(t, "Columns +1 / −0", len(output))
	press(tea.KeyCtrlZ)
	output = capture.waitForAfter(t, "CSV · table.csv", len(output))
	press(tea.KeyCtrlS)
	output = capture.waitForAfter(t, "Saved table.csv", len(output))
	if got, err := os.ReadFile(csvPath); err != nil || string(got) != csvText {
		t.Fatalf("CSV undo saved %q, %v", got, err)
	}
	hooks.OnToolCall(agent.Name, agent.Color, "run_terminal_command", nil)
	if err := os.WriteFile(csvPath, []byte("name,tag\n\"Ada, L\",alpha\n"), 0600); err != nil {
		t.Fatal(err)
	}
	hooks.OnToolResult(agent.Name, agent.Color, "run_terminal_command", "OUTPUT:\n")
	start = len(output)
	capture.waitForAfter(t, "Columns +0 / −1 · Rows +0 / −1", start)
	capture.waitForAfter(t, "− B", start)
}

func TestIDEWorkspaceExternalChangesShowDiffAndCanBeUndone(t *testing.T) {
	m, orch, hooks := newChatTestModel(t)
	path := filepath.Join(orch.Paths.WorkspaceDir(), "external.txt")
	write := func(text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	middle := strings.Repeat("same line\n", 500)
	original := "old text\n" + middle + "second line\n"
	write(original)
	p, capture := startIDEWorkspaceTest(t, &m, hooks)
	press := func(key tea.KeyType) { p.Send(tea.KeyMsg{Type: key}) }
	sendIDEWorkspaceText(p, "/ide external.txt")
	press(tea.KeyEnter)
	output := capture.waitFor(t, "old text")
	p.Send(csiKey("98;5u"))
	capture.waitForAfter(t, "Message, &file", len(output))
	agent := orch.ActiveAgent()
	hooks.OnToolCall(agent.Name, agent.Color, "run_terminal_command", map[string]any{"command": "change external.txt"})
	write("new text\n" + middle + "last edit\n")
	hooks.OnToolResult(agent.Name, agent.Color, "run_terminal_command", "OUTPUT:\n")
	press(tea.KeyCtrlE)
	output = capture.waitFor(t, `Modified "external.txt" (+2 / −2)`)
	p.Send(csiKey("98;5u"))
	output = capture.waitForAfter(t, "Changes since open", len(output))
	press(tea.KeyCtrlD)
	output = capture.waitForAfter(t, "IDE · external.txt", len(output))
	press(tea.KeyCtrlD)
	output = capture.waitForAfter(t, "Changes since open", len(output))
	if !strings.Contains(output, "- old text") || !strings.Contains(output, "+ new text") || !strings.Contains(output, "+ last edit") {
		t.Fatalf("actual diff was not rendered: %q", output[len(output)-min(len(output), 1200):])
	}
	hooks.OnToolCall(agent.Name, agent.Color, "run_terminal_command", nil)
	write("again text\n" + middle + "last edit\n")
	hooks.OnToolResult(agent.Name, agent.Color, "run_terminal_command", "OUTPUT:\n")
	output = capture.waitForAfter(t, "+ again text", len(output))
	press(tea.KeyCtrlZ)
	output = capture.waitForAfter(t, "+ new text", len(output))
	press(tea.KeyCtrlZ)
	press(tea.KeyCtrlS)
	capture.waitForAfter(t, "Saved external.txt", len(output))
	if got, err := os.ReadFile(path); err != nil || string(got) != original {
		t.Fatalf("undo saved %q, %v", got, err)
	}

	press(tea.KeyEnd)
	sendIDEWorkspaceText(p, " local")
	output = capture.waitFor(t, "old text local")
	p.Send(csiKey("98;5u"))
	output = capture.waitForAfter(t, "Message, &file", len(output))
	hooks.OnToolCall(agent.Name, agent.Color, "edit_file", map[string]any{"filepath": path, "search": "old text", "replace": "remote text"})
	external := "remote text\n" + middle + "second line\n"
	write(external)
	hooks.OnToolResult(agent.Name, agent.Color, "edit_file", "Successfully edited external.txt")
	output = capture.waitForAfter(t, "+ remote text", len(output))
	p.Send(csiKey("98;5u"))
	output = capture.waitForAfter(t, "Changes since open", len(output))
	press(tea.KeyCtrlD)
	output = capture.waitForAfter(t, "old text local", len(output))
	press(tea.KeyCtrlS)
	capture.waitForAfter(t, "Ctrl+S again replaces it", len(output))
	if got, err := os.ReadFile(path); err != nil || string(got) != external {
		t.Fatalf("pending local edit clobbered the disk: %q, %v", got, err)
	}
}

func TestIDEWorkspaceKeepsSeparateLiveExecutions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX shell fixtures")
	}
	t.Setenv("SHELL", "/bin/sh")
	m, orch, hooks := newChatTestModel(t)
	for _, name := range []string{"first", "second"} {
		script := "printf '%s-ready\\n' " + name + "\nread -r value\nprintf '%s-received-%s\\n' " + name + " \"$value\"\n"
		if err := os.WriteFile(filepath.Join(orch.Paths.WorkspaceDir(), name+".sh"), []byte(script), 0600); err != nil {
			t.Fatal(err)
		}
	}
	p, capture := startIDEWorkspaceTest(t, &m, hooks)
	press := func(key tea.KeyType) { p.Send(tea.KeyMsg{Type: key}) }
	var output string
	for _, name := range []string{"first", "second"} {
		sendIDEWorkspaceText(p, "/ide "+name+".sh")
		press(tea.KeyEnter)
		output = capture.waitForAfter(t, "IDE · "+name+".sh", len(output))
		press(tea.KeyCtrlR)
		output = capture.waitForAfter(t, name+"-ready", len(output))
		if name == "first" {
			p.Send(csiKey("98;5u"))
			output = capture.waitForAfter(t, "Message, &file", len(output))
		}
	}
	press(tea.KeyCtrlP)
	output = capture.waitForAfter(t, "Execution · first.sh", len(output))
	press(tea.KeyCtrlT)
	output = capture.waitForAfter(t, "IDE · first.sh", len(output))
	press(tea.KeyCtrlT)
	output = capture.waitForAfter(t, "Execution · first.sh", len(output))
	sendIDEWorkspaceText(p, "coffee")
	press(tea.KeyEnter)
	output = capture.waitForAfter(t, "first-received-coffee", len(output))
	sendIDEWorkspaceText(p, "exit")
	press(tea.KeyEnter)
	output = capture.waitForAfter(t, "Exit 0", len(output))
	press(tea.KeyCtrlN)
	output = capture.waitForAfter(t, "Execution · second.sh", len(output))
	sendIDEWorkspaceText(p, "tea")
	press(tea.KeyEnter)
	output = capture.waitForAfter(t, "second-received-tea", len(output))
	sendIDEWorkspaceText(p, "exit")
	press(tea.KeyEnter)
	capture.waitForAfter(t, "Exit 0", len(output))
}

func TestIPhoneIDEKeepsOpenFileAndChatSummary(t *testing.T) {
	_, orch, hooks := newChatTestModel(t)
	agent := orch.ActiveAgent()
	if err := orch.Keystore.SetAgentAPIKey(agent.Name, false, "test-key"); err != nil {
		t.Fatal(err)
	}
	tui.SetIPhoneMode(true)
	t.Cleanup(func() { tui.SetIPhoneMode(false) })
	m := tui.NewModel(orch, hooks)
	path := filepath.Join(orch.Paths.WorkspaceDir(), "phone.txt")
	if err := os.WriteFile(path, []byte("old content\n"), 0600); err != nil {
		t.Fatal(err)
	}
	p, capture := startIDEWorkspaceTest(t, &m, hooks)
	press := func(key tea.KeyType) { p.Send(tea.KeyMsg{Type: key}) }
	sendIDEWorkspaceText(p, "/ide phone.txt")
	press(tea.KeyEnter)
	capture.waitFor(t, "old content")
	startGit := len(capture.contents())
	press(tea.KeyCtrlG)
	gitOutput := capture.waitForAfter(t, "Git  ", startGit)
	if transition := gitOutput[startGit:]; !strings.Contains(transition, ansi.EraseEntireScreen) {
		t.Fatalf("opening Git from the iPhone editor did not clear the screen: %q", transition)
	}
	press(tea.KeyCtrlG)
	capture.waitForAfter(t, "old content", len(gitOutput))
	hooks.OnToolCall(agent.Name, agent.Color, "run_terminal_command", nil)
	if err := os.WriteFile(path, []byte("new content\n"), 0600); err != nil {
		t.Fatal(err)
	}
	hooks.OnToolResult(agent.Name, agent.Color, "run_terminal_command", "OUTPUT:\n")
	output := capture.waitFor(t, "Disk changed")
	press(tea.KeyCtrlB)
	press(tea.KeyCtrlE)
	output = capture.waitForAfter(t, `Modified "phone.txt" (+1 / −1)`, len(output))
	start := len(output)
	press(tea.KeyCtrlB)
	output = capture.waitForAfter(t, "new content", start)
	transition := output[start:]
	clear := strings.Index(transition, ansi.EraseEntireScreen)
	enter := strings.Index(transition, ansi.SetAltScreenSaveCursorMode)
	if clear < 0 || enter < 0 || clear > enter {
		t.Fatalf("iPhone IDE did not clear the chat screen before entering the alternate screen: %q", transition)
	}
	press(tea.KeyCtrlB)
	capture.waitForAfter(t, `Modified "phone.txt" (+1 / −1)`, len(output))
}

func TestTabStaysInChatAndIndentsInIDE(t *testing.T) {
	m, orch, hooks := newChatTestModel(t)
	path := filepath.Join(orch.Paths.WorkspaceDir(), "tab.txt")
	if err := os.WriteFile(path, []byte("line\n"), 0600); err != nil {
		t.Fatal(err)
	}
	p, capture := startIDEWorkspaceTest(t, &m, hooks)
	press := func(key tea.KeyType) { p.Send(tea.KeyMsg{Type: key}) }

	capture.waitFor(t, "Message, &file")
	press(tea.KeyTab)
	sendIDEWorkspaceText(p, "/ide tab.txt")
	press(tea.KeyEnter)
	output := capture.waitFor(t, "IDE · tab.txt")

	press(tea.KeyHome)
	press(tea.KeyTab)
	press(tea.KeyCtrlS)
	output = capture.waitForAfter(t, "Saved tab.txt", len(output))
	if got, err := os.ReadFile(path); err != nil || string(got) != "\tline\n" {
		t.Fatalf("Tab did not indent the file, got %q, %v", got, err)
	}

	press(tea.KeyCtrlB)
	capture.waitForAfter(t, "Message, &file", len(output))
}

func TestIDECreateBlankFileAndWideCSVHeaders(t *testing.T) {
	m, orch, hooks := newChatTestModel(t)
	root := orch.Paths.WorkspaceDir()
	if err := os.WriteFile(filepath.Join(root, "wide.csv"), []byte(strings.Repeat("value,", 27)+"last\n"), 0600); err != nil {
		t.Fatal(err)
	}
	p, capture := startIDEWorkspaceTest(t, &m, hooks)
	press := func(key tea.KeyType) { p.Send(tea.KeyMsg{Type: key}) }

	press(tea.KeyCtrlB)
	capture.waitFor(t, "wide.csv")
	press(tea.KeyCtrlU)
	capture.waitFor(t, "New blank file")
	sendIDEWorkspaceText(p, "wide.csv")
	press(tea.KeyEnter)
	capture.waitFor(t, "A file or directory already exists")
	press(tea.KeyEsc)
	press(tea.KeyCtrlU)
	sendIDEWorkspaceText(p, "blank.txt")
	press(tea.KeyEnter)
	capture.waitFor(t, "IDE · blank.txt")
	path := filepath.Join(root, "blank.txt")
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("unsaved file should be an empty buffer: %v", err)
	}
	press(tea.KeyCtrlS)
	capture.waitFor(t, "Saved blank.txt")
	if data, err := os.ReadFile(path); err != nil || len(data) != 0 {
		t.Fatalf("blank file contents = %q, %v", data, err)
	}

	press(tea.KeyEsc)
	if !waitForIDECondition(t.Context(), func() bool {
		return strings.Contains(ansi.Strip(capture.contents()), "Files · "+root)
	}) {
		t.Fatal("browser did not reopen")
	}
	press(tea.KeyEnter)
	output := capture.waitFor(t, "CSV · wide.csv")
	press(tea.KeyEnd)
	capture.waitForAfter(t, "AA", len(output))
	capture.waitForAfter(t, "AB", len(output))
}

func TestIDEFunctionKeyWorkflows(t *testing.T) {
	m, orch, hooks := newChatTestModel(t)
	root := orch.Paths.WorkspaceDir()
	if err := os.Mkdir(filepath.Join(root, "projects"), 0755); err != nil {
		t.Fatal(err)
	}
	p, capture := startIDEWorkspaceTest(t, &m, hooks)
	press := func(key tea.KeyType) { p.Send(tea.KeyMsg{Type: key}) }
	press(tea.KeyF1)
	capture.waitFor(t, "N Add")
	sendIDEWorkspaceText(p, "n")
	capture.waitFor(t, "Choose a name for your team")
	press(tea.KeyEsc)
	press(tea.KeyEsc)
	press(tea.KeyF7)
	capture.waitFor(t, "projects/")
	press(tea.KeyDown)
	press(tea.KeyEnter)
	capture.waitFor(t, "Back to folders")
	sendIDEWorkspaceText(p, "report")
	press(tea.KeyEnter)
	created := capture.waitFor(t, "report/")
	press(tea.KeyF8)
	capture.waitFor(t, "Change browser directory")
	out := capture.waitForAfter(t, "report/", len(created))
	press(tea.KeyDown)
	press(tea.KeyEnter)
	capture.waitForAfter(t, "Files · ", len(out))
	if got := orch.Paths.WorkspaceDir(); got != filepath.Join(root, "projects", "report") {
		t.Fatal(got)
	}
	press(tea.KeyF9)
	capture.waitFor(t, "1/3")
	press(tea.KeyEnter)
	capture.waitFor(t, "2/3")
	press(tea.KeyEsc)
	press(tea.KeyF10)
	capture.waitFor(t, "Use an existing environment")
	press(tea.KeyDown)
	press(tea.KeyEnter)
	capture.waitFor(t, ".venv")
	press(tea.KeyEsc)
	press(tea.KeyF1)
	sendIDEWorkspaceText(p, "n")
	sendIDEWorkspaceText(p, "Research")
	press(tea.KeyEnter)
	capture.waitFor(t, "Team folder")
	press(tea.KeyEnter)
	capture.waitFor(t, "Team identity")
	press(tea.KeyEnter)
	// Leaving each remote URL blank skips its username and PAT.
	capture.waitFor(t, "Team folder · HTTPS Git URL")
	press(tea.KeyEnter)
	capture.waitFor(t, "Workspace folder · HTTPS Git URL")
	press(tea.KeyEnter)
	capture.waitFor(t, "Review team")
	press(tea.KeyEnter)
	capture.waitFor(t, "Provider")
}

func TestIPhoneShortcutDialogsUsePrimaryScreen(t *testing.T) {
	tui.SetIPhoneMode(true)
	t.Cleanup(func() { tui.SetIPhoneMode(false) })
	m, orch, hooks := newChatTestModel(t)
	root := orch.Paths.WorkspaceDir()
	p, capture := startChatRenderer(t, &m, hooks, true, 54)
	press := func(key tea.KeyType) { p.Send(tea.KeyMsg{Type: key}) }
	press(tea.KeyEsc)
	agent := orch.ActiveAgent()
	hooks.OnToolCall(agent.Name, agent.Color, "read", nil)
	hooks.OnToolResult(agent.Name, agent.Color, "read", "Chat survives dialogs")
	last := capture.waitFor(t, "Chat survives dialogs")
	transition := func(marker string) {
		t.Helper()
		next := capture.waitForAfter(t, marker, len(last))
		raw := next[len(last):]
		if strings.Contains(raw, ansi.SetAltScreenSaveCursorMode) || strings.Contains(raw, ansi.ResetAltScreenSaveCursorMode) {
			t.Fatalf("alternate buffer used for %q", marker)
		}
		at := strings.Index(raw, ansi.EraseEntireScreen)
		if at < 0 || !strings.Contains(ansi.Strip(raw[at:]), marker) {
			t.Fatalf("no clear before %q: %q", marker, raw)
		}
		last = next
	}
	sendChatCommand(p, "/runsettings")
	transition("1/3")
	press(tea.KeyEnter)
	transition("2/3")
	press(tea.KeyEnter)
	transition("3/3")
	press(tea.KeyEsc)
	transition("Chat survives dialogs")
	sendChatCommand(p, "/team")
	transition("N Add")
	sendIDEWorkspaceText(p, "n")
	transition("Choose a name for your team")
	press(tea.KeyEsc)
	transition("N Add")
	press(tea.KeyEsc)
	transition("Chat survives dialogs")
	sendChatCommand(p, "/venv")
	transition("Use an existing")
	press(tea.KeyEnter)
	transition(".venv")
	press(tea.KeyEsc)
	transition("Chat survives dialogs")
	sendChatCommand(p, "/mkdir")
	transition("Choose folder")
	press(tea.KeyEnter)
	transition("Back to folders")
	sendChatCommand(p, "notes")
	transition("Chat survives dialogs")
	if info, err := os.Stat(filepath.Join(root, "notes")); err != nil || !info.IsDir() {
		t.Fatal("missing created folder", err)
	}
	sendChatCommand(p, "/cd")
	transition("notes/")
	press(tea.KeyDown)
	press(tea.KeyEnter)
	transition("Chat survives dialogs")
	if orch.Paths.WorkspaceDir() != filepath.Join(root, "notes") {
		t.Fatal("wrong workspace", orch.Paths.WorkspaceDir())
	}
}
