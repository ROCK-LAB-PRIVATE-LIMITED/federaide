package tools

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestRegressionVirtualEnvironment(t *testing.T) {
	team := t.TempDir()
	host := filepath.Join(team, "host")
	bin := "bin"
	if runtime.GOOS == "windows" {
		bin = "Scripts"
	}
	oldbin := filepath.Join(host, bin)
	other := filepath.Join(team, "other")
	sep := string(os.PathListSeparator)
	path := strings.Join([]string{oldbin, other, oldbin}, sep)
	t.Setenv("PATH", path)
	t.Setenv("VIRTUAL_ENV", host)
	t.Setenv("UV_ACTIVE", "1")
	check := func(path, venv, uv string) {
		t.Helper()
		vars := map[string][]string{}
		for _, s := range buildTerminalEnv(team) {
			k, v, _ := strings.Cut(s, "=")
			vars[strings.ToUpper(k)] = append(vars[strings.ToUpper(k)], v)
		}
		if strings.Join(vars["PATH"], "|") != path || strings.Join(vars["VIRTUAL_ENV"], "|") != venv || strings.Join(vars["UV_ACTIVE"], "|") != uv {
			t.Fatal("wrong child environment")
		}
	}
	check(path, host, "1")
	local := filepath.Join(team, "defaultVenv")
	if err := os.Mkdir(local, 0700); err != nil {
		t.Fatal(err)
	}
	check(filepath.Join(local, bin)+sep+other, local, "")
	if os.Getenv("PATH") != path || os.Getenv("VIRTUAL_ENV") != host {
		t.Fatal("parent changed")
	}
}
func TestRegressionAttachmentBoundaries(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	put := func(path, s string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, path), []byte(s), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, d := range []string{"empty", "many"} {
		if err := os.Mkdir(filepath.Join(root, d), 0700); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 8; i++ {
		put(fmt.Sprintf("many/%d.txt", i), fmt.Sprintf("unique-%d", i))
	}
	put("a.txt", "hello-fixture")
	put("two words.txt", "second-fixture")
	protected := "<!-- FEDLITE_PASTE --> &a.txt " + pathPasteOpen + "a.txt" + pathPasteClose + " <!-- /FEDLITE_PASTE -->"
	s := protected + " &a.txt, &missing &&foo &empty! &many &'two words.txt'"
	var logs []string
	log := func(msg string) { logs = append(logs, msg) }
	got, _ := expandPromptReferences(t.Context(), root, s, log, true)
	for _, part := range []string{protected, "/FEDLITE_ATTACH_FILE -->\n,", "&missing &&foo", "[No readable text files in empty]!", "second-fixture", "unique-7"} {
		if !strings.Contains(got, part) {
			t.Errorf("missing %q: %.400s", part, got)
		}
	}
	if strings.Count(got, "hello-fixture") != 1 || len(logs) < 5 {
		t.Error("unexpected expansion", logs)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if got, d := expandPromptReferences(ctx, root, s, nil, true); got != s || d != "" {
		t.Fatal("partial expansion on cancellation")
	}
	put("large.txt", strings.Repeat(strings.Repeat("x", 1024)+"\n", 2200))
	got, _ = expandPromptReferences(t.Context(), root, "&large.txt &a.txt &many", log, true)
	if strings.Count(got, "Attachment limit reached") != 2 || strings.Contains(got, "hello-fixture") || strings.Contains(got, "unique-7") {
		t.Fatal("budget overrun", len(got), logs)
	}
}
