/*
 * FEDERaiDE-Lite is a TUI agent harness that runs (almost) everywhere.
 * Copyright (C) 2026-2027  ROCK LAB PRIVATE LIMITED
 *
 * This program is free software: you can redistribute it and/or modify
 * it under the terms of the GNU Affero General Public License as published
 * by the Free Software Foundation, either version 3 of the License, or
 * (at your option) any later version.
 *
 * This program is distributed in the hope that it will be useful,
 * but WITHOUT ANY WARRANTY; without even the implied warranty of
 * MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
 * GNU Affero General Public License for more details.
 *
 * You should have received a copy of the GNU Affero General Public License
 * along with this program.  If not, see <https://www.gnu.org/licenses/>.
 */

package tui

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/doug/termtex"
)

var (
	// Single-pass inline markdown matcher: backticks are matched FIRST so inner symbols are never mangled.
	inlineSpanRe = regexp.MustCompile(
		"`([^`\\n]+)`" +
			`|\\\(([^\n]+?)\\\)` +
			`|\$([^\s$\n][^$\n]*?[^\s$\n]|[^\s$\n])\$` +
			`|\[([^\]]+)\]\(([^)]+)\)` +
			`|(https?://[^\s<>"'` + "`" + `]+)` +
			`|\*\*\*([^\*\n]+)\*\*\*` +
			`|\*\*([^\*\n]+)\*\*` +
			`|~~([^~\n]+)~~` +
			`|\*([^\*\n]+)\*` +
			`|(?i:<u>)([^\n]+?)(?i:</u>)` +
			`|\b___([^_\n]+)___\b` +
			`|\b__([^_\n]+)__\b` +
			`|\b_([^_\n]+)_\b`,
	)

	orderedListRe = regexp.MustCompile(`^(\s*)(\d+)\.\s+(.*)$`)
	tableCellANSI = regexp.MustCompile(`\x1b\[[0-9;:]*m|\x1b\]8;[^\x07\x1b]*(?:\x07|\x1b\\)`)
	tableSepRe    = regexp.MustCompile(`^\|?\s*:?-{2,}:?\s*(\|\s*:?-{2,}:?\s*)+\|?$`)
	bareLatexRe   = regexp.MustCompile(`\\(?:frac|sqrt|begin|int|sum|nabla|partial|mathbf|times|cdot|det)\b`)

	// Consume quoted text and escape sequences whole, before looking for punctuation.
	// Keep the scan local to the visible span, including for very long IDE lines.
	syntaxToken = regexp.MustCompile(
		`\x1b\[[0-9;:]*m|"(?:\\.|[^"\\])*"?|'(?:\\.|[^'\\])*'?|` + "`[^`]*`?" +
			`|/\*.*?(?:\*/|$)|//|--|#` +
			`|0[xX][0-9a-fA-F_]+|0[bB][01_]+|0[oO][0-7_]+|[0-9][0-9_]*(?:\.[0-9_]+)?(?:[eE][+-]?[0-9_]+)?` +
			`|[@$\pL_][$\pL\pM\pN_]*|[+*=!<>%&|^~?:-]+|[^\s]`)
)

// Render external text as text rather than letting it change the terminal
// state behind the renderer. Apply theme styles and links after this step.
func safeChatText(text string) string {
	isControl := func(r rune) bool {
		return r != '\n' && r != '\t' && unicode.IsControl(r)
	}
	if strings.IndexFunc(text, func(r rune) bool { return r == unicode.ReplacementChar || isControl(r) }) < 0 {
		return text
	}
	text = ansi.Strip(text)
	text = strings.ReplaceAll(text, "\r\n", "\n")
	return strings.Map(func(r rune) rune {
		if r == '\r' {
			return '\n'
		}
		if isControl(r) {
			return -1
		}
		return r
	}, text)
}

func RenderMarkdown(sty Styles, content string, width int) string {
	return renderMarkdownInternal(sty, content, width, false)
}

func RenderQuietMarkdown(sty Styles, content string, width int) string {
	return renderMarkdownInternal(sty, content, width, true)
}

func renderLatexBlock(sty Styles, expr string, width int, quiet bool) string {
	clean := strings.TrimSpace(expr)
	if clean == "" {
		return ""
	}
	out, err := termtex.Render(clean, termtex.Style{
		Width: maxInt(24, width-6),
	})
	if err != nil || strings.TrimSpace(out) == "" {
		out = clean
	}
	st := lipgloss.NewStyle().Foreground(lipgloss.Color(sty.Palette.Accent))
	if quiet {
		st = lipgloss.NewStyle().Foreground(lipgloss.Color(sty.Palette.FgMoreSubtle))
	}
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	for i, l := range lines {
		lines[i] = "  " + st.Render(l)
	}
	return strings.Join(lines, "\n")
}

func renderInlineLatex(expr string) string {
	clean := strings.TrimSpace(expr)
	if clean == "" {
		return ""
	}
	out, err := termtex.Render(clean, termtex.Style{
		Inline: true,
	})
	if err != nil || strings.TrimSpace(out) == "" {
		return clean
	}
	return strings.TrimSpace(out)
}

