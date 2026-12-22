package tui

import (
	"runtime"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

func (b *ideBuffer) point() idePoint { return idePoint{b.row, b.col} }

func (b *ideBuffer) cursorState() ideCursor {
	return ideCursor{point: b.point(), anchor: b.anchor, marked: b.marked}
}

func (b *ideBuffer) restoreCursor(state ideCursor) {
	b.row, b.col = state.point.row, state.point.col
	b.anchor, b.marked = state.anchor, state.marked
}

func (b *ideBuffer) selection() *ideRange {
	point := b.point()
	if !b.marked || b.anchor == point {
		return nil
	}
	start, end := b.anchor, point
	if start.row > end.row || start.row == end.row && start.col > end.col {
		start, end = end, start
	}
	return &ideRange{start: start, end: end}
}

func (m *Model) handleIDESelection(event tea.MouseEvent) {
	s := m.ide
	if s.buffer == nil || s.inExecution() || s.search != nil || s.jump != nil || s.pending || m.height < 3 {
		return
	}
	s.selectEditorText(event, m.width, m.ideBodyRows(m.ideViewHeight()), 1+m.ideTabRows(m.ideViewHeight()))
}

func (s *ideScreen) selectEditorText(event tea.MouseEvent, screenWidth, rows, top int) {
	b := s.buffer
	gutter := b.gutterWidth()
	width := max(1, screenWidth-gutter)
	x, y := min(event.X-gutter, width-1), event.Y-top
	switch event.Action {
	case tea.MouseActionPress:
		s.dragging = false
		if event.Button != tea.MouseButtonLeft || y < 0 || y >= rows {
			return
		}
		s.dragging = true
		s.confirmExit, s.message = false, ""
		if !event.Shift {
			b.anchor = b.pointAtCell(x, y, width)
		} else if !b.marked {
			b.anchor = b.point()
		}
	case tea.MouseActionMotion:
		if !s.dragging || event.Button != tea.MouseButtonLeft {
			return
		}
		b.top = b.viewTop(width)
		switch {
		case y < 0:
			b.scrollVertical(-1, width, rows)
		case y >= rows:
			b.scrollVertical(1, width, rows)
		}
	case tea.MouseActionRelease:
		if !s.dragging || (event.Button != tea.MouseButtonLeft && event.Button != tea.MouseButtonNone) {
			return
		}
		s.dragging = false
	default:
		return
	}
	point := b.pointAtCell(x, max(0, min(y, rows-1)), width)
	b.row, b.col = point.row, point.col
	b.marked = point != b.anchor
	b.manualScroll = s.dragging || b.marked
}

func (b *ideBuffer) pointAtCell(x, row, width int) idePoint {
	pos := b.viewTop(width)
	for i := 0; i < row; i++ {
		next, ok := b.next(pos, width)
		if !ok {
			return idePoint{pos.line, len(b.lines[pos.line].text)}
		}
		pos = next
	}
	span, cells, _ := b.viewSpan(pos, width)
	for col, r := range b.lines[pos.line].text[span.start:span.end] {
		w := ideRuneWidth(r)
		if w > 0 && x < cells+(w+1)/2 {
			return idePoint{pos.line, span.start + col}
		}
		cells += w
	}
	return idePoint{pos.line, span.end}
}

func (b *ideBuffer) textRange(start, end idePoint) string {
	if start.row == end.row {
		return string(b.lines[start.row].text[start.col:end.col])
	}
	var text strings.Builder
	text.WriteString(string(b.lines[start.row].text[start.col:]))
	for row := start.row + 1; row < end.row; row++ {
		if row%128 == 0 {
			runtime.Gosched()
		}
		text.WriteByte('\n')
		text.WriteString(string(b.lines[row].text))
	}
	text.WriteByte('\n')
	text.WriteString(string(b.lines[end.row].text[:end.col]))
	return text.String()
}

func (b *ideBuffer) moveForKey(key tea.KeyMsg, width, page int) bool {
	var shift bool
	move := key.Type
	switch move {
	case tea.KeyShiftLeft, tea.KeyShiftRight, tea.KeyShiftUp, tea.KeyShiftDown, tea.KeyShiftHome, tea.KeyShiftEnd, tea.KeyCtrlShiftHome, tea.KeyCtrlShiftEnd:
		shift = true
		move = map[tea.KeyType]tea.KeyType{
			tea.KeyShiftLeft: tea.KeyLeft, tea.KeyShiftRight: tea.KeyRight, tea.KeyShiftUp: tea.KeyUp,
			tea.KeyShiftDown: tea.KeyDown, tea.KeyShiftHome: tea.KeyHome, tea.KeyShiftEnd: tea.KeyEnd,
			tea.KeyCtrlShiftHome: tea.KeyCtrlHome, tea.KeyCtrlShiftEnd: tea.KeyCtrlEnd,
		}[move]
	}
	switch move {
	case tea.KeyLeft, tea.KeyRight, tea.KeyUp, tea.KeyDown, tea.KeyHome, tea.KeyEnd, tea.KeyCtrlHome, tea.KeyCtrlEnd, tea.KeyPgUp, tea.KeyPgDown:
	default:
		return false
	}
	if shift && !b.marked {
		b.anchor, b.marked = b.point(), true
	} else if !shift {
		rangeBefore := b.selection()
		b.marked = false
		if rangeBefore != nil && (move == tea.KeyLeft || move == tea.KeyRight) {
			point := rangeBefore.start
			if move == tea.KeyRight {
				point = rangeBefore.end
			}
			b.row, b.col = point.row, point.col
			return true
		}
	}
	switch move {
	case tea.KeyUp:
		b.moveVertical(-1, width)
	case tea.KeyDown:
		b.moveVertical(1, width)
	case tea.KeyPgUp:
		b.moveVertical(-page, width)
	case tea.KeyPgDown:
		b.moveVertical(page, width)
	case tea.KeyLeft:
		b.moveHorizontal(-1)
	case tea.KeyRight:
		b.moveHorizontal(1)
	case tea.KeyHome:
		b.col = 0
	case tea.KeyEnd:
		b.col = len(b.lines[b.row].text)
	case tea.KeyCtrlHome:
		b.row, b.col = 0, 0
	case tea.KeyCtrlEnd:
		b.row = len(b.lines) - 1
		b.col = len(b.lines[b.row].text)
	}
	return true
}

func (b *ideBuffer) indent(outdent bool) bool {
	state := b.cursorState()
	first, last := state.point.row, state.point.row
	if sel := b.selection(); sel != nil {
		first, last = sel.start.row, sel.end.row
		if last > first && sel.end.col == 0 {
			last--
		}
	}
	var result strings.Builder
	changed := false
	for row := first; row <= last; row++ {
		if row > first {
			result.WriteByte('\n')
		}
		if row%128 == 0 {
			runtime.Gosched()
		}
		line := b.lines[row].text
		delta := 0
		if outdent {
			n := 0
			if len(line) > 0 && line[0] == '\t' {
				n = 1
			} else {
				for n < min(ideTabWidth, len(line)) && line[n] == ' ' {
					n++
				}
			}
			line = line[n:]
			delta = -n
		} else if len(line) > 0 || row == first && first == last {
			result.WriteString("    ")
			delta = ideTabWidth
		}
		result.WriteString(string(line))
		changed = changed || delta != 0
		for _, point := range []*idePoint{&state.point, &state.anchor} {
			if point.row == row && (!state.marked || point.col > 0) {
				point.col = max(0, point.col+delta)
			}
		}
	}
	return !changed || b.replace(idePoint{first, 0}, idePoint{last, len(b.lines[last].text)}, result.String(), &state)
}
