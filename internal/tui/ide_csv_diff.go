package tui

import (
	"encoding/binary"
	"fmt"
	"hash/maphash"
	"runtime"
	"strconv"
	"strings"

	"github.com/charmbracelet/lipgloss"
)

type ideCSVAxis struct{ old, current int }

type ideCSVChanges struct {
	before, after                *ideTable
	columns, rows                []ideCSVAxis
	addedColumns, removedColumns int
	addedRows, removedRows       int
	firstColumn                  int
}

// Align matching entries first, then pair unmatched neighbors as edits.
func alignIDECSV[T comparable](before, after []T) []ideCSVAxis {
	var axes []ideCSVAxis
	i, j := 0, 0
	gap := func(oldEnd, newEnd int) {
		for i < oldEnd && j < newEnd {
			axes = append(axes, ideCSVAxis{i, j})
			i++
			j++
		}
		for i < oldEnd {
			axes = append(axes, ideCSVAxis{i, -1})
			i++
		}
		for j < newEnd {
			axes = append(axes, ideCSVAxis{-1, j})
			j++
		}
	}
	prefix, suffix := 0, 0
	for prefix < len(before) && prefix < len(after) && before[prefix] == after[prefix] {
		prefix++
	}
	for suffix < len(before)-prefix && suffix < len(after)-prefix && before[len(before)-1-suffix] == after[len(after)-1-suffix] {
		suffix++
	}
	gap(prefix, prefix)
	for _, match := range ideMatchingLines(before[prefix:len(before)-suffix], after[prefix:len(after)-suffix]) {
		old, current := prefix+match.row, prefix+match.col
		gap(old, current)
		gap(old+1, current+1)
	}
	gap(len(before)-suffix, len(after)-suffix)
	gap(len(before), len(after))
	return axes
}

type ideCSVColumnKey struct {
	header string
	digest uint64
}

func ideCSVHeaderCounts(table *ideTable) map[string]int {
	counts := make(map[string]int)
	if len(table.rows) > 0 {
		for _, field := range table.rows[0] {
			counts[field]++
		}
	}
	return counts
}

func ideCSVColumnKeys(table *ideTable, oldCounts, newCounts map[string]int, seed maphash.Seed) []ideCSVColumnKey {
	if len(table.rows) == 0 {
		return nil
	}
	keys := make([]ideCSVColumnKey, table.columns)
	needsDigest := false
	for i := range keys {
		name := table.cell(0, i)
		if name != "" && oldCounts[name] <= 1 && newCounts[name] <= 1 {
			keys[i].header = name
		} else {
			needsDigest = true
		}
	}
	if needsDigest {
		// Empty and repeated headers are distinguished by the values beneath them.
		for row, fields := range table.rows {
			if row%128 == 0 {
				runtime.Gosched()
			}
			for col, field := range fields {
				if keys[col].header == "" && field != "" {
					keys[col].digest = 1099511628211*keys[col].digest ^ (maphash.String(seed, field) + uint64(row))
				}
			}
		}
	}
	return keys
}

func ideCSVRowKeys(table *ideTable, shared []int, seed maphash.Seed) []uint64 {
	keys := make([]uint64, len(table.rows))
	var hash maphash.Hash
	hash.SetSeed(seed)
	var field [8]byte
	for i, row := range table.rows {
		if i%128 == 0 {
			runtime.Gosched()
		}
		for col, value := range row {
			if shared[col] == 0 || value == "" {
				continue
			}
			binary.LittleEndian.PutUint32(field[:4], uint32(shared[col]))
			binary.LittleEndian.PutUint32(field[4:], uint32(len(value)))
			hash.Write(field[:])
			hash.WriteString(value)
		}
		keys[i] = hash.Sum64()
		hash.Reset()
	}
	return keys
}

func diffIDETables(before, after *ideTable) *ideCSVChanges {
	change := &ideCSVChanges{before: before, after: after, firstColumn: -1}
	seed := maphash.MakeSeed()
	oldCounts, newCounts := ideCSVHeaderCounts(before), ideCSVHeaderCounts(after)
	change.columns = alignIDECSV(ideCSVColumnKeys(before, oldCounts, newCounts, seed), ideCSVColumnKeys(after, oldCounts, newCounts, seed))
	oldShared, newShared := make([]int, before.columns), make([]int, after.columns)
	for i, col := range change.columns {
		switch {
		case col.old < 0:
			change.addedColumns++
		case col.current < 0:
			change.removedColumns++
		default:
			oldShared[col.old], newShared[col.current] = i+1, i+1
		}
		if change.firstColumn == -1 && (col.old < 0 || col.current < 0) {
			change.firstColumn = i
		}
	}
	change.rows = alignIDECSV(ideCSVRowKeys(before, oldShared, seed), ideCSVRowKeys(after, newShared, seed))
	for _, row := range change.rows {
		if row.old < 0 {
			change.addedRows++
		} else if row.current < 0 {
			change.removedRows++
		}
	}
	return change
}

func (change *ideCSVChanges) summary() string {
	return fmt.Sprintf(uiText("columns_d_d_rows_d_d"), change.addedColumns, change.removedColumns, change.addedRows, change.removedRows)
}

func ideCSVSide(table *ideTable, row, col int) string {
	if row < 0 || col < 0 || row >= len(table.rows) {
		return ""
	}
	return table.cell(row, col)
}