func renderMarkdownInternal(sty Styles, content string, width int, quiet bool) string {
	if width < 16 {
		width = 16
	}
	lines := strings.Split(safeChatText(content), "\n")

	var blocks []string
	inFence := false
	fenceLang := ""
	var fenceBuf []string

	inMath := false
	mathEnd := ""
	var mathBuf []string

	for i := 0; i < len(lines); i++ {
		line := lines[i]
		trimmed := strings.TrimSpace(line)

		// Fenced code blocks
		if strings.HasPrefix(trimmed, "```") {
			if !inFence {
				inFence = true
				fenceLang = strings.TrimSpace(strings.TrimPrefix(trimmed, "```"))
				fenceBuf = nil
			} else {
				inFence = false
				blocks = append(blocks, renderFencedCode(sty, fenceLang, strings.Join(fenceBuf, "\n"), width, quiet))
				fenceLang = ""
				fenceBuf = nil
			}
			continue
		}
		if inFence {
			fenceBuf = append(fenceBuf, line)
			continue
		}

		// Multi-line block math: \[ ... \] or $$ ... $$
		if !inMath && (trimmed == `\[` || trimmed == `$$`) {
			inMath = true
			if trimmed == `\[` {
				mathEnd = `\]`
			} else {
				mathEnd = `$$`
			}
			mathBuf = nil
			continue
		}
		if inMath {
			if trimmed == mathEnd {
				inMath = false
				blocks = append(blocks, renderLatexBlock(sty, strings.Join(mathBuf, "\n"), width, quiet))
				mathBuf = nil
				continue
			}
			mathBuf = append(mathBuf, trimmed)
			continue
		}
		if strings.HasPrefix(trimmed, `\[`) && strings.HasSuffix(trimmed, `\]`) && len(trimmed) > 4 {
			expr := strings.TrimSuffix(strings.TrimPrefix(trimmed, `\[`), `\]`)
			blocks = append(blocks, renderLatexBlock(sty, expr, width, quiet))
			continue
		}
		if strings.HasPrefix(trimmed, `$$`) && strings.HasSuffix(trimmed, `$$`) && len(trimmed) > 4 {
			expr := strings.TrimSuffix(strings.TrimPrefix(trimmed, `$$`), `$$`)
			blocks = append(blocks, renderLatexBlock(sty, expr, width, quiet))
			continue
		}

		// Markdown Tables
		if i+1 < len(lines) && isTableRow(line) && isTableSeparator(lines[i+1]) {
			var tblLines []string
			for i < len(lines) && isTableRow(lines[i]) {
				tblLines = append(tblLines, lines[i])
				i++
			}
			i--
			blocks = append(blocks, renderMarkdownTable(sty, tblLines, width, quiet))
			continue
		}

		// Horizontal rule
		if trimmed == "---" || trimmed == "***" || trimmed == "___" {
			blocks = append(blocks, sty.Divider.Render(strings.Repeat("─", maxInt(4, width))))
			continue
		}

		// Headings H1..H6
		if strings.HasPrefix(trimmed, "#") {
			level := 0
			for level < len(trimmed) && trimmed[level] == '#' {
				level++
			}
			if level >= 1 && level <= 6 && (level == len(trimmed) || trimmed[level] == ' ') {
				txt := strings.TrimSpace(trimmed[level:])
				headingStyles := sty
				if level == 1 && !quiet {
					headingStyles.Palette.BgBase = sty.Palette.Primary
					if ink, ok := sty.H1Badge.GetForeground().(lipgloss.Color); ok {
						headingStyles.Palette.FgBase = string(ink)
					}
				}
				renderedTxt := renderInlineSpans(headingStyles, txt, quiet)
				if quiet {
					blocks = append(blocks, lipgloss.NewStyle().Foreground(lipgloss.Color(sty.Palette.FgMoreSubtle)).Bold(true).Width(width).Render(renderedTxt))
					continue
				}
				switch level {
				case 1:
					if lipgloss.Width(renderedTxt)+2 > width {
						blocks = append(blocks, sty.H1Badge.Width(width).Render(renderedTxt))
					} else {
						blocks = append(blocks, sty.H1Badge.Render(renderedTxt))
					}
				case 2:
					h2 := sty.H2Style.Render(renderedTxt)
					ruleW := minInt(lipgloss.Width(h2)+2, width)
					if lipgloss.Width(renderedTxt) > width {
						h2 = sty.H2Style.Width(width).Render(renderedTxt)
						ruleW = width
					}
					blocks = append(blocks, h2+"\n"+sty.Divider.Render(strings.Repeat("─", ruleW)))
				case 3:
					if lipgloss.Width(renderedTxt) > width {
						blocks = append(blocks, sty.H3Style.Width(width).Render(renderedTxt))
					} else {
						blocks = append(blocks, sty.H3Style.Render(renderedTxt))
					}
				case 4:
					h4St := lipgloss.NewStyle().Foreground(lipgloss.Color(sty.Palette.Accent)).Bold(true)
					if lipgloss.Width(renderedTxt) > width {
						h4St = h4St.Width(width)
					}
					blocks = append(blocks, h4St.Render(renderedTxt))
				default:
					h5St := lipgloss.NewStyle().Foreground(lipgloss.Color(sty.Palette.FgSubtle)).Bold(true).Italic(true)
					if lipgloss.Width(renderedTxt) > width {
						h5St = h5St.Width(width)
					}
					blocks = append(blocks, h5St.Render(renderedTxt))
				}
				continue
			}
		}

		// Blockquote
		if strings.HasPrefix(trimmed, ">") && (len(trimmed) == 1 || trimmed[1] == ' ') {
			txt := strings.TrimSpace(strings.TrimPrefix(trimmed, ">"))
			styled := renderInlineSpans(sty, txt, quiet)
			wrapped := lipgloss.NewStyle().Width(maxInt(10, width-3)).Foreground(lipgloss.Color(sty.Palette.FgSubtle)).Italic(true).Render(styled)
			wLines := strings.Split(wrapped, "\n")
			bar := sty.QuoteBar.Render("│ ")
			for j, wl := range wLines {
				wLines[j] = bar + wl
			}
			blocks = append(blocks, strings.Join(wLines, "\n"))
			continue
		}

		// Unordered & Task Lists
		if strings.HasPrefix(trimmed, "- ") || strings.HasPrefix(trimmed, "* ") {
			indent := len(line) - len(strings.TrimLeft(line, " "))
			itemText := strings.TrimSpace(trimmed[2:])
			bullet := lipgloss.NewStyle().Foreground(lipgloss.Color(sty.Palette.Accent)).Render("• ")
			if strings.HasPrefix(itemText, "[x] ") || strings.HasPrefix(itemText, "[X] ") {
				bullet = lipgloss.NewStyle().Foreground(lipgloss.Color(sty.Palette.Success)).Bold(true).Render("✓ ")
				itemText = strings.TrimSpace(itemText[4:])
			} else if strings.HasPrefix(itemText, "[ ] ") {
				bullet = lipgloss.NewStyle().Foreground(lipgloss.Color(sty.Palette.FgMostSubtle)).Render("☐ ")
				itemText = strings.TrimSpace(itemText[4:])
			} else if quiet {
				bullet = lipgloss.NewStyle().Foreground(lipgloss.Color(sty.Palette.FgMostSubtle)).Render("• ")
			}
			pad := strings.Repeat(" ", minInt(indent, 8))
			bodyW := maxInt(10, width-len(pad)-2)
			fg := sty.Palette.FgBase
			if quiet {
				fg = sty.Palette.FgMoreSubtle
			}
			rendered := lipgloss.NewStyle().Width(bodyW).Foreground(lipgloss.Color(fg)).Render(renderInlineSpans(sty, itemText, quiet))
			rLines := strings.Split(rendered, "\n")
			for j, rl := range rLines {
				if j == 0 {
					rLines[j] = pad + bullet + rl
				} else {
					rLines[j] = pad + "  " + rl
				}
			}
			blocks = append(blocks, strings.Join(rLines, "\n"))
			continue
		}

		// Ordered Lists
		if m := orderedListRe.FindStringSubmatch(line); len(m) == 4 {
			pad := strings.Repeat(" ", minInt(len(m[1]), 8))
			numStr := m[2] + ". "
			numStyled := lipgloss.NewStyle().Foreground(lipgloss.Color(sty.Palette.Accent)).Bold(true).Render(numStr)
			if quiet {
				numStyled = lipgloss.NewStyle().Foreground(lipgloss.Color(sty.Palette.FgMoreSubtle)).Render(numStr)
			}
			bodyW := maxInt(10, width-len(pad)-len(numStr))
			fg := sty.Palette.FgBase
			if quiet {
				fg = sty.Palette.FgMoreSubtle
			}
			rendered := lipgloss.NewStyle().Width(bodyW).Foreground(lipgloss.Color(fg)).Render(renderInlineSpans(sty, m[3], quiet))
			rLines := strings.Split(rendered, "\n")
			contPad := pad + strings.Repeat(" ", len(numStr))
			for j, rl := range rLines {
				if j == 0 {
					rLines[j] = pad + numStyled + rl
				} else {
					rLines[j] = contPad + rl
				}
			}
			blocks = append(blocks, strings.Join(rLines, "\n"))
			continue
		}

		if trimmed == "" {
			blocks = append(blocks, "")
			continue
		}

		// Bare LaTeX equation line (if LLM omitted \[ ... \] around \frac, \begin{bmatrix}, etc.)
		if !strings.Contains(trimmed, "`") && bareLatexRe.MatchString(trimmed) && !strings.Contains(trimmed, `\)`) && !strings.Contains(trimmed, "$") && len(strings.Fields(trimmed)) <= 18 {
			blocks = append(blocks, renderLatexBlock(sty, trimmed, width, quiet))
			continue
		}

		fg := sty.Palette.FgBase
		if quiet {
			fg = sty.Palette.FgMoreSubtle
		}
		rendered := lipgloss.NewStyle().Width(width).Foreground(lipgloss.Color(fg)).Render(renderInlineSpans(sty, line, quiet))
		blocks = append(blocks, rendered)
	}

	if inFence && len(fenceBuf) > 0 {
		blocks = append(blocks, renderFencedCode(sty, fenceLang, strings.Join(fenceBuf, "\n"), width, quiet))
	}
	if inMath && len(mathBuf) > 0 {
		blocks = append(blocks, renderLatexBlock(sty, strings.Join(mathBuf, "\n"), width, quiet))
	}

	return strings.Join(blocks, "\n")
}

