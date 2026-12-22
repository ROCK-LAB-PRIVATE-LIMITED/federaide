package tui

import (
	"fmt"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

var agentColorPresets = [...]struct{ Name, Hex string }{
	{"Cyan", "#00FFFF"},
	{"Magenta", "#FF00FF"},
	{"Pink", "#FF69B4"},
	{"Purple", "#BD93F9"},
	{"Blue", "#87CEFA"},
	{"Green", "#50FA7B"},
	{"Yellow", "#F1FA8C"},
	{"Gold", "#FFD700"},
	{"Orange", "#FFB86C"},
	{"Red", "#FF5555"},
	{"White", "#F8F8F2"},
}

type rgbColorPicker struct {
	value   string
	preset  int
	rgb     [3]int
	channel int // -1 when choosing a named color
}

func newRGBColorPicker(color string) *rgbColorPicker {
	p := &rgbColorPicker{value: color, rgb: onboardingRGB(color), channel: -1}
	p.findPreset()
	return p
}

func (p *rgbColorPicker) findPreset() {
	p.preset = -1
	for i, preset := range agentColorPresets {
		if strings.EqualFold(p.value, preset.Hex) {
			p.preset = i
			break
		}
	}
}

func (p *rgbColorPicker) stepPreset(delta int) {
	count := len(agentColorPresets)
	index := p.preset + delta
	if p.preset < 0 && delta < 0 {
		index = count - 1
	}
	p.preset = (index + count) % count
	p.value = agentColorPresets[p.preset].Hex
	p.rgb = onboardingRGB(p.value)
}

func (p *rgbColorPicker) adjust(delta int) {
	next := min(255, max(0, p.rgb[p.channel]+delta))
	if p.rgb[p.channel] == next {
		return
	}
	p.rgb[p.channel] = next
	p.value = fmt.Sprintf("#%02X%02X%02X", p.rgb[0], p.rgb[1], p.rgb[2])
	p.findPreset()
}

func onboardingRGB(color string) [3]int {
	if len(color) == 7 && color[0] == '#' {
		if n, err := strconv.ParseUint(color[1:], 16, 24); err == nil {
			return [3]int{int(n >> 16), int(n>>8) & 255, int(n) & 255}
		}
	}
	// Existing agents can use ANSI colors. Seed the sliders with their
	// standard xterm RGB values and retain the original until edited.
	if index, err := strconv.Atoi(color); err == nil && index >= 0 && index < 256 {
		switch {
		case index < 16:
			standard := [...]string{"#000000", "#800000", "#008000", "#808000", "#000080", "#800080", "#008080", "#C0C0C0",
				"#808080", "#FF0000", "#00FF00", "#FFFF00", "#0000FF", "#FF00FF", "#00FFFF", "#FFFFFF"}
			return onboardingRGB(standard[index])
		case index < 232:
			n := index - 16
			levels := [...]int{0, 95, 135, 175, 215, 255}
			return [3]int{levels[n/36], levels[n/6%6], levels[n%6]}
		default:
			gray := 8 + (index-232)*10
			return [3]int{gray, gray, gray}
		}
	}
	return [3]int{0, 255, 255}
}

func (m *Model) handleOnboardingColorKey(key tea.KeyMsg) tea.Cmd {
	o := m.onb
	p := o.colorPicker
	action := key.String()
	switch action {
	case "esc":
		return m.cancelGuidedOnboarding()
	case "ctrl+n", "enter":
		return m.advanceOnboarding(p.value)
	case "ctrl+p", "backspace", "alt+left":
		if o.existingName != "" && !iphoneMode.Load() {
			m.showOnboardingStep(onbStepVoice)
		} else {
			m.showOnboardingStep(onbStepBackstory)
		}
		return nil
	case "tab", "shift+tab":
		if p.channel < 0 {
			p.channel = 0
		} else {
			p.channel = -1
		}
	default:
		if p.channel < 0 {
			switch action {
			case "up", "left":
				p.stepPreset(-1)
			case "down", "right":
				p.stepPreset(1)
			}
		} else {
			p.handleRGBKey(action)
		}
	}
	m.syncLayout()
	return nil
}

func (p *rgbColorPicker) handleRGBKey(action string) {
	switch action {
	case "up":
		p.channel = (p.channel + 2) % 3
	case "down":
		p.channel = (p.channel + 1) % 3
	case "left":
		p.adjust(-8)
	case "right":
		p.adjust(8)
	case "shift+left", "-":
		p.adjust(-1)
	case "shift+right", "+":
		p.adjust(1)
	}
}

func renderOnboardingColor(sty Styles, picker *rgbColorPicker, name string, width, height int) []string {
	ink := lipgloss.NewStyle().Foreground(lipgloss.Color(picker.value))
	label := strings.ReplaceAll(cleanMCPText(picker.value), "\n", "")
	if picker.preset >= 0 {
		label += "  " + agentColorPresets[picker.preset].Name
	}
	preview := ink.Bold(true).Render(strings.ReplaceAll(cleanMCPText(name), "\n", " "))
	rows := []string{TruncateANSI(preview+"  "+sty.DialogHint.Render(label), width, "…")}

	if picker.channel < 0 {
		count := min(len(agentColorPresets), max(1, height-11))
		start := min(max(0, picker.preset-count/2), len(agentColorPresets)-count)
		for i := start; i < start+count; i++ {
			preset := agentColorPresets[i]
			selected := i == picker.preset
			marker := "  "
			if selected {
				marker = "› "
			}
			color := lipgloss.NewStyle().Foreground(lipgloss.Color(preset.Hex)).Bold(selected)
			rows = append(rows, marker+color.Render(preset.Name))
		}
		return rows
	}

	return append(rows, renderRGBSliders(sty, picker, width)...)
}

func renderRGBSliders(sty Styles, picker *rgbColorPicker, width int) []string {
	ink := lipgloss.NewStyle().Foreground(lipgloss.Color(picker.value))
	barWidth := min(12, max(0, width-8))
	var rows []string
	for i, value := range picker.rgb {
		cells := (value*barWidth + 127) / 255
		marker := " "
		if i == picker.channel {
			marker = "›"
		}
		bar := ink.Render(strings.Repeat("━", cells)) +
			sty.DialogHint.Render(strings.Repeat("─", barWidth-cells))
		rows = append(rows, fmt.Sprintf("%s %c %s %3d", marker, "RGB"[i], bar, value))
	}
	return rows
}
