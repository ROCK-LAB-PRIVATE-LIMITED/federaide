//go:build !windows

package selfupdate

import "os"

func replaceBinary(staged, dest string) error {
	return os.Rename(staged, dest)
}