func renderInlineSpans(sty Styles, line string, quiet bool) string {
	baseFg := sty.Palette.FgBase
	if quiet {
		baseFg = sty.Palette.FgMoreSubtle
	}
	baseSt := lipgloss.NewStyle().Foreground(lipgloss.Color(baseFg))
	codeSt := lipgloss.NewStyle().Foreground(lipgloss.Color(sty.Palette.Attention))
	if quiet {
		codeSt = lipgloss.NewStyle().Foreground(lipgloss.Color(sty.Palette.FgSubtle))
	}
	mathSt := lipgloss.NewStyle().Foreground(lipgloss.Color(sty.Palette.Accent))
	emphasisColor := func(color, fallback string) lipgloss.Color {
		if color == "" {
			color = fallback
		}
		if color == "" || strings.EqualFold(color, sty.Palette.BgBase) {
			color = baseFg
		}
		return lipgloss.Color(color)
	}
	boldColor := emphasisColor(sty.Palette.BoldColor, sty.Palette.Primary)
	italicColor := emphasisColor(sty.Palette.ItalicColor, sty.Palette.Secondary)
	boldSt := lipgloss.NewStyle().Foreground(boldColor).Bold(true)
	italicSt := lipgloss.NewStyle().Foreground(italicColor).Italic(true)
	boldItalicSt := boldSt.Italic(true)
	underlineSt := lipgloss.NewStyle().Foreground(emphasisColor(sty.Palette.UnderlineColor, sty.Palette.Accent)).Underline(true)
	strikeSt := lipgloss.NewStyle().Foreground(lipgloss.Color(sty.Palette.FgMostSubtle)).Strikethrough(true)

	matches := inlineSpanRe.FindAllStringSubmatchIndex(line, -1)
	if len(matches) == 0 {
		return line
	}

	var b strings.Builder
	cursor := 0
	for _, m := range matches {
		if m[0] > cursor {
			b.WriteString(baseSt.Render(line[cursor:m[0]]))
		}
		switch {
		case m[2] >= 0: // `code`
			b.WriteString(codeSt.Render("`" + line[m[2]:m[3]] + "`"))
		case m[4] >= 0: // \( ... \)
			b.WriteString(mathSt.Render(renderInlineLatex(line[m[4]:m[5]])))
		case m[6] >= 0: // $ ... $
			b.WriteString(mathSt.Render(renderInlineLatex(line[m[6]:m[7]])))
		case m[8] >= 0: // [label](url)
			lbl := line[m[8]:m[9]]
			u := strings.TrimSpace(line[m[10]:m[11]])
			if quiet {
				b.WriteString(osc8Link(u, baseSt.Render(lbl+" ("+u+")")))
			} else {
				lblRendered := lipgloss.NewStyle().Foreground(lipgloss.Color(sty.Palette.Success)).Bold(true).Render(lbl)
				b.WriteString(osc8Link(u, lblRendered))
				b.WriteByte(' ')
				b.WriteString(osc8Link(u, sty.LinkStyle.Render(u)))
			}
		case m[12] >= 0: // bare http(s)://... URL
			u, trail := trimTrailingURLPunct(line[m[12]:m[13]])
			if _, ok := isSafeHTTPURL(u); ok {
				if quiet {
					b.WriteString(osc8Link(u, baseSt.Render(u)))
				} else {
					b.WriteString(osc8Link(u, sty.LinkStyle.Render(u)))
				}
				if trail != "" {
					b.WriteString(baseSt.Render(trail))
				}
			} else {
				b.WriteString(baseSt.Render(line[m[12]:m[13]]))
			}
		case m[14] >= 0: // ***bold italic***
			b.WriteString(boldItalicSt.Render(line[m[14]:m[15]]))
		case m[16] >= 0: // **bold**
			b.WriteString(boldSt.Render(line[m[16]:m[17]]))
		case m[18] >= 0: // ~~strike~~
			b.WriteString(strikeSt.Render(line[m[18]:m[19]]))
		case m[20] >= 0: // *italic*
			b.WriteString(italicSt.Render(line[m[20]:m[21]]))
		case m[22] >= 0: // <u>underline</u>
			b.WriteString(underlineSt.Render(line[m[22]:m[23]]))
		case m[24] >= 0: // ___bold italic___
			b.WriteString(boldItalicSt.Render(line[m[24]:m[25]]))
		case m[26] >= 0: // __bold__
			b.WriteString(boldSt.Render(line[m[26]:m[27]]))
		case m[28] >= 0: // _italic_
			b.WriteString(italicSt.Render(line[m[28]:m[29]]))
		}
		cursor = m[1]
	}
	if cursor < len(line) {
		b.WriteString(baseSt.Render(line[cursor:]))
	}
	return b.String()
}

