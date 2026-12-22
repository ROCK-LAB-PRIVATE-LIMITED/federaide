package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/gitrepo"
)

func TestGitChangedFilenameUsesGreenForegroundOnly(t *testing.T) {
	old := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(old) })
	m := Model{sty: LoadTheme("tokyo-night")}
	sample := lipgloss.NewStyle().Foreground(lipgloss.Color("#62D697")).Render("sample")
	green, _, _ := strings.Cut(sample, "sample")
	for _, status := range []byte{'A', 'D', 'M', 'R'} {
		line := m.renderGitChange(gitrepo.File{Path: "changed.txt", Status: status, Staged: true}, true, true, 80)
		if green == "" || !strings.HasPrefix(line, green) || strings.Contains(line, "\x1b[48;") {
			t.Fatalf("changed file %c should have green text without a background: %q", status, line)
		}
	}
}

func TestAlternateScreenOutputClearsIPhoneScrollbackBeforeEntering(t *testing.T) {
	path := filepath.Join(t.TempDir(), "terminal-output")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	out := altScreenKeyboardOutput{File: file, inline: true, clearScrollback: true}
	if _, err := out.WriteString(ansi.SetAltScreenSaveCursorMode); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(raw), ansi.EraseEntireDisplay+ansi.SetAltScreenSaveCursorMode) {
		t.Fatalf("iPhone terminal did not clear saved chat before switching screens: %q", raw)
	}
}

func TestGitSelectedFilenameScrolls(t *testing.T) {
	const width = 34
	m := Model{animation: config.AnimationSettings{StepMS: 50, IPhoneStepMS: 50, RepeatDelayMS: 1000}}
	file := gitrepo.File{Path: "界-abcdefghijklmnopqrstuvwxyz-filename.txt", Status: 'M', Staged: true}

	before := ansi.Strip(m.renderGitChange(file, true, true, width))
	idle := ansi.Strip(m.renderGitChange(file, false, false, width))
	m.rollNow = m.rollNow.Add(3 * m.rollInterval())
	after := ansi.Strip(m.renderGitChange(file, true, true, width))
	const prefix = "› ■  Staged  Changed  "
	if !strings.HasPrefix(before, prefix+"界-") || !strings.HasPrefix(after, prefix+"a") || ansi.StringWidth(after) != width {
		t.Fatalf("expected the path to scroll with its badges in place, got %q then %q", before, after)
	}
	if next := ansi.Strip(m.renderGitChange(file, false, false, width)); next != idle {
		t.Fatalf("unselected filename moved from %q to %q", idle, next)
	}
	if next := ansi.Strip(m.renderGitChange(gitrepo.File{Path: "another-long-filename-abcdefghijklmnopqrstuvwxyz.txt", Status: 'M', Staged: true}, true, true, width)); !strings.HasPrefix(next, prefix+"another") {
		t.Fatalf("newly selected filename did not start at its first column: %q", next)
	}

	detail := &ideGitDetail{files: []gitrepo.File{file}, picking: true, pickerCursor: 1}
	first, _ := m.renderGitDetail(detail, width, 5)
	m.rollNow = m.rollNow.Add(3 * m.rollInterval())
	second, _ := m.renderGitDetail(detail, width, 5)
	if first[1] == second[1] || !strings.Contains(ansi.Strip(second[1]), "M  a") || ansi.StringWidth(second[1]) > width {
		t.Fatalf("expected the selected diff filename to scroll within its row, got %q then %q", first[1], second[1])
	}
}

func TestWindowsUsesNativeKeyboardOnBothScreens(t *testing.T) {
	flags := terminalKeyboardFlags("windows", false)
	if flags != 0 || terminalScreenEnter(flags) != ansi.ResetModeAutoWrap || terminalScreenLeave(flags) != ansi.SetModeAutoWrap {
		t.Fatal("Windows main screen must avoid Kitty keyboard protocol")
	}
	path := filepath.Join(t.TempDir(), "terminal-output")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	out := altScreenKeyboardOutput{File: file, inline: true, keyboardFlags: flags}
	for _, seq := range []string{ansi.SetAltScreenSaveCursorMode, ansi.ResetAltScreenSaveCursorMode} {
		if _, err := out.WriteString(seq); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := ansi.SetAltScreenSaveCursorMode + ansi.ResetModeAutoWrap + ansi.SetModeAutoWrap + ansi.ResetAltScreenSaveCursorMode + ansi.ResetModeAutoWrap
	if string(raw) != want {
		t.Fatalf("wrong Windows screen transitions: %q", raw)
	}
	if got := terminalKeyboardFlags("darwin", false); got != ansi.KittyDisambiguateEscapeCodes|ansi.KittyReportEventTypes {
		t.Fatalf("desktop keyboard flags changed: %d", got)
	}
	if got := terminalKeyboardFlags("linux", true); got != ansi.KittyDisambiguateEscapeCodes {
		t.Fatalf("iPhone keyboard flags changed: %d", got)
	}
}
