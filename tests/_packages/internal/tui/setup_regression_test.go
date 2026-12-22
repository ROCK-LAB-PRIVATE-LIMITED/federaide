package tui

import (
	"strings"
	"testing"
)

func TestRegressionSetupCredentials(t *testing.T) {
	m := regModel(t)
	m.startGuidedOnboarding("Ada", true)
	const token = "fixture-only-credential"
	step := func(value string, want onboardingStep) {
		t.Helper()
		m.advanceOnboarding(value)
		if m.onb == nil || m.onb.step != want {
			t.Fatalf("wrong step after %q: %s", value, m.toastText)
		}
		for _, width := range []int{48, 120} {
			if card := m.renderOnboardingCard(m.onb, "", width, 22); card == "" || strings.Contains(card, token) {
				t.Fatal("missing or unmasked card")
			}
		}
	}
	step("unknown", onbStepProvider)
	step("custom", onbStepModel)
	step("", onbStepModel)
	step("local", onbStepBaseURL)
	step("file:///tmp", onbStepBaseURL)
	step("https://example.invalid/v1", onbStepAPIKey)
	step("", onbStepAPIKey)
	step(token, onbStepName)
	step("bad/name", onbStepName)
	step("Rita", onbStepName)
	step("Ada", onbStepBackstory)
	step("A writer", onbStepColor)
	if _, ok := m.orch.Agents.GetAgent("Ada"); ok {
		t.Fatal("premature save")
	}
	save := func() {
		t.Helper()
		cmd := m.advanceOnboarding("")
		if cmd == nil || m.finishGuidedOnboarding() != nil {
			t.Fatal("save not serialized")
		}
		msg := cmd().(onboardingSavedMsg)
		if msg.err != nil {
			t.Fatal(msg.err)
		}
		m.Update(msg)
	}
	save()
	if a, ok := m.orch.Agents.GetAgent("Ada"); !ok || a.Model != "local" || a.Backstory != "A writer" || m.orch.Keystore.GetAgentAPIKey("Ada", false) != token {
		t.Fatal("profile not saved")
	}
	m.startGuidedOnboarding("Ada", false)
	step("custom", onbStepModel)
	step("local2", onbStepBaseURL)
	step("https://new.invalid/v1", onbStepAPIKey)
	if m.onb.apiKey != "" || m.onb.inputs[onbStepAPIKey] != "" {
		t.Fatal("key followed endpoint")
	}
	step("skip", onbStepName)
	step("Nora", onbStepName)
	step("Ada", onbStepBackstory)
	step("", onbStepVoice)
	step("use sample", onbStepVoice)
	step("yes sample", onbStepColor)
	save()
	if a, _ := m.orch.Agents.GetAgent("Ada"); a.VoxFederaide != "sample" || m.orch.Keystore.GetAgentAPIKey("Ada", false) != "" {
		t.Fatal("credential or voice not updated")
	}
	m.startGuidedOnboarding("Unused", true)
	m.advanceOnboarding("/skip")
	if _, ok := m.orch.Agents.GetAgent("Unused"); ok || m.onb != nil {
		t.Fatal("cancelled draft persisted")
	}
}
