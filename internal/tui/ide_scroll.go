package tui

import tea "github.com/charmbracelet/bubbletea"

func (m *Model) syncIDEMouseCmd() tea.Cmd {
	capture := (m.overlay == overlayIDE || m.overlay == overlayMCP) && !m.mouseOn
	if capture == m.ideMouseCapture {
		return nil
	}
	m.ideMouseCapture = capture
	if capture {
		return tea.EnableMouseCellMotion
	}
	return tea.DisableMouse
}

func (m *Model) handleIDEMouse(event tea.MouseEvent) {
	s := m.ide
	if s == nil {
		return
	}
	if s.table != nil && !s.inExecution() && !s.showingDiff() {
		m.handleIDETableMouse(event)
		return
	}
	if s.showingDiff() {
		if event.IsWheel() && event.Action != tea.MouseActionRelease {
			delta := 3
			if event.Button == tea.MouseButtonWheelUp || event.Button == tea.MouseButtonWheelLeft {
				delta = -3
			}
			horizontal := event.Ctrl || event.Button == tea.MouseButtonWheelLeft || event.Button == tea.MouseButtonWheelRight
			if horizontal && s.change.csv != nil {
				s.diffColumn = max(0, s.diffColumn+delta)
			} else if !horizontal {
				s.diffOffset = max(0, s.diffOffset+delta)
			}
		}
		return
	}
	if s.buffer != nil && s.buffer.preview != nil && !s.inExecution() {
		v := s.buffer.preview
		v.Model, _ = v.Update(tea.MouseMsg(event))
		return
	}
	if !event.IsWheel() {
		m.handleIDESelection(event)
		return
	}
	if event.Action == tea.MouseActionRelease {
		return
	}
	delta := 3
	if event.Button == tea.MouseButtonWheelUp || event.Button == tea.MouseButtonWheelLeft {
		delta = -delta
	}
	horizontal := event.Ctrl || event.Button == tea.MouseButtonWheelLeft || event.Button == tea.MouseButtonWheelRight
	switch {
	case s.inExecution():
		if !horizontal {
			s.outputOffset = max(0, s.outputOffset-delta)
		}
	case s.buffer != nil:
		b := s.buffer
		width := max(1, m.width-b.gutterWidth())
		rows := max(1, m.ideBodyRows(m.ideViewHeight()))
		if s.search != nil {
			rows = max(1, rows-2*min(2, rows/2))
		}
		if horizontal {
			if b.hardWrap {
				b.scrollHorizontal(3*delta, width, rows)
			}
		} else {
			b.scrollVertical(delta, width, rows)
		}
	case s.browser != nil && !horizontal && !s.pending:
		b := s.browser
		rows := max(1, m.ideBodyRows(m.ideViewHeight())-1)
		b.top = min(max(0, b.top+delta), max(0, len(b.dir.entries)-rows))
		b.cursor = min(max(b.cursor, b.top), b.top+rows-1)
	}
}

func (b *ideBuffer) followCaret(caret idePosition, width, rows int) {
	if b.top.line > caret.line || b.top.line == caret.line && b.top.part > caret.part {
		b.top = caret
	}
	for pos, i := b.top, 0; i < rows; i++ {
		if pos == caret {
			break
		}
		next, more := b.next(pos, width)
		if !more || i == rows-1 {
			b.top = caret
			for j := 1; j < rows; j++ {
				b.top, _ = b.previous(b.top, width)
			}
			break
		}
		pos = next
	}
	if b.hardWrap {
		x := ideTextWidth(b.lines[b.row].text[:b.col], 0)
		b.left = max(x-width+1, min(x, b.left))
	}
}

func (b *ideBuffer) scrollVertical(delta, width, rows int) {
	b.manualScroll = true
	if delta < 0 {
		for i := 0; i > delta; i-- {
			b.top, _ = b.previous(b.top, width)
		}
		return
	}
	last := b.top
	for i := 0; i < rows-1; i++ {
		var more bool
		last, more = b.next(last, width)
		if !more {
			return
		}
	}
	for i := 0; i < delta; i++ {
		var more bool
		last, more = b.next(last, width)
		if !more {
			return
		}
		b.top, _ = b.next(b.top, width)
	}
}

func (b *ideBuffer) scrollHorizontal(delta, width, rows int) {
	b.manualScroll = true
	want := max(0, b.left+delta)
	if want <= b.left {
		b.left = want
		return
	}
	available := 0
	for row := b.top.line; row < min(len(b.lines), b.top.line+rows); row++ {
		available = max(available, ideTextWidth(b.lines[row].text, want+width))
		if available >= want+width {
			break
		}
	}
	b.left = min(want, max(0, available-width))
}

// Passing a positive limit lets scrolling stop measuring a long line as
// soon as it knows the requested column is available.
func ideTextWidth(text []rune, limit int) int {
	width := 0
	for _, r := range text {
		width += ideRuneWidth(r)
		if limit > 0 && width >= limit {
			break
		}
	}
	return width
}

func ideHorizontalWindow(text []rune, left, width int) (ideSpan, int, bool) {
	start, x := 0, 0
	for start < len(text) && x < left {
		x += ideRuneWidth(text[start])
		start++
	}
	if x < left {
		return ideSpan{start: start, end: start}, 0, false
	}
	padding := min(width, x-left)
	end, cells := start, padding
	for end < len(text) {
		cells += ideRuneWidth(text[end])
		if cells > width {
			break
		}
		end++
	}
	return ideSpan{start: start, end: end}, padding, true
}