// --- Markdown Table Renderer ---

func isTableRow(line string) bool {
	t := strings.TrimSpace(line)
	return strings.HasPrefix(t, "|") && strings.Count(t, "|") >= 2
}

func isTableSeparator(line string) bool {
	return tableSepRe.MatchString(strings.TrimSpace(line))
}

func splitTableCells(line string) []string {
	t := strings.TrimSpace(line)
	t = strings.TrimPrefix(t, "|")
	t = strings.TrimSuffix(t, "|")
	raw := strings.Split(t, "|")
	cells := make([]string, len(raw))
	for i, c := range raw {
		cells[i] = strings.TrimSpace(strings.ReplaceAll(c, "\t", " "))
	}
	return cells
}

func renderMarkdownTable(sty Styles, lines []string, maxWidth int, quiet bool) string {
	if len(lines) < 2 {
		return strings.Join(lines, "\n")
	}
	headers := splitTableCells(lines[0])
	seps := splitTableCells(lines[1])
	numCols := len(headers)
	if numCols == 0 {
		return ""
	}

	aligns := make([]string, numCols)
	for c := 0; c < numCols; c++ {
		if c < len(seps) {
			s := strings.TrimSpace(seps[c])
			left := strings.HasPrefix(s, ":")
			right := strings.HasSuffix(s, ":")
			switch {
			case left && right:
				aligns[c] = "center"
			case right:
				aligns[c] = "right"
			default:
				aligns[c] = "left"
			}
		} else {
			aligns[c] = "left"
		}
	}

	var rows [][]string
	for _, ln := range lines[2:] {
		cells := splitTableCells(ln)
		row := make([]string, numCols)
		for c := 0; c < numCols; c++ {
			if c < len(cells) {
				row[c] = renderInlineSpans(sty, cells[c], quiet)
			}
		}
		rows = append(rows, row)
	}

	renderedHeaders := make([]string, numCols)
	colWidths := make([]int, numCols)
	hdrSt := lipgloss.NewStyle().Foreground(lipgloss.Color(sty.Palette.Accent)).Bold(true)
	if quiet {
		hdrSt = lipgloss.NewStyle().Foreground(lipgloss.Color(sty.Palette.FgMoreSubtle)).Bold(true)
	}
	for c := 0; c < numCols; c++ {
		renderedHeaders[c] = hdrSt.Render(renderInlineSpans(sty, headers[c], quiet))
		colWidths[c] = lipgloss.Width(renderedHeaders[c])
		for _, r := range rows {
			if w := lipgloss.Width(r[c]); w > colWidths[c] {
				colWidths[c] = w
			}
		}
		if colWidths[c] < 3 {
			colWidths[c] = 3
		}
	}

	// Keep at least two terminal cells per column for wide characters.
	padding := 1
	if maxWidth < 5*numCols+1 {
		padding = 0
	}
	available := maxWidth - (2*padding+1)*numCols - 1
	if available < 2*numCols {
		return renderStackedMarkdownTable(renderedHeaders, rows, maxWidth)
	}
	fitTableColumns(colWidths, available)

	bSt := sty.Divider
	drawRule := func(left, mid, right string) string {
		segs := make([]string, numCols)
		for c, w := range colWidths {
			segs[c] = strings.Repeat("─", w+2*padding)
		}
		return bSt.Render(left + strings.Join(segs, mid) + right)
	}
	padCell := func(s string, w int, align string) string {
		sw := lipgloss.Width(s)
		gap := maxInt(0, w-sw)
		switch align {
		case "right":
			return strings.Repeat(" ", gap) + s
		case "center":
			l := gap / 2
			r := gap - l
			return strings.Repeat(" ", l) + s + strings.Repeat(" ", r)
		default:
			return s + strings.Repeat(" ", gap)
		}
	}
	drawRow := func(cells []string) string {
		cellLines := make([][]string, numCols)
		height := 1
		for c, cell := range cells {
			cellLines[c] = wrapTableCell(cell, colWidths[c])
			height = max(height, len(cellLines[c]))
		}
		var sb strings.Builder
		border := bSt.Render("│")
		space := strings.Repeat(" ", padding)
		for line := 0; line < height; line++ {
			if line > 0 {
				sb.WriteByte('\n')
			}
			sb.WriteString(border)
			for c, wrapped := range cellLines {
				text := ""
				if line < len(wrapped) {
					text = wrapped[line]
				}
				sb.WriteString(space)
				sb.WriteString(padCell(text, colWidths[c], aligns[c]))
				sb.WriteString(space)
				sb.WriteString(border)
			}
		}
		return sb.String()
	}

	var out []string
	out = append(out, drawRule("┌", "┬", "┐"))
	out = append(out, drawRow(renderedHeaders))
	out = append(out, drawRule("├", "┼", "┤"))
	for _, r := range rows {
		out = append(out, drawRow(r))
	}
	out = append(out, drawRule("└", "┴", "┘"))
	return strings.Join(out, "\n")
}

