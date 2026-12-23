package tui

import (
	"strings"

	"github.com/charmbracelet/x/ansi"
)

// Measure in the same cells as the editor, without modifying the document.
func ideIndent(text []rune) (int, []rune) {
	cells := 0
	for i, r := range text {
		if r != ' ' && r != '\t' {
			return cells, text[i:]
		}
		cells += ideRuneWidth(r)
	}
	return cells, nil
}

func (b *ideBuffer) nearbyIndent(row, step int) (int, bool) {
	for i := row + step; i >= 0 && i < len(b.lines) && i > row-200 && i < row+200; i += step {
		n, body := ideIndent(b.lines[i].text)
		if len(body) == 0 {
			continue
		}
		return n, strings.ContainsRune("})]>", body[0]) || len(body) > 1 && (body[0] == '<' && body[1] == '/' || body[0] == '/' && body[1] == '>')
	}
	return 0, false
}

func (b *ideBuffer) withIndentGuides(sty Styles, pos idePosition, span *ideSpan, width int, text string) string {
	line := b.lines[pos.line].text
	if len(line) > 0 && line[0] != ' ' && line[0] != '\t' {
		return text
	}
	indent, body := ideIndent(line)
	left := 0
	if b.hardWrap {
		left = b.left
	} else if span.start > 0 {
		var prefix []rune
		left, prefix = ideIndent(line[:span.start])
		if len(prefix) > 0 || left >= indent {
			return text
		}
	}
	next, closing := b.nearbyIndent(pos.line, 1)
	if len(body) == 0 {
		prev, _ := b.nearbyIndent(pos.line, -1)
		indent = min(prev, next)
	}
	cells := min(width, indent-left)
	if cells <= 0 {
		return text
	}
	var guides strings.Builder
	for x := left; x < left+cells; x++ {
		base := x - x%ideTabWidth
		end := len(body) > 0 && (next < base || next == base && !closing)
		switch {
		case end && x == base:
			guides.WriteRune('╰')
		case end && x == base+1:
			guides.WriteRune('─')
		case x == base:
			guides.WriteRune('│')
		default:
			guides.WriteByte(' ')
		}
	}
	return sty.indentGuide.Render(guides.String()) + ansi.Cut(text, cells, width)
}
