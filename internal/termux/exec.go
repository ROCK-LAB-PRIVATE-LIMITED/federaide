// Package termux handles Android launches that bypass Termux's exec hook.
package termux

import (
	"context"
	"debug/elf"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// Launcher identifies the Android linker for a denied Termux executable.
func Launcher(startErr error) (linker, path string) {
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

var gitLaunch struct {
	sync.Mutex
	path, linker string
}

// PrepareGit runs after Dir and Env are set, before opening pipes. Probe
// once per binary path so even streaming Git commands launch exactly once.
func PrepareGit(ctx context.Context, cmd *exec.Cmd) {
	if runtime.GOOS != "android" || cmd.Err != nil || !filepath.IsAbs(cmd.Path) {
		return
	}
	gitLaunch.Lock()
	defer gitLaunch.Unlock()
	if gitLaunch.path != cmd.Path {
		probeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		err := exec.CommandContext(probeCtx, cmd.Path, "--version").Run()
		if probeCtx.Err() != nil {
			return
		}
		gitLaunch.linker, _ = Launcher(err)
		gitLaunch.path = cmd.Path
	}
	if gitLaunch.linker != "" {
		viaLinker(cmd, gitLaunch.linker)
	}
}

func viaLinker(cmd *exec.Cmd, linker string) {
	cmd.Env = append(cmd.Environ(), "TERMUX_EXEC__PROC_SELF_EXE="+cmd.Path)
	cmd.Args = append([]string{linker, cmd.Path}, cmd.Args[1:]...)
	cmd.Path = linker
}