// Keep short columns at their natural widths and share the remaining space
// between long columns.
func fitTableColumns(widths []int, available int) {
	low, high := 2, min(available, slices.Max(widths))
	for low < high {
		mid := low + (high-low+1)/2
		total := 0
		for _, width := range widths {
			total += min(width, mid)
		}
		if total <= available {
			low = mid
		} else {
			high = mid - 1
		}
	}
	for _, width := range widths {
		available -= min(width, low)
	}
	for i, width := range widths {
		widths[i] = min(width, low)
		if available > 0 && width > low {
			widths[i]++
			available--
		}
	}
}

// Closing and reopening styles at line breaks keeps cell padding and the
// neighboring cells outside the original style or hyperlink.
func wrapTableCell(cell string, width int) []string {
	if !strings.Contains(cell, "\n") && lipgloss.Width(cell) <= width {
		return []string{cell}
	}
	lines := strings.Split(ansi.Wrap(cell, width, ""), "\n")
	if len(lines) == 1 || !strings.Contains(cell, "\x1b") {
		return lines
	}
	var style, link string
	for i, line := range lines {
		prefix := style + link
		for _, seq := range tableCellANSI.FindAllString(line, -1) {
			switch {
			case seq == ansi.ResetStyle || seq == "\x1b[0m":
				style = ""
			case strings.HasPrefix(seq, "\x1b["):
				style += seq
			case seq == ansi.ResetHyperlink():
				link = ""
			default:
				link = seq
			}
		}
		var suffix string
		if link != "" {
			suffix += ansi.ResetHyperlink()
		}
		if style != "" {
			suffix += ansi.ResetStyle
		}
		lines[i] = prefix + line + suffix
	}
	return lines
}

// When the terminal cannot fit even an unpadded grid, keep each row together
// and show its column headings above its values.
func renderStackedMarkdownTable(headers []string, rows [][]string, width int) string {
	var out []string
	if len(rows) == 0 {
		for _, header := range headers {
			out = append(out, wrapTableCell(header, width)...)
		}
	}
	for i, row := range rows {
		if i > 0 {
			out = append(out, "")
		}
		for c, cell := range row {
			out = append(out, wrapTableCell(headers[c], width)...)
			out = append(out, wrapTableCell(cell, width)...)
		}
	}
	return strings.Join(out, "\n")
}

// --- Code Blocks & Diffs ---

func wrapPlainLine(s string, maxW int) []string {
	s = strings.ReplaceAll(s, "\t", "    ")
	if maxW <= 4 || lipgloss.Width(s) <= maxW {
		return []string{s}
	}
	var out []string
	var cur strings.Builder
	w := 0
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		rw := lipgloss.Width(string(r))
		if w+rw > maxW && cur.Len() > 0 {
			out = append(out, cur.String())
			cur.Reset()
			w = 0
		}
		cur.WriteRune(r)
		w += rw
		i += size
	}
	if cur.Len() > 0 || len(out) == 0 {
		out = append(out, cur.String())
	}
	return out
}

func renderFencedCode(sty Styles, lang, code string, width int, quiet bool) string {
	codeW := maxInt(16, width-3)
	gutter := lipgloss.NewStyle().Foreground(lipgloss.Color(sty.Palette.Primary)).Render("│ ")
	if quiet {
		gutter = lipgloss.NewStyle().Foreground(lipgloss.Color(sty.Palette.Separator)).Render("│ ")
	}

	var out []string
	if lang != "" && !quiet {
		label := " " + strings.ToLower(lang) + " "
		ruleLen := maxInt(2, codeW-len(label)-2)
		hdr := lipgloss.NewStyle().Foreground(lipgloss.Color(sty.Palette.Accent)).Bold(true).Render(label) +
			sty.Divider.Render(strings.Repeat("─", ruleLen))
		out = append(out, gutter+hdr)
	}

	for _, rawLine := range strings.Split(code, "\n") {
		for _, seg := range wrapPlainLine(rawLine, codeW) {
			out = append(out, gutter+highlightCodeLine(sty, seg, quiet, lang))
		}
	}
	return strings.Join(out, "\n")
}

func highlightCodeLine(sty Styles, line string, quiet bool, lang string) string {
	line = strings.ReplaceAll(line, "\t", "    ")
	if quiet || line == "" {
		return lipgloss.NewStyle().Foreground(lipgloss.Color(sty.Palette.FgMoreSubtle)).Render(line)
	}
	var b strings.Builder
	styleCodeTokens(sty, line, lang, func(style lipgloss.Style, text string) {
		b.WriteString(style.Render(text))
	})
	return b.String()
}

