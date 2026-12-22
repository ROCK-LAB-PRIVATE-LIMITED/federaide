package tests

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func TestIDEGitOpensSelectedFolderAndShowsCommitDiff(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("Git unavailable")
	}
	m, o, hooks := newChatTestModel(t)
	folder := filepath.Join(o.Paths.WorkspaceDir(), "selected-project")
	if err := os.Mkdir(folder, 0700); err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = folder
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %s %v", args, out, err)
		}
	}
	git("init")
	for name, contents := range map[string]string{"alpha.txt": "visible alpha marker\n", "beta.txt": "visible beta marker\n"} {
		if err := os.WriteFile(filepath.Join(folder, name), []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	git("add", ".")
	git("-c", "user.name=IDE Test", "-c", "user.email=ide@example.test", "-c", "commit.gpgsign=false", "commit", "-m", "Fixture commit")
	git("-c", "tag.gpgSign=false", "tag", "test-v1")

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

	p.Send(tea.WindowSizeMsg{Width: 140, Height: 28})
	typeText("/ide")
	press(tea.KeyEnter)
	capture.waitFor(t, "selected-project")
	press(tea.KeyCtrlG)
	capture.waitFor(t, "No changes in this view.")
	typeText("2")
	capture.waitFor(t, "test-v1")
	press(tea.KeyEnter)
	capture.waitFor(t, "visible alpha marker")
	both := capture.waitFor(t, "visible beta marker")
	typeText("f")
	capture.waitForAfter(t, "alpha.txt", len(both))
	press(tea.KeyDown)
	press(tea.KeyEnter)
	one := capture.waitForAfter(t, "visible alpha marker", len(both))
	if strings.Contains(one[len(both):], "visible beta marker") {
		t.Fatal("file diff included another file")
	}
	press(tea.KeyEsc)
	typeText("4")
	capture.waitFor(t, "Fetch updates and tags")
	typeText("e")
	capture.waitFor(t, "Personal access token")
	const token = "secret-ide-fixture-pat"
	const remote = "https://example.test/test/repo.git"
	typeText(remote)
	press(tea.KeyTab)
	typeText("ide-user")
	press(tea.KeyTab)
	typeText(token)
	press(tea.KeyCtrlS)
	out := capture.waitFor(t, "Git operation completed.")
	if strings.Contains(out, token) {
		t.Fatal("PAT appeared in terminal output")
	}
	cfg, err := os.ReadFile(filepath.Join(folder, ".git", "config"))
	if err != nil || !strings.Contains(string(cfg), remote) || strings.Contains(string(cfg), token) {
		t.Fatal("remote URL and credentials were stored incorrectly")
	}
	press(tea.KeyCtrlG)
}

func TestInlineGitTokensStayOutOfChatHistory(t *testing.T) {
	m, _, _ := newChatTestModel(t)
	const token = "legacy-inline-pat-test"
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 24})
	for _, command := range []string{"git", "relay"} {
		line := "/team " + command + " https://example.test/repo user " + token
		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(line)})
		m.Update(tea.KeyMsg{Type: tea.KeyEnter})
		m.Update(tea.KeyMsg{Type: tea.KeyUp})
		if view := m.View(); strings.Contains(view, token) {
			t.Fatal("inline Git token was retained in chat or history")
		}
	}
}

func TestIDEGitLandingTabsAndMergeResolution(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("Git unavailable")
	}
	m, o, hooks := newChatTestModel(t)
	folder := o.Paths.WorkspaceDir()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = folder
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %s (%v)", args, out, err)
		}
		return strings.TrimSpace(string(out))
	}
	write := func(name, value string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(folder, name), []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "-b", "main")
	git("config", "user.name", "IDE Test")
	git("config", "user.email", "ide@example.test")
	git("config", "commit.gpgsign", "false")
	write("conflict.txt", "base\n")
	write("clean.txt", "clean\n")
	write("edited.txt", "base\n")
	git("add", ".")
	git("commit", "-m", "Base commit")
	git("checkout", "-b", "other")
	write("conflict.txt", "other\n")
	git("commit", "-am", "Incoming commit")
	git("checkout", "main")
	write("conflict.txt", "main\n")
	git("commit", "-am", "Current commit")
	write("edited.txt", "staged edit\n")
	git("add", "edited.txt")
	write("edited.txt", "unstaged edit\n")
	write("new.txt", "untracked\n")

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
	click := func(x, y int) {
		p.Send(tea.MouseMsg{X: x, Y: y, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	}

	p.Send(tea.WindowSizeMsg{Width: 100, Height: 24})
	typeText("/ide")
	press(tea.KeyEnter)
	browser := capture.waitFor(t, "conflict.txt")
	press(tea.KeyCtrlG)
	capture.waitFor(t, "All changes")
	capture.waitFor(t, "Staged")
	capture.waitFor(t, "Unstaged")
	capture.waitFor(t, "Untracked")
	changes := capture.waitForAfter(t, "Untracked  new.txt", len(browser))
	if strings.Contains(changes[len(browser):], "clean.txt") {
		t.Fatal("Git Changes listed a clean tracked file")
	}
	git("stash", "push", "-m", "Stage and status fixture")
	// Click the wrapped Remote tab, then use the keyboard to reach History.
	p.Send(tea.WindowSizeMsg{Width: 34, Height: 20})
	capture.waitFor(t, "4 Remote")
	click(1, 2)
	capture.waitFor(t, "Fetch updates and tags")
	p.Send(tea.WindowSizeMsg{Width: 100, Height: 24})
	typeText("2")
	capture.waitFor(t, "Incoming commit")
	press(tea.KeyRight)
	capture.waitFor(t, "main  (current)")
	press(tea.KeyDown)
	typeText("m")
	capture.waitFor(t, "Merge other into the current branch?")
	typeText("y")
	opened := capture.waitFor(t, "Resolve conflicts · 1")
	typeText("s")
	capture.waitForAfter(t, "Remove the conflict markers", len(opened))
	press(tea.KeyEnter)
	capture.waitFor(t, "Resolve conflict · conflict.txt")
	press(tea.KeyCtrlA)
	typeText("manually resolved")
	press(tea.KeyCtrlS)
	saved := capture.waitForAfter(t, "Saved conflict.txt", len(opened))
	press(tea.KeyCtrlG)
	capture.waitForAfter(t, "Resolve conflicts · 1", len(saved))
	typeText("s")
	ready := capture.waitFor(t, "Press C in Changes to commit the merge")
	if got := git("show", ":conflict.txt"); got != "manually resolved" {
		t.Fatalf("index contains %q", got)
	}
	typeText("c")
	capture.waitForAfter(t, "Commit message", len(ready))
	typeText("Merge other with manual resolution")
	press(tea.KeyEnter)
	capture.waitForAfter(t, "Git operation completed.", len(ready))
	if parents := strings.Fields(git("rev-list", "--parents", "-n", "1", "HEAD")); len(parents) != 3 {
		t.Fatalf("expected a merge commit with two parents, got %v", parents)
	}
}
