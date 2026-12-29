package tools

import (
	"debug/elf"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"

	gopty "github.com/aymanbagabas/go-pty"
)

// InteractivePTY owns a single child and its terminal. The caller drains
// output before closing the terminal so the child's last writes stay visible.
type InteractivePTY struct {
	gopty.Pty
	cmd       *gopty.Cmd
	closeOnce sync.Once
	stopOnce  sync.Once
}

func StartInteractivePTY(args, env []string, dir, teamDir string, width, height int) (*InteractivePTY, error) {
	if len(args) == 0 {
		return nil, errors.New("no command to run")
	}
	terminal, err := gopty.New()
	if err != nil {
		return nil, err
	}
	if err := terminal.Resize(width, height); err != nil {
		_ = terminal.Close()
		return nil, err
	}
	runnerEnv := append(buildTerminalEnv(teamDir), "TERM=vt100", "PYTHONUNBUFFERED=1")
	cmd, err := startPTYCommand(terminal, args, dir, append(runnerEnv, env...), nil)
	if err != nil {
		_ = terminal.Close()
		return nil, err
	}
	if unix, ok := terminal.(gopty.UnixPty); ok {
		_ = unix.Slave().Close()
	}
	return &InteractivePTY{Pty: terminal, cmd: cmd}, nil
}

func startPTYCommand(terminal gopty.Pty, args []string, dir string, env []string, configure func(*gopty.Cmd)) (*gopty.Cmd, error) {
	executable := args[0]
	if runtime.GOOS == "windows" {
		// go-pty uses CreateProcess directly and resolves a bare executable
		// relative to Dir. Resolve PATH before passing the workspace as Dir.
		resolved, err := exec.LookPath(executable)
		if err != nil {
			return nil, err
		}
		executable, err = filepath.Abs(resolved)
		if err != nil {
			return nil, err
		}
	}
	cmd := terminal.Command(executable, args[1:]...)
	cmd.Dir = dir
	cmd.Env = env
	if configure != nil {
		configure(cmd)
	}
	if err := cmd.Start(); err != nil {
		if runtime.GOOS == "android" {
			return retryTermuxCommand(terminal, cmd, args[1:], err)
		}
		return nil, err
	}
	return cmd, nil
}

func retryTermuxCommand(terminal gopty.Pty, cmd *gopty.Cmd, args []string, startErr error) (*gopty.Cmd, error) {
	linker, path := TermuxExecLauncher(startErr)
	if linker == "" {
		return nil, startErr
	}

	// Go uses a raw exec syscall, so Termux's LD_PRELOAD hook cannot route
	// the launch through the Android linker. Keep the original shell name
	// (including symlinks such as sh) and the inherited environment.
	retry := terminal.Command(linker, append([]string{path}, args...)...)
	retry.Dir = cmd.Dir
	retry.Env = append(slices.Clone(cmd.Env), "TERMUX_EXEC__PROC_SELF_EXE="+path)
	if err := retry.Start(); err != nil {
		return nil, fmt.Errorf("%w (Termux linker launch: %v)", startErr, err)
	}
	return retry, nil
}

// TermuxExecLauncher identifies the Android linker for a denied Termux executable.
func TermuxExecLauncher(startErr error) (linker, path string) {
	var pathErr *os.PathError
	if !errors.As(startErr, &pathErr) || pathErr.Op != "fork/exec" || !errors.Is(startErr, os.ErrPermission) {
		return "", ""
	}
	prefix := os.Getenv("TERMUX__PREFIX")
	if prefix == "" {
		prefix = os.Getenv("PREFIX")
	}
	if prefix == "" {
		prefix = "/data/data/com.termux/files/usr"
	}
	return termuxLinker(pathErr.Path, prefix), pathErr.Path
}

func termuxLinker(path, prefix string) string {
	if !filepath.IsAbs(path) || !filepath.IsAbs(prefix) {
		return ""
	}
	rel, err := filepath.Rel(filepath.Join(prefix, "bin"), path)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, "../") {
		return ""
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 {
		return ""
	}
	file, err := elf.Open(path)
	if err != nil {
		return ""
	}
	defer file.Close()
	for _, prog := range file.Progs {
		if prog.Type != elf.PT_INTERP {
			continue
		}
		interp, err := io.ReadAll(io.LimitReader(prog.Open(), 128))
		if err != nil {
			return ""
		}
		switch strings.TrimSuffix(string(interp), "\x00") {
		case "/system/bin/linker", "/apex/com.android.runtime/bin/linker":
			return "/system/bin/linker"
		case "/system/bin/linker64", "/apex/com.android.runtime/bin/linker64":
			return "/system/bin/linker64"
		}
		return ""
	}
	return ""
}

func (p *InteractivePTY) Wait() error {
	return p.cmd.Wait()
}

// HasForegroundJob reports whether a Unix shell has given the terminal to a program.
func (p *InteractivePTY) HasForegroundJob() bool {
	terminal, ok := p.Pty.(gopty.UnixPty)
	if !ok || p.cmd.Process == nil {
		return false
	}
	var group int
	_ = terminal.Control(func(fd uintptr) { group = ptyForegroundGroup(fd, p.cmd.Process.Pid) })
	return group != 0
}

func (p *InteractivePTY) Close() error {
	var err error
	p.closeOnce.Do(func() { err = p.Pty.Close() })
	return err
}

func (p *InteractivePTY) Stop() {
	p.stopOnce.Do(func() {
		stopPTYProcess(p.Pty, p.cmd)
	})
}

func stopPTYProcess(pty gopty.Pty, cmd *gopty.Cmd) {
	if cmd.Process == nil {
		return
	}
	pid := cmd.Process.Pid
	if unix, ok := pty.(gopty.UnixPty); ok {
		_ = unix.Control(func(fd uintptr) { stopPTYForeground(fd, pid) })
	}
	killPIDTree(pid)
	_ = cmd.Process.Kill()
}
