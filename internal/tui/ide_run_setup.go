package tui

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/rock-lab/fedlite/internal/config"
)

type ideRunSetup struct {
	input         textinput.Model
	previous      overlayKind
	base, problem string
	choice        int
	step          int
	language      string
	draft         ideRunConfig
	pending       bool
}

type ideRunSetupMsg struct {
	setup *ideRunSetup
	draft ideRunConfig
	saved bool
	err   error
}

func (s *ideRunSetup) prefill(value string) {
	s.input.SetValue(value)
	s.input.CursorEnd()
}

func (m *Model) newRunWizard() *ideRunSetup {
	s := &ideRunSetup{input: textinput.New(), previous: m.overlay}
	s.input.CharLimit = editorLimit(config.EditorInput)
	s.input.Focus()
	m.ideRunSetup, m.overlay = s, overlayRunSetup
	return s
}

func (m *Model) startVirtualenvSetup() tea.Cmd {
	base := m.ideActionDirectory()
	s := m.newRunWizard()
	s.base, s.language = base, "python"
	return nil
}

func (m *Model) startIDERunSetup(args []string) tea.Cmd {
	if len(args) > 1 {
		return m.showToast(toastWarn, uiText("usage_runsettings_language"))
	}
	s := m.newRunWizard()
	s.prefill("python")
	if len(args) == 1 {
		s.prefill(args[0])
		return m.advanceIDERunSetup(args[0])
	}
	return nil
}

func (m *Model) closeRunWizard() {
	m.overlay, m.ideRunSetup = m.ideRunSetup.previous, nil
	m.syncLayout()
}

var venvActions = [...]string{"use", "create", "default"}
var venvLabels = [...]string{"venv_use", "venv_create", "venv_default"}

func (m *Model) handleIDERunSetupKey(key tea.KeyMsg) tea.Cmd {
	s := m.ideRunSetup
	if s.pending {
		return nil
	}
	s.problem = ""
	switch key.Type {
	case tea.KeyEsc:
		m.closeRunWizard()
		return nil
	case tea.KeyCtrlP:
		if s.step == 2 {
			s.draft.Flags = s.input.Value()
			s.prefill(s.draft.Executable)
			s.step = 1
		} else if s.step == 1 {
			s.step = 0
			s.prefill(s.language)
		}
		return nil
	case tea.KeyUp, tea.KeyDown:
		if s.step == 0 {
			delta := 1
			if key.Type == tea.KeyUp {
				delta = -1
			}
			if s.base != "" {
				s.choice = (s.choice + delta + len(venvActions)) % len(venvActions)
			} else {
				languages := ideRunLanguages()
				i := slices.Index(languages, strings.ToLower(s.input.Value()))
				s.prefill(languages[(i+delta+len(languages))%len(languages)])
			}
			return nil
		}
	case tea.KeyEnter:
		if s.base != "" {
			return m.advanceVirtualenvSetup()
		}
		return m.advanceIDERunSetup(s.input.Value())
	}
	if s.base != "" && (s.step == 0 || venvActions[s.choice] == "default") {
		return nil
	}
	var cmd tea.Cmd
	s.input, cmd = s.input.Update(key)
	return cmd
}

func (m *Model) advanceVirtualenvSetup() tea.Cmd {
	s := m.ideRunSetup
	op := venvActions[s.choice]
	if s.step == 0 {
		s.step = 1
		s.prefill(".venv")
		return nil
	}
	value := strings.TrimSpace(s.input.Value())
	if op != "default" && value == "" {
		s.problem = uiText("venv_path")
		return nil
	}
	path := resolveIDEPath(s.base, value)
	team := m.orch.Paths.TeamDir()
	s.pending = true
	return func() tea.Msg {
		return ideRunSetupMsg{setup: s, saved: true, err: setIDEVirtualenv(context.Background(), team, op, path)}
	}
}

func (m *Model) renderRunWizard(w, h int) string {
	s := m.ideRunSetup
	title, subtitle, footer := uiText("run_settings"), "", uiText("ctrl_p_back_enter_next")
	var rows []string
	cursor := -1
	if s.base != "" {
		title = uiText("ide_venv_manager")
		_, inner := fullWidthDialog(m.sty.DialogBox, w)
		subtitle = oneLine(cleanMCPText(shortenHomePath(s.base)))
		if n := ansi.StringWidth(subtitle); n > inner {
			subtitle = ansi.TruncateLeft(subtitle, n-inner+1, "…")
		}
		if s.step == 0 {
			for _, label := range venvLabels {
				rows = append(rows, uiText(label))
			}
			cursor, footer = s.choice, uiText("wizard_choose")
		} else {
			title = uiText(venvLabels[s.choice])
			footer = uiText("wizard_save")
			if venvActions[s.choice] == "default" {
				subtitle = uiText("venv_reset_hint")
				rows = []string{oneLine(shortenHomePath(s.base))}
			}
		}
	} else {
		switch s.step {
		case 0:
			title += " · " + uiText("1_3_language")
			rows = ideRunLanguages()
			cursor = slices.Index(rows, strings.ToLower(strings.TrimSpace(s.input.Value())))
			subtitle = m.modalInputView(&s.input, w)
			footer = uiText("wizard_choose")
		case 1:
			title += " · " + uiText("2_3_executable_for") + s.language
			subtitle = uiText("enter_an_executable_name_or")
		case 2:
			title += " · " + uiText("3_3_flags_for") + s.language
			subtitle = uiText("wizard_flags")
			footer = uiText("wizard_save")
		}
	}
	if rows == nil {
		rows = []string{m.modalInputView(&s.input, w)}
	}
	if s.pending {
		footer = uiText("working") + "…"
	}
	if s.problem != "" {
		footer = m.rollLine("wizard.error", oneLine(cleanMCPText(s.problem)), max(1, w-10), false)
	}
	return m.renderOverlayModal(title, subtitle, rows, cursor, footer, w, h)
}

func (m *Model) advanceIDERunSetup(input string) tea.Cmd {
	setup := m.ideRunSetup
	if setup.pending {
		return nil
	}
	value := strings.TrimSpace(input)
	if strings.ContainsFunc(value, unicode.IsControl) {
		setup.problem = uiText("use_a_single_line_for")
		return nil
	}
	switch setup.step {
	case 0:
		language := strings.ToLower(value)
		languages := ideRunLanguages()
		if !slices.Contains(languages, language) {
			setup.problem = uiText("choose_one_of") + strings.Join(languages, ", ")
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
			setup.problem = uiText("enter_an_executable_name_or")
			return nil
		}
		setup.draft.Executable, setup.step = value, 2
		setup.prefill(setup.draft.Flags)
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
		setup.problem = msg.err.Error()
	case msg.saved:
		m.closeRunWizard()
		message := fmt.Sprintf(uiText("saved_s_execution_settings"), setup.language)
		if m.overlay == overlayIDE && m.ide != nil {
			m.ide.message = message
		} else {
			m.appendLog(uiText("run_settings"), message)
		}
	default:
		setup.draft = msg.draft
		setup.step = 1
		setup.prefill(setup.draft.Executable)
	}
	m.syncLayout()
}
