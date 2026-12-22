//go:build ignore

// Run from the repository root with go run tests/run.go [go test flags] ./...
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func main() {
	if err := run(); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			os.Exit(exit.ExitCode())
		}
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	root, err := os.Getwd()
	if err != nil {
		return err
	}
	args := os.Args[1:]
	if len(args) == 0 {
		args = []string{"./..."}
	}
	base := filepath.Join(root, "tests", "_packages")
	files := map[string]string{}
	err = filepath.WalkDir(filepath.Join(base, "internal"), func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && d.Name() == "testdata" {
			return filepath.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(path, "_test.go") {
			return nil
		}
		rel, err := filepath.Rel(base, path)
		if err != nil {
			return err
		}
		target := filepath.Join(root, rel)
		if info, err := os.Stat(filepath.Dir(target)); err != nil || !info.IsDir() {
			return fmt.Errorf("no source package for %s", rel)
		}
		files[target] = path
		return nil
	})
	if err != nil {
		return err
	}
	if len(files) == 0 {
		return errors.New("no package tests found")
	}
	// The fallback invokes this runner for bare go test ./... only.
	files[filepath.Join(root, "tests", "package_suite_test.go")] = ""
	data, err := json.Marshal(map[string]any{"Replace": files})
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "fedlite-overlay-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	overlay := filepath.Join(dir, "overlay.json")
	if err := os.WriteFile(overlay, data, 0600); err != nil {
		return err
	}
	// Keep auto-generated module checksums out of the source tree.
	for _, ext := range []string{".mod", ".sum"} {
		contents, err := os.ReadFile(filepath.Join(root, "go"+ext))
		if ext == ".sum" && errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dir, "check"+ext), contents, 0600); err != nil {
			return err
		}
	}
	flags := []string{"test", "-overlay=" + overlay, "-mod=mod", "-modfile=" + filepath.Join(dir, "check.mod")}
	cmd := exec.Command("go", append(flags, args...)...)
	cmd.Dir = root
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return cmd.Run()
}
