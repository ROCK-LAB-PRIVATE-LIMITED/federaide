//go:build ignore

// Run from cli_workers.sh with its temporary binary and home directory.
package main

import (
	"context"
	"fmt"
	"github.com/creack/pty"
	"github.com/rock-lab/fedlite/internal/config"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

func main() {
	root, err := filepath.Abs(os.Args[1])
	if err != nil {
		panic(err)
	}
	home := filepath.Join(root, "terminal-home")
	if err := os.Mkdir(home, 0700); err != nil {
		panic(err)
	}
	os.Setenv("HOME", home)
	os.Setenv("USERPROFILE", home)
	os.Setenv("GOCOVERDIR", filepath.Join(root, "coverage"))
	os.Setenv("TERM", "xterm-256color")
	g := config.LoadGlobalSettings()
	g.UseOSKeychain = false
	g.EmbeddingProvider = "disabled"
	if err := config.SaveGlobalSettings(g); err != nil {
		panic(err)
	}
	for _, binary := range []string{"federaide", "iphone"} {
		if err := exercise(root, binary); err != nil {
			panic(err)
		}
	}
}

func exercise(root, binary string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, filepath.Join(root, binary), "--debug", root)
	cmd.Dir = root
	f, err := pty.StartWithSize(cmd, &pty.Winsize{Rows: 32, Cols: 120})
	if err != nil {
		return err
	}
	defer f.Close()
	var screen strings.Builder
	buf := make([]byte, 4096)
	quit := false
	for {
		n, e := f.Read(buf)
		screen.Write(buf[:n])
		if !quit && strings.Contains(strings.ToLower(screen.String()), "password") {
			if _, err := f.Write([]byte{17}); err != nil {
				return err
			}
			quit = true
		}
		if e != nil {
			break
		}
	}
	if err := cmd.Wait(); err != nil || !quit || !strings.Contains(screen.String(), "\x1b[?25h") {
		return fmt.Errorf("%s terminal startup or cursor restoration failed (%v): %.600q", binary, err, screen.String())
	}
	return nil
}
