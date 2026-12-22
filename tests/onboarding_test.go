package tests

import (
	"bytes"
	cryptorand "crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/llm"
	"github.com/rock-lab/fedlite/internal/tui"
)

func TestEmptyTeamStartsOnboarding(t *testing.T) {
	for _, mode := range []string{"already unlocked", "unlock in chat"} {
		t.Run(mode, func(t *testing.T) {
			orch, hooks := newChatTestOrchestrator(t)
			if mode == "already unlocked" {
				if err := orch.Keystore.Unlock("test passphrase"); err != nil {
					t.Fatal(err)
				}
			}
			m := tui.NewModel(orch, hooks)
			m.Update(tea.WindowSizeMsg{Width: 84, Height: 30})
			press := func(key tea.KeyType) { m.Update(tea.KeyMsg{Type: key}) }
			typeText := func(value string) { m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(value)}) }
			if mode == "unlock in chat" {
				if !strings.Contains(ansi.Strip(m.View()), "Master password") {
					t.Fatal("keystore unlock did not appear before onboarding")
				}
				typeText("test passphrase")
				press(tea.KeyEnter)
			}
			checkOnboarding(t, &m, "SETUP 1/6", "Google Gemini")
			if len(orch.Agents.AllAgents()) != 0 {
				t.Fatal("startup created an agent before onboarding was saved")
			}
			press(tea.KeyEnter) // Provider.
			press(tea.KeyEnter) // Model.
			typeText("skip")
			press(tea.KeyEnter)
			checkOnboarding(t, &m, "Agent Name", "")
			press(tea.KeyCtrlU)
			typeText("Nova")
			press(tea.KeyEnter) // Name.
			press(tea.KeyEnter) // Backstory.
			completeOnboardingSave(t, &m)
			if all := orch.Agents.AllAgents(); len(all) != 1 || all[0].Name != "Nova" || orch.ActiveAgent().Name != "Nova" || orch.Agents.GetDefaultAgentName() != "Nova" {
				t.Fatalf("expected Nova as the only agent and the active default, got %+v", all)
			}
		})
	}
}

func TestFreshOnboardingSamplesThePresetPool(t *testing.T) {
	orch, hooks := newChatTestOrchestrator(t)
	if err := orch.Keystore.Unlock("test passphrase"); err != nil {
		t.Fatal(err)
	}
	reader := cryptorand.Reader
	t.Cleanup(func() { cryptorand.Reader = reader })
	for _, sample := range []struct {
		value byte
		name  string
	}{{0, "Rita"}, {3, "Leila"}, {7, "Theo"}, {9, "Mateo"}} {
		cryptorand.Reader = bytes.NewReader(bytes.Repeat([]byte{sample.value}, 128))
		m := tui.NewModel(orch, hooks)
		cryptorand.Reader = reader
		m.Update(tea.WindowSizeMsg{Width: 84, Height: 30})
		m.Update(tea.KeyMsg{Type: tea.KeyEnter}) // Provider.
		m.Update(tea.KeyMsg{Type: tea.KeyEnter}) // Model.
		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("skip")})
		m.Update(tea.KeyMsg{Type: tea.KeyEnter})
		checkOnboarding(t, &m, "Agent Name", sample.name)
	}
}

func TestOnboardingRotatesTenPersonasEvenAfterRenaming(t *testing.T) {
	orch, hooks := newChatTestOrchestrator(t)
	if err := orch.Keystore.Unlock("test passphrase"); err != nil {
		t.Fatal(err)
	}
	seen := make(map[string]bool)
	colors := make(map[string]bool)
	pronouns := make(map[string]int)
	const personaCount = 10
	for i := 0; i <= personaCount; i++ {
		// Reload the saved profiles and create a fresh UI so uniqueness
		// depends on the saved persona, even when its agent was renamed.
		orch.Agents.LoadAgents()
		m := tui.NewModel(orch, hooks)
		m.Update(tea.WindowSizeMsg{Width: 100, Height: 28})
		press := func(key tea.KeyType) { m.Update(tea.KeyMsg{Type: key}) }
		typeText := func(value string) { m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(value)}) }
		if i > 0 {
			typeText("/onboarding")
			press(tea.KeyEnter)
		}
		press(tea.KeyEnter) // Provider.
		press(tea.KeyEnter) // Model.
		typeText("skip")
		press(tea.KeyEnter)
		if i == personaCount {
			checkOnboarding(t, &m, "Agent Name", "Agent1")
			break
		}
		name := fmt.Sprintf("Developer %d", i+1)
		press(tea.KeyCtrlU)
		typeText(name)
		press(tea.KeyEnter)
		checkOnboarding(t, &m, "Agent Backstory", "You are "+name+", a junior developer.")
		press(tea.KeyEnter)
		completeOnboardingSave(t, &m)
		agent := orch.ActiveAgent()
		if agent.Name != name || agent.OnboardingPersona == "" || seen[agent.OnboardingPersona] || colors[agent.Color] {
			t.Fatalf("expected a new persona and color, got %+v", agent)
		}
		seen[agent.OnboardingPersona], colors[agent.Color] = true, true
		pronouns[agent.Pronouns]++
	}
	if !seen["Rita"] {
		t.Fatal("Rita is missing from the preset pool")
	}
	if pronouns["he/him"] != 5 || pronouns["she/her"] != 5 {
		t.Fatalf("expected five of each persona, got %v", pronouns)
	}
}

