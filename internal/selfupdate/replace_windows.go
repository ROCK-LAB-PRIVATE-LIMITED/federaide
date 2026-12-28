package selfupdate

import (
	"fmt"
	"os"
	"path/filepath"
)

// Windows permits renaming a running image but may deny replacing it directly.
func replaceBinary(staged, dest string) error {
	if err := os.Rename(staged, dest); err == nil {
		return nil
	}
	backupDir, err := os.MkdirTemp(filepath.Dir(dest), ".federaide-previous-*")
	if err != nil {
		return err
	}
	defer os.Remove(backupDir) // Only remove an empty directory.
	old := filepath.Join(backupDir, filepath.Base(dest))
	if err := os.Rename(dest, old); err != nil {
		return err
	}
	if err := os.Rename(staged, dest); err != nil {
		if restore := os.Rename(old, dest); restore != nil {
			return fmt.Errorf("install failed (%v); previous executable saved at %s: %w", err, old, restore)
		}
		return err
	}
	// Windows may keep the old image locked until the running process exits.
	_ = os.Remove(old)
	return nil
}
