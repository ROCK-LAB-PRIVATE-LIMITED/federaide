package config

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestStorageUpgrade(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("FEDLITE_WORKSPACES_DIR", home)
	root := filepath.Join(home, ".fedlite")
	team := filepath.Join(root, "teams", "default")
	db := filepath.Join(team, ".fedlite_state.db")
	ws := filepath.Join(home, "FedLiteDefaultWorkspace")
	python := filepath.Join(home, ".federaide", "global_settings.json")
	for _, file := range []string{db, filepath.Join(team, "agents", "Rita.json"), filepath.Join(ws, "work"), python} {
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte("keep"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	original := NewPaths("")
	k := NewKeystore(original, false)
	if err := k.Unlock("fixture-password"); err != nil {
		t.Fatal(err)
	}
	if err := k.WriteToolPolicies(team, map[string]AgentToolPolicy{"Rita": {DenyAll: true}}); err != nil {
		t.Fatal(err)
	}
	if err := k.SetAgentAPIKey("Rita", false, "fixture-key"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		paths := NewPaths("")
		if paths.TeamDir() != team || paths.DBPath() != db || paths.WorkspaceDir() != ws {
			t.Fatal("changed legacy paths", paths)
		}
		keys := NewKeystore(paths, false)
		if err := keys.Unlock("fixture-password"); err != nil {
			t.Fatal(err)
		}
		policies, _, err := keys.ReadToolPolicies(team)
		if err != nil || !policies["Rita"].DenyAll || keys.GetAgentAPIKey("Rita", false) != "fixture-key" {
			t.Fatal("lost legacy policy or credential", err)
		}
	}
	if runtime.GOOS != "windows" {
		for _, file := range []string{filepath.Join(home, ".federaide", "core", "teams", "default", "agents", "Rita.json"), filepath.Join(home, "FederaideDefaultWorkspace", "work"), python} {
			if b, err := os.ReadFile(file); err != nil || string(b) != "keep" {
				t.Fatal(file, err)
			}
		}
	}
}

func TestStorageCollisionDoesNotMerge(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("FEDLITE_WORKSPACES_DIR", home)
	for _, dir := range []string{".fedlite", ".federaide/core", "FedLiteDefaultWorkspace", "FederaideDefaultWorkspace"} {
		path := filepath.Join(home, dir)
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(path, "keep"), []byte(dir), 0600); err != nil {
			t.Fatal(err)
		}
	}
	p := NewPaths("")
	if SysDir() != filepath.Join(home, ".fedlite") || p.WorkspaceDir() != filepath.Join(home, "FedLiteDefaultWorkspace") {
		t.Fatal("legacy paths shadowed")
	}
	for _, dir := range []string{".federaide/core", "FederaideDefaultWorkspace"} {
		if b, err := os.ReadFile(filepath.Join(home, dir, "keep")); err != nil || string(b) != dir {
			t.Fatal("collision overwritten", err)
		}
	}
}
