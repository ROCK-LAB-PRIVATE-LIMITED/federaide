//go:build darwin || linux

package contractor

import (
	"fmt"
	"os"
	"os/exec"
	"testing"

	"golang.org/x/sys/unix"
)

func TestContractorStartsInItsOwnTerminalSession(t *testing.T) {
	if os.Getenv("FEDLITE_CONTRACTOR_SESSION_CHILD") == "1" {
		sid, err := unix.Getsid(0)
		if err != nil || sid != os.Getpid() {
			fmt.Fprintf(os.Stderr, "pid=%d sid=%d err=%v", os.Getpid(), sid, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), exe, "-test.run=^TestContractorStartsInItsOwnTerminalSession$")
	cmd.Env = append(os.Environ(), "FEDLITE_CONTRACTOR_SESSION_CHILD=1")
	configureProcess(cmd)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("contractor terminal session: %s: %v", out, err)
	}
}
