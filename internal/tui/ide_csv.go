package tui

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"runtime"
	"strconv"
	"strings"
	"unicode"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/rock-lab/fedlite/internal/config"
)

type ideTable struct {
	rows                [][]string
	columns, top, left  int
	cursor, anchor, end idePoint
	selected, extending bool
	selection           ideTableSelection
}

type ideTableSelection uint8

const (
	ideTableCells ideTableSelection = iota
	ideTableRows
	ideTableColumns
)

func parseIDETable(ctx context.Context, text string) (*ideTable, error) {
	reader := csv.NewReader(strings.NewReader(strings.TrimPrefix(text, "\uFEFF")))
	reader.FieldsPerRecord, reader.ReuseRecord = -1, true
	table := &ideTable{columns: 1}
	maxCells, maxRows := editorLimit(config.EditorCSVCells), editorLimit(config.EditorCSVRows)
	if iphoneMode.Load() {
		// Limit CSV reader allocations even when the first record alone is huge.
		if maxCells <= len(text)/4 && strings.Count(text, ",") > 4*maxCells {
			return nil, errors.New(uiText("csv_exceeds_the_iphone_viewer_s_cell"))
		}
	}
	cells := 0
	for {
		if len(table.rows)%128 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			runtime.Gosched()
		}
		record, err := reader.Read()
		if errors.Is(err, io.EOF) {
			return table, nil
		}
		if err != nil {
			return nil, fmt.Errorf(uiText("invalid_csv_w"), err)
		}
		cells += len(record)
		if cells > maxCells || len(table.rows) >= maxRows {
			return nil, errors.New(uiText("csv_exceeds_the_viewer_s_d_row"))
		}
		table.rows = append(table.rows, append([]string(nil), record...))
		table.columns = max(table.columns, len(record))
	}
}

func (t *ideTable) clearSelection() {
	t.selected, t.extending = false, false
	t.selection = ideTableCells
}

func (t *ideTable) limits() (lastRow, lastColumn int) {
	return max(0, len(t.rows)-1), t.columns - 1
}

func (t *ideTable) bounds() (top, left, bottom, right int) {
	if !t.selected {
		return t.cursor.row, t.cursor.col, t.cursor.row, t.cursor.col
	}
	top, left, bottom, right = min(t.anchor.row, t.end.row), min(t.anchor.col, t.end.col), max(t.anchor.row, t.end.row), max(t.anchor.col, t.end.col)
	switch t.selection {
	case ideTableRows:
		left, right = 0, t.columns-1
	case ideTableColumns:
		top, bottom = 0, len(t.rows)-1
	}
	return
}

func (t *ideTable) move(point idePoint, extend bool) {
	row, col := t.limits()
	point = idePoint{min(max(0, point.row), row), min(max(0, point.col), col)}
	if extend || t.extending {
		if !t.selected {
			t.anchor = t.cursor
		}
		t.selected, t.end = true, point
	} else {
		t.clearSelection()
	}
	t.cursor = point
}

func (m *Model) handleIDETableKey(key tea.KeyMsg) tea.Cmd {
	s := m.ide
	t := s.table
	if len(t.rows) == 0 && !strings.EqualFold(key.String(), "b") {
		return nil
	}
	point := t.cursor
	lastRow, lastCol := t.limits()
	switch key.String() {
	case "up", "shift+up":
		point.row--
	case "down", "shift+down":
		point.row++
	case "left", "shift+left":
		point.col--
	case "right", "shift+right":
		point.col++
	case "pgup":
		point.row -= max(1, m.ideBodyRows(m.ideViewHeight())-2)
	case "pgdown":
		point.row += max(1, m.ideBodyRows(m.ideViewHeight())-2)
	case "home":
		point.col = 0
	case "end":
		point.col = lastCol
	case "ctrl+home":
		point = idePoint{}
	case "ctrl+end":
		point = idePoint{lastRow, lastCol}
	case " ":
		if t.extending {
			t.extending = false
		} else {
			t.anchor, t.end = t.cursor, t.cursor
			t.selected, t.extending = true, true
			t.selection = ideTableCells
		}
		return nil
	case "r", "R":
		t.anchor, t.end = point, point
		t.selected, t.extending = true, false
		t.selection = ideTableRows
		return nil
	case "c", "C":
		t.anchor, t.end = point, point
		t.selected, t.extending = true, false
		t.selection = ideTableColumns
		return nil
	case "ctrl+a":
		t.anchor, t.end = idePoint{}, idePoint{lastRow, lastCol}
		t.selected, t.extending = true, false
		t.selection = ideTableCells
		return nil
	case "b", "B":
		m.idePreferences.CSVBorders = !m.idePreferences.CSVBorders
		return m.saveIDEPreferences()
	case "ctrl+c":
		top, left, bottom, right := t.bounds()
		if len(s.tableCopies) >= 8 {
			return nil
		}
		s.tableCopies = append(s.tableCopies, ideTableCopy{t, top, left, bottom, right})
		return s.nextTableCopy()
	default:
		return nil
	}
	t.move(point, strings.HasPrefix(key.String(), "shift+"))
	return nil
}

