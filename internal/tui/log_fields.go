package tui

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

type logField struct {
	indent, key, paddedKey, value string
	separator                     byte
}

func splitLogField(line string) (logField, bool) {
	trimmed := strings.TrimLeft(line, " \t")
	i := strings.IndexAny(trimmed, "=:")
	// Require whitespace after the delimiter to distinguish field labels from
	// things like URL schemes, timestamps and shell assignments.
	if i <= 0 || i+1 >= len(trimmed) || trimmed[i+1] != ' ' && trimmed[i+1] != '\t' {
		return logField{}, false
	}
	left := trimmed[:i]
	key := strings.TrimRight(left, " \t")
	if key == "" {
		return logField{}, false
	}
	return logField{
		indent:    strings.ReplaceAll(line[:len(line)-len(trimmed)], "\t", "    "),
		key:       key,
		paddedKey: strings.ReplaceAll(left, "\t", "    "),
		value:     strings.TrimLeft(trimmed[i+1:], " \t"),
		separator: trimmed[i],
	}, true
}

func renderLogBody(sty Styles, text string, width int) string {
	keyStyle := lipgloss.NewStyle().Foreground(lipgloss.Color(sty.Palette.Keyword)).Bold(true)
	valueStyle := lipgloss.NewStyle().Foreground(lipgloss.Color(sty.Palette.FgBase))
	plainStyle := lipgloss.NewStyle().Foreground(lipgloss.Color(sty.Palette.FgSubtle)).Width(width)
	var body strings.Builder
	for i, line := range strings.Split(text, "\n") {
		if i > 0 {
			body.WriteByte('\n')
		}
		if field, ok := splitLogField(line); ok {
			body.WriteString(field.render(sty, keyStyle, valueStyle, width))
		} else {
			body.WriteString(linkifyRenderedText(sty, plainStyle.Render(line)))
		}
	}
	return body.String()
}

func (f logField) render(sty Styles, keyStyle, valueStyle lipgloss.Style, width int) string {
	indent := f.indent[:min(len(f.indent), max(0, width-3))]
	available := width - len(indent)
	separator := string(f.separator)
	if f.separator == '=' && available > 2 {
		separator = " ="
	}
	compact := f.key + separator
	padded := f.paddedKey
	if padded == f.key {
		padded = compact
	} else {
		padded += string(f.separator)
	}
	value := linkifyRenderedText(sty, f.value)
	gap := ""
	if f.value != "" {
		gap = " "
	}
	valueWidth := len(gap) + ansi.StringWidth(f.value)
	for _, label := range []string{padded, compact} {
		if ansi.StringWidth(label)+valueWidth <= available {
			return indent + keyStyle.Render(label) + gap + valueStyle.Render(value)
		}
	}

	// Reserve space for the delimiter when wrapping a label wider than the
	// viewport. The value begins on its own indented line.
	label := strings.Split(ansi.Wrap(f.key, max(1, available-len(separator)), ""), "\n")
	label[len(label)-1] += separator
	for i := range label {
		label[i] = indent + keyStyle.Render(label[i])
	}
	if f.value != "" {
		valueIndent := indent + strings.Repeat(" ", min(2, max(0, available-1)))
		for line := range strings.SplitSeq(ansi.Wrap(value, width-len(valueIndent), ""), "\n") {
			label = append(label, valueIndent+valueStyle.Render(line))
		}
	}
	return strings.Join(label, "\n")
}
