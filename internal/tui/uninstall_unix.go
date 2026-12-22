//go:build !windows

package tui

import "os"

func removeInstalledExecutable(path string) error {
	return os.Remove(path)
}
