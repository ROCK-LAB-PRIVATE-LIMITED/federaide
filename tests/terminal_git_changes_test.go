package tests

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/rock-lab/fedlite/internal/tools"
)

func TestTerminalGitChangesReportOnlyThisCommandsChanges(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a POSIX shell pipeline")
	}
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is unavailable")
	}
	dir := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	write := func(path, value string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, path), []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, "nested"), 0700); err != nil {
		t.Fatal(err)
	}
	runGit("init", "-q")
	for _, path := range []string{"nested/file.txt", "nested/deleted.txt", "nested/dirty.txt", "existing.txt"} {
		write(path, "before\n")
	}
	write("nested/large.txt", strings.Repeat("before\n", 20000))
	write("nested/one-mib.txt", strings.Repeat("before"+strings.Repeat("x", 2041)+"\n", 512))
	runGit("add", ".")
	runGit("-c", "user.name=Test", "-c", "user.email=test@example.com", "-c", "commit.gpgsign=false", "commit", "-qm", "Initial")
	write("existing.txt", "unrelated dirty file\n")
	write("nested/dirty.txt", "initial edit\n")

	tools.SetLowMemoryPDF(true)
	t.Cleanup(func() { tools.SetLowMemoryPDF(false) })

	var report string
	out := tools.RunTerminalCommandWithTimeout(t.Context(), filepath.Join(dir, "nested"), dir,
		"grep before file.txt | sed 's/before/after/' > replacement && mv replacement file.txt && "+
			"printf 'second edit\nmore\n' > dirty.txt && printf 'after\n' >> large.txt && "+
			"sed '1s/before/AFTER!/' one-mib.txt > replacement && mv replacement one-mib.txt && "+
			"cp one-mib.txt new-large.txt && printf tail >> new-large.txt && "+
			"printf 'one\ntwo\n' > staged.txt && git add staged.txt && "+
			"printf '\\000\\001' > binary.dat && touch new.txt && rm deleted.txt",
		3*time.Second, nil, func(changes string) { report = changes })
	want := strings.Join([]string{
		`Added "nested/binary.dat"`,
		`Deleted "nested/deleted.txt" (+0 / −1)`,
		`Modified "nested/dirty.txt"`,
		`Modified "nested/file.txt" (+1 / −1)`,
		`Modified "nested/large.txt"`,
		`Added "nested/new-large.txt" (+513 / −0)`,
		`Added "nested/new.txt" (+0 / −0)`,
		`Modified "nested/one-mib.txt" (+1 / −1)`,
		`Added "nested/staged.txt" (+2 / −0)`,
	}, "\n")
	if report != want {
		t.Fatalf("report = %q, want %q (terminal result: %s)", report, want, out)
	}
}
