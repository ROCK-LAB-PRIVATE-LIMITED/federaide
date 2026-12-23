package tui

import (
	"fmt"
	"io"
	"strings"
	"sync/atomic"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// Only interactive CLI sessions own the terminal palette. OSC 11 also colors
// erased cells and unused rows in inline mode. Paint frames for terminals
// that implement SGR backgrounds but ignore OSC 11.
type screenBackground struct {
	disabled atomic.Bool // Shared with the terminal output writer.
	primary  *primarySurface
	out      io.StringWriter
	sequence atomic.Value
	fill     string
}

func (bg *screenBackground) paintsPrimary() bool {
	return bg != nil && bg.primary != nil && !bg.disabled.Load()
}

func (bg *screenBackground) set(color string) {
	if bg == nil || bg.disabled.Load() {
		return
	}
	r, g, b, ok := parseHexRGB(color)
	if !ok {
		return
	}
	hex := fmt.Sprintf("#%02x%02x%02x", int(r*255), int(g*255), int(b*255))
	seq := ansi.SetBackgroundColor(hex)
	if bg.sequence.Load() == seq {
		return
	}
	bg.sequence.Store(seq)
	bg.fill, _, _ = strings.Cut(lipgloss.NewStyle().Background(lipgloss.Color(hex)).Render(" "), " ")
	bg.apply()
}
func (bg *screenBackground) setEnabled(enabled bool, color string) bool {
	if bg == nil || enabled == !bg.disabled.Load() {
		return false
	}
	if enabled {
		bg.disabled.Store(false)
		bg.set(color)
	} else {
		bg.reset()
		bg.disabled.Store(true)
		bg.sequence.Store("")
		bg.fill = ""
	}
	return true
}

func (bg *screenBackground) apply() {
	if bg != nil && !bg.disabled.Load() {
		if s, ok := bg.sequence.Load().(string); ok && s != "" {
			_, _ = bg.out.WriteString(s)
		}
	}
}
func (bg *screenBackground) reset() {
	if bg != nil && !bg.disabled.Load() && bg.sequence.Load() != nil {
		_, _ = bg.out.WriteString(ansi.ResetStyle + ansi.ResetBackgroundColor)
	}
}
func (bg *screenBackground) paint(view string, width int) string {
	if bg == nil || bg.fill == "" || view == "" || width <= 0 {
		return view
	}
	var out strings.Builder
	for {
		line, rest, more := strings.Cut(view, "\n")
		out.WriteString(bg.fill)
		if strings.Contains(line, "\x1b[") {
			line = strings.ReplaceAll(line, "\x1b[0m", "\x1b[0m"+bg.fill)
			line = strings.ReplaceAll(line, ansi.ResetStyle, ansi.ResetStyle+bg.fill)
			line = strings.ReplaceAll(line, "\x1b[49m", bg.fill)
		}
		out.WriteString(line)
		if pad := width - ansi.StringWidth(line); pad > 0 {
			out.WriteString(strings.Repeat(" ", pad))
		}
		out.WriteString(ansi.ResetStyle)
		if !more {
			break
		}
		out.WriteByte('\n')
		view = rest
	}
	return out.String()
}