func TestGuidedOnboardingKeepsEditsWhenMovingBetweenSteps(t *testing.T) {
	m, orch, _ := newChatTestModel(t)
	m.Update(tea.WindowSizeMsg{Width: 84, Height: 30})
	press := func(key tea.KeyType) { m.Update(tea.KeyMsg{Type: key}) }
	typeText := func(value string) { m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(value)}) }
	replaceInput := func(value string) {
		press(tea.KeyCtrlU)
		typeText(value)
	}
	check := func(title, value string) { checkOnboarding(t, &m, title, value) }

	typeText("/onboarding Nova")
	press(tea.KeyEnter)
	check("SETUP 1/6", "Google Gemini")
	press(tea.KeyCtrlN)
	check("SETUP 2/6", "gemini-3.5-flash-lite")
	replaceInput("gemini-custom")
	press(tea.KeyCtrlP)
	check("SETUP 1/6", "Google Gemini")
	press(tea.KeyCtrlN)
	check("SETUP 2/6", "gemini-custom")
	press(tea.KeyEnter)
	check("API Key", "")
	typeText("test-secret")
	check("SETUP 3/6", "***********")
	if strings.Contains(m.View(), "test-secret") {
		t.Fatal("API key appeared in the view")
	}
	press(tea.KeyCtrlN)
	check("SETUP 4/6", "Nova")
	replaceInput("Luna")
	press(tea.KeyCtrlN)
	check("SETUP 5/6", "You are Luna, a general purpose junior developer.")
	replaceInput("Help users debug issues.")
	press(tea.KeyLeft)
	typeText(" efficiently")
	press(tea.KeyRight)
	press(tea.KeyCtrlJ)
	typeText("Keep it concise.")
	press(tea.KeyCtrlN)
	checkColor := func(marker string) {
		t.Helper()
		frame := ansi.Strip(m.View())
		if !strings.Contains(frame, "Agent Color") || !strings.Contains(frame, marker) {
			t.Fatalf("expected color picker with %q:\n%s", marker, frame)
		}
	}
	checkColor("#00FFFF  Cyan")
	checkColor("› Cyan")
	frame := ansi.Strip(m.View())
	_, afterCyan, _ := strings.Cut(frame, "› Cyan")
	row, below, _ := strings.Cut(afterCyan, "\n")
	if strings.Contains(row, "Magenta") || !strings.Contains(below, "Magenta") {
		t.Fatalf("expected Cyan and Magenta on separate rows:\n%s", frame)
	}
	press(tea.KeyDown)
	checkColor("#FF00FF  Magenta")
	checkColor("› Magenta")
	press(tea.KeyTab)
	checkColor("› R")
	press(tea.KeyLeft)
	m.Update(csiKey("57350;2u")) // Fine adjustment with Kitty Shift+Left.
	checkColor("#F600FF")
	press(tea.KeyBackspace)
	check("SETUP 5/6", "Keep it concise.")
	press(tea.KeyCtrlN)
	checkColor("#F600FF")
	completeOnboardingSave(t, &m)

	got, ok := orch.Agents.GetAgent("Luna")
	if !ok || orch.ActiveAgent().Name != "Luna" || got.Model != "gemini-custom" ||
		got.BaseURL != "https://generativelanguage.googleapis.com/v1beta" || got.Color != "#F600FF" ||
		got.Backstory != "Help users debug issues efficiently.\nKeep it concise." {
		t.Fatalf("unexpected saved agent: %+v", got)
	}
	if key := orch.Keystore.GetAgentAPIKey("Luna", false); key != "test-secret" {
		t.Fatal("the key was not saved for the final agent name")
	}
}