// A CSV diff page is measured in display lines, which can differ from its
// number of records when changed cells have a separate line for old values.
type ideCSVPage struct {
	gutter, cellWidth    int
	headerRows, bodyRows int
	columns              []ideCSVAxis
}

func (s *ideScreen) csvDiffPage(width, rows int, borders bool) ideCSVPage {
	change := s.change.csv
	page := ideCSVPage{gutter: len(strconv.Itoa(len(change.rows))) + 2, headerRows: 1}
	page.cellWidth = max(1, min(20, width-page.gutter-1))
	columns := max(1, (width-page.gutter)/(page.cellWidth+1))
	s.diffColumn = min(s.diffColumn, max(0, len(change.columns)-columns))
	page.columns = change.columns[s.diffColumn:min(s.diffColumn+columns, len(change.columns))]
	if borders && rows >= 3 {
		page.headerRows++
	}
	page.bodyRows = max(0, rows-page.headerRows)
	return page
}

func (change *ideCSVChanges) rowHasCellEdits(row ideCSVAxis, cols []ideCSVAxis) bool {
	if row.old < 0 || row.current < 0 {
		return false
	}
	for _, col := range cols {
		if col.old >= 0 && col.current >= 0 &&
			ideCSVSide(change.before, row.old, col.old) != ideCSVSide(change.after, row.current, col.current) {
			return true
		}
	}
	return false
}

func (change *ideCSVChanges) pageLength(start, step int, page ideCSVPage) int {
	left, count := page.bodyRows, 0
	for i := start; i >= 0 && i < len(change.rows) && left > 0; i += step {
		height := 1
		if page.bodyRows > 1 && change.rowHasCellEdits(change.rows[i], page.columns) {
			height++
		}
		if height > left {
			break
		}
		left -= height
		count++
	}
	return count
}

func (s *ideScreen) renderCSVChanges(sty Styles, width, rows int, borders bool) []string {
	change := s.change.csv
	if len(change.columns) == 0 || rows == 0 {
		return []string{sty.DialogHint.Render(uiText("empty_csv"))}
	}
	page := s.csvDiffPage(width, rows, borders)
	lastPage := len(change.rows) - change.pageLength(len(change.rows)-1, -1, page)
	s.diffOffset = min(s.diffOffset, lastPage)
	end := s.diffOffset + change.pageLength(s.diffOffset, 1, page)
	separator := " "
	if borders {
		separator = sty.Divider.Render("│")
	}
	current := lipgloss.NewStyle().Foreground(lipgloss.Color(sty.Palette.FgBase))
	added := filledStyle(sty.Palette.DiffInsertCodeBg).Foreground(lipgloss.Color(sty.Palette.DiffInsertFg)).Bold(true)
	removed := filledStyle(sty.Palette.DiffDeleteCodeBg).Foreground(lipgloss.Color(sty.Palette.DiffDeleteFg)).Bold(true)
	var line strings.Builder
	line.WriteString(strings.Repeat(" ", page.gutter))
	for _, col := range page.columns {
		label, style := ideCSVColumnLabel(col.current), sty.DialogHint
		switch {
		case col.old < 0:
			label, style = "+ "+label, added
		case col.current < 0:
			label, style = "− "+ideCSVColumnLabel(col.old), removed
		}
		line.WriteString(separator)
		line.WriteString(style.Render(ideTableCellText(label, page.cellWidth)))
	}
	out := []string{line.String()}
	if page.headerRows == 2 {
		out = append(out, sty.Divider.Render(strings.Repeat("─", min(width, page.gutter+len(page.columns)*(page.cellWidth+1)))))
	}
	for _, row := range change.rows[s.diffOffset:end] {
		edited := change.rowHasCellEdits(row, page.columns)
		if page.bodyRows > 1 && edited {
			line.Reset()
			line.WriteString(removed.Render(fmt.Sprintf("−%*d ", page.gutter-2, row.old+1)))
			for _, col := range page.columns {
				line.WriteString(separator)
				old := ideCSVSide(change.before, row.old, col.old)
				if col.old >= 0 && col.current >= 0 && old != ideCSVSide(change.after, row.current, col.current) {
					line.WriteString(removed.Render(ideTableCellText(old, page.cellWidth)))
				} else {
					line.WriteString(strings.Repeat(" ", page.cellWidth))
				}
			}
			out = append(out, line.String())
		}

		line.Reset()
		number, mark := row.current+1, " "
		switch {
		case row.old < 0:
			mark = "+"
		case row.current < 0:
			number, mark = row.old+1, "−"
		case edited:
			mark = "+"
		}
		line.WriteString(sty.DialogHint.Render(fmt.Sprintf("%s%*d ", mark, page.gutter-2, number)))
		for _, col := range page.columns {
			old := ideCSVSide(change.before, row.old, col.old)
			text := ideCSVSide(change.after, row.current, col.current)
			style := current
			switch {
			case row.current < 0 || col.current < 0:
				text, style = old, removed
			case row.old < 0 || col.old < 0 || old != text:
				style = added
			}
			line.WriteString(separator)
			line.WriteString(style.Render(ideTableCellText(text, page.cellWidth)))
		}
		out = append(out, line.String())
	}
	return out
}
