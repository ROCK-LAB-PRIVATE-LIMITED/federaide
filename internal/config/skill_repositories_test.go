package config

import (
	"bytes"
	"os"
	"slices"
	"testing"
)

func TestSkillRepositoriesRequireOptIn(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	if err := PurgeLegacySkillRepositories(); err != nil {
		t.Fatal(err)
	}
	if repos := LoadGlobalSettings().SkillRepositories; len(repos) != 0 {
		t.Fatalf("fresh settings include skill repositories: %v", repos)
	}

	path := GlobalSettingsFile()
	legacy := []byte(`{"skill_repositories":["mattpocock/skills","example/handbook"],"skill_repositories_explicit":true,"user_name":"Rita","custom_setting":"keep"}`)
	if err := AtomicWriteFile(path, legacy, 0o644); err != nil {
		t.Fatal(err)
	}
	if repos := LoadGlobalSettings().SkillRepositories; len(repos) != 0 {
		t.Fatalf("legacy repositories are available before the purge: %v", repos)
	}
	if err := PurgeLegacySkillRepositories(); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte("skill_repositories")) || !bytes.Contains(raw, []byte(`"custom_setting": "keep"`)) {
		t.Fatalf("unexpected persisted settings after purge: %s", raw)
	}

	settings := LoadGlobalSettings()
	settings.SkillRepositories = []string{"mattpocock/skills", "example/handbook"}
	settings.SkillRepositoriesOptedIn = true
	if err := SaveGlobalSettings(settings); err != nil {
		t.Fatal(err)
	}
	if err := PurgeLegacySkillRepositories(); err != nil {
		t.Fatal(err)
	}
	if got := LoadGlobalSettings().SkillRepositories; !slices.Equal(got, settings.SkillRepositories) {
		t.Fatalf("post-upgrade opt-in did not survive restart: %v", got)
	}
}
