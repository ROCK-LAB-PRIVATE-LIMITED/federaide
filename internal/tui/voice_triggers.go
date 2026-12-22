package tui

import (
	"errors"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/huh"
	"github.com/rock-lab/fedlite/internal/config"
)

var voiceTriggerKeys = [...]string{"start", "stop", "send", "delete", "agent"}

func (m *Model) openVoiceTriggers(gs config.GlobalSettings) tea.Cmd {
	labels := [len(voiceTriggerKeys)]string{
		uiText("voice_triggers_start"), uiText("voice_triggers_stop"),
		uiText("voice_triggers_send"), uiText("voice_triggers_delete"), uiText("voice_triggers_agent"),
	}
	sf := &settingsFormState{voiceTriggers: make([]string, len(voiceTriggerKeys))}
	fields := make([]huh.Field, 0, len(voiceTriggerKeys))
	for i, key := range voiceTriggerKeys {
		sf.voiceTriggers[i] = micTrigger(gs, key)
		fields = append(fields, huh.NewInput().Title(labels[i]).
			Value(&sf.voiceTriggers[i]).Validate(func(raw string) error {
			phrase := strings.ToUpper(strings.TrimSpace(raw))
			if len([]rune(phrase)) > 400 {
				return errors.New(uiText("voice_triggers_length"))
			}
			if key == "agent" && strings.Contains(phrase, ",") {
				return errors.New(uiText("voice_triggers_agent_single"))
			}
			return nil
		}))
	}
	sf.form = huh.NewForm(huh.NewGroup(fields...).Description(uiText("voice_triggers_help")))
	return m.openSettingsForm(sf)
}

func (m *Model) saveVoiceTriggers(gs config.GlobalSettings, values []string) tea.Cmd {
	triggers := make(map[string]string, len(voiceTriggerKeys))
	for i, key := range voiceTriggerKeys {
		phrase := strings.ToUpper(strings.TrimSpace(values[i]))
		if phrase != defaultVoiceTriggers[key] {
			triggers[key] = phrase
		}
	}
	gs.VoxFederaideTriggers = triggers
	return m.saveVoiceSettings(gs)
}
