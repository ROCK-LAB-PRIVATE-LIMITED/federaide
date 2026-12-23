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

// Only repair a normal PATH installation. Running a development binary or a
// renamed download must not put a new command in the working directory.
func ensureIDELauncher(executable string) error {
	installed, err := exec.LookPath("federaide")
	if err != nil {
		return nil
	}
	installed, err = filepath.Abs(installed)
	if err != nil {
		return err
	}
	binary, err := filepath.EvalSymlinks(installed)
	if err != nil {
		return err
	}
	actual, err := filepath.EvalSymlinks(executable)
	if err != nil {
		return err
	}
	if binary != actual {
		return nil
	}
	if _, err := exec.LookPath("ide"); !errors.Is(err, exec.ErrNotFound) {
		return nil
	}
	dir := filepath.Dir(installed)
	if runtime.GOOS == "windows" {
		path := filepath.Join(dir, "ide.cmd")
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
		if os.IsExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		_, writeErr := f.WriteString(ideLauncher)
		return errors.Join(writeErr, f.Close())
	}
	err = os.Symlink("federaide", filepath.Join(dir, "ide"))
	if os.IsExist(err) {
		return nil
	}
	return err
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
	}
	return ""
}