type ideTableCopy struct {
	table                    *ideTable
	top, left, bottom, right int
}

func (s *ideScreen) nextTableCopy() tea.Cmd {
	if s.tableCopyActive || len(s.tableCopies) == 0 {
		return nil
	}
	copy := s.tableCopies[0]
	s.tableCopies[0] = ideTableCopy{}
	s.tableCopies = s.tableCopies[1:]
	s.tableCopyActive = true
	return func() tea.Msg {
		text, err := copy.table.copyCells(s.ctx, copy.top, copy.left, copy.bottom, copy.right)
		if err == nil {
			err = copyTextToClipboard(s.ctx, text)
		}
		return ideClipboardMsg{screen: s, tableCopy: true, err: err}
	}
}

func (t *ideTable) copyCells(ctx context.Context, top, left, bottom, right int) (string, error) {
	if top == bottom && left == right {
		return t.cell(top, left), nil
	}
	var out strings.Builder
	writer := csv.NewWriter(&out)
	width := right - left + 1
	if bottom-top+1 > ideFileLimit()/width {
		return "", errors.New(uiText("selection_is_too_large_to_copy"))
	}
	byteLimit := ideCSVByteLimit()
	record := make([]string, width)
	for row := top; row <= bottom; row++ {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		cells := t.rows[row]
		start, end := min(left, len(cells)), min(right+1, len(cells))
		clear(record)
		copy(record, cells[start:end])
		if err := writer.Write(record); err != nil {
			return "", err
		}
		if out.Len() > byteLimit {
			return "", errors.New(uiText("selection_is_too_large_to_copy"))
		}
		if row%128 == 0 {
			writer.Flush()
			runtime.Gosched()
		}
	}
	writer.Flush()
	if out.Len() > byteLimit {
		return "", errors.New(uiText("selection_is_too_large_to_copy"))
	}
	return out.String(), writer.Error()
}

func (t *ideTable) cell(row, col int) string {
	if col < len(t.rows[row]) {
		return t.rows[row][col]
	}
	return ""
}

func (t *ideTable) layout(width, rows int, borders bool) (gutter, cellWidth, columns, dataRows, header int) {
	gutter = len(strconv.Itoa(len(t.rows))) + 1
	cellWidth = max(1, min(14, width-gutter-1))
	columns = max(1, (width-gutter)/(cellWidth+1))
	header = 1
	if borders && rows >= 3 {
		header++
	}
	dataRows = max(1, rows-header)
	return
}

func (t *ideTable) render(sty Styles, width, rows int, borders bool) []string {
	if len(t.rows) == 0 {
		return []string{sty.DialogHint.Render(uiText("empty_csv"))}
	}
	gutter, cellWidth, columns, dataRows, header := t.layout(width, rows, borders)
	t.top = max(t.cursor.row-dataRows+1, min(t.top, t.cursor.row))
	t.left = max(t.cursor.col-columns+1, min(t.left, t.cursor.col))
	top, left, bottom, right := t.bounds()
	separator := " "
	if borders {
		separator = sty.Divider.Render("│")
	}
	cellStyle := lipgloss.NewStyle().Foreground(lipgloss.Color(sty.Palette.FgBase))
	selectedStyle := cellStyle.Background(lipgloss.Color(sty.Palette.BgLessVisible))
	cursorStyle := cellStyle.Bold(true).Reverse(true)

	lastCol := min(t.left+columns, t.columns)
	var lines []string
	var line strings.Builder
	line.WriteString(strings.Repeat(" ", gutter))
	for col := t.left; col < lastCol; col++ {
		line.WriteString(separator)
		line.WriteString(sty.DialogHint.Render(ideTableCellText(ideCSVColumnLabel(col), cellWidth)))
	}
	lines = append(lines, line.String())
	if header == 2 {
		lines = append(lines, sty.Divider.Render(strings.Repeat("─", min(width, gutter+(lastCol-t.left)*(cellWidth+1)))))
	}
	for row := t.top; row < min(t.top+dataRows, len(t.rows)); row++ {
		line.Reset()
		line.WriteString(sty.DialogHint.Render(fmt.Sprintf("%*d ", gutter-1, row+1)))
		for col := t.left; col < lastCol; col++ {
			line.WriteString(separator)
			style := cellStyle
			if row == t.cursor.row && col == t.cursor.col {
				style = cursorStyle
			} else if t.selected && row >= top && row <= bottom && col >= left && col <= right {
				style = selectedStyle
			}
			line.WriteString(style.Render(ideTableCellText(t.cell(row, col), cellWidth)))
		}
		lines = append(lines, line.String())
	}
	return lines
}

