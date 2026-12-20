//go:build !windows

/*
 * FEDERaiDE-Lite is a TUI agent harness that runs (almost) everywhere.
 * Copyright (C) 2026-2027  ROCK LAB PRIVATE LIMITED
 *
 * This program is free software: you can redistribute it and/or modify
 * it under the terms of the GNU Affero General Public License as published
 * by the Free Software Foundation, either version 3 of the License, or
 * (at your option) any later version.
 *
 * This program is distributed in the hope that it will be useful,
 * but WITHOUT ANY WARRANTY; without even the implied warranty of
 * MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
 * GNU Affero General Public License for more details.
 *
 * You should have received a copy of the GNU Affero General Public License
 * along with this program.  If not, see <https://www.gnu.org/licenses/>.
 */

package tools

import (
	"os/exec"
	"syscall"

	gopty "github.com/aymanbagabas/go-pty"
	"golang.org/x/sys/unix"
)

func startTerminalShell(terminal gopty.Pty, command, dir string, env []string) (*gopty.Cmd, error) {
	return startPTYCommand(terminal, []string{"sh", "-c", command}, dir, env, nil)
}

func configureProcGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func killProcTree(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	killPIDTree(cmd.Process.Pid)
}

func killPIDTree(pid int) {
	if pid <= 0 {
		return
	}
	_ = syscall.Kill(-pid, syscall.SIGKILL)
	_ = syscall.Kill(pid, syscall.SIGKILL)
}

// A job-control shell puts a running program in a separate foreground group.
func ptyForegroundGroup(fd uintptr, shellPID int) int {
	group, err := unix.IoctlGetInt(int(fd), unix.TIOCGPGRP)
	if err == nil && group > 0 && group != shellPID {
		return group
	}
	return 0
}

func stopPTYForeground(fd uintptr, shellPID int) {
	if group := ptyForegroundGroup(fd, shellPID); group != 0 {
		_ = syscall.Kill(-group, syscall.SIGKILL)
	}
}
