package tui

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

const ideLauncher = "@\"%~dp0federaide.exe\" ide %*\r\n"

// An update can be launched through a symlink, or from a second installation
// later on PATH. Match the actual file rather than the first command name.
func ideInstallPath(executable string) string {
	actual, err := os.Stat(executable)
	if err != nil {
		return ""
	}
	name := "federaide"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if !filepath.IsAbs(dir) {
			continue
		}
		candidate := filepath.Join(dir, name)
		if info, err := os.Stat(candidate); err == nil && os.SameFile(info, actual) {
			return candidate
		}
	}
	return ""
}

func ensureIDELauncher(executable string) error {
	if _, err := exec.LookPath("ide"); !errors.Is(err, exec.ErrNotFound) {
		return nil
	}
	installed := ideInstallPath(executable)
	if installed == "" {
		return exec.ErrNotFound
	}
	dir := filepath.Dir(installed)
	if runtime.GOOS == "windows" {
		path := filepath.Join(dir, "ide.cmd")
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
		if err != nil {
			return err
		}
		_, writeErr := f.WriteString(ideLauncher)
		return errors.Join(writeErr, f.Close())
	}
	err := os.Symlink("federaide", filepath.Join(dir, "ide"))
	if err == nil {
		return nil
	}
	// A system package may live in a read-only bin directory. Only fall back
	// to an existing personal bin directory already on the user's PATH.
	for _, bin := range ideUserBins() {
		if bin != dir && os.Symlink(installed, filepath.Join(bin, "ide")) == nil {
			return nil
		}
	}
	return err
}

func ideUserBins() []string {
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return nil
	}
	var bins []string
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		dir = filepath.Clean(dir)
		if dir == filepath.Join(home, ".local", "bin") || dir == filepath.Join(home, "bin") {
			bins = append(bins, dir)
		}
	}
	return bins
}

// Only offer to remove the exact shortcut created by our installers.
func installedIDEShortcut(executable string) string {
	dir := filepath.Dir(executable)
	if runtime.GOOS == "windows" && strings.EqualFold(filepath.Base(executable), "federaide.exe") {
		path := filepath.Join(dir, "ide.cmd")
		if info, err := os.Lstat(path); err == nil && info.Mode().IsRegular() && info.Size() == int64(len(ideLauncher)) {
			if data, err := os.ReadFile(path); err == nil && string(data) == ideLauncher {
				return path
			}
		}
	} else if filepath.Base(executable) == "federaide" {
		path := filepath.Join(dir, "ide")
		if target, err := os.Readlink(path); err == nil && target == "federaide" {
			return path
		}
		for _, bin := range ideUserBins() {
			path := filepath.Join(bin, "ide")
			if target, err := os.Readlink(path); err == nil && target == executable {
				return path
			}
		}
	}
	return ""
}
