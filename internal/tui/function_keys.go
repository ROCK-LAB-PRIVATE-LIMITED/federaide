package tui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/shortcuts"
)

func (m *Model) desktopFunctionKey(key tea.KeyMsg) (tea.Cmd, bool) {
	if iphoneMode.Load() || key.Alt || key.Paste || m.mode != modeChat || m.ideRunSetup != nil ||
		(m.overlay != overlayNone && m.overlay != overlayIDE) {
		return nil, false
	}
	inIDE := m.overlay == overlayIDE && m.ide != nil
	if inIDE && (m.ide.creating || m.ide.git != nil || m.ide.search != nil || m.ide.jump != nil || m.ide.pending) {
		return nil, false
	}
	action := shortcuts.FunctionKeyAction(strings.ToUpper(key.Type.String()))
	if key.Type == tea.KeyCtrlR {
		action = shortcuts.HoldMic
	}
	switch action {
	case "":
		return nil, false
	case shortcuts.CycleView:
		if inIDE && m.ide.terminal != nil {
			if m.ide.editorVisible {
				m.ide.editorVisible = false
				return m.activateIDE(m.ide), true
			}
			m.ide.editorVisible = true
		}
		return m.toggleIDE(), true
	case "/runsettings":
		return m.startIDERunSetup(nil), true
	case "/team":
		m.openTeamPicker()
		return nil, true
	case shortcuts.CreateFolder, shortcuts.ChangeFolder:
		return m.openFolderPicker(action), true
	case shortcuts.PythonVenv:
		return m.startVirtualenvSetup(), true
	case shortcuts.HoldMic:
		if inIDE {
			return nil, false
		}
		return m.holdMic(key.Type, false, false), true
	}
	if inIDE {
		m.overlay = overlayNone
	}
	cmd, _ := m.handleSlashCommand(action)
	m.syncLayout()
	return cmd, true
}

type idePathActionDone struct {
	screen *ideScreen
	err    error
}

func idePathActionTitle(action string) string {
	switch action {
	case shortcuts.CreateFolder:
		return uiText("ide_create_folder")
	case shortcuts.ChangeFolder:
		return uiText("ide_change_folder")
	default:
		return uiText("ide_venv_manager")
	}
}

func (m *Model) ideActionDirectory() string {
	if m.overlay == overlayIDE && m.ide != nil {
		if m.ide.browser != nil {
			return m.ide.browser.dir.path
		}
		if m.ide.disk.path != "" {
			return filepath.Dir(m.ide.disk.path)
		}
	}
	return m.orch.Paths.WorkspaceDir()
}

func (m *Model) openFolderPicker(action string) tea.Cmd {
	dir := m.ideActionDirectory()
	previous := m.ide
	inIDE := m.overlay == overlayIDE
	if inIDE && previous.pathAction != "" {
		previous.pathAction, previous.message = action, ""
		return nil
	}
	// Reuse an existing browser without losing its place on cancellation.
	if inIDE && previous.browser != nil {
		previous.pickerBrowser, previous.browser = previous.browser, nil
		previous.pathAction, previous.pathBase = action, dir
		return m.loadIDEFile(dir)
	}
	// A separate tab keeps open files, selections and unsaved edits intact.
	cmd := m.openIDEScreen(dir, true)
	if m.ide == previous {
		return cmd
	}
	s := m.ide
	if inIDE {
		s.pickerOwner = previous
	}
	s.creating, s.pathAction, s.pathBase = false, action, dir
	s.path.Blur()
	return m.loadIDEFile(dir)
}

