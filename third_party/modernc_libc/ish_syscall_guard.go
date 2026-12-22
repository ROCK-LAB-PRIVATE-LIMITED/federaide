//go:build linux

package libc

import (
	"runtime"
	"syscall"
)

func ishSyscall(trap, a1, a2, a3 uintptr) (uintptr, uintptr, syscall.Errno) {
	if runtime.GOARCH == "386" && trap >= 400 {
		return 0, 0, syscall.ENOSYS
	}
	return syscall.Syscall(trap, a1, a2, a3)
}

func ishSyscall6(trap, a1, a2, a3, a4, a5, a6 uintptr) (uintptr, uintptr, syscall.Errno) {
	if runtime.GOARCH == "386" && trap >= 400 {
		return 0, 0, syscall.ENOSYS
	}
	return syscall.Syscall6(trap, a1, a2, a3, a4, a5, a6)
}

func ishRawSyscall(trap, a1, a2, a3 uintptr) (uintptr, uintptr, syscall.Errno) {
	if runtime.GOARCH == "386" && trap >= 400 {
		return 0, 0, syscall.ENOSYS
	}
	return syscall.RawSyscall(trap, a1, a2, a3)
}

func ishRawSyscall6(trap, a1, a2, a3, a4, a5, a6 uintptr) (uintptr, uintptr, syscall.Errno) {
	if runtime.GOARCH == "386" && trap >= 400 {
		return 0, 0, syscall.ENOSYS
	}
	return syscall.RawSyscall6(trap, a1, a2, a3, a4, a5, a6)
}
