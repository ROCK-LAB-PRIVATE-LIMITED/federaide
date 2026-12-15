package activeskill

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/rock-lab/fedlite/internal/config"
)

func TestLifecycleAndCredentialHandling(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell fixture requires POSIX sh")
	}
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("Git required for skill versioning")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	library := Library{Team: filepath.Join(home, "team"), Workspace: t.TempDir(), Agent: "Rita"}
	library.Keys = config.NewKeystore(nil, false)
	if err := library.Keys.Unlock("test passphrase"); err != nil {
		t.Fatal(err)
	}
	token := "sensitive-skill-fixture"
	if err := library.Keys.UpdateManagedSecret(library.Team, "tool_token", []byte(token)); err != nil {
		t.Fatal(err)
	}
	source := "#!/bin/sh\n[ \"$1\" = \"$FEDLITE_SECRET_TOOL_TOKEN\" ] || exit 1\nprintf '%s\\n' \"$1\"\n"
	if err := os.WriteFile(filepath.Join(library.Workspace, "check.sh"), []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	manifest := Manifest{Name: "check_credential", EntryPoint: "check.sh", ArgOrder: []string{"value"},
		TestInput: map[string]any{"value": "%tool_token%"}}
	if err := library.Finalize(ctx, manifest.Name, "Check", "Manual", nil); err == nil {
		t.Fatal("unvalidated skill was registered")
	}
	out, err := library.Prepare(ctx, []string{"check.sh"}, manifest)
	if err != nil || out != "%tool_token%" || len(library.List()) != 0 {
		t.Fatalf("prepare did not produce masked output with no public registration: %q, %v", out, err)
	}
	if err := library.Finalize(ctx, manifest.Name, "Validate a credential", "Use %tool_token%.", nil); err != nil {
		t.Fatal(err)
	}
	path, _ := library.dir(false, manifest.Name)
	raw, err := os.ReadFile(filepath.Join(path, "metadata.json"))
	if err != nil || strings.Contains(string(raw), token) {
		t.Fatal("metadata contains a raw credential")
	}
	if _, err := library.Revise(ctx, manifest.Name, Revision{Action: "read", File: "../../outside"}); err == nil {
		t.Fatal("skill read escaped its source directory")
	}
	if _, err := library.Revise(ctx, manifest.Name, Revision{Action: "documentation", Documentation: "Updated manual"}); err != nil {
		t.Fatal(err)
	}
	if err := library.Manage(manifest.Name, "rename", "updated_check"); err != nil {
		t.Fatal(err)
	}
	out, err = library.Execute(ctx, "updated_check", manifest.TestInput)
	if err != nil || out != "%tool_token%" {
		t.Fatalf("renamed skill did not execute with masked output: %q, %v", out, err)
	}
	if err := library.Manage("updated_check", "remove", ""); err != nil || len(library.List()) != 0 {
		t.Fatal("active skill was not removed")
	}
}
