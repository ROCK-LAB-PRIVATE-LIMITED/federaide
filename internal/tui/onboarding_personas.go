package tui

import (
	cryptorand "crypto/rand"
	"fmt"
	"math/big"
	"math/rand/v2"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/rock-lab/fedlite/internal/config"
)

var onboardingPersonas = [...]struct {
	name, pronouns, color, backstory string
}{
	{"Rita", "she/her", "#BD93F9", "You like tracing bugs with small, reproducible examples."},
	{"Maya", "she/her", "#FF69B4", "You enjoy building accessible interfaces and checking keyboard navigation."},
	{"Nora", "she/her", "#50FA7B", "You like writing clear tests around edge cases."},
	{"Leila", "she/her", "#F1FA8C", "You enjoy making documentation and setup instructions easy to follow."},
	{"Sofia", "she/her", "#FFB86C", "You like simplifying data handling and validating inputs."},
	{"Leo", "he/him", "#87CEFA", "You enjoy debugging API integrations and explaining errors clearly."},
	{"Omar", "he/him", "#FFD700", "You like automating repetitive tasks with small scripts."},
	{"Theo", "he/him", "#00FFFF", "You enjoy profiling slow code and checking improvements with measurements."},
	{"Ravi", "he/him", "#FF5555", "You like untangling build failures and dependency issues."},
	{"Mateo", "he/him", "#FF00FF", "You enjoy breaking larger changes into small, reviewable steps."},
}

func onboardingBackstory(name, preset string) string {
	for _, persona := range onboardingPersonas {
		if persona.name == preset {
			return fmt.Sprintf("You are %s, a junior developer. %s", name, persona.backstory)
		}
	}
	return config.DefaultAgentConfig(name).Backstory
}

func (m *Model) suggestOnboardingAgent() config.AgentConfig {
	team := m.orch.Paths.TeamDir()
	if m.shownPersonas == nil {
		m.shownPersonas = make(map[string]map[string]bool)
	}
	shown := m.shownPersonas[team]
	if shown == nil {
		shown = make(map[string]bool)
		m.shownPersonas[team] = shown
	}
	available := m.availablePersonas(shown)
	if len(available) > 0 {
		// Use OS entropy even for the first suggestion on emulated terminals.
		sample, err := cryptorand.Int(cryptorand.Reader, big.NewInt(int64(len(available))))
		index := 0
		if err != nil {
			index = rand.IntN(len(available))
		} else {
			index = int(sample.Int64())
		}
		persona := onboardingPersonas[available[index]]
		shown[persona.name] = true
		draft := config.DefaultAgentConfig(persona.name)
		draft.OnboardingPersona = persona.name
		draft.Pronouns = persona.pronouns
		draft.Color = persona.color
		draft.Backstory = onboardingBackstory(draft.Name, draft.OnboardingPersona)
		return draft
	}

	for i := 1; ; i++ {
		name := fmt.Sprintf("Agent%d", i)
		if m.orch.Agents.CheckNewAgentName(name) == nil {
			return config.DefaultAgentConfig(name)
		}
	}
}

func (m *Model) availablePersonas(shown map[string]bool) []int {
	used := make(map[string]bool)
	for _, agent := range m.orch.Agents.AllAgents() {
		if agent.OnboardingPersona != "" {
			used[agent.OnboardingPersona] = true
		}
	}
	var available []int
	for i, persona := range onboardingPersonas {
		if !shown[persona.name] && !used[persona.name] && m.orch.Agents.CheckNewAgentName(persona.name) == nil {
			available = append(available, i)
		}
	}
	return available
}

// Explicit browsing wraps through unused presets, including earlier suggestions.
func (m *Model) cyclePersona(back bool) tea.Cmd {
	o := m.onb
	choices := m.availablePersonas(nil)
	if len(choices) == 0 {
		return m.showToast(toastInfo, uiText("no_free_personas"))
	}
	index := 0
	if back {
		index = len(choices) - 1
	}
	for pos, i := range choices {
		if onboardingPersonas[i].name == o.draft.OnboardingPersona {
			index = (pos + 1) % len(choices)
			if back {
				index = (pos + len(choices) - 1) % len(choices)
			}
			break
		}
	}
	p := onboardingPersonas[choices[index]]
	old := onboardingBackstory(o.draft.Name, o.draft.OnboardingPersona)
	if o.draft.Backstory == old {
		o.draft.Backstory = onboardingBackstory(p.name, p.name)
	}
	if o.inputs[onbStepBackstory] == old {
		delete(o.inputs, onbStepBackstory)
	}
	o.draft.Name, o.draft.OnboardingPersona = p.name, p.name
	o.draft.Pronouns, o.draft.Color = p.pronouns, p.color
	o.colorPicker = nil
	delete(o.inputs, onbStepName)
	m.setActiveInputValue(p.name)
	m.syncLayout()
	return nil
}
