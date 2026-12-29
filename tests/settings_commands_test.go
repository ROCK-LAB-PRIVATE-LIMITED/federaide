package tests

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/react"
	"github.com/rock-lab/fedlite/internal/session"
)

func TestEditingAnotherAgentPersistsWithoutSwitchingOrLeakingKeys(t *testing.T) {
	m, o, _ := newChatTestModel(t)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 60})
	if err := o.Agents.SaveAgent(config.DefaultAgentConfig("Ada")); err != nil {
		t.Fatal(err)
	}
	submit := func(cmd string) {
		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(cmd)})
		m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	}
	for _, setting := range []string{
		"model primary-model", "base_url https://primary.invalid/v1", "api_key fixture-primary-secret",
		"backup_model secondary-model", "backup_base_url https://secondary.invalid/v1", "backup_api_key fixture-secondary-secret", "use_backup true",
		"reasoning_effort high", "temperature 0.3", "max_tokens 64000", "token_equivalent_char_number 4.5",
		"enable_streaming false", "is_capable_vision true", "backstory Review release notes",
		"acute_duration 0.01", "mood_duration 100", "relational_acute_duration 0.5", "relational_mood_duration 2", "drive_duration 1.25",
		"acute_duration 0.009", "mood_duration 100.1", "relational_acute_duration NaN", "relational_mood_duration +Inf", "drive_duration 0",
		"affect_history persistent", "affect_position suffix", "affect_history invalid", "affect_position invalid", "timeout 900", "timeout 0", "timeout -1", "timeout 1.5", "reasoning_effort xhigh", "reasoning_effort two words", "temperature invalid", "max_tokens invalid", "enable_streaming unknown",
	} {
		submit("/edit Ada " + setting)
	}
	if o.ActiveAgent().Name != "Rita" || o.Keystore.GetAgentAPIKey("Rita", false) != "" {
		t.Fatal("editing a peer changed the current agent")
	}
	reloaded := session.NewAgentManager(o.Paths, o.Keystore)
	a, ok := reloaded.GetAgent("Ada")
	if a.AffectDurations != (config.AffectDurations{AcuteDuration: 0.01, MoodDuration: 100, RelationalAcuteDuration: 0.5, RelationalMoodDuration: 2, DriveDuration: 1.25}) || o.ActiveAgent().DriveDuration != 1 {
		t.Fatalf("duration settings changed or leaked: %+v", a.AffectDurations)
	}
	if !ok || a.Backstory != "Review release notes" || a.ReasoningEffort != "xhigh" || a.AffectHistory != "persistent" || a.AffectPosition != "suffix" || a.TimeoutSeconds != 900 || a.MaxTokens != 64000 || a.Temperature != 0.3 || a.TokenEquivalentCharNumber != 4.5 || a.EnableStreaming == nil || *a.EnableStreaming || !a.IsCapableVision || !a.UseBackup {
		t.Fatalf("saved agent differs: %+v", a)
	}
	for _, backup := range []bool{false, true} {
		a.UseBackup = backup
		model, url, key := o.LLMClient.ResolveEndpoint(a)
		which := "primary"
		if backup {
			which = "secondary"
		}
		if model != which+"-model" || url != "https://"+which+".invalid/v1" || key != "fixture-"+which+"-secret" {
			t.Errorf("incorrect %s endpoint or credential", which)
		}
	}
	submit("/edit Ada list")
	view := ansi.Strip(m.View())
	data, err := os.ReadFile(filepath.Join(o.Paths.AgentsDir(), "Ada.json"))
	if err != nil || !strings.Contains(view, "secondary-model") {
		t.Fatalf("missing profile or settings display: %v", err)
	}
	for _, key := range []string{"fixture-primary-secret", "fixture-secondary-secret"} {
		if strings.Contains(string(data), key) || strings.Contains(view, key) {
			t.Error("key escaped the keystore into settings or JSON")
		}
	}
}

func TestCommandModeAndGlobalSettingsValidation(t *testing.T) {
	m, o, _ := newChatTestModel(t)
	m.Update(tea.WindowSizeMsg{Width: 110, Height: 60})
	submit := func(cmd string) {
		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(cmd)})
		m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	}
	for _, step := range []struct {
		command string
		want    react.OperatingMode
	}{
		{"/safe", react.ModeSafe}, {"/mode full", react.ModeSafe}, {"/mode semi", react.ModeSafe},
		{"/full", react.ModeSafe}, {"/yolo extra", react.ModeSafe}, {"/semi extra", react.ModeSafe}, {"/yolo", react.ModeFullAuto}, {"/mode safe", react.ModeFullAuto}, {"/mode plan", react.ModeFullAuto},
		{"/mode intermediate", react.ModeFullAuto}, {"/mode semi-auto", react.ModeFullAuto},
		{"/safe", react.ModeSafe}, {"/mode bad", react.ModeSafe}, {"/mode execute", react.ModeSafe}, {"/mode full-auto", react.ModeSafe},
		{"/semi", react.ModeSemiAuto}, {"/mode", react.ModeSemiAuto}, {"/safe", react.ModeSafe},
	} {
		submit(step.command)
		if got := o.Mode(); got != step.want {
			t.Fatalf("%s produced mode %s", step.command, got)
		}
	}
	for _, setting := range []string{"attachment_max_lines 0", "attachment_max_kb 32768", "attachment_folder_max_kb 16384", "attachment_max_lines -1", "attachment_max_kb 0", "attachment_folder_max_kb -1", "precompress_mode borrow", "tool_result_visibility private", "tool_output_context_lines 17", "keep_verbatim_count 6", "max_api_retries 4", "precompress_mode invalid", "tool_result_visibility everyone", "tool_output_context_lines -5", "keep_verbatim_count invalid", "max_api_retries invalid"} {
		submit("/settings " + setting)
	}
	gs := config.LoadGlobalSettings()
	if gs.AttachmentMaxLines != 0 || gs.AttachmentMaxKB != 32768 || gs.AttachmentFolderMaxKB != 16384 {
		t.Fatal("attachment preferences lost")
	}
	if gs.PrecompressMode != "borrow" || gs.ToolResultVisibility != "private" || gs.ToolOutputContextLines != 17 || gs.KeepVerbatimCount != 6 || gs.MaxAPIRetries != 4 {
		t.Fatal("invalid settings overwrote valid preferences")
	}
	submit("/settings list")
	view := ansi.Strip(m.View())
	if !strings.Contains(view, "precompress_mode") || !strings.Contains(view, "borrow") {
		t.Fatal("settings listing does not reflect stored mode")
	}
}