func TestGuidedOnboardingAuthenticatesOAuthBeforeProfile(t *testing.T) {
	m, orch, _ := newChatTestModel(t)
	if err := orch.OAuth.SaveToken(llm.ChatGPTToken{
		AccessToken: "test-oauth-token", ExpiresAt: time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	m.Update(tea.WindowSizeMsg{Width: 84, Height: 30})
	press := func(key tea.KeyType) { m.Update(tea.KeyMsg{Type: key}) }
	typeText := func(value string) { m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(value)}) }

	typeText("/onboarding Nova")
	press(tea.KeyEnter)
	press(tea.KeyCtrlU)
	typeText("oauth")
	press(tea.KeyEnter)
	checkOnboarding(t, &m, "SETUP 2/6", "gpt-6-luna")
	press(tea.KeyCtrlN)
	checkOnboarding(t, &m, "ChatGPT OAuth", "")
	_, command := m.Update(tea.KeyMsg{Type: tea.KeyCtrlN})
	if command == nil {
		t.Fatal("OAuth step did not schedule authentication")
	}
	m.Update(command())
	checkOnboarding(t, &m, "SETUP 4/6", "Nova")
	press(tea.KeyCtrlP)
	checkOnboarding(t, &m, "ChatGPT OAuth", "")
	press(tea.KeyCtrlN)
	checkOnboarding(t, &m, "SETUP 4/6", "Nova")
	press(tea.KeyCtrlN)
	press(tea.KeyCtrlN)
	completeOnboardingSave(t, &m)
	if key := orch.Keystore.GetAgentAPIKey("Nova", false); key != llm.ChatGPTOAuthMarkerKey {
		t.Fatal("OAuth configuration was not saved")
	}
}

func TestGuidedOnboardingDoesNotReuseKeysAcrossCustomEndpoints(t *testing.T) {
	_, orch, hooks := newChatTestModel(t)
	agent := orch.ActiveAgent()
	agent.Model = "custom-model"
	agent.BaseURL = "https://old.example/v1"
	if err := orch.Agents.SaveAgent(agent); err != nil {
		t.Fatal(err)
	}
	orch.SelectAgent(agent.Name)
	if err := orch.Keystore.SetAgentAPIKey(agent.Name, false, "existing-secret"); err != nil {
		t.Fatal(err)
	}

	tui.SetIPhoneMode(false)
	m := tui.NewModel(orch, hooks)
	m.Update(tea.WindowSizeMsg{Width: 84, Height: 30})
	press := func(key tea.KeyType) { m.Update(tea.KeyMsg{Type: key}) }
	typeText := func(value string) { m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(value)}) }
	typeText("/edit_agent " + agent.Name)
	press(tea.KeyEnter)
	checkOnboarding(t, &m, "SETUP 1/6", "Custom / Local")
	press(tea.KeyCtrlN)
	checkOnboarding(t, &m, "SETUP 2/6", "custom-model")
	press(tea.KeyCtrlN)
	checkOnboarding(t, &m, "Custom API Endpoint", "https://old.example/v1")
	press(tea.KeyCtrlN)
	checkOnboarding(t, &m, "API Key", "***************")
	press(tea.KeyCtrlP)
	press(tea.KeyCtrlU)
	typeText("https://new.example/v1")
	press(tea.KeyCtrlN)
	checkOnboarding(t, &m, "API Key", "API key (hidden)")
	press(tea.KeyEsc)
	if key := orch.Keystore.GetAgentAPIKey(agent.Name, false); key != "existing-secret" {
		t.Fatal("canceling onboarding modified the saved credential")
	}
}

func TestGuidedOnboardingColorPickerPreservesExistingANSIColor(t *testing.T) {
	_, orch, hooks := newChatTestModel(t)
	agent := orch.ActiveAgent()
	agent.Color = "33"
	if err := orch.Agents.SaveAgent(agent); err != nil {
		t.Fatal(err)
	}
	orch.SelectAgent(agent.Name)
	tui.SetIPhoneMode(true)
	t.Cleanup(func() { tui.SetIPhoneMode(false) })
	m := tui.NewModel(orch, hooks)
	m.Update(tea.WindowSizeMsg{Width: 40, Height: 14})
	press := func(key tea.KeyType) { m.Update(tea.KeyMsg{Type: key}) }
	write := func(text string) { m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(text)}) }
	press(tea.KeyCtrlN)
	press(tea.KeyCtrlN)
	write("skip")
	press(tea.KeyCtrlN)
	press(tea.KeyCtrlN)
	press(tea.KeyCtrlN)
	press(tea.KeyTab)
	preview := ansi.Strip(m.View())
	if !strings.Contains(preview, "Agent Color") || !strings.Contains(preview, "› R") {
		t.Fatalf("RGB picker was not visible on a compact terminal:\n%s", preview)
	}
	completeOnboardingSave(t, &m)
	saved, ok := orch.Agents.GetAgent(agent.Name)
	if !ok || saved.Color != "33" {
		t.Fatalf("untouched ANSI color changed to %q", saved.Color)
	}
}

