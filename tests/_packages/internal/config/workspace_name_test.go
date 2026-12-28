package config

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestCleanTeamWorkspace(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := t.TempDir()
	t.Setenv("FEDLITE_WORKSPACES_DIR", root)
	dir := filepath.Join(t.TempDir(), "my_project")
	target := filepath.Join(root, "FederaideMyProjectWorkspace")
	if got := WorkspaceForTeam(dir); got != target {
		t.Fatal(got)
	}
	sum := sha256.Sum256([]byte(dir))
	old := filepath.Join(root, fmt.Sprintf("FedLiteMyProject-%xWorkspace", sum[:5]))
	if err := os.Mkdir(old, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(old, "keep"), []byte("existing"), 0600); err != nil {
		t.Fatal(err)
	}
	paths := NewPaths(t.TempDir())
	paths.SetTeamDir(dir)
	if paths.WorkspaceDir() != target || WorkspaceForTeam(dir) != target {
		t.Fatal(paths.WorkspaceDir())
	}
	if data, err := os.ReadFile(filepath.Join(target, "keep")); err != nil || string(data) != "existing" {
		t.Fatal("lost workspace contents", err)
	}
	if err := os.Mkdir(old, 0700); err != nil {
		t.Fatal(err)
	}
	if got := teamWorkspace(dir, true); got != old {
		t.Fatal("merged two existing workspaces", got)
	}
}