func styleCodeTokens(sty Styles, line, lang string, emit func(lipgloss.Style, string)) {
	p := sty.Palette
	paint := func(color string) lipgloss.Style { return lipgloss.NewStyle().Foreground(lipgloss.Color(color)) }
	hash, slash, dash := true, true, false
	switch strings.ToLower(strings.TrimPrefix(lang, ".")) {
	case "python", "py", "sh", "bash", "zsh", "rb", "yaml", "yml", "toml", "r":
		slash = false
	case "sql", "lua", "hs":
		hash, slash, dash = false, false, true
	case "go", "rs", "c", "cpp", "h", "hpp", "cs", "java", "js",
		"ts", "tsx", "jsx", "javascript", "typescript", "css", "scss", "html", "swift",
		"kt":
		hash = false
	}
	var plain lipgloss.Style
	prev := ""
	for len(line) > 0 {
		at := syntaxToken.FindStringIndex(line)
		if at == nil {
			emit(plain, line)
			break
		}
		if at[0] > 0 {
			emit(plain, line[:at[0]])
		}
		tok := line[at[0]:at[1]]
		line = line[at[1]:]
		if tok[0] == 27 {
			emit(plain, tok)
			continue
		}
		if hash && tok == "#" || slash && tok == "//" || dash && tok == "--" {
			emit(paint(p.FgMostSubtle).Italic(true), tok+line)
			break
		}
		next := strings.TrimLeft(line, " ")
		first, _ := utf8.DecodeRuneInString(tok)
		style := paint(p.FgBase)
		switch {
		case strings.HasPrefix(tok, "/*"):
			style = paint(p.FgMostSubtle).Italic(true)
		case first == '"' || first == '\'' || first == '`':
			if strings.HasPrefix(next, ":") {
				style = paint(p.Accent)
			} else {
				style = paint(p.Success)
			}
		case first >= '0' && first <= '9':
			style = paint(p.Attention)
		case first == '@' || first == '$':
			style = paint(p.Secondary)
		case unicode.IsLetter(first) || first == '_':
			switch tok {
			case "true", "false", "True", "False", "null", "nil", "None", "undefined", "NaN", "this", "self", "super":
				style = paint(p.Attention)
			case "int", "int32", "int64", "uint", "uint32", "uint64", "float", "float32", "float64",
				"double", "bool", "boolean", "number", "str", "string", "char", "byte", "rune",
				"void", "any", "error", "list", "dict", "tuple":
				style = paint(p.Accent)
			case "func", "return", "if", "else", "elif", "for", "while", "in", "not",
				"and", "or", "break", "continue", "pass", "range", "switch", "case", "default",
				"type", "struct", "interface", "package", "import", "from", "as", "var", "const",
				"go", "defer", "select", "chan", "map", "def", "class", "async", "await",
				"try", "except", "finally", "raise", "with", "lambda", "yield", "let", "function",
				"export", "pub", "fn", "impl", "match", "use", "mod", "new", "extends",
				"implements", "public", "private", "protected", "static", "final", "abstract", "override", "throw",
				"throws", "catch", "enum", "namespace", "using", "typedef", "constexpr", "mut", "trait",
				"where", "dyn", "is", "assert", "del", "do", "end", "then", "fi",
				"done", "local", "readonly", "declare", "require", "SELECT", "FROM", "WHERE", "INSERT",
				"UPDATE", "DELETE", "JOIN", "ORDER", "BY", "GROUP", "AS", "AND", "OR",
				"INTO", "VALUES":
				style = paint(p.Keyword).Bold(true)
			default:
				switch {
				case strings.HasPrefix(next, "(") || prev == "def" || prev == "function" || prev == "fn" || prev == "func":
					style = paint(p.Warning)
				case unicode.IsUpper(first):
					style = paint(p.Accent)
				case prev == "." || strings.HasPrefix(next, ":"):
					style = paint(p.Accent)
				default:
					style = paint(p.Info)
				}
			}
		case tok == "(" || tok == ")":
			style = paint(p.Warning)
		case tok == "[" || tok == "]":
			style = paint(p.Secondary)
		case tok == "{" || tok == "}":
			style = paint(p.Accent)
		case tok == "." || tok == "," || tok == ";":
			style = paint(p.FgSubtle)
		case strings.ContainsRune("+-*/%=!<>&|^~?:#@", first):
			style = paint(p.Secondary)
		}
		emit(style, tok)
		prev = tok
	}
}

func RenderCodePreview(sty Styles, _ string, content string, width int, maxLines int, expanded bool) string {
	return renderToolLines(codePreviewLines(sty, content, width, maxLines, expanded))
}

func codePreviewLines(sty Styles, content string, width, maxLines int, expanded bool) []chatLine {
	return numberedCodeLines(sty, content, width, maxLines, expanded, false)
}

func numberedCodeLines(sty Styles, content string, width, maxLines int, expanded, tail bool) []chatLine {
	lines := strings.Split(safeChatText(content), "\n")
	total := len(lines)
	limit := total
	if !expanded && maxLines > 0 && total > maxLines+1 {
		limit = maxLines
	}

	start := 0
	if tail {
		start = total - limit
	}
	numW := len(fmt.Sprintf("%d", start+limit))
	codeW := maxInt(16, width-numW-4)
	numSt := lipgloss.NewStyle().Foreground(lipgloss.Color(sty.Palette.FgMostSubtle))
	sepSt := sty.Divider.Render("│ ")

	var out []chatLine
	if start > 0 {
		out = append(out, expandHintLine(sty, start, uiText("expand_unit_lines"), width))
	}
	for i := start; i < start+limit; i++ {
		num := numSt.Render(fmt.Sprintf("%*d ", numW, i+1))
		raw := strings.ReplaceAll(lines[i], "\t", "    ")
		if lipgloss.Width(raw) > codeW {
			raw = TruncateANSI(raw, codeW, "…")
		}
		out = append(out, chatLine{text: num + sepSt + highlightCodeLine(sty, raw, false, "")})
	}
	if hidden := total - limit; !tail && hidden > 0 {
		out = append(out, expandHintLine(sty, hidden, uiText("expand_unit_lines"), width))
	}
	return out
}