func (m *Model) folderPickerKey(key tea.KeyMsg) tea.Cmd {
	s := m.ide
	if key.Type == tea.KeyEsc {
		if s.pickerBrowser != nil {
			if s.pending {
				return nil
			}
			s.browser, s.pickerBrowser = s.pickerBrowser, nil
			s.pathAction, s.message = "", ""
			return nil
		}
		owner := s.pickerOwner
		m.closeIDE()
		if owner != nil && slices.Contains(m.ideScreens, owner) {
			return m.activateIDE(owner)
		}
		return nil
	}
	if s.pending {
		return nil
	}
	s.message = ""
	if key.Type == tea.KeyTab {
		m.promptFolder(s.pathBase)
		return s.path.Focus()
	}
	if s.browser == nil || s.browser.cursor >= len(s.browser.dir.entries) {
		return nil
	}
	switch key.String() {
	case "enter":
		entry := s.browser.dir.entries[s.browser.cursor]
		if entry.parent {
			return m.loadIDEFile(entry.path)
		}
		if s.pathAction == shortcuts.CreateFolder {
			m.promptFolder(entry.path)
			return s.path.Focus()
		}
		s.path.SetValue(entry.path)
		return m.submitIDEPathAction()
	case "right", " ":
		entry := s.browser.dir.entries[s.browser.cursor]
		if entry.parent || entry.path == s.browser.dir.path {
			return nil
		}
	case "left", "backspace", "up", "down", "pgup", "pgdown", "home", "end", "i", "I":
	default:
		return nil
	}
	return m.handleIDEBrowserKey(key)
}

func (m *Model) promptFolder(dir string) {
	s := m.ide
	s.beginNewFile(dir)
	s.pathBase = dir
	s.path.Prompt = "> "
	s.path.Placeholder = idePathActionTitle(s.pathAction)
	s.path.SetValue("")
	if s.pathAction == shortcuts.ChangeFolder {
		s.path.SetValue(dir)
		s.path.CursorEnd()
	}
}

func (m *Model) submitIDEPathAction() tea.Cmd {
	s := m.ide
	input := strings.TrimSpace(s.path.Value())
	if input == "" {
		return nil
	}
	path := resolveIDEPath(s.pathBase, input)
	if s.pathAction == shortcuts.ChangeFolder {
		if info, err := os.Stat(path); err != nil || !info.IsDir() {
			s.message = uiText("ide_folder_required")
			return nil
		}
		s.finishFolderPicker()
		m.orch.Paths.SetWorkspaceDir(path)
		m.gitBranch = readGitBranch(path)
		if iphoneMode.Load() {
			m.closeIDE()
			return m.showToast(toastSuccess, shortenHomePath(path))
		}
		return m.loadIDEFile(path)
	}
	s.pending = true
	return func() tea.Msg { return idePathActionDone{s, os.Mkdir(path, 0755)} }
}

func (s *ideScreen) finishFolderPicker() {
	s.creating, s.pathAction = false, ""
	s.pickerOwner, s.pickerBrowser = nil, nil
	s.path.Blur()
}

func resolveIDEPath(base, input string) string {
	if filepath.IsAbs(input) || input == "~" || strings.HasPrefix(input, "~/") || strings.HasPrefix(input, `~\`) {
		return config.ExpandPath(input)
	}
	return filepath.Join(base, input)
}

func setIDEVirtualenv(parent context.Context, team, operation, path string) error {
	configs, err := loadIDERunConfigs()
	if err != nil {
		return err
	}
	cfg, ok := configs["python"]
	if !ok {
		cfg = effectiveDefaultIDERunConfig("python", team)
	}
	switch operation {
	case "default":
		cfg.Executable = effectiveDefaultIDERunConfig("python", team).Executable
	case "use", "create":
		if operation == "create" {
			if _, err := os.Lstat(path); !os.IsNotExist(err) {
				return fmt.Errorf(uiText("ide_new_file_exists"), path)
			}
			ctx, cancel := context.WithTimeout(parent, 2*time.Minute)
			defer cancel()
			python := "python3"
			if _, err := exec.LookPath(python); err != nil {
				python = "python"
			}
			result, err := exec.CommandContext(ctx, python, "-m", "venv", path).CombinedOutput()
			if err != nil {
				return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(result)))
			}
		}
		python := filepath.Join(path, "bin", "python")
		if runtime.GOOS == "windows" {
			python = filepath.Join(path, "Scripts", "python.exe")
		}
		if info, err := os.Stat(python); err != nil {
			return err
		} else if !info.Mode().IsRegular() || (runtime.GOOS != "windows" && info.Mode().Perm()&0111 == 0) {
			return fmt.Errorf(uiText("venv_invalid_python"), python)
		}
		cfg.Executable = python
	default:
		return errors.New(uiText("ide_venv_help"))
	}
	return saveIDERunConfig("python", cfg)
}
