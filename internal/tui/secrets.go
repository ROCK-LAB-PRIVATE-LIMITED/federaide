package tui

import (
	"errors"
	"fmt"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/rock-lab/fedlite/internal/config"
)

type secretsPanel struct {
	team, status  string
	names         []string
	cursor, field int
	input         [2]textinput.Model
	busy          bool
	confirm       tea.KeyType
}

type secretsResult struct {
	panel *secretsPanel
	names []string
	err   error
	saved bool
}

func (m *Model) openSecrets() tea.Cmd {
	panel := &secretsPanel{team: m.orch.Paths.TeamDir(), busy: true}
	for i, key := range []string{"secrets_mnemonic", "secrets_value"} {
		panel.input[i] = textinput.New()
		panel.input[i].Placeholder = uiText(key)
		panel.input[i].CharLimit = 65536
	}
	panel.input[0].CharLimit = 64
	panel.input[1].EchoMode = textinput.EchoPassword
	panel.input[1].EchoCharacter = '•'
	m.secrets = panel
	m.overlay = overlaySecrets
	m.syncLayout()
	keys := m.orch.Keystore
	return func() tea.Msg {
		names, err := keys.ManagedSecretNames(panel.team)
		return secretsResult{panel: panel, names: names, err: err}
	}
}

func (m *Model) finishSecrets(result secretsResult) {
	panel := result.panel
	if m.secrets != panel {
		return
	}
	panel.busy = false
	if result.err != nil {
		key := "secrets_failed"
		if errors.Is(result.err, config.ErrInvalidMnemonic) {
			key = "secrets_invalid"
		}
		panel.status = uiText(key)
		return
	}
	panel.names = result.names
	panel.cursor = max(0, min(panel.cursor, len(panel.names)-1))
	if result.saved {
		panel.status = uiText("secrets_updated")
	}
}

func (m *Model) handleSecretsKey(key tea.KeyMsg) tea.Cmd {
	panel := m.secrets
	if key.Type == tea.KeyEsc || key.Type == tea.KeyCtrlC {
		if panel.confirm != 0 {
			panel.confirm, panel.status = 0, ""
			return nil
		}
		panel.input[1].Reset()
		m.secrets = nil
		m.overlay = overlayNone
		m.syncLayout()
		return nil
	}
	if panel.busy {
		return nil
	}

	var name string
	var value []byte
	switch key.Type {
	case tea.KeyUp, tea.KeyDown:
		if len(panel.names) == 0 {
			return nil
		}
		delta := 1
		if key.Type == tea.KeyUp {
			delta = -1
		}
		panel.cursor = (panel.cursor + delta + len(panel.names)) % len(panel.names)
		panel.confirm, panel.status = 0, ""
		panel.input[0].SetValue(panel.names[panel.cursor])
		panel.input[1].Reset()
		return nil
	case tea.KeyTab, tea.KeyShiftTab:
		panel.input[panel.field].Blur()
		panel.field = 1 - panel.field
		return panel.input[panel.field].Focus()
	case tea.KeyCtrlD:
		if len(panel.names) == 0 {
			return nil
		}
		name = panel.names[panel.cursor]
		if panel.confirm != key.Type {
			panel.confirm = key.Type
			panel.status = fmt.Sprintf(uiText("secrets_delete_confirm"), name)
			return nil
		}
	case tea.KeyCtrlP:
		if len(panel.names) == 0 {
			return nil
		}
		if panel.confirm != key.Type {
			panel.confirm = key.Type
			panel.status = uiText("secrets_purge_confirm")
			return nil
		}
	case tea.KeyEnter:
		panel.confirm = 0
		name = panel.input[0].Value()
		if panel.input[1].Value() == "" {
			panel.status = uiText("secrets_value_required")
			return nil
		}
		value = []byte(panel.input[1].Value())
	default:
		panel.confirm = 0
		return m.updateSecretsInput(key)
	}
	panel.confirm, panel.busy = 0, true
	panel.input[1].Reset()
	keys := m.orch.Keystore
	return func() tea.Msg {
		defer clear(value)
		var err error
		if key.Type == tea.KeyCtrlP {
			err = keys.PurgeManagedSecrets(panel.team)
		} else {
			err = keys.UpdateManagedSecret(panel.team, name, value)
		}
		if err != nil {
			return secretsResult{panel: panel, err: err}
		}
		names, err := keys.ManagedSecretNames(panel.team)
		return secretsResult{panel: panel, names: names, err: err, saved: true}
	}
}

func (m *Model) updateSecretsInput(msg tea.Msg) tea.Cmd {
	panel := m.secrets
	if panel.busy {
		return nil
	}
	if !panel.input[panel.field].Focused() {
		panel.input[panel.field].Focus()
	}
	var cmd tea.Cmd
	panel.input[panel.field], cmd = panel.input[panel.field].Update(msg)
	return cmd
}

func (m *Model) renderSecrets(w, h int) string {
	panel := m.secrets
	var lines []string
	lines = append(lines, uiText("secrets_title"))
	if len(panel.names) == 0 {
		lines = append(lines, uiText("secrets_empty"))
	} else {
		count := max(1, h-10)
		start := max(0, min(panel.cursor-count+1, len(panel.names)-count))
		for i := start; i < min(start+count, len(panel.names)); i++ {
			prefix := "  "
			if i == panel.cursor {
				prefix = "› "
			}
			lines = append(lines, prefix+"%"+panel.names[i]+"%")
		}
	}
	for i := range panel.input {
		panel.input[i].Width = max(6, w-8)
		lines = append(lines, panel.input[i].View())
	}
	lines = append(lines, panel.status, uiText("secrets_controls"), uiText("secrets_purge_hint"))
	return m.sty.Panel.Width(w).Height(h).Render(lipgloss.NewStyle().MaxWidth(w).Render(strings.Join(lines, "\n")))
}
