package tui

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
)

func removeInstalledExecutable(path string) error {
	// Windows can rename a running image. Remove it from its installed path,
	// then let a helper delete the renamed image once this process exits.
	dir, err := os.MkdirTemp(filepath.Dir(path), ".federaide-uninstall-*")
	if err != nil {
		return err
	}
	target := filepath.Join(dir, filepath.Base(path))
	if err := os.Rename(path, target); err != nil {
		_ = os.Remove(dir)
		return err
	}
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-Command",
		`Wait-Process -Id ([int]$env:FEDLITE_UNINSTALL_PID) -ErrorAction SilentlyContinue; Remove-Item -LiteralPath $env:FEDLITE_UNINSTALL_IMAGE -Force -ErrorAction Stop; Remove-Item -LiteralPath $env:FEDLITE_UNINSTALL_DIR -Force`)
	cmd.Env = append(os.Environ(), "FEDLITE_UNINSTALL_PID="+strconv.Itoa(os.Getpid()), "FEDLITE_UNINSTALL_IMAGE="+target, "FEDLITE_UNINSTALL_DIR="+dir)
	if err := cmd.Start(); err != nil {
		if restoreErr := os.Rename(target, path); restoreErr != nil {
			return restoreErr
		}
		_ = os.Remove(dir)
		return err
	}
	_ = cmd.Process.Release()
	return nil
}
