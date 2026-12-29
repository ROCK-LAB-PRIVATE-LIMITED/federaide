package tui

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/selfupdate"
	"github.com/rock-lab/fedlite/internal/tools"
)

func recordCLI(workspace string, args []string) (bool, error) {
	recorder, err := exec.LookPath("asciinema")
	if err != nil {
		return false, nil
	}
	executable, err := selfupdate.Executable()
	if err != nil {
		return false, err
	}
	cast, err := recordingPath(config.NewPaths(workspace).WorkspaceDir())
	if err != nil {
		return false, err
	}

	// asciinema accepts a shell command. Quote each argument separately.
	var command strings.Builder
	command.WriteString("exec")
	for _, arg := range append([]string{executable}, args...) {
		command.WriteString(" '")
		command.WriteString(strings.ReplaceAll(arg, "'", `'\''`))
		command.WriteByte('\'')
	}
	rec := exec.Command(recorder, "rec", "-c", command.String(), cast)
	rec.Stdin, rec.Stdout, rec.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := rec.Start(); err != nil {
		if runtime.GOOS != "android" {
			return true, err
		}
		linker, path := tools.TermuxExecLauncher(err)
		if linker == "" {
			return true, err
		}
		return true, recordViaLinker(rec, linker, path)
	}
	return true, rec.Wait()
}

func recordViaLinker(rec *exec.Cmd, linker, path string) error {
	retry := exec.Command(linker, append([]string{path}, rec.Args[1:]...)...)
	retry.Env = append(rec.Environ(), "TERMUX_EXEC__PROC_SELF_EXE="+path)
	retry.Stdin, retry.Stdout, retry.Stderr = rec.Stdin, rec.Stdout, rec.Stderr
	return retry.Run()
}

func recordingPath(dir string) (string, error) {
	for n := 0; ; n++ {
		name := "footage.cast"
		if n > 0 {
			name = fmt.Sprintf("footage%d.cast", n)
		}
		path := filepath.Join(dir, name)
		_, err := os.Lstat(path)
		if os.IsNotExist(err) {
			return path, nil
		}
		if err != nil {
			return "", err
		}
	}
}
