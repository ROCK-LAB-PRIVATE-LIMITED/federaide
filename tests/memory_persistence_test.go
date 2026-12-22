package tests

import (
	"strings"
	"testing"

	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/memory"
)

func TestCoreMemoryEditsAndPromptPrivacy(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := t.TempDir()
	p := config.NewPaths(root)
	update := func(section, id, subject, value string) {
		t.Helper()
		if msg := memory.UpdateCoreMemory(p, config.AgentConfig{Name: "Rita"}, nil, false, "session", section, subject, value, id); strings.Contains(msg, "Error") {
			t.Fatal(msg)
		}
	}
	update("memory", "", "project", "old-fact")
	update("USER", "", "language", "Bengali")
	update("MEMORY", "", "obsolete", "remove-me")
	update("MEMORY", "1", "", "new-fact")
	update("MEMORY", "2", "", "")
	memory.MarkQuagmire(p, "Rita", "trap-fixture", "bad-step", "safe-step")
	memory.SaveSkill(p, "Rita", "fixtureplaybook", "private-steps")
	p = config.NewPaths(root)
	prompt := memory.FormatPromptSections(p, "Rita", false)
	for _, want := range []string{"project", "new-fact", "Bengali", "safe-step", "fixtureplaybook"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("lost %s after reopening", want)
		}
	}
	for _, bad := range []string{"old-fact", "remove-me", "private-steps"} {
		if strings.Contains(prompt, bad) {
			t.Errorf("stale or unrequested content: %s", bad)
		}
	}
	hidden := memory.FormatPromptSections(p, "Rita", true)
	other := memory.FormatPromptSections(p, "Bob", false)
	for _, secret := range []string{"new-fact", "Bengali", "safe-step", "private-steps"} {
		if strings.Contains(hidden, secret) || strings.Contains(other, secret) {
			t.Errorf("memory leaked: %s", secret)
		}
	}
	if !strings.Contains(hidden, "fixtureplaybook") || strings.Contains(other, "fixtureplaybook") {
		t.Error("skill listing escaped agent scope")
	}
}

func TestPassiveSkillOverwriteAndDeleteAreAgentLocal(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	p := config.NewPaths(t.TempDir())
	memory.SaveSkill(p, "Bob", "deploy", "bob-steps")
	memory.SaveSkill(p, "Rita", "deploy", "first")
	memory.SaveSkill(p, "Rita", "deploy", "revised")
	if got := memory.ReadSkill(p, "Rita", "deploy"); got != "revised" {
		t.Fatal(got)
	}
	memory.DeletePassiveSkill(p, "Rita", "deploy")
	if len(memory.ListPassiveSkillNames(p, "Rita")) != 0 || memory.ReadSkill(p, "Rita", "deploy") == "revised" || memory.ReadSkill(p, "Bob", "deploy") != "bob-steps" {
		t.Error("delete affected wrong skill")
	}
}
