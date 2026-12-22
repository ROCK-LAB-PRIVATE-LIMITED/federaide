package config

import (
	"encoding/json"
	"errors"
	"os"
)

// PurgeLegacySkillRepositories clears the old list before the harness starts.
func PurgeLegacySkillRepositories() error {
	path := GlobalSettingsFile()
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}

	var settings map[string]json.RawMessage
	if err := json.Unmarshal(raw, &settings); err != nil {
		return err
	}
	if _, hasRepos := settings["skill_repositories"]; !hasRepos {
		return nil
	}
	var optedIn bool
	if optIn, ok := settings["skill_repositories_opted_in"]; ok && json.Unmarshal(optIn, &optedIn) == nil && optedIn {
		return nil
	}
	delete(settings, "skill_repositories")
	delete(settings, "skill_repositories_explicit")
	updated, err := json.MarshalIndent(settings, "", "    ")
	if err != nil {
		return err
	}
	return AtomicWriteFile(path, updated, 0o644)
}
