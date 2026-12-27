package tui

import (
	"fmt"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/rock-lab/fedlite/internal/shortcuts"
	"github.com/rock-lab/fedlite/tests/_fixtures"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

type regCSI string

func (c regCSI) String() string { return fmt.Sprintf("?CSI%v?", []byte(c)) }
func TestRegressionTerminalKeys(t *testing.T) {
	for encoded, want := range map[regCSI]tea.KeyType{"57364u": tea.KeyF1, "57373u": tea.KeyF10, "1;2A": tea.KeyShiftUp, "1;2B": tea.KeyShiftDown, "1;5H": tea.KeyCtrlHome, "1;6F": tea.KeyCtrlShiftEnd, "57350u": tea.KeyLeft, "57351;2u": tea.KeyShiftRight, "57357;2u": tea.KeyShiftEnd, "57356u": tea.KeyHome, "9;2u": tea.KeyShiftTab, "13u": tea.KeyEnter, "27u": tea.KeyEsc, "127u": tea.KeyBackspace, "32;5u": tea.KeyCtrlAt, "27;5;103~": tea.KeyCtrlG, "91;5u": tea.KeyCtrlOpenBracket} {
		k, ok := normalizeTerminalKey(encoded, true).(tea.KeyMsg)
		if !ok || k.Type != want {
			t.Errorf("%s got %v expected %v", encoded, normalizeTerminalKey(encoded, true), want)
		}
	}
	if _, ok := normalizeTerminalKey(regCSI("107;6u"), false).(noMemoryShortcutMsg); !ok {
		t.Fatal("private shortcut lost")
	}
	if k, ok := normalizeTerminalKey(regCSI("97;2u"), false).(tea.KeyMsg); !ok || string(k.Runes) != "A" {
		t.Fatal(k)
	}
	for _, raw := range []regCSI{"57351;2u", "57357;2u", "57373;3u", "1;7F", "1;99Q"} {
		if normalizeTerminalKey(raw, false) != raw {
			t.Fatal("unhandled key consumed", raw)
		}
	}
}
func TestRegressionFolderShortcuts(t *testing.T) {
	m := regModel(t)
	defer m.shutdownIDE()
	base := m.orch.Paths.WorkspaceDir()
	for _, k := range []tea.KeyType{tea.KeyF1, tea.KeyF2, tea.KeyF3, tea.KeyF4, tea.KeyF5, tea.KeyF6, tea.KeyF7, tea.KeyF8, tea.KeyF9, tea.KeyF10, tea.KeyF12} {
		key := regKey(k)
		key.Paste = true
		if _, handled := m.desktopFunctionKey(key); handled {
			t.Fatal("paste activated shortcut", k)
		}
	}
	_, open := m.updateInner(regKey(tea.KeyF7))
	m.Update(open())
	s := m.ide
	if s == nil || s.pathAction != shortcuts.CreateFolder {
		t.Fatal("folder not requested")
	}
	regPress(m, tea.KeyEnter)
	s.path.SetValue("nested dir")
	_, refresh := m.updateInner(m.submitIDEPathAction()())
	m.Update(refresh())
	dir := filepath.Join(base, "nested dir")
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		t.Fatal(err)
	}
	_, open = m.updateInner(regKey(tea.KeyF8))
	m.Update(open())
	s = m.ide
	regPress(m, tea.KeyTab)
	s.path.SetValue("missing")
	if m.submitIDEPathAction() != nil || m.orch.Paths.WorkspaceDir() != base {
		t.Fatal("missing directory selected")
	}
	regPress(m, tea.KeyEsc, tea.KeyDown)
	_, open = m.updateInner(regKey(tea.KeyEnter))
	m.Update(open())
	if m.orch.Paths.WorkspaceDir() != dir || s.browser == nil {
		t.Fatal("not switched", s.message)
	}
	python := filepath.Join(dir, "bin", "python")
	if runtime.GOOS == "windows" {
		python = filepath.Join(dir, "Scripts", "python.exe")
	}
	if err := os.MkdirAll(filepath.Dir(python), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(python, nil, 0600); err != nil {
		t.Fatal(err)
	}
	team := m.orch.Paths.TeamDir()
	if err := setIDEVirtualenv(s.ctx, team, "create", dir); err == nil {
		t.Fatal("replaced folder")
	}
	if runtime.GOOS != "windows" {
		if err := setIDEVirtualenv(s.ctx, team, "use", dir); err == nil {
			t.Fatal("accepted non-executable Python")
		}
		if err := os.Chmod(python, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := setIDEVirtualenv(s.ctx, team, "use", dir); err != nil {
		t.Fatal(err)
	}
	cfg, err := loadIDERunConfigs()
	if err != nil || cfg["python"].Executable != python {
		t.Fatal(cfg, err)
	}
	if err = setIDEVirtualenv(s.ctx, team, "default", ""); err != nil {
		t.Fatal(err)
	}
	cfg, err = loadIDERunConfigs()
	if err != nil || cfg["python"].Executable == python {
		t.Fatal("venv not reset")
	}
	for ext, language := range ideLanguages {
		if language == "batch" || language == "html" {
			continue
		}
		path := "source file's version" + ext
		for _, ps := range []bool{false, true} {
			command, tmp, env, err := ideRunCommand(path, team, ps)
			if tmp != "" {
				defer os.RemoveAll(tmp)
			}
			if err != nil || strings.Contains(command, path) || !slices.Contains(env, "FEDLITE_IDE_FILE="+path) || strings.HasPrefix(command, "& ") != ps {
				t.Error(language, command, env, err)
			}
		}
	}
}
func TestRegressionCredentialEditor(t *testing.T) {
	fixtures.PrivateGit(t)
	m := regModel(t)
	for _, kind := range []string{"git", "workspace", "relay"} {
		batch := m.openTeamGitCredentials(kind, nil)().(tea.BatchMsg)
		m.Update(batch[len(batch)-1]())
		regPress(m, tea.KeyCtrlS)
		if m.gitCredentials == nil {
			t.Fatal("accepted missing URL")
		}
		regPress(m, "https://fixture.invalid/"+kind, tea.KeyTab, "test", tea.KeyTab, "example-only", "界", tea.KeyBackspace)
		form := m.gitCredentials
		if string(form.token) != "example-only" || strings.Contains(m.View(), "example-only") {
			t.Fatal("token editing failed")
		}
		old := form.token
		regPress(m, tea.KeyCtrlD)
		if !form.clearPAT || len(form.token) != 0 || strings.Trim(string(old), "\x00") != "" {
			t.Fatal("token not cleared")
		}
		regPress(m, "fixture-data")
		old = form.token
		regPress(m, tea.KeyEsc)
		if m.gitCredentials != nil || strings.Trim(string(old), "\x00") != "" {
			t.Fatal("retained cancelled token")
		}
	}
}

func TestFunctionKeyEventReports(t *testing.T) {
	previous := iphoneMode.Swap(false)
	t.Cleanup(func() { iphoneMode.Store(previous) })
	for i, prefix := range []string{"11", "12", "13", "14", "15", "17", "18", "19", "20", "21"} {
		forms := []string{prefix + ";1:%d~", fmt.Sprintf("%d;1:%%du", 57364+i)}
		if i < 4 {
			forms = append(forms, "1;1:%d"+string(rune('P'+i)))
		}
		for _, form := range forms {
			raw := regCSI(fmt.Sprintf(form, 1))
			key, ok := normalizeTerminalKey(raw, false).(tea.KeyMsg)
			if !ok || key.String() != fmt.Sprintf("f%d", i+1) {
				t.Errorf("%q decoded as %v", string(raw), key)
			}
			for _, event := range []int{2, 3} {
				if got := normalizeTerminalKey(regCSI(fmt.Sprintf(form, event)), false); got != nil {
					t.Errorf("%s event %d retriggered %v", form, event, got)
				}
			}
		}
	}
	for _, raw := range []regCSI{"1;1R", "1;5:1P", "15;5:1~", "23;1:1~", "3;1:1~"} {
		if normalizeTerminalKey(raw, false) != raw {
			t.Errorf("unrelated sequence consumed: %q", string(raw))
		}
	}
}
