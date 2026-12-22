package tui

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/huh"
	"github.com/charmbracelet/lipgloss"
	"github.com/rock-lab/fedlite/internal/config"
)

type highlightTarget string

const (
	userHighlightTarget  highlightTarget = "user_message_highlight_color"
	agentHighlightTarget highlightTarget = "agent_message_highlight_color"
)

func (t highlightTarget) title() string {
	if t == userHighlightTarget {
		return uiText("user_message_highlight")
	}
	return uiText("agent_response_highlight")
}

func (t highlightTarget) value(gs *config.GlobalSettings) *string {
	if t == userHighlightTarget {
		return &gs.UserMessageHighlightColor
	}
	return &gs.AgentMessageHighlightColor
}

func (t highlightTarget) colorHint() string {
	if t == userHighlightTarget {
		return uiText("choose_off_theme_rgb_or_a_hex")
	}
	return uiText("choose_off_rgb_or_a_hex_color")
}

type highlightChoice struct{ label, color string }

func (t highlightTarget) choices(color, themeSeed string) []highlightChoice {
	choices := []highlightChoice{{uiText("off"), config.HighlightColorOff}}
	if t == userHighlightTarget {
		choices = append(choices, highlightChoice{uiText("highlight_theme"), config.HighlightColorTheme})
	}
	if !strings.HasPrefix(color, "#") {
		color = themeSeed
	}
	return append(choices, highlightChoice{uiText("highlight_rgb_picker") + color, color})
}

func highlightCompletionNodes(t highlightTarget) []cmdNode {
	options := []cmdNode{{Name: config.HighlightColorOff, Desc: uiText("disable_highlight"), AutoGo: true}}
	if t == userHighlightTarget {
		options = append(options, cmdNode{Name: config.HighlightColorTheme, Desc: uiText("use_the_active_theme"), AutoGo: true})
	}
	return append(options,
		cmdNode{Name: "rgb", Desc: uiText("open_the_rgb_picker"), AutoGo: true},
		cmdNode{Name: "<#RRGGBB>", Desc: uiText("use_a_custom_hex_color"), HintOnly: true},
	)
}

func highlightSelectOptions(choices []highlightChoice) []huh.Option[string] {
	options := make([]huh.Option[string], 0, len(choices))
	for _, choice := range choices {
		options = append(options, huh.NewOption(choice.label, choice.color))
	}
	return options
}

func (sf *settingsFormState) highlightSelect(t highlightTarget, seed string) *huh.Select[string] {
	value := sf.highlightValue(t)
	return huh.NewSelect[string]().Title(t.title()).Key(string(t)).
		Description(uiText("enter_edits_rgb_tab_moves")).
		Options(highlightSelectOptions(t.choices(*value, seed))...).Value(value)
}

func (sf *settingsFormState) highlightValue(t highlightTarget) *string {
	if t == userHighlightTarget {
		return &sf.userMessageHighlightColor
	}
	return &sf.agentMessageHighlightColor
}

type highlightEditor struct {
	target  highlightTarget
	choices []highlightChoice
	index   int
	rgb     *rgbColorPicker
	field   *huh.Select[string]
}

func (m *Model) openHighlightEditor(t highlightTarget, current string, editRGB bool, field *huh.Select[string]) {
	editor := &highlightEditor{target: t, choices: t.choices(current, m.sty.Palette.BgLessVisible), field: field}
	for i, choice := range editor.choices {
		if choice.color == current {
			editor.index = i
		}
	}
	if editRGB {
		editor.index = len(editor.choices) - 1
		editor.startRGB()
	}
	m.highlightEditor = editor
	m.overlay = overlayHighlight
	m.compOpen = false
}

func (e *highlightEditor) startRGB() {
	e.rgb = newRGBColorPicker(e.choices[e.index].color)
	e.rgb.channel = 0
}

