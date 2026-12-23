package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/rock-lab/fedlite/internal/config"
)

type uninstallPlan struct {
	executable string
	shortcut   string
	dirs       []string
	confirmed  bool
}

func (m *Model) uninstallCommand(args []string) (tea.Cmd, bool) {
	mode := "normal"
	if len(args) > 1 {
		return m.showToast(toastError, uiText("uninstall_usage")), false
	}
	if len(args) == 1 {
		mode = strings.ToLower(args[0])
	}
	switch mode {
	case "cancel":
		m.uninstall = nil
		return m.showToast(toastInfo, uiText("uninstall_canceled")), false
	case "confirm":
		if m.uninstall == nil {
			return m.showToast(toastError, uiText("uninstall_requires_preview")), false
		}
		if m.orch.IsBusy() || m.reindex != nil || m.appUpdate != nil {
			return m.showToast(toastWarn, uiText("uninstall_wait_for_idle")), false
		}
		m.uninstall.confirmed = true
		return nil, true
	case "normal", "thorough", "extreme":
		m.uninstall = nil
	default:
		return m.showToast(toastError, uiText("uninstall_usage")), false
	}

	executable, err := os.Executable()
	if err == nil {
		executable, err = filepath.EvalSymlinks(executable)
	}
	if err != nil {
		return m.showToast(toastError, fmt.Sprintf(uiText("uninstall_failed"), err)), false
	}
	plan := &uninstallPlan{executable: executable, shortcut: installedIDEShortcut(executable)}
	if mode != "normal" {
		home, err := os.UserHomeDir()
		if err != nil || !filepath.IsAbs(home) {
			return m.showToast(toastError, uiText("uninstall_no_home")), false
		}
		plan.dirs = append(plan.dirs, filepath.Join(home, ".fedlite"))
		if mode == "extreme" {
			plan.dirs = append(plan.dirs, config.DefaultWorkspaceDir(home))
		}
	}
	m.uninstall = plan
	paths := append([]string{plan.executable}, plan.dirs...)
	if plan.shortcut != "" {
		paths = append(paths, plan.shortcut)
	}
	for i, path := range paths {
		paths[i] = fmt.Sprintf("%q", path)
	}
	m.appendLog(uiText("uninstall_title"), fmt.Sprintf(uiText("uninstall_preview"), strings.Join(paths, "\n")))
	return m.showToast(toastWarn, uiText("uninstall_confirm_hint")), false
}

func (plan *uninstallPlan) remove() error {
	if err := removeInstalledExecutable(plan.executable); err != nil && !os.IsNotExist(err) {
		return &os.PathError{Op: "uninstall", Path: plan.executable, Err: err}
	}
	if plan.shortcut != "" && installedIDEShortcut(plan.executable) == plan.shortcut {
		if err := os.Remove(plan.shortcut); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	for _, dir := range plan.dirs {
		if err := os.RemoveAll(dir); err != nil {
			return err
		}
	}
	return nil
}
