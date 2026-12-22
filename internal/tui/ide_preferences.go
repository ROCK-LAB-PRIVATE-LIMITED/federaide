package tui

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/rock-lab/fedlite/internal/config"
)

type idePreferences struct {
	HardWrap   bool `json:"hard_wrap"`
	MatchCase  bool `json:"match_case"`
	CSVBorders bool `json:"csv_borders"`
	NerdIcons  bool `json:"nerd_icons"`
}

type idePreferencesWriter struct {
	mu      sync.Mutex
	written uint64
}

type idePreferencesSavedMsg struct {
	revision uint64
	err      error
}

func idePreferencesPath() string {
	return filepath.Join(config.SysDir(), "ide_preferences.json")
}

func loadIDEPreferences() idePreferences {
	defaults := idePreferences{MatchCase: true, NerdIcons: !iphoneMode.Load()}
	raw, err := os.ReadFile(idePreferencesPath())
	if err == nil {
		prefs := defaults
		if json.Unmarshal(raw, &prefs) == nil {
			return prefs
		}
	}
	return defaults
}

func (w *idePreferencesWriter) save(prefs idePreferences, revision uint64) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if revision <= w.written {
		return nil
	}
	data, err := json.MarshalIndent(prefs, "", "  ")
	if err != nil {
		return err
	}
	path := idePreferencesPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	if err := config.AtomicWriteFile(path, append(data, '\n'), 0o600); err != nil {
		return err
	}
	w.written = revision
	return nil
}

func (m *Model) saveIDEPreferences() tea.Cmd {
	m.idePreferencesRevision++
	writer, prefs, revision := m.idePreferencesWriter, *m.idePreferences, m.idePreferencesRevision
	return func() tea.Msg {
		return idePreferencesSavedMsg{revision: revision, err: writer.save(prefs, revision)}
	}
}
