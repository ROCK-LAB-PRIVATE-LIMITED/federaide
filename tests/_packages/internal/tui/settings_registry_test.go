package tui

import (
	"testing"

	"github.com/rock-lab/fedlite/internal/config"
)

func TestBooleanSlashChoicesUseLocalizedDescriptions(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	previous := uiLanguage.Load()
	defer uiLanguage.Store(previous)

	agent := config.DefaultAgentConfig("Rita")
	ctx := CompletionContext{
		Agents:      []config.AgentConfig{agent},
		ActiveAgent: agent,
		Global:      config.DefaultGlobalSettings(),
	}
	for _, tc := range []struct {
		command string
		choice  string
	}{
		{"/settings input_highlight", "highlight"},
		{"/settings use_os_keychain", "keychain"},
		{"/edit is_capable_vision", "vision"},
		{"/edit Rita enable_streaming", "streaming"},
		{"/edit local_skills", "local_skills"},
		{"/edit enable_emotions", "emotions"},
		{"/edit disable_all_tools", "disable_tools"},
		{"/edit use_backup", "backup"},
	} {
		t.Run(tc.command, func(t *testing.T) {
			for index, language := range uiLanguages {
				setUILanguage(language)
				_, choices := ComputeCompletions(tc.command+" ", ctx)
				if len(choices) != 2 {
					t.Fatalf("%s: got %v, want two choices", language, choices)
				}
				for i, token := range []string{"yes", "no"} {
					translation := uiMessages["command_"+tc.choice+"_"+token][index]
					got := choices[i]
					if translation == "" || got.Insert != token || !got.AutoGo || got.Desc != translation {
						t.Fatalf("%s: got %+v, want executable %q with description %q", language, got, token, translation)
					}
				}
				if choices[0].Desc == choices[1].Desc {
					t.Fatalf("%s: yes and no have identical descriptions", language)
				}
			}
		})
	}
}
