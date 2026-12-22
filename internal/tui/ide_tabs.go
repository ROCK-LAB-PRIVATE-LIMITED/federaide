package tui

import (
	"path/filepath"
	"slices"
	"strings"

	"github.com/charmbracelet/lipgloss"
)

type ideTabLabel struct {
	screen *ideScreen
	label  string
	width  int
}

func (m *Model) ideTabRows(height int) int {
	if len(m.ideScreens) > 1 && height >= 4 {
		return 1
	}
	return 0
}

func (m *Model) ideBodyRows(height int) int {
	return max(0, height-2-m.ideTabRows(height))
}

func (m *Model) ideViewHeight() int {
	return m.height - min(m.activityRows(), max(0, m.height-1))
}

func (m *Model) ideTabs(width int) (tabs []ideTabLabel, leading, trailing bool) {
	count := min(len(m.ideScreens), max(1, width/10))
	if count == 0 {
		return nil, false, false
	}
	active := max(0, slices.Index(m.ideScreens, m.ide))
	start := min(max(0, active-count/2), len(m.ideScreens)-count)
	end := start + count
	leading, trailing = start > 0 && width > 2, end < len(m.ideScreens) && width > 2
	available := width - count + 1
	if leading {
		available--
	}
	if trailing {
		available--
	}
	for _, s := range m.ideScreens[start:end] {
		label := uiText("files_2")
		if path := s.disk.path; path != "" {
			label = filepath.Base(path)
			for _, other := range m.ideScreens {
				if other != s && other.disk.path != "" && filepath.Base(other.disk.path) == label {
					label = filepath.Base(filepath.Dir(path)) + "/" + label
					break
				}
			}
		} else if s.browser != nil {
			label += " · " + filepath.Base(s.browser.dir.path)
		}
		label = strings.ReplaceAll(cleanMCPText(label), "\n", " ")
		if s.buffer != nil && s.buffer.dirty || s.tableDraft != nil {
			label = "• " + label
		} else if s.terminal != nil {
			if finished, _ := s.terminal.status(); !finished {
				label = "▶ " + label
			}
		}
		w := max(1, available/(count-len(tabs)))
		tabs = append(tabs, ideTabLabel{screen: s, label: label, width: w})
		available -= w
	}
	return tabs, leading, trailing
}

func (m *Model) renderIDETabs(width int) string {
	tabs, leading, trailing := m.ideTabs(width)
	p := m.sty.Palette
	active := filledStyle(p.Primary).Foreground(lipgloss.Color(ContrastInk(p.Primary, p.OnPrimary, p.FgBase))).Bold(true)
	inactive := filledStyle(p.BgLessVisible).Foreground(lipgloss.Color(p.FgSubtle))
	var row strings.Builder
	if leading {
		row.WriteString(m.sty.DialogHint.Render("‹"))
	}
	for i, tab := range tabs {
		if i > 0 {
			row.WriteByte(' ')
		}
		padding := ""
		if tab.width > 2 {
			padding = " "
			if tab.screen == m.ide && tab.width >= 5 {
				padding = "▸ "
			}
		}
		available := max(1, tab.width-lipgloss.Width(padding)-1)
		style := inactive
		var text string
		if tab.screen == m.ide {
			style = active
			text = m.rollLine("ide.tab", tab.label, available, false)
		} else {
			text = TruncateANSI(tab.label, available, "…")
		}
		text = padding + text
		row.WriteString(style.Width(tab.width).Render(text))
	}
	if trailing {
		row.WriteString(m.sty.DialogHint.Render("›"))
	}
	return row.String()
}

func (m *Model) ideTabAtColumn(x int) *ideScreen {
	tabs, leading, trailing := m.ideTabs(m.width)
	column := 0
	if leading {
		if x == 0 {
			return m.ideScreens[slices.Index(m.ideScreens, tabs[0].screen)-1]
		}
		column++
	}
	for i, tab := range tabs {
		if i > 0 {
			column++
		}
		if x >= column && x < column+tab.width {
			return tab.screen
		}
		column += tab.width
	}
	if trailing && x == column {
		return m.ideScreens[slices.Index(m.ideScreens, tabs[len(tabs)-1].screen)+1]
	}
	return nil
}
