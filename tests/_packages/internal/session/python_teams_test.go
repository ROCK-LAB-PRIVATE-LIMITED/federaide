package session

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rock-lab/fedlite/internal/config"
)

func pythonHome(t *testing.T) (string, func(string, string)) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("FEDLITE_WORKSPACES_DIR", home)
	return home, func(rel, body string) {
		t.Helper()
		p := filepath.Join(home, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestPythonTeamsReviveOnce(t *testing.T) {
	home, put := pythonHome(t)
	gs := config.DefaultGlobalSettings()
	gs.RegisteredTeams = append(gs.RegisteredTeams, config.TeamEntry{Name: "Lab_legacy", Path: filepath.Join(home, "existing")})
	if err := config.SaveGlobalSettings(gs); err != nil {
		t.Fatal(err)
	}
	put(".federaide/global_settings.json", `{"registered_teams":[{"name":"old","path":"~/lab"},{"name":"again","path":"~/lab/."}],"active_team_dir":"~/active"}`)
	put("lab/team_settings.json", `{"team_name":"Lab","theme":"night","remote_url":"private"}`)
	const raw = `{"name":"Ada","model":"example","backstory":"Analyst","base_url":"https://example.org","api_key":"private","voice_tts_certificate":"private","enabled_tools":["bash"]}`
	put("lab/agents/Ada.json", raw)
	put("lab/agents/Rita.json", `{"name":"Rita","model":"second"}`)
	put("lab/agents/settings.json", `{"default_agent":"Ada"}`)
	put("lab/agents/schedules.json", `{"name":"schedules","model":"bad"}`)
	put("lab/agents/x.json", `{"name":"../bad","model":"bad"}`)
	put("active/agents/Ada.json", raw)
	put(".federate/agents/Ada.json", raw)
	ImportPythonTeams()
	got := config.LoadGlobalSettings()
	if len(got.RegisteredTeams) != 5 || got.ActiveTeamDir != gs.ActiveTeamDir {
		t.Fatal(got.RegisteredTeams)
	}
	for i, name := range []string{"Lab_2_legacy", "active_legacy", "Default_legacy"} {
		if got.RegisteredTeams[i+2].Name != name {
			t.Fatal(got.RegisteredTeams)
		}
	}
	team := got.RegisteredTeams[2]
	paths := config.NewPaths("")
	paths.SetTeamDir(team.Path)
	if paths.TeamName() != team.Name || paths.LoadTeamSettings().Theme != "night" || paths.LoadTeamSettings().RemoteURL != "" {
		t.Fatal(paths.LoadTeamSettings())
	}
	files, err := os.ReadDir(paths.AgentsDir())
	if err != nil || len(files) != 3 {
		t.Fatal(files, err)
	}
	data, err := os.ReadFile(filepath.Join(paths.AgentsDir(), "Ada.json"))
	if err != nil || strings.Contains(string(data), "private") {
		t.Fatal("profile filtering failed", err)
	}
	keys := config.NewKeystore(paths, false)
	if err := keys.Unlock("test"); err != nil {
		t.Fatal(err)
	}
	mgr := NewAgentManager(paths, keys)
	a, ok := mgr.GetAgent("Ada")
	if !ok || a.Model != "example" || a.Backstory != "Analyst" || !a.DisableAllTools || mgr.GetDefaultAgentName() != "Ada" {
		t.Fatal(a)
	}
	if _, ok := mgr.GetAgent("Rita"); !ok {
		t.Fatal("missing second agent")
	}
	got.RegisteredTeams[2].Name = "Renamed"
	got.RegisteredTeams = got.RegisteredTeams[:3]
	if err := paths.SaveTeamSettings(config.TeamSettings{TeamName: "Renamed"}); err != nil {
		t.Fatal(err)
	}
	if err := config.SaveGlobalSettings(got); err != nil {
		t.Fatal(err)
	}
	ImportPythonTeams()
	if teams := config.LoadGlobalSettings().RegisteredTeams; len(teams) != 3 || teams[2].Name != "Renamed" || paths.TeamName() != "Renamed" {
		t.Fatal(teams)
	}
	if data, err := os.ReadFile(filepath.Join(home, "lab/agents/Ada.json")); err != nil || string(data) != raw {
		t.Fatal("source changed", err)
	}
}

func TestPythonTeamsRetryAndProtectExistingData(t *testing.T) {
	home, put := pythonHome(t)
	put(".federate/global_settings.json", `{"registered_teams":[{"name":"Research","path":"~/research"}]}`)
	put("research/agents/Ada.json", "broken")
	put(".fedlite/teams/research_legacy/keep", "existing")
	ImportPythonTeams()
	if len(config.LoadGlobalSettings().RegisteredTeams) != 1 {
		t.Fatal("imported invalid team")
	}
	put("research/agents/Ada.json", `{"name":"Ada","model":"example"}`)
	put(".fedlite/global_settings.json", "broken")
	ImportPythonTeams()
	if data, _ := os.ReadFile(config.GlobalSettingsFile()); string(data) != "broken" {
		t.Fatal("overwrote broken settings")
	}
	if err := config.SaveGlobalSettings(config.DefaultGlobalSettings()); err != nil {
		t.Fatal(err)
	}
	ImportPythonTeams()
	teams := config.LoadGlobalSettings().RegisteredTeams
	if len(teams) != 2 || teams[1].Name != "Research_2_legacy" {
		t.Fatal(teams)
	}
	if data, _ := os.ReadFile(filepath.Join(home, ".fedlite/teams/research_legacy/keep")); string(data) != "existing" {
		t.Fatal("overwrote existing team")
	}
}

func TestPythonTeamsSkipCurrentAndAmbiguousCredentials(t *testing.T) {
	_, put := pythonHome(t)
	put(".federaide/global_settings.json", `{"registered_teams":[{"path":"~/.fedlite/teams/default"},{"path":"~/other"}]}`)
	put(".fedlite/teams/default/agents/Ada.json", `{"name":"Ada","model":"example"}`)
	put("other/.fedlite_state.db", "current")
	put("other/agents/Ada.json", `{"name":"Ada","model":"example"}`)
	put(".federate/agents/A B.json", `{"name":"A B","model":"first"}`)
	put(".federate/agents/A_B.json", `{"name":"A_B","model":"second"}`)
	ImportPythonTeams()
	if got := config.LoadGlobalSettings(); len(got.RegisteredTeams) != 1 || len(got.ImportedPythonTeams) != 0 {
		t.Fatal(got.RegisteredTeams)
	}
}

func TestPythonTeamsSkipEmptyUntilPopulated(t *testing.T) {
	home, put := pythonHome(t)
	put(".federaide/global_settings.json", `{"registered_teams":[{"name":"Empty","path":"~/empty"},{"name":"Metadata","path":"~/meta"}]}`)
	if err := os.MkdirAll(filepath.Join(home, "empty", "agents"), 0700); err != nil {
		t.Fatal(err)
	}
	put("meta/agents/settings.json", `{"default_agent":"Gone"}`)
	put("meta/agents/schedules.json", `{"name":"schedules","model":"ignored"}`)
	put("meta/agents/translated_backstories.json", `{}`)
	put(".federate/agents/Gone.json", `{"name":"Gone","model":"  "}`)
	put(".federate/agents/Wrong.json", `{"name":"Other","model":"test"}`)
	ImportPythonTeams()
	gs := config.LoadGlobalSettings()
	if len(gs.RegisteredTeams) != 1 || len(gs.ImportedPythonTeams) != 0 {
		t.Fatal(gs.RegisteredTeams)
	}
	if _, err := os.Stat(filepath.Join(config.SysDir(), "teams")); !os.IsNotExist(err) {
		t.Fatal("allocated team directories for empty sources", err)
	}
	put("meta/agents/Ada.json", `{"name":"Ada","model":"test"}`)
	ImportPythonTeams()
	gs = config.LoadGlobalSettings()
	if len(gs.RegisteredTeams) != 2 || gs.RegisteredTeams[1].Name != "Metadata_legacy" || len(gs.ImportedPythonTeams) != 1 {
		t.Fatal(gs.RegisteredTeams)
	}
	paths := config.NewPaths("")
	paths.SetTeamDir(gs.RegisteredTeams[1].Path)
	am := NewAgentManager(paths, config.NewKeystore(paths, false))
	if am.GetDefaultAgentName() != "Ada" || len(am.AllAgents()) != 1 {
		t.Fatal("missing fallback agent")
	}
}

func TestPythonTeamsRequireReadableDestination(t *testing.T) {
	home, put := pythonHome(t)
	for _, raw := range []string{"broken", `{"name":"Other","model":"test"}`, `{"name":"Ada","model":" "}`} {
		put("Ada.json", raw)
		if hasImportedDefault(home, "Ada") {
			t.Fatal("accepted invalid default", raw)
		}
	}
}
