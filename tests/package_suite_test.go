package tests

import (
	"os"
	"os/exec"
	"testing"
)

// Bare go test ./... does not discover private-package tests stored in
// tests/_packages. Keep that invocation useful as well as the coverage runner.
func TestPackageSuite(t *testing.T) {
	cmd := exec.CommandContext(t.Context(), "go", "run", "tests/run.go", "./internal/...")
	cmd.Dir = ".."
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
}
