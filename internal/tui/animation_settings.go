package tui

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/huh"
	"github.com/rock-lab/fedlite/internal/config"
)

type animationParameter struct {
	key, title       string
	value            *int
	minimum, maximum int
	unitless         bool
}

func animationParameters(a *config.AnimationSettings) []animationParameter {
	return []animationParameter{
		{"start_delay_ms", uiText("animation_start_delay"), &a.StartDelayMS, 0, config.MaxAnimationMillis, false},
		{"step_ms", uiText("animation_column_duration"), &a.StepMS, 1, config.MaxAnimationMillis, false},
		{"iphone_step_ms", uiText("animation_iphone_duration"), &a.IPhoneStepMS, 1, config.MaxAnimationMillis, false},
		{"repeat_delay_ms", uiText("animation_pause"), &a.RepeatDelayMS, 0, config.MaxAnimationMillis, false},
		{"composer_pause_ms", uiText("animation_composer_pause"), &a.ComposerPauseMS, 1, config.MaxAnimationMillis, false},
		{"flourish_duration_ms", uiText("animation_flourish_duration"), &a.FlourishDurationMS, 1, config.MaxAnimationMillis, false},
		{"flourish_pause_ms", uiText("animation_flourish_pause"), &a.FlourishPauseMS, 0, config.MaxAnimationMillis, false},
		{"flourish_start_speed", uiText("animation_flourish_start_speed"), &a.FlourishStartSpeed, 1, config.MaxFlourishSpeed, true},
		{"flourish_end_speed", uiText("animation_flourish_end_speed"), &a.FlourishEndSpeed, 1, config.MaxFlourishSpeed, true},
	}
}

func (p animationParameter) parse(raw string) (int, error) {
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || n < p.minimum || n > p.maximum {
		return 0, fmt.Errorf(uiText("enter_a_whole_number_from_d_to"), p.minimum, p.maximum)
	}
	return n, nil
}

func (p animationParameter) displayValue() string {
	if p.unitless {
		return strconv.Itoa(*p.value)
	}
	return fmt.Sprintf(uiText("d_ms"), *p.value)
}

const shortcutDirectionKey = "shortcut_direction"
const flourishCurveKey = "flourish_curve"

func shortcutScrollDirections() []huh.Option[string] {
	return []huh.Option[string]{
		huh.NewOption(uiText("animation_shortcuts_right_to_left"), config.ShortcutScrollRightToLeft),
		huh.NewOption(uiText("animation_shortcuts_left_to_right"), config.ShortcutScrollLeftToRight),
	}
}

func flourishCurves() []huh.Option[string] {
	return []huh.Option[string]{
		huh.NewOption(uiText("animation_flourish_logarithmic"), config.FlourishCurveLogarithmic),
		huh.NewOption(uiText("animation_flourish_linear"), config.FlourishCurveLinear),
	}
}

func (sf *settingsFormState) animationGroup(a config.AnimationSettings, title string) *huh.Group {
	params := animationParameters(&a)
	sf.animationValues = make([]string, len(params))
	fields := make([]huh.Field, 0, len(params)+2)
	for i, p := range params {
		sf.animationValues[i] = strconv.Itoa(*p.value)
		title := p.title
		if !p.unitless {
			title += " (ms)"
		}
		fields = append(fields, huh.NewInput().Title(title).Value(&sf.animationValues[i]).
			Validate(func(raw string) error {
				_, err := p.parse(raw)
				return err
			}))
	}
	sf.shortcutDirection = a.ShortcutDirection
	fields = append(fields, huh.NewSelect[string]().Title(uiText("animation_shortcut_direction")).
		Options(shortcutScrollDirections()...).Value(&sf.shortcutDirection))
	sf.flourishCurve = a.FlourishCurve
	fields = append(fields, huh.NewSelect[string]().Title(uiText("animation_flourish_curve")).
		Options(flourishCurves()...).Value(&sf.flourishCurve))
	return huh.NewGroup(fields...).Title(title)
}

func (sf *settingsFormState) applyAnimationValues(a *config.AnimationSettings) error {
	for i, p := range animationParameters(a) {
		n, err := p.parse(sf.animationValues[i])
		if err != nil {
			return fmt.Errorf("%s: %w", p.key, err)
		}
		*p.value = n
	}
	a.ShortcutDirection = sf.shortcutDirection
	a.FlourishCurve = sf.flourishCurve
	return nil
}

