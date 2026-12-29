package tui

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/rock-lab/fedlite/internal/config"
)

// Check the published HTML, including the commands that only appear on iSH.
// Never enumerate a user's configured agents, tools, endpoints or credentials.
func TestManualCommands(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	read := func(path string) string {
		t.Helper()
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	manual := read(filepath.Join("..", "..", "landing", "manual.html"))
	_, reference, ok := strings.Cut(manual, `<section id="slash">`)
	if !ok {
		t.Fatal("missing slash reference")
	}
	entries := make(map[string]string)
	for _, row := range regexp.MustCompile(`<tr data-command="([^"]+)">(.+?)</tr>`).FindAllStringSubmatch(reference, -1) {
		if entries[row[1]] != "" {
			t.Errorf("duplicate manual entry %s", row[1])
		}
		entries[row[1]] = row[2]
	}
	check := func(path string) {
		t.Helper()
		if !strings.Contains(entries[path], "<code>"+path) {
			t.Errorf("document %s in landing/manual.html", path)
		}
	}
	ctx := CompletionContext{Global: config.DefaultGlobalSettings(), ActiveAgent: config.DefaultAgentConfig("Agent")}
	old := IsIPhoneMode()
	defer SetIPhoneMode(old)
	for _, ish := range []bool{false, true} {
		SetIPhoneMode(ish)
		for _, root := range buildSlashCommandTree(ctx) {
			check(root.Name)
			children := root.Children
			switch root.Name {
			case "/settings", "/edit", "/limits":
				children = root.Dynamic(ctx, nil, "")
			case "/themebg", "/video", "/oauth", "/align", "/width", "/rollback":
				continue // Inline alternatives, not subcommands.
			}
			for _, child := range children {
				if child.HintOnly {
					continue
				}
				path := root.Name + " " + child.Name
				check(path)
				if path == "/edit voice" || path == "/settings contractors" {
					for _, sub := range child.Children {
						check(path + " " + sub.Name)
					}
				}
			}
		}
	}
	for _, spec := range agentSettingSpecs {
		for _, alias := range spec.aliases {
			if !strings.Contains(entries["/edit "+spec.key], alias) {
				t.Errorf("document alias %s for /edit %s", alias, spec.key)
			}
		}
	}
	// Some supported verbs are intentionally absent from autocomplete.
	for _, path := range []string{"/team rename", "/team workspace", "/team workspace whitelist", "/team workspace off", "/team workspace pull", "/team workspace push", "/team workspace sync", "/contractors list"} {
		check(path)
	}
	_, cli, _ := strings.Cut(manual, `<section id="cli">`)
	cli, _, _ = strings.Cut(cli, "</section>")
	for _, flag := range regexp.MustCompile(`"(-{1,2}[a-z][a-z-]*)=?"`).FindAllStringSubmatch(read("cli.go"), -1) {
		if !strings.Contains(cli, "<code>"+flag[1]+"<") && !strings.Contains(cli, "<code>"+flag[1]+" ") {
			t.Errorf("document CLI option %s in landing/manual.html", flag[1])
		}
	}
}
