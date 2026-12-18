package tui

import (
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/contractor"
)

func (m *Model) handleContractorSettings(command string) tea.Cmd {
	verb, value, _ := strings.Cut(command, " ")
	value = strings.TrimSpace(value)
	settings := config.LoadGlobalSettings()
	switch verb {
	case "", "list":
		result, _ := json.MarshalIndent(config.Contractors(), "", "  ")
		m.appendLog(uiText("contractors_heading"), uiText("contractor_settings_usage")+"\n"+m.orch.Keystore.RedactManagedText(m.orch.Paths.TeamDir(), string(result)))
		return nil
	case "set":
		var profile contractor.Profile
		reader := json.NewDecoder(strings.NewReader(value))
		reader.DisallowUnknownFields()
		if len(value) > 32768 || reader.Decode(&profile) != nil || reader.Decode(new(any)) != io.EOF {
			return m.showToast(toastError, uiText("contractor_settings_invalid_json"))
		}
		if err := profile.Validate(); err != nil {
			return m.showToast(toastError, fmt.Sprintf(uiText("contractor_settings_invalid"), err))
		}
		settings.Contractors = slices.DeleteFunc(settings.Contractors, func(p contractor.Profile) bool { return p.Name == profile.Name })
		settings.Contractors = append(settings.Contractors, profile)
	case "remove":
		old := len(settings.Contractors)
		settings.Contractors = slices.DeleteFunc(settings.Contractors, func(p contractor.Profile) bool { return p.Name == value })
		if len(settings.Contractors) == old {
			return m.showToast(toastError, uiText("contractor_settings_missing"))
		}
	default:
		return m.showToast(toastInfo, uiText("contractor_settings_usage"))
	}
	if err := config.SaveGlobalSettings(settings); err != nil {
		return m.showToast(toastError, fmt.Sprintf(uiText("contractor_settings_save_failed"), err))
	}
	return m.showToast(toastSuccess, uiText("contractor_settings_saved"))
}