func FormatCondensedDiffHeader(sty Styles, filePath string, added, removed, width int) string {
	label := uiText("diff_hdr_edit")
	if path := oneLine(safeChatText(filePath)); path != "" {
		label = "~ " + path + " "
	}
	total := added + removed
	var plusLen, minusLen int
	if total > 0 {
		barLen := minInt(20, total)
		if added > 0 {
			plusLen = int(math.Round((float64(added) / float64(total)) * float64(barLen)))
			if plusLen < 1 {
				plusLen = 1
			}
		}
		if removed > 0 {
			minusLen = barLen - plusLen
			if minusLen < 1 {
				minusLen = 1
			}
		}
		if plusLen+minusLen > barLen && barLen >= 2 {
			plusLen = barLen - minusLen
		}
	}
	lblSt := lipgloss.NewStyle().Foreground(lipgloss.Color(sty.Palette.Info)).Bold(true)
	cntSt := lipgloss.NewStyle().Foreground(lipgloss.Color(sty.Palette.FgMoreSubtle))
	addSt := lipgloss.NewStyle().Foreground(lipgloss.Color(sty.Palette.DiffInsertFg)).Bold(true)
	delSt := lipgloss.NewStyle().Foreground(lipgloss.Color(sty.Palette.DiffDeleteFg)).Bold(true)

	line := lblSt.Render(label) + cntSt.Render(fmt.Sprintf("(+%d -%d) ", added, removed))
	if plusLen > 0 {
		line += addSt.Render(strings.Repeat("+", plusLen))
	}
	if minusLen > 0 {
		line += delSt.Render(strings.Repeat("-", minusLen))
	}
	return TruncateANSI(line, maxInt(16, width), "…")
}

func FormatNewFileDiffHeader(sty Styles, filePath, content string, width int) string {
	lines := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")
	added := len(lines)
	barLen := minInt(20, maxInt(1, added))
	label := uiText("diff_hdr_new_file")
	if path := oneLine(safeChatText(filePath)); path != "" {
		label = "+ " + path + " "
	}
	addSt := lipgloss.NewStyle().Foreground(lipgloss.Color(sty.Palette.DiffInsertFg)).Bold(true)
	cntSt := lipgloss.NewStyle().Foreground(lipgloss.Color(sty.Palette.FgMoreSubtle))
	line := addSt.Render(label) + cntSt.Render(fmt.Sprintf(uiText("diff_hdr_d_lines"), added)) + addSt.Render(strings.Repeat("+", barLen))
	return TruncateANSI(line, maxInt(16, width), "…")
}

func RenderDiff(sty Styles, oldText, newText string, width int, expanded bool) string {
	return RenderDiffWithPath(sty, "", oldText, newText, width, expanded)
}

func RenderDiffWithPath(sty Styles, filePath, oldText, newText string, width int, expanded bool) string {
	return renderToolLines(diffPreviewLines(sty, filePath, oldText, newText, width, expanded))
}

func diffPreviewLines(sty Styles, filePath, oldText, newText string, width int, expanded bool) []chatLine {
	oldLines := strings.Split(strings.ReplaceAll(oldText, "\r\n", "\n"), "\n")
	newLines := strings.Split(strings.ReplaceAll(newText, "\r\n", "\n"), "\n")

	type diffRow struct {
		kind rune
		num  int
		text string
	}
	var rows []diffRow

	if len(oldLines)*len(newLines) <= 40000 {
		m, n := len(oldLines), len(newLines)
		dp := make([][]int, m+1)
		for i := range dp {
			dp[i] = make([]int, n+1)
		}
		for i := m - 1; i >= 0; i-- {
			for j := n - 1; j >= 0; j-- {
				if oldLines[i] == newLines[j] {
					dp[i][j] = dp[i+1][j+1] + 1
				} else if dp[i+1][j] >= dp[i][j+1] {
					dp[i][j] = dp[i+1][j]
				} else {
					dp[i][j] = dp[i][j+1]
				}
			}
		}
		i, j := 0, 0
		for i < m && j < n {
			if oldLines[i] == newLines[j] {
				rows = append(rows, diffRow{kind: ' ', num: j + 1, text: oldLines[i]})
				i++
				j++
			} else if dp[i+1][j] >= dp[i][j+1] {
				rows = append(rows, diffRow{kind: '-', num: i + 1, text: oldLines[i]})
				i++
			} else {
				rows = append(rows, diffRow{kind: '+', num: j + 1, text: newLines[j]})
				j++
			}
		}
		for i < m {
			rows = append(rows, diffRow{kind: '-', num: i + 1, text: oldLines[i]})
			i++
		}
		for j < n {
			rows = append(rows, diffRow{kind: '+', num: j + 1, text: newLines[j]})
			j++
		}
	} else {
		for idx, l := range oldLines {
			rows = append(rows, diffRow{kind: '-', num: idx + 1, text: l})
		}
		for idx, l := range newLines {
			rows = append(rows, diffRow{kind: '+', num: idx + 1, text: l})
		}
	}

	added, removed := 0, 0
	for _, r := range rows {
		switch r.kind {
		case '+':
			added++
		case '-':
			removed++
		}
	}
	limit := len(rows)
	if !expanded && limit > 12 {
		limit = 10
	}
	codeW := maxInt(16, width-6)
	deleteCode := filledStyle(sty.Palette.DiffDeleteCodeBg).Foreground(lipgloss.Color(sty.Palette.DiffDeleteFg)).Width(codeW)
	insertCode := filledStyle(sty.Palette.DiffInsertCodeBg).Foreground(lipgloss.Color(sty.Palette.DiffInsertFg)).Width(codeW)
	out := []chatLine{{text: FormatCondensedDiffHeader(sty, filePath, added, removed, width)}}
	for k := 0; k < limit; k++ {
		r := rows[k]
		txt := strings.ReplaceAll(safeChatText(r.text), "\t", "    ")
		txt = TruncateANSI(txt, codeW-2, "…")
		switch r.kind {
		case '-':
			gut := lipgloss.NewStyle().Foreground(lipgloss.Color(sty.Palette.DiffDeleteFg)).Background(lipgloss.Color(sty.Palette.DiffDeleteGutBg)).Padding(0, 1).Render(fmt.Sprintf("%2d", r.num))
			code := deleteCode.Render("- " + txt)
			out = append(out, chatLine{text: gut + code})
		case '+':
			gut := lipgloss.NewStyle().Foreground(lipgloss.Color(sty.Palette.DiffInsertFg)).Background(lipgloss.Color(sty.Palette.DiffInsertGutBg)).Padding(0, 1).Render(fmt.Sprintf("%2d", r.num))
			code := insertCode.Render("+ " + txt)
			out = append(out, chatLine{text: gut + code})
		default:
			gut := lipgloss.NewStyle().Foreground(lipgloss.Color(sty.Palette.FgMostSubtle)).Padding(0, 1).Render(fmt.Sprintf("%2d", r.num))
			code := lipgloss.NewStyle().Foreground(lipgloss.Color(sty.Palette.FgMoreSubtle)).Render("  " + txt)
			out = append(out, chatLine{text: gut + code})
		}
	}
	if hidden := len(rows) - limit; hidden > 0 {
		out = append(out, expandHintLine(sty, hidden, uiText("expand_unit_diff_lines"), width))
	}
	return out
}