func (m *Model) editFocusedHighlight() bool {
	if m.settingsForm == nil {
		return false
	}
	field, ok := m.settingsForm.form.GetFocusedField().(*huh.Select[string])
	if !ok || field.GetFiltering() {
		return false
	}
	target := highlightTarget(field.GetKey())
	if target != userHighlightTarget && target != agentHighlightTarget {
		return false
	}
	color, _ := field.GetValue().(string)
	if !strings.HasPrefix(color, "#") {
		return false
	}
	m.openHighlightEditor(target, color, true, field)
	return true
}

func (m *Model) closeHighlightEditor() {
	editor := m.highlightEditor
	m.highlightEditor = nil
	m.overlay = overlayNone
	if editor.field != nil {
		m.overlay = overlaySettingsForm
	}
}

func (m *Model) saveHighlightChoice(color string) tea.Cmd {
	editor := m.highlightEditor
	m.closeHighlightEditor()
	if editor.field != nil {
		color, _ = config.NormalizeHighlightColor(color, editor.target == userHighlightTarget)
		*m.settingsForm.highlightValue(editor.target) = color
		editor.field.Options(highlightSelectOptions(editor.target.choices(color, m.sty.Palette.BgLessVisible))...)
		_, cmd := m.updateActiveHuhForm(huh.NextField())
		return cmd
	}
	message, ok := applyGlobalSettingKV(string(editor.target), color, m.orch.Keystore)
	if !ok {
		return m.showToast(toastError, message)
	}
	m.applyChatAppearance(config.LoadGlobalSettings())
	m.syncLayout()
	return m.showToast(toastSuccess, message)
}

func (m *Model) handleHighlightKey(key tea.KeyMsg) tea.Cmd {
	e := m.highlightEditor
	action := key.String()
	if e.rgb != nil {
		switch action {
		case "esc":
			if e.field != nil {
				m.closeHighlightEditor()
			} else {
				e.rgb = nil
			}
		case "enter":
			return m.saveHighlightChoice(e.rgb.value)
		default:
			e.rgb.handleRGBKey(action)
		}
		return nil
	}
	switch action {
	case "esc":
		m.closeHighlightEditor()
	case "up":
		e.index = (e.index + len(e.choices) - 1) % len(e.choices)
	case "down":
		e.index = (e.index + 1) % len(e.choices)
	case "enter":
		choice := e.choices[e.index]
		if strings.HasPrefix(choice.color, "#") {
			e.startRGB()
		} else {
			return m.saveHighlightChoice(choice.color)
		}
	}
	return nil
}

func (m *Model) renderHighlightEditor(w, h int) string {
	e := m.highlightEditor
	style := m.sty.DialogBox
	if iphoneMode.Load() || w < 28 || h < 12 {
		style = style.Border(lipgloss.Border{}).Padding(0)
	}
	box, width := fullWidthDialog(style, w)
	rows := []string{m.sty.DialogTitle.Render(TruncateANSI(e.target.title(), width, "…"))}
	hint := uiText("select_enter_apply_esc_close")
	if e.rgb != nil {
		preview, _ := messageHighlightStyle(m.sty.Palette, e.rgb.value)
		rows = append(rows, preview.Padding(0, 1).Render(uiText("preview"))+" "+m.sty.DialogHint.Render(e.rgb.value))
		rows = append(rows, renderRGBSliders(m.sty, e.rgb, width)...)
		hint = uiText("channel_adjust_fine_enter_apply")
	} else {
		for i, choice := range e.choices {
			line := "  " + choice.label
			if i == e.index {
				line = m.sty.DialogTitle.Render("› " + choice.label)
			}
			rows = append(rows, line)
		}
	}
	rows = append(rows, m.sty.DialogHint.Width(max(1, width)).Render(hint))
	body := box.Render(strings.Join(rows, "\n"))
	return lipgloss.Place(w, h, lipgloss.Center, lipgloss.Center, body)
}
