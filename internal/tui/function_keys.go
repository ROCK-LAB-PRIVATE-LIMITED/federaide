package tui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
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
	case shortcuts.CreateFolder, shortcuts.ChangeFolder, shortcuts.PythonVenv:
		if !inIDE {
			cmd := m.openIDEScreen(m.orch.Paths.WorkspaceDir(), true)
			if m.overlay == overlayIDE && m.ide.creating {
				cmd = m.beginIDEPathAction(action)
			}
			return cmd, true
		}
		return m.beginIDEPathAction(action), true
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

func (m *Model) beginIDEPathAction(action string) tea.Cmd {
	s := m.ide
	dir := m.orch.Paths.WorkspaceDir()
	if s.browser != nil {
		dir = s.browser.dir.path
	} else if s.disk.path != "" {
		dir = filepath.Dir(s.disk.path)
	}
	s.beginNewFile(dir)
	s.pathAction, s.pathBase = action, dir
	s.path.Prompt = "> "
	if action == shortcuts.PythonVenv {
		s.path.SetValue("")
		s.path.Placeholder = uiText("ide_venv_help")
	}
	return s.path.Focus()
}

func (m *Model) submitIDEPathAction() tea.Cmd {
	s := m.ide
	action, input := s.pathAction, strings.TrimSpace(s.path.Value())
	if input == "" {
		return nil
	}
	resolve := func(path string) string {
		if filepath.IsAbs(path) || path == "~" || strings.HasPrefix(path, "~/") || strings.HasPrefix(path, `~\`) {
			return config.ExpandPath(path)
		}
		return filepath.Join(s.pathBase, path)
	}
	if action == shortcuts.ChangeFolder {
		path := resolve(input)
		info, err := os.Stat(path)
		if err != nil || !info.IsDir() {
			s.message = uiText("ide_folder_required")
			return nil
		}
		s.pathAction, s.creating = "", false
		m.orch.Paths.SetWorkspaceDir(path)
		m.gitBranch = readGitBranch(path)
		return m.loadIDEFile(path)
	}
	s.pending = true
	if action == shortcuts.CreateFolder {
		path := resolve(input)
		return func() tea.Msg {
			return idePathActionDone{s, os.Mkdir(path, 0o755)}
		}
	}
	operation, path, _ := strings.Cut(input, " ")
	if operation != "default" && strings.TrimSpace(path) == "" {
		s.pending = false
		s.message = uiText("ide_venv_help")
		return nil
	}
	path = resolve(strings.Trim(strings.TrimSpace(path), "\"'"))
	team := m.orch.Paths.TeamDir()
	return func() tea.Msg {
		err := setIDEVirtualenv(s, team, operation, path)
		return idePathActionDone{s, err}
	}
}

func setIDEVirtualenv(s *ideScreen, team, operation, path string) error {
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
			ctx, cancel := context.WithTimeout(s.ctx, 2*time.Minute)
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
		if _, err := os.Stat(python); err != nil {
			return err
		}
		cfg.Executable = python
	default:
		return errors.New(uiText("ide_venv_help"))
	}
	return saveIDERunConfig("python", cfg)
}