func (m *Model) applyAnimationSettings(a config.AnimationSettings) {
	if m.animation != a {
		m.animation = a
		clear(m.rollingLines)
		m.composerIdleSince = time.Time{}
	}
}

func (m *Model) saveAnimationSettings(gs config.GlobalSettings, message string) tea.Cmd {
	if err := config.SaveGlobalSettings(gs); err != nil {
		return m.showToast(toastError, uiText("save_failed")+err.Error())
	}
	m.applyAnimationSettings(gs.Animation)
	return m.showToast(toastSuccess, message)
}

const animationSettingsUsage = "/animations <key> <value>"

func formatAnimationSettings(a config.AnimationSettings) string {
	var summary strings.Builder
	summary.WriteString(uiText("animation_parameters"))
	for _, p := range animationParameters(&a) {
		fmt.Fprintf(&summary, "\n%s = %s", p.key, p.displayValue())
	}
	fmt.Fprintf(&summary, "\n%s = %s\n%s = %s", shortcutDirectionKey, a.ShortcutDirection, flourishCurveKey, a.FlourishCurve)
	summary.WriteString("\n\n" + animationSettingsUsage)
	return summary.String()
}

func (m *Model) handleAnimationSettings(args []string) tea.Cmd {
	if len(args) > 0 && strings.EqualFold(args[0], "parameters") {
		args = args[1:]
	}
	gs := config.LoadGlobalSettings()
	if len(args) == 0 && !iphoneMode.Load() {
		sf := &settingsFormState{animationOnly: true}
		sf.form = huh.NewForm(sf.animationGroup(gs.Animation, ""))
		return m.openSettingsForm(sf)
	}
	if len(args) == 0 || len(args) == 1 && strings.EqualFold(args[0], "list") {
		m.appendLog(uiText("settings"), formatAnimationSettings(gs.Animation))
		return nil
	}
	if len(args) > 2 {
		return m.showToast(toastError, uiText("usage")+animationSettingsUsage)
	}
	if strings.EqualFold(args[0], shortcutDirectionKey) {
		if len(args) == 1 {
			m.appendLog(uiText("settings"), fmt.Sprintf(uiText("animation_shortcuts_current"), gs.Animation.ShortcutDirection))
			return nil
		}
		direction := strings.ToLower(args[1])
		if direction != config.ShortcutScrollRightToLeft && direction != config.ShortcutScrollLeftToRight {
			return m.showToast(toastError, uiText("animation_shortcuts_invalid"))
		}
		gs.Animation.ShortcutDirection = direction
		return m.saveAnimationSettings(gs, uiText("saved_animation_parameters"))
	}
	if strings.EqualFold(args[0], flourishCurveKey) {
		if len(args) == 1 {
			m.appendLog(uiText("settings"), fmt.Sprintf(uiText("animation_value_and_command"), flourishCurveKey, gs.Animation.FlourishCurve, flourishCurveKey))
			return nil
		}
		curve := strings.ToLower(args[1])
		if curve != config.FlourishCurveLogarithmic && curve != config.FlourishCurveLinear {
			return m.showToast(toastError, uiText("animation_flourish_curve_invalid"))
		}
		gs.Animation.FlourishCurve = curve
		return m.saveAnimationSettings(gs, uiText("saved_animation_parameters"))
	}
	for _, p := range animationParameters(&gs.Animation) {
		if !strings.EqualFold(p.key, args[0]) {
			continue
		}
		if len(args) == 1 {
			m.appendLog(uiText("settings"), fmt.Sprintf(uiText("animation_value_and_command"), p.key, p.displayValue(), p.key))
			return nil
		}
		n, err := p.parse(args[1])
		if err != nil {
			return m.showToast(toastError, p.key+" "+err.Error())
		}
		*p.value = n
		return m.saveAnimationSettings(gs, fmt.Sprintf(uiText("animation_value_updated"), p.key, p.displayValue()))
	}
	return m.showToast(toastError, uiText("unknown_animation_parameter")+args[0])
}
