package session

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/mesh"
)

func TestPlatformGuidance(t *testing.T) {
	for _, tc := range []struct {
		os          string
		ish, termux bool
		want        string
	}{
		{"linux", true, false, "iOS (iSH shell, 32-bit x86 Linux)"},
		{"linux", false, false, "Linux."},
		{"linux", false, true, "Android (Termux)"},
		{"android", false, true, "Android (Termux)"},
		{"android", false, false, "Android."},
		{"darwin", false, false, "macOS"},
		{"windows", false, false, "Windows."},
	} {
		line := platformGuidance(tc.os, tc.ish, tc.termux)
		if !strings.Contains(line, tc.want) || strings.Contains(line, "\n") || strings.Contains(line, "cmd.exe") != (tc.os == "windows") {
			t.Errorf("%+v: %s", tc, line)
		}
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", t.TempDir())
	t.Setenv("TERMUX_VERSION", "0.1\nextra instruction")
	paths := config.NewPaths(t.TempDir())
	prompt := BuildFullSystemPrompt(paths, config.DefaultAgentConfig("Test"), nil, nil, true)
	if strings.Count(prompt, PlatformGuidance()) != 1 || strings.Contains(prompt, "extra instruction") || strings.Contains(prompt, "{platform}") {
		t.Fatal("runtime guidance missing or unsafe")
	}
}

func TestTeamIdentityInPrompt(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", t.TempDir())
	paths := config.NewPaths(t.TempDir())
	settings := paths.LoadTeamSettings()
	settings.TeamName = "Research Division"
	if err := paths.SaveTeamSettings(settings); err != nil {
		t.Fatal(err)
	}
	for _, readme := range []string{"", "  \n", "Study climate.\nPublish findings."} {
		if readme != "" {
			if err := os.WriteFile(filepath.Join(paths.TeamDir(), "README.md"), []byte(readme), 0600); err != nil {
				t.Fatal(err)
			}
		}
		for _, noMemory := range []bool{false, true} {
			prompt := BuildFullSystemPrompt(paths, config.DefaultAgentConfig("Test"), nil, nil, noMemory)
			want := "--- TEAM IDENTITY ---\nTeam name: Research Division\n\n" + strings.TrimSpace(readme)
			if !strings.Contains(prompt, want) || strings.Count(prompt, "--- TEAM IDENTITY ---") != 1 {
				t.Fatalf("incorrect team identity for README %q, noMemory=%t", readme, noMemory)
			}
		}
	}
}

func TestClientGuidance(t *testing.T) {
	for _, tc := range []struct{ command, want string }{
		{"cmd/mobile", "FEDERaiDE Mobile"},
		{"cmd/desktop-bridge", "FEDERaiDE Desktop"},
		{"cmd/iphone", "terminal interface"},
		{"cmd/federaide", "terminal interface"},
		{"", "terminal interface"},
	} {
		if got := clientGuidance("github.com/rock-lab/fedlite/" + tc.command); !strings.Contains(got, tc.want) {
			t.Errorf("%s: %s", tc.command, got)
		}
	}
}

func TestRestoredChatUsesCurrentClient(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", t.TempDir())
	prior := ishShell.Load()
	SetISHShell(true)
	t.Cleanup(func() { SetISHShell(prior) })
	paths := config.NewPaths(t.TempDir())
	agent := config.DefaultAgentConfig("Theo")
	sm := NewDetachedSession(paths, nil, nil, nil)
	sm.SetCurrentSession("sess_42", map[string][]HistoryMessage{
		agent.Name: {{Role: "system", Content: clientGuidance("github.com/rock-lab/fedlite/cmd/desktop-bridge") + " Running on Linux."}, {Role: "human", Content: "Continue the report."}},
	})
	sm.UpdateSystemPrompt(agent.Name, BuildFullSystemPrompt(paths, agent, nil, nil, false))
	history := sm.GetHistory(agent.Name)
	if len(history) != 2 || history[1].Content != "Continue the report." {
		t.Fatal("chat changed on refresh")
	}
	prompt := history[0].Content
	if !strings.Contains(prompt, "terminal interface") || !strings.Contains(prompt, "iOS (iSH shell") || strings.Contains(prompt, "FEDERaiDE Desktop") {
		t.Fatal("restored prompt retained the wrong client or shell")
	}
}

func TestStablePeerPrompt(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", t.TempDir())
	paths := config.NewPaths(t.TempDir())
	settings := paths.LoadTeamSettings()
	settings.MeshRelayURL = "https://example.org/example/relay.git"
	if err := paths.SaveTeamSettings(settings); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"Zulu", "Bravo", "Alpha"} {
		if err := os.MkdirAll(filepath.Join(mesh.RelayLocalDir(paths, ""), "teams", name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	a := config.DefaultAgentConfig("Theo")
	previous := ""
	for range 12 {
		prompt := BuildFullSystemPrompt(paths, a, nil, nil, false)
		alpha, bravo, zulu := strings.Index(prompt, "Team `Alpha`"), strings.Index(prompt, "Team `Bravo`"), strings.Index(prompt, "Team `Zulu`")
		if alpha < 0 || bravo <= alpha || zulu <= bravo || previous != "" && previous != prompt || strings.Contains(prompt, "Today's date is") {
			t.Fatal("system prompt is missing peers or unstable")
		}
		previous = prompt
	}
}

func TestRosterMarksHostWithoutRepeatingBackstory(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	paths := config.NewPaths(t.TempDir())
	host, peer := config.DefaultAgentConfig("Leila"), config.DefaultAgentConfig("Rita")
	host.Backstory, peer.Backstory = "I study tides.", "I study clouds."
	cache := map[string]BackstoryCacheEntry{
		host.Name: {Original: host.Backstory, Translated: "Leila studies tides."},
		peer.Name: {Original: peer.Backstory, Translated: "Rita studies clouds."},
	}
	for _, noMemory := range []bool{false, true} {
		prompt := BuildFullSystemPrompt(paths, host, []config.AgentConfig{peer, host}, cache, noMemory)
		if !strings.HasPrefix(prompt, host.Backstory) || strings.Count(prompt, host.Backstory) != 1 ||
			!strings.Contains(prompt, "- Rita: Rita studies clouds.\n- Leila: (You)\n") {
			t.Fatalf("incorrect identity or roster with noMemory=%t", noMemory)
		}
	}
}
