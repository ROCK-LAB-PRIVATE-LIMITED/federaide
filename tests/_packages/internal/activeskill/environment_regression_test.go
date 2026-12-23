//go:build !windows

package activeskill

import (
	"github.com/rock-lab/fedlite/internal/config"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestRegressionSkillEnvironmentRollback(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git unavailable")
	}
	base := t.TempDir()
	t.Setenv("HOME", base)
	t.Setenv("PATH", base+":"+os.Getenv("PATH"))
	// Replace both venv creation and pip with a local fixture. No packages are installed.
	put := func(path, data string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(data), 0700); err != nil {
			t.Fatal(err)
		}
	}
	put(filepath.Join(base, "python3"), `#!/bin/sh
set -eu
test "$1" = "-m" && test "$2" = "venv" || exit 9
mkdir "$3/bin"
cat >"$3/bin/python" <<'PY'
#!/bin/sh
set -eu
test "$0" = "$VIRTUAL_ENV/bin/python" || exit 7
if [ "$1" = "-m" ]; then
 test "$2" = pip || exit 8
 case "$*" in *broken-package*) exit 2;; esac
 echo "$*" > "$VIRTUAL_ENV/deps"
else
 test -f ready
 cat "$VIRTUAL_ENV/deps"
 echo "args $*"
fi
PY
chmod +x "$3/bin/python"
`)
	l := Library{Team: filepath.Join(base, "team"), Workspace: t.TempDir(), Agent: "Rita", Keys: config.NewKeystore(nil, false)}
	if err := l.Keys.Unlock("test password"); err != nil {
		t.Fatal(err)
	}
	put(filepath.Join(l.Workspace, "job.py"), "# job")
	ctx := t.Context()
	const name = "report"
	m := Manifest{Name: name, EntryPoint: "job.py", Before: []string{"echo ok >ready"}, Dependencies: []string{"first-package"}, TestInput: map[string]any{"name": "sample"}}
	out, err := l.Prepare(ctx, []string{"job.py"}, m)
	if err != nil || !strings.Contains(out, "first-package") {
		t.Fatal(out, err)
	}
	if err := l.Finalize(ctx, name, "Reports", "Manual", nil); err != nil {
		t.Fatal(err)
	}
	dir, err := l.dir(false, name)
	if err != nil {
		t.Fatal(err)
	}
	check := func() string {
		v, e := parseManifest(dir)
		if e != nil {
			t.Fatal(e)
		}
		env := filepath.Join(l.root(), "skill_environments")
		entries, e := os.ReadDir(env)
		if e != nil || len(entries) != 1 || entries[0].Name() != v.Environment {
			t.Fatal("dangling environment", entries, e)
		}
		return v.Environment
	}
	first := check()
	for _, rev := range []Revision{{Action: "install"}, {Action: "install", Dependencies: []string{"broken-package"}}, {Action: "edit", File: "../bad"}, {Action: "documentation", ArgOrder: []string{"bad name"}}, {Action: "read", File: "../file"}, {Action: "unknown"}} {
		if _, err := l.Revise(ctx, name, rev); err == nil || check() != first {
			t.Fatal("failed revision changed live environment", rev)
		}
	}
	if _, err := l.Revise(ctx, name, Revision{Action: "install", Dependencies: []string{"second-package"}}); err != nil || check() == first {
		t.Fatal("upgrade failed", err)
	}
	if _, err := l.Revise(ctx, name, Revision{Action: "documentation", ArgOrder: []string{"name"}, Documentation: "new docs"}); err != nil {
		t.Fatal(err)
	}
	out, err = l.Revise(ctx, name, Revision{Action: "test"})
	if err != nil || !strings.Contains(out, "first-package second-package") || !strings.Contains(out, "job.py sample") {
		t.Fatal(out, err)
	}
}

func TestProviderEnvironmentExcluded(t *testing.T) {
	for _, key := range []string{"OPENAI_API_KEY", "GOOGLE_API_KEY", "GEMINI_API_KEY", "ANTHROPIC_API_KEY", "provider_api_token"} {
		t.Setenv(key, "must-not-be-inherited")
	}
	for _, entry := range cleanEnvironment() {
		if strings.HasSuffix(entry, "=must-not-be-inherited") {
			t.Fatal("provider environment inherited")
		}
	}
}