func expandHintLine(sty Styles, hidden int, kind string, width int) chatLine {
	return chatLine{
		text:   fmt.Sprintf(uiText("d_more_s_ctrl_e_to_expand"), hidden, kind),
		style:  lipgloss.NewStyle().Foreground(lipgloss.Color(sty.Palette.FgMoreSubtle)).Italic(true),
		width:  max(1, width),
		scroll: true,
	}
}

func renderToolLines(lines []chatLine) string {
	out := make([]string, len(lines))
	for i, line := range lines {
		if line.scroll {
			out[i] = line.style.Render(line.text)
		} else {
			out[i] = line.preview()
		}
	}
	return strings.Join(out, "\n")
}

func appendToolOutput(out []chatLine, sty Styles, content string, width int, expanded bool) []chatLine {
	trimmed := strings.TrimSpace(safeChatText(content))
	if trimmed == "" {
		return out
	}
	var raw json.RawMessage
	if json.Unmarshal([]byte(trimmed), &raw) == nil {
		if pretty, err := json.MarshalIndent(raw, "", "  "); err == nil {
			return append(out, numberedCodeLines(sty, string(pretty), width, 10, expanded, true)...)
		}
	}

	lines := strings.Split(trimmed, "\n")
	limit := len(lines)
	if !expanded && limit > 11 {
		limit = 10
	}

	lineWidth := max(1, width-2)
	style := lipgloss.NewStyle().Foreground(lipgloss.Color(sty.Palette.FgSubtle))
	if hidden := len(lines) - limit; hidden > 0 {
		out = append(out, expandHintLine(sty, hidden, uiText("expand_unit_lines"), lineWidth))
	}
	for _, line := range lines[len(lines)-limit:] {
		raw := strings.ReplaceAll(line, "\t", "    ")
		if expanded && iphoneMode.Load() {
			for seg := range strings.SplitSeq(ansi.Wrap(raw, lineWidth, ""), "\n") {
				out = append(out, chatLine{text: style.Render(seg)})
			}
		} else if expanded {
			for _, seg := range wrapPlainLine(raw, lineWidth) {
				out = append(out, chatLine{text: style.Render(seg)})
			}
		} else {
			out = append(out, chatLine{text: raw, style: style, width: lineWidth})
		}
	}
	return out
}

func PrettyToolName(raw string) string {
	switch raw {
	case "read":
		return uiText("read")
	case "run_terminal_command":
		return uiText("bash")
	case "edit_file":
		return uiText("edit")
	case "save_file":
		return uiText("write")
	case "perform_research":
		return uiText("deep_research")
	case "renderpdf":
		return uiText("render_pdf")
	case "fetch_url":
		return uiText("fetch")
	case "search_web_images":
		return uiText("search_images")
	case "search_web":
		return uiText("search")
	case "dispatch_subagent":
		return uiText("private_subagent")
	case "send_team_dispatch":
		return uiText("cross_team_dispatch")
	case "update_core_memory":
		return uiText("core_memory")
	case "search_episodic_memory":
		return uiText("search_memory")
	case "retrieve_episodic_memory":
		return uiText("recall_session")
	case "get_toolresult":
		return uiText("read_tool_result")
	case "set_toolresult":
		return uiText("toggle_visibility")
	case "get_user_clarification":
		return uiText("clarify")
	case "save_skill":
		return uiText("save_skill")
	case "read_skill":
		return uiText("read_skill")
	case "list_skills":
		return uiText("list_skills")
	case "searchcommonsweskills":
		return uiText("common_swe_skills_label")
	case "distill_journey":
		return uiText("distill_skill")
	case "delete_passive_skill":
		return uiText("delete_skill")
	case "mark_quagmire":
		return uiText("log_quagmire")
	default:
		clean := strings.ReplaceAll(strings.ReplaceAll(raw, "_", " "), "-", " ")
		words := strings.Fields(clean)
		for i, w := range words {
			if len(w) > 0 {
				words[i] = strings.ToUpper(w[:1]) + w[1:]
			}
		}
		if len(words) == 0 {
			return raw
		}
		return strings.Join(words, " ")
	}
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
