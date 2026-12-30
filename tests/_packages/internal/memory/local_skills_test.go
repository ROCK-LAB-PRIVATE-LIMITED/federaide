package memory

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rock-lab/fedlite/internal/config"
)

func TestLocalSkillsOptInAndReferences(t *testing.T) {
	p := regPaths(t)
	home, _ := os.UserHomeDir()
	a := config.DefaultAgentConfig("Test")
	if a.LocalSkills {
		t.Fatal("local discovery must start disabled")
	}
	write := func(path, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	user := filepath.Join(home, ".agents", "skills")
	workspace := filepath.Join(p.WorkspaceDir(), ".agents", "skills")
	write(filepath.Join(user, "omarchy", "SKILL.md"), "---\ndescription: >-\n  Configure\n  the desktop\n---\nuser instructions")
	write(filepath.Join(user, "omarchy", "references", "theme.md"), "theme details")
	write(filepath.Join(user, "omarchy", "secret.txt"), "secret")
	write(filepath.Join(user, "private.md"), "secret")
	write(filepath.Join(workspace, "omarchy", "SKILL.md"), "workspace instructions")
	write(filepath.Join(workspace, "other", "private.md"), "secret")
	write(filepath.Join(workspace, "large", "SKILL.md"), strings.Repeat("z", localSkillLimit+1))
	SaveSkill(p, a.Name, "omarchy", "personal")
	before := FormatPromptSections(p, a.Name, false)
	if AgentPromptSections(p, a, false) != before || AgentSkills(p, a) != ListSkills(p, a.Name) || strings.Contains(ReadLocalSkill(p, a, "local:omarchy"), "user instructions") {
		t.Fatal("disabled agent sees extra content")
	}
	a.LocalSkills = true
	for _, catalog := range []string{AgentPromptSections(p, a, false), AgentPromptSections(p, a, true), AgentSkills(p, a)} {
		if !strings.Contains(catalog, "local:omarchy — Configure the desktop") || !strings.Contains(catalog, "workspace:omarchy") || strings.Contains(catalog, "instructions") || strings.Contains(catalog, "theme details") || strings.Contains(catalog, "workspace:large") {
			t.Fatal(catalog)
		}
	}
	if ReadSkill(p, a.Name, "omarchy") != "personal" || ReadLocalSkill(p, a, "workspace:omarchy") != "workspace instructions" || ReadLocalSkill(p, a, "local:omarchy/references/theme.md") != "theme details" {
		t.Fatal("wrong skill source")
	}
	for _, id := range []string{"local:omarchy/../private.md", "workspace:other/private.md", "local:omarchy/secret.txt", "local:omarchy/..\\private.md", "local:omarchy//private.md", "workspace:large"} {
		if ReadLocalSkill(p, a, id) != ReadLocalSkill(p, a, "local:missing") {
			t.Fatal(id)
		}
	}
	write(filepath.Join(user, "omarchy", "SKILL.md"), "updated")
	if ReadLocalSkill(p, a, "local:omarchy") != "updated" {
		t.Fatal("stale skill")
	}
	p.SetWorkspaceDir(t.TempDir())
	if strings.Contains(AgentSkills(p, a), "workspace:omarchy") {
		t.Fatal("stale workspace")
	}
}

func TestLocalSkillDirectoryLinks(t *testing.T) {
	p := regPaths(t)
	home, _ := os.UserHomeDir()
	pkg := t.TempDir()
	if err := os.WriteFile(filepath.Join(pkg, "SKILL.md"), []byte("packaged"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, base := range []string{home, p.WorkspaceDir()} {
		root := filepath.Join(base, ".agents", "skills")
		if err := os.MkdirAll(root, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(pkg, filepath.Join(root, "omarchy")); err != nil {
			t.Skip(err)
		}
	}
	if err := os.Symlink(filepath.Join(pkg, "SKILL.md"), filepath.Join(pkg, "escape.md")); err != nil {
		t.Fatal(err)
	}
	a := config.AgentConfig{Name: "Test", LocalSkills: true}
	if catalog := AgentSkills(p, a); !strings.Contains(catalog, "local:omarchy") || strings.Contains(catalog, "workspace:omarchy") {
		t.Fatal(catalog)
	}
	if ReadLocalSkill(p, a, "local:omarchy") != "packaged" || ReadLocalSkill(p, a, "workspace:omarchy") == "packaged" || ReadLocalSkill(p, a, "local:omarchy/escape.md") == "packaged" {
		t.Fatal("skill link boundaries")
	}
}
