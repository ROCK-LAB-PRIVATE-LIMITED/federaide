package tui

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/rock-lab/fedlite/internal/config"
)

type ideRunSetup struct {
	step     int
	language string
	draft    ideRunConfig
	pending  bool
}

type ideRunSetupMsg struct {
	setup *ideRunSetup
	draft ideRunConfig
	saved bool
	err   error
}

func (m *Model) startIDERunSetup(args []string) tea.Cmd {
	if len(args) > 1 {
		m.appendLog(uiText("run_settings"), uiText("usage_runsettings_language"))
		return nil
	}
	m.ideRunSetup = &ideRunSetup{}
	if len(args) == 1 {
		return m.advanceIDERunSetup(args[0])
	}
	m.appendLog(uiText("run_settings"), uiText("1_3_language")+strings.Join(ideRunLanguages(), ", ")+uiText("runsettings_enter_lang_cancel"))
	m.setActiveInputValue("python")
	return nil
}

func (m *Model) handleIDERunSetupKey(key tea.KeyMsg) tea.Cmd {
	setup := m.ideRunSetup
	if setup.pending {
		return nil
	}
	switch key.Type {
	case tea.KeyEsc:
		m.ideRunSetup = nil
		m.resetActiveInput()
		m.appendLog(uiText("run_settings"), uiText("cancelled"))
		m.syncLayout()
		return nil
	case tea.KeyEnter:
		value := m.activeInputValue()
		m.resetActiveInput()
		cmd := m.advanceIDERunSetup(value)
		m.syncLayout()
		return cmd
	}
	var cmd tea.Cmd
	m.input, cmd = m.input.Update(key)
	m.updateComposerHeight()
	m.syncLayout()
	return cmd
}

func (m *Model) advanceIDERunSetup(input string) tea.Cmd {
	setup := m.ideRunSetup
	if setup.pending {
		return nil
	}
	value := strings.TrimSpace(input)
	if strings.ContainsFunc(value, unicode.IsControl) {
		m.appendLog(uiText("run_settings"), uiText("use_a_single_line_for"))
		return nil
	}
	switch setup.step {
	case 0:
		language := strings.ToLower(value)
		languages := ideRunLanguages()
		if !slices.Contains(languages, language) {
			m.appendLog(uiText("run_settings"), uiText("choose_one_of")+strings.Join(languages, ", "))
			return nil
		}
		setup.language, setup.pending = language, true
		team := m.orch.Paths.TeamDir()
		return func() tea.Msg {
			configs, err := loadIDERunConfigs()
			draft, ok := configs[language]
			if !ok && err == nil {
				draft = effectiveDefaultIDERunConfig(language, team)
			}
			return ideRunSetupMsg{setup: setup, draft: draft, err: err}
		}
	case 1:
		if value == "" {
			m.appendLog(uiText("run_settings"), uiText("enter_an_executable_name_or"))
			return nil
		}
		setup.draft.Executable, setup.step = value, 2
		m.appendLog(uiText("run_settings"), uiText("3_3_flags_for")+setup.language+uiText("runsettings_flags_hint"))
		m.setActiveInputValue(setup.draft.Flags)
	case 2:
		setup.pending = true
		language, draft := setup.language, setup.draft
		draft.Flags = value
		setup.draft.Flags = value
		return func() tea.Msg {
			err := saveIDERunConfig(language, draft)
			return ideRunSetupMsg{setup: setup, saved: true, err: err}
		}
	}
	return nil
}

func saveIDERunConfig(language string, cfg ideRunConfig) error {
	configs, err := loadIDERunConfigs()
	if err != nil {
		return err
	}
	configs[language] = cfg
	data, err := json.MarshalIndent(configs, "", "  ")
	if err != nil {
		return err
	}
	path := ideRunSettingsPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return config.AtomicWriteFile(path, append(data, '\n'), 0o600)
}

func (m *Model) finishIDERunSetup(msg ideRunSetupMsg) {
	setup := m.ideRunSetup
	setup.pending = false
	switch {
	case msg.err != nil:
		m.appendLog(uiText("run_settings"), msg.err.Error())
		if msg.saved {
			m.setActiveInputValue(setup.draft.Flags)
		}
	case msg.saved:
		m.ideRunSetup = nil
		m.appendLog(uiText("run_settings"), fmt.Sprintf(uiText("saved_s_execution_settings"), setup.language))
	default:
		setup.draft = msg.draft
		setup.step = 1
		m.appendLog(uiText("run_settings"), uiText("2_3_executable_for")+setup.language+uiText("runsettings_enter_continues"))
		m.setActiveInputValue(setup.draft.Executable)
	}
	m.syncLayout()
}
