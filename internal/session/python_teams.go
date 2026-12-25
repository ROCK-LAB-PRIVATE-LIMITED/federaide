package session

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"unicode"

	"github.com/rock-lab/fedlite/internal/config"
)

var pythonImportMu sync.Mutex

// ImportPythonTeams runs before agent managers start. The source ledger lives
// outside each team so an edit, deletion or Git rollback cannot replay an import.
func ImportPythonTeams() {
	pythonImportMu.Lock()
	defer pythonImportMu.Unlock()
	home, err := os.UserHomeDir()
	if err != nil {
		return
	}
	def := filepath.Join(home, ".federate")
	var sources []config.TeamEntry
	for _, root := range []string{filepath.Join(home, ".federaide"), def} {
		var registry struct {
			Teams  []config.TeamEntry `json:"registered_teams"`
			Active string             `json:"active_team_dir"`
		}
		if readPythonJSON(filepath.Join(root, "global_settings.json"), &registry) {
			sources = append(sources, registry.Teams...)
			if registry.Active != "" {
				sources = append(sources, config.TeamEntry{Path: registry.Active})
			}
			break
		}
	}
	sources = append(sources, config.TeamEntry{Path: def, Name: "Default"})
	var gs config.GlobalSettings
	checked := false
	for _, src := range sources {
		if !filepath.IsAbs(src.Path) && !strings.HasPrefix(src.Path, "~/") && !strings.HasPrefix(src.Path, `~\`) {
			continue
		}
		path, err := filepath.EvalSymlinks(config.ExpandPath(src.Path))
		if err != nil {
			continue
		}
		agents := filepath.Join(path, "agents")
		if fi, err := os.Lstat(agents); err != nil || !fi.IsDir() {
			continue
		}
		if _, err := os.Lstat(config.TeamDBPath(path)); !os.IsNotExist(err) {
			continue
		}
		// LoadGlobalSettings tolerates a damaged file. Never overwrite one during startup.
		if !checked {
			var existing *config.GlobalSettings
			if _, err := os.Lstat(config.GlobalSettingsFile()); !os.IsNotExist(err) && (!readPythonJSON(config.GlobalSettingsFile(), &existing) || existing == nil) {
				return
			}
			gs = config.LoadGlobalSettings()
			checked = true
		}
		if slices.Contains(gs.ImportedPythonTeams, path) {
			continue
		}
		sourceInfo, err := os.Stat(path)
		if err != nil || slices.ContainsFunc(gs.RegisteredTeams, func(team config.TeamEntry) bool {
			info, err := os.Stat(config.ExpandPath(team.Path))
			return err == nil && os.SameFile(sourceInfo, info)
		}) {
			continue
		}
		ts := config.TeamSettings{Theme: "tokyo-night"}
		readPythonJSON(filepath.Join(path, "team_settings.json"), &ts)
		name := strings.TrimSpace(ts.TeamName)
		if name == "" {
			name = strings.TrimSpace(src.Name)
		}
		if name == "" && config.ExpandPath(src.Path) == def {
			name = "Default"
		}
		if name == "" {
			name = strings.TrimLeft(filepath.Base(path), ".")
		}
		if name == "" || strings.ContainsFunc(name, unicode.IsControl) {
			continue
		}
		entry, ok := copyPythonAgents(agents, gs.RegisteredTeams, name, ts.Theme)
		if !ok {
			continue
		}
		gs.RegisteredTeams = append(gs.RegisteredTeams, entry)
		gs.ImportedPythonTeams = append(gs.ImportedPythonTeams, path)
		if config.SaveGlobalSettings(gs) != nil {
			os.RemoveAll(entry.Path)
			return
		}
	}
}

// Read only bounded, ordinary JSON files. No Python code or database is opened.
func readPythonJSON(path string, dst any) bool {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 4<<20 {
		return false
	}
	data, err := os.ReadFile(path)
	return err == nil && json.Unmarshal(data, dst) == nil
}

func pythonDestination(teams []config.TeamEntry, name string) (config.TeamEntry, bool) {
	root := filepath.Join(config.SysDir(), "teams")
	if os.MkdirAll(root, 0700) != nil {
		return config.TeamEntry{}, false
	}
	tag := config.TeamTagForDir(name)
	if len(tag) > 100 {
		tag = tag[:100]
	}
	for i := 1; ; i++ {
		suffix := "_legacy"
		if i > 1 {
			suffix = fmt.Sprintf("_%d_legacy", i)
		}
		entry := config.TeamEntry{Name: name + suffix, Path: filepath.Join(root, tag+suffix)}
		if config.TeamConflict(teams, entry.Name, entry.Path, "") {
			continue
		}
		if _, err := os.Lstat(config.WorkspaceForTeam(entry.Path)); err == nil {
			continue
		} else if !os.IsNotExist(err) {
			return config.TeamEntry{}, false
		}
		err := os.Mkdir(entry.Path, 0700)
		if os.IsExist(err) {
			continue
		}
		return entry, err == nil
	}
}

func copyPythonAgents(src string, teams []config.TeamEntry, teamName, theme string) (team config.TeamEntry, imported bool) {
	files, err := os.ReadDir(src)
	if err != nil {
		return team, false
	}
	var dest string
	defer func() {
		if !imported && dest != "" {
			os.RemoveAll(team.Path)
		}
	}()
	var settings struct {
		Default string `json:"default_agent"`
	}
	readPythonJSON(filepath.Join(src, "settings.json"), &settings)
	seen := map[string]string{}
	first := ""
	for _, f := range files {
		name, ok := strings.CutSuffix(f.Name(), ".json")
		if !ok || validateAgentFileName(name) != nil {
			continue
		}
		agent := config.DefaultAgentConfig(name)
		agent.Name, agent.Model = "", ""
		agent.BaseURL = "https://openrouter.ai/api/v1"
		agent.Backstory = "You are a helpful AI assistant."
		if !readPythonJSON(filepath.Join(src, f.Name()), &agent) || agent.Name != name || strings.TrimSpace(agent.Model) == "" {
			continue
		}
		// Tool grants are reviewed in the new installation. Never activate legacy
		// automation, MCP grants, voice routes or an agent's plaintext API key.
		profile := config.DefaultAgentConfig(name)
		profile.Model, profile.BaseURL = agent.Model, agent.BaseURL
		profile.Backstory, profile.Color, profile.Pronouns = agent.Backstory, agent.Color, agent.Pronouns
		profile.IsCapableVision = agent.IsCapableVision
		profile.BackupModel, profile.BackupBaseURL, profile.UseBackup = agent.BackupModel, agent.BackupBaseURL, agent.UseBackup
		profile.EnableStreaming, profile.ReasoningEffort = agent.EnableStreaming, agent.ReasoningEffort
		profile.Temperature, profile.MaxTokens = agent.Temperature, agent.MaxTokens
		profile.TokenEquivalentCharNumber = agent.TokenEquivalentCharNumber
		profile.EnableEmotions, profile.EmotionalSensitivity = agent.EnableEmotions, agent.EmotionalSensitivity
		profile.MoodResilience, profile.EmotionalExpressiveness = agent.MoodResilience, agent.EmotionalExpressiveness
		profile.DisableAllTools = true
		for _, tool := range agent.DisabledTools {
			if !slices.Contains(profile.DisabledTools, tool) {
				profile.DisabledTools = append(profile.DisabledTools, tool)
			}
		}
		if first == "" || name == "Rita" {
			first = name
		}
		key := config.AgentCredentialName(name)
		if _, exists := seen[key]; exists {
			return team, false
		}
		seen[key] = name
		// Allocate a destination only after finding a genuine agent.
		if dest == "" {
			team, ok = pythonDestination(teams, teamName)
			if !ok {
				return team, false
			}
			dest = filepath.Join(team.Path, "agents")
			if os.Mkdir(dest, 0700) != nil {
				return team, false
			}
		}
		if !writeImportedJSON(filepath.Join(dest, f.Name()), profile) {
			return team, false
		}
	}
	if first == "" {
		return team, false
	}
	if settings.Default == "" || seen[config.AgentCredentialName(settings.Default)] != settings.Default {
		settings.Default = first
	}
	if !hasImportedDefault(dest, settings.Default) {
		return team, false
	}
	return team, writeImportedJSON(filepath.Join(dest, "settings.json"), settings) &&
		writeImportedJSON(filepath.Join(team.Path, "team_settings.json"), config.TeamSettings{TeamName: team.Name, Theme: theme})
}

// Check the directory as the agent manager will see it, without opening the
// keystore or migrating tool permissions before registration.
func hasImportedDefault(dir, name string) bool {
	files, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, file := range files {
		if file.Name() == name+".json" {
			profile, _, ok := readAgentProfile(dir, file)
			return ok && strings.TrimSpace(profile.Model) != ""
		}
	}
	return false
}

func writeImportedJSON(path string, v any) bool {
	data, err := json.MarshalIndent(v, "", "  ")
	return err == nil && os.WriteFile(path, data, 0600) == nil
}