func TestGuidedOnboardingAddsAnAgentWithoutChangingProfilesOrKeys(t *testing.T) {
	m, orch, _ := newChatTestModel(t)
	primary := orch.ActiveAgent()
	peer := config.DefaultAgentConfig("Peer Agent")
	if err := orch.Agents.SaveAgent(peer); err != nil {
		t.Fatal(err)
	}
	for _, agent := range []config.AgentConfig{primary, peer} {
		if err := orch.Keystore.SetAgentAPIKey(agent.Name, false, agent.Name+" primary"); err != nil {
			t.Fatal(err)
		}
		if err := orch.Keystore.SetAgentAPIKey(agent.Name, true, agent.Name+" backup"); err != nil {
			t.Fatal(err)
		}
	}
	if err := orch.Agents.SetDefaultAgentName(peer.Name); err != nil {
		t.Fatal(err)
	}

	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	press := func(key tea.KeyType) { m.Update(tea.KeyMsg{Type: key}) }
	write := func(value string) { m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(value)}) }
	write("/onboarding peer_agent")
	press(tea.KeyEnter)
	if !strings.Contains(ansi.Strip(m.View()), "conflicts with existing agent") {
		t.Fatal("agent name sharing an existing credential namespace was accepted")
	}
	write("/onboarding")
	press(tea.KeyEnter)
	press(tea.KeyEnter) // Provider.
	press(tea.KeyEnter) // Model.
	write("skip")
	press(tea.KeyEnter)
	checkOnboarding(t, &m, "Agent Name", "")
	press(tea.KeyEnter) // Name.
	press(tea.KeyEnter) // Backstory.
	completeOnboardingSave(t, &m)

	if got := orch.ActiveAgent(); got.OnboardingPersona == "" || got.Name != got.OnboardingPersona {
		t.Fatalf("new persona was not selected: %+v", got)
	}
	if got := orch.Agents.GetDefaultAgentName(); got != peer.Name {
		t.Fatalf("onboarding changed the default from %q to %q", peer.Name, got)
	}
	for _, original := range []config.AgentConfig{primary, peer} {
		got, ok := orch.Agents.GetAgent(original.Name)
		if !ok || !reflect.DeepEqual(got, original) {
			t.Fatalf("onboarding changed existing agent %q", original.Name)
		}
		if orch.Keystore.GetAgentAPIKey(original.Name, false) != original.Name+" primary" ||
			orch.Keystore.GetAgentAPIKey(original.Name, true) != original.Name+" backup" {
			t.Fatalf("onboarding changed credentials for %q", original.Name)
		}
	}
}

func TestAddAgentProtectsExistingFilesAndRollsBackFailedCredentials(t *testing.T) {
	_, orch, _ := newChatTestModel(t)
	dir := orch.Paths.AgentsDir()
	existing := filepath.Join(dir, "unloaded.json")
	data := []byte("preserve this existing file")
	if err := os.WriteFile(existing, data, 0o600); err != nil {
		t.Fatal(err)
	}
	err := orch.Agents.AddAgent(config.DefaultAgentConfig("unloaded"), func() error {
		t.Error("credential setup ran for an existing profile file")
		return nil
	})
	if !errors.Is(err, os.ErrExist) {
		t.Fatalf("expected collision error, got %v", err)
	}
	if got, err := os.ReadFile(existing); err != nil || string(got) != string(data) {
		t.Fatalf("existing profile file changed: %q, %v", got, err)
	}

	failure := errors.New("credential write failed")
	newAgent := config.DefaultAgentConfig("new-agent")
	if err := orch.Agents.AddAgent(newAgent, func() error { return failure }); !errors.Is(err, failure) {
		t.Fatalf("expected credential error, got %v", err)
	}
	if _, ok := orch.Agents.GetAgent(newAgent.Name); ok {
		t.Fatal("failed creation left an agent in memory")
	}
	if _, err := os.Stat(filepath.Join(dir, "new-agent.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failed creation left a profile file: %v", err)
	}
	if err := orch.Agents.AddAgent(newAgent, nil); err != nil {
		t.Fatalf("could not retry agent creation: %v", err)
	}
}

func completeOnboardingSave(t *testing.T, m *tui.Model) {
	t.Helper()
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil {
		t.Fatal("onboarding did not schedule a save")
	}
	msg := cmd()
	if batch, ok := msg.(tea.BatchMsg); ok {
		for _, item := range batch {
			m.Update(item())
		}
	} else {
		m.Update(msg)
	}
}

func checkOnboarding(t *testing.T, m *tui.Model, title, value string) {
	t.Helper()
	frame := ansi.Strip(m.View())
	start, end := strings.LastIndex(frame, "╭"), strings.LastIndex(frame, "╰")
	if !strings.Contains(frame, title) || start < 0 || end <= start ||
		!strings.Contains(frame[start:end], value) {
		t.Fatalf("expected onboarding %q with %q in the composer:\n%s", title, value, frame)
	}
}
