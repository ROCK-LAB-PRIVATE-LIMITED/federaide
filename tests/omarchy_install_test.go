//go:build linux || darwin

package tests

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/creack/pty"
)

// Exercise both real scripts with a controlling terminal, without installing
// a release or touching the machine's Omarchy settings.
func TestUnifiedOmarchyConsent(t *testing.T) {
	root, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	for _, answer := range []string{"", "n", "yes"} {
		t.Run("answer_"+answer, func(t *testing.T) {
			home := t.TempDir()
			bin := filepath.Join(home, "bin")
			if err := os.Mkdir(bin, 0755); err != nil {
				t.Fatal(err)
			}
			for name, script := range map[string]string{
				"uname": "echo x86_64",
				"curl": `case "$2" in
                    */install-omarchy.sh) cat "$ROOT/install-omarchy.sh" ;;
                    */install-curl.sh) printf '%s\n' 'touch "$HOME/installed"' > "$4" ;;
                    *) exit 1 ;;
                esac`,
				"omarchy-agent": "exit 1",
				"omarchy": `case "$*" in
                    "default agent --installed federaide") exit 0 ;;
                    "default agent --select federaide") touch "$HOME/selected" ;;
                    *) exit 1 ;;
                esac`,
			} {
				if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+script+"\n"), 0755); err != nil {
					t.Fatal(err)
				}
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, "/bin/sh", "install.sh")
			cmd.Dir = root
			cmd.Env = []string{"ROOT=" + root, "HOME=" + home, "OMARCHY_PATH=" + home, "PATH=" + bin + ":/usr/bin:/bin"}
			terminal, err := pty.Start(cmd)
			if err != nil {
				t.Fatal(err)
			}
			defer terminal.Close()
			if _, err := io.WriteString(terminal, answer+"\n"); err != nil {
				t.Fatal(err)
			}
			output, _ := io.ReadAll(terminal) // Linux PTYs return EIO on close.
			if err := cmd.Wait(); err != nil {
				t.Fatalf("%v: %s", err, output)
			}
			if strings.Count(string(output), "default Omarchy assistant? [y/N]") != 1 {
				t.Fatalf("missing or duplicate prompt: %s", output)
			}
			if _, err := os.Stat(filepath.Join(home, "installed")); err != nil {
				t.Fatal(err)
			}
			_, err = os.Stat(filepath.Join(home, "selected"))
			if answer == "yes" && err != nil || answer != "yes" && !os.IsNotExist(err) {
				t.Fatalf("unexpected default selection for %q: %v", answer, err)
			}
		})
	}
}
