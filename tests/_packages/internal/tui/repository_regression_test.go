package tui

import (
	"context"
	tea "github.com/charmbracelet/bubbletea"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestRegressionGitPanel(t *testing.T) {
	if _, e := exec.LookPath("git"); e != nil {
		t.Skip("git unavailable")
	}
	m := regModel(t)
	dir := t.TempDir()
	for _, key := range []string{"AUTHOR", "COMMITTER"} {
		t.Setenv("GIT_"+key+"_NAME", "Test")
		t.Setenv("GIT_"+key+"_EMAIL", "test@example.invalid")
	}
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	file := filepath.Join(dir, "example.txt")
	write := func(text string) {
		if e := os.WriteFile(file, []byte(text), 0600); e != nil {
			t.Fatal(e)
		}
	}
	write("original\n")
	m.ide = &ideScreen{ctx: context.Background()}
	m.ide.disk.path = file
	defer m.ide.closeGit()
	run := func(cmd tea.Cmd) {
		t.Helper()
		if cmd != nil && m.ide.git.busy {
			msg := cmd().(ideGitResult)
			if msg.err != nil {
				t.Fatal(msg.err)
			}
			m.finishIDEGit(msg)
		}
	}
	run(m.openIDEGit())
	g := m.ide.git
	press := func(keys ...any) {
		t.Helper()
		for _, k := range keys {
			run(m.handleIDEGitKey(regKey(k)))
		}
	}
	shows := func(s string) {
		t.Helper()
		if out := m.renderIDEGit(g, 115, 36); !strings.Contains(out, s) {
			t.Fatal(s, out)
		}
	}
	press("i", "n")
	if _, err := os.Stat(filepath.Join(dir, ".git")); !os.IsNotExist(err) {
		t.Fatal("init without consent")
	}
	press("i", "y")
	shows("example.txt")
	press(tea.KeySpace, "s")
	if len(g.snapshot.Files) != 1 || !g.snapshot.Files[0].Staged {
		t.Fatal(g.snapshot)
	}
	press("u")
	if g.snapshot.Files[0].Staged {
		t.Fatal("unstage failed")
	}
	press("S", "c", tea.KeyEnter)
	if g.form == nil {
		t.Fatal("accepted empty message")
	}
	press("initial", tea.KeyEnter)
	if g.snapshot.LastSubject != "initial" || len(g.snapshot.Files) != 0 {
		t.Fatal(g.snapshot)
	}
	write("replacement\n")
	press("r", tea.KeyEnter)
	shows("original")
	shows("replacement")
	press("f", tea.KeyHome, tea.KeyEnter, tea.KeyRight, tea.KeyLeft, tea.KeyPgDown, tea.KeyPgUp, "]", "[", "0", tea.KeyEsc)
	press("x", "n")
	if data, _ := os.ReadFile(file); string(data) != "replacement\n" {
		t.Fatal("discard without consent")
	}
	press("x", "y")
	if data, _ := os.ReadFile(file); string(data) != "original\n" {
		t.Fatal("discard failed")
	}
	press("2")
	shows("initial")
	press(tea.KeyEnter)
	shows("original")
	press("t", "v1", tea.KeyEnter)
	if g.detail != nil {
		press(tea.KeyEsc)
	}
	press("3", "n", "candidate", tea.KeyEnter)
	shows("candidate")
	original := g.snapshot.Branch
	selectBranch := func(name string) {
		t.Helper()
		press(tea.KeyHome)
		for i, b := range g.snapshot.Branches {
			if b.Name == name {
				if g.cursor[gitBranches] != i {
					t.Fatal("wrong branch selection")
				}
				return
			}
			press(tea.KeyDown)
		}
		t.Fatal("missing branch", name)
	}
	selectBranch("candidate")
	press("x", "n", tea.KeyEnter)
	if g.snapshot.Branch != "candidate" {
		t.Fatal("switch failed")
	}
	selectBranch(original)
	press("m", "n", tea.KeyEnter)
	selectBranch("candidate")
	press("x", "y")
	if len(g.snapshot.Branches) != 1 || g.snapshot.Branch != original {
		t.Fatal("delete affected wrong branch")
	}
	press("1")
	before := g.allChanges
	press("v", "v", "v")
	if g.allChanges != before {
		t.Fatal("view cycle changed filter")
	}
	press("a", tea.KeyTab, tea.KeyShiftTab, tea.KeyEnter, "n")
	if g.snapshot.LastSubject != "initial" {
		t.Fatal("amended without confirmation")
	}
	press("4", tea.KeyEnd, tea.KeyHome, tea.KeyEnter)
	if g.form == nil || g.form.action != "remote" {
		t.Fatal("remote settings missing")
	}
	press(tea.KeyEsc)
	for _, op := range []string{"f", "p", "l"} {
		cmd := m.handleIDEGitKey(regKey(op))
		if cmd == nil {
			t.Fatal("no command", op)
		}
		msg := cmd().(ideGitResult)
		if msg.err == nil {
			t.Fatal("sync without remote", op)
		}
		m.finishIDEGit(msg)
	}
	press(tea.KeyTab)
	if g.tab != gitChanges {
		t.Fatal("tab did not wrap")
	}
}
func TestRegressionTreeSelection(t *testing.T) {
	m := regModel(t)
	dir := t.TempDir()
	sub := filepath.Join(dir, "src")
	if err := os.Mkdir(sub, 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"src/test.go", "src/data.csv", "readme.md"} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.Background()
	listing, err := readIDEDirectory(ctx, dir, false)
	if err != nil {
		t.Fatal(err)
	}
	b := &ideBrowser{marks: map[string]bool{}}
	b.setDirectory(listing)
	m.ide = &ideScreen{ctx: ctx, browser: b}
	m.ideScreens = []*ideScreen{m.ide}
	m.overlay = overlayIDE
	m.idePreferences = &idePreferences{}
	press := func(keys ...any) {
		for _, key := range keys {
			if cmd := m.handleIDEBrowserKey(regKey(key)); cmd != nil && m.ide.pending {
				m.Update(cmd())
			}
		}
	}
	visible := func() string { _, _, lines := m.renderIDEBrowser(b, 85, 22); return strings.Join(lines, "\n") }
	press(tea.KeyHome, tea.KeyDown, "m", tea.KeyRight)
	if !strings.Contains(visible(), "test.go") || !ideMarked(b.marks, filepath.Join(sub, "test.go")) {
		t.Fatal(visible(), b.marks)
	}
	press(tea.KeyRight, "m")
	if ideMarked(b.marks, filepath.Join(sub, "data.csv")) || !ideMarked(b.marks, filepath.Join(sub, "test.go")) {
		t.Fatal("child exclusion lost", b.marks)
	}
	press(tea.KeyLeft, tea.KeySpace)
	if strings.Contains(visible(), "test.go") {
		t.Fatal("collapse failed", visible())
	}
	press("m", tea.KeyPgDown, tea.KeyPgUp, tea.KeyEnd)
	if len(b.marks) != 0 || b.dir.entries[b.cursor].name != "readme.md" {
		t.Fatal("stale marks", b.marks)
	}
}
