//go:build windows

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
	"strconv"
	"syscall"

	gopty "github.com/aymanbagabas/go-pty"
)

func startTerminalShell(terminal gopty.Pty, command, dir string, env []string) (*gopty.Cmd, error) {
	return startPTYCommand(terminal, []string{"cmd.exe"}, dir, env, func(cmd *gopty.Cmd) {
		// cmd.exe uses its own parsing for /C. /S strips the outer quotes
		// and leaves quotes inside the supplied shell command intact.
		cmd.SysProcAttr = &syscall.SysProcAttr{
			CmdLine: syscall.EscapeArg(cmd.Path) + ` /D /S /C "` + command + `"`,
		}
	})
}

func configureProcGroup(_ *exec.Cmd) {}

func killProcTree(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	killPIDTree(cmd.Process.Pid)
	_ = cmd.Process.Kill()
}

func killPIDTree(pid int) {
	if pid <= 0 {
		return
	}
	_ = exec.Command("taskkill", "/F", "/T", "/PID", strconv.Itoa(pid)).Run()
}

// Windows stops the shell and its descendants together via killPIDTree.
func stopPTYForeground(uintptr, int) {}

func ptyForegroundGroup(uintptr, int) int { return 0 }