// ideCSVColumnLabel converts a zero-based column to a spreadsheet label.
func ideCSVColumnLabel(column int) string {
	var letters [16]byte
	i := len(letters)
	for column >= 0 {
		i--
		letters[i] = 'A' + byte(column%26)
		column = column/26 - 1
	}
	return string(letters[i:])
}

func ideTableCellText(value string, cellWidth int) string {
	// Avoid measuring or sanitizing a giant cell on every redraw.
	var text strings.Builder
	count := 0
	for _, r := range value {
		if count == 2*cellWidth {
			text.WriteRune('…')
			break
		}
		switch {
		case r == '\n' || r == '\r':
			r = '↵'
		case unicode.IsControl(r):
			r = ' '
		}
		text.WriteRune(r)
		count++
	}
	clipped := TruncateANSI(text.String(), cellWidth, "…")
	return clipped + strings.Repeat(" ", max(0, cellWidth-lipgloss.Width(clipped)))
}

func (m *Model) handleIDETableMouse(event tea.MouseEvent) {
	s := m.ide
	t := s.table
	if len(t.rows) == 0 || m.idePreferences == nil || s.pending {
		return
	}
	gutter, cellWidth, columns, dataRows, header := t.layout(m.width, max(1, m.ideBodyRows(m.ideViewHeight())), m.idePreferences.CSVBorders)
	lastRow, lastCol := t.limits()
	if event.IsWheel() {
		if event.Action == tea.MouseActionRelease {
			return
		}
		point := t.cursor
		delta := 3
		if event.Button == tea.MouseButtonWheelUp || event.Button == tea.MouseButtonWheelLeft {
			delta = -3
		}
		if event.Ctrl || event.Button == tea.MouseButtonWheelLeft || event.Button == tea.MouseButtonWheelRight {
			t.left = min(lastCol, max(0, t.left+delta))
			point.col = max(t.left, min(t.left+columns-1, point.col))
		} else {
			t.top = min(lastRow, max(0, t.top+delta))
			point.row = max(t.top, min(t.top+dataRows-1, point.row))
		}
		t.cursor = point
		return
	}
	bodyY := event.Y - m.ideTabRows(m.ideViewHeight())
	x, y := event.X-gutter, bodyY-1-header
	if event.Action == tea.MouseActionPress && event.Button == tea.MouseButtonLeft {
		if bodyY < 1 || y >= dataRows || x >= columns*(cellWidth+1) || y < 0 && (x < 0 || bodyY != 1) {
			return
		}
		s.dragging = true
		t.extending = false
	}
	if !s.dragging {
		return
	}
	point := idePoint{
		min(lastRow, t.top+min(max(0, y), dataRows-1)),
		min(lastCol, t.left+min(max(0, x)/(cellWidth+1), columns-1)),
	}
	switch event.Action {
	case tea.MouseActionPress:
		if x < 0 || y < 0 {
			kind := ideTableRows
			if y < 0 {
				kind = ideTableColumns
			}
			if !event.Shift || !t.selected || t.selection != kind {
				t.anchor = point
			}
			t.cursor, t.end, t.selected, t.selection = point, point, true, kind
			return
		}
		t.move(point, event.Shift)
		if !event.Shift {
			t.anchor = point
		}
	case tea.MouseActionMotion, tea.MouseActionRelease:
		t.selected, t.end, t.cursor = t.selected || point != t.anchor, point, point
		if event.Action == tea.MouseActionRelease {
			s.dragging = false
		}
	}
}
