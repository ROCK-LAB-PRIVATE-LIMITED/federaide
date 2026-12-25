package tools

import (
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/xuri/excelize/v2"
)

func (b *officeFile) cell(ref string) (int, int, error) {
	c, r, err := excelize.CellNameToCoordinates(ref)
	if err != nil {
		return 0, 0, err
	}
	// Excelize materializes gaps in a worksheet when addressing sparse cells.
	if b.low && (c > 256 || r > 8192) {
		return 0, 0, errors.New("cell outside iSH worksheet budget")
	}
	if b.low {
		b.maxCol, b.maxRow = max(b.maxCol, c), max(b.maxRow, r)
		if b.maxCol*b.maxRow > 65536 {
			return 0, 0, errors.New("sparse workbook exceeds iSH worksheet budget")
		}
	}
	return c, r, nil
}

func (b *officeFile) excel() error {
	var book *excelize.File
	var err error
	if b.Create {
		book = excelize.NewFile()
	} else {
		book, err = excelize.OpenReader(b.src)
		if err != nil {
			return err
		}
	}
	defer book.Close()
	if err = b.checkpoint(); err != nil {
		return err
	}
	if len(b.Ops) == 0 {
		return b.previewSheets(book)
	}
	for i, op := range b.Ops {
		if err = b.ctx.Err(); err != nil {
			return err
		}
		if err = b.applySheet(book, op); err != nil {
			return fmt.Errorf("operation %d: %w", i+1, err)
		}
		if b.low && i%8 == 0 {
			if err = b.checkpoint(); err != nil {
				return err
			}
		}
	}
	return book.Write(b.out)
}

func (b *officeFile) previewSheets(f *excelize.File) error {
	parts := b.sheetParts()
	for i, name := range f.GetSheetList() {
		if !b.page(i + 1) {
			continue
		}
		b.pageLabel = ""
		if !b.line(0, fmt.Sprintf("Sheet %d: %s", i+1, name)) {
			break
		}
		b.pageLabel = fmt.Sprintf("Sheet %d ", i+1)
		if err := b.sheetLayout(f, parts[name]); err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}
		rows, err := f.Rows(name)
		if err != nil {
			return err
		}
		for n := 1; (b.End == 0 || n <= b.End) && rows.Next(); n++ {
			if n%128 == 0 {
				if err = b.checkpoint(); err != nil {
					rows.Close()
					return err
				}
			}
			if n < b.Start {
				continue
			}
			values, err := rows.Columns()
			if err != nil {
				rows.Close()
				return err
			}
			var line strings.Builder
			for col, v := range values {
				ref, _ := excelize.CoordinatesToCellName(col+1, n)
				formula, err := f.GetCellFormula(name, ref)
				if err != nil {
					rows.Close()
					return err
				}
				if formula != "" {
					v = "=" + strings.TrimPrefix(formula, "=")
				}
				if v != "" {
					fmt.Fprintf(&line, "%s=%q ", ref, v)
				}
				if line.Len() > 65536 {
					break
				}
			}
			if line.Len() > 0 && !b.line(n, line.String()) {
				return rows.Close()
			}
		}
		if err = errors.Join(rows.Error(), rows.Close()); err != nil {
			return err
		}
	}
	return nil
}

func (b *officeFile) applySheet(f *excelize.File, o officeOp) error {
	name := o.Sheet
	if o.Op == "add_sheet" {
		if n, _ := f.GetSheetIndex(name); n >= 0 {
			return errors.New("sheet already exists")
		}
		_, err := f.NewSheet(name)
		return err
	}
	if name == "" {
		name = f.GetSheetName(0)
	}
	if n, err := f.GetSheetIndex(name); err != nil || n < 0 {
		return fmt.Errorf("unknown worksheet %q", name)
	}
	if o.Op == "rename_sheet" {
		return f.SetSheetName(name, o.Text)
	}
	if o.Cell == "" {
		return errors.New("cell is required")
	}
	col, row, err := b.cell(o.Cell)
	if err != nil {
		return err
	}
	if o.End == "" {
		o.End = o.Cell
	}
	endCol, endRow, err := b.cell(o.End)
	if err != nil {
		return err
	}
	if endRow < row || endCol < col {
		return errors.New("inverted cell range")
	}
	area := int64(endCol-col+1) * int64(endRow-row+1)
	if area > 1000000 || b.low && area > 12000 {
		return errors.New("split large ranges into smaller operations")
	}
	areaRef := o.Cell + ":" + o.End
	switch o.Op {
	case "freeze":
		pane := "bottomRight"
		if col == 1 {
			pane = "bottomLeft"
		} else if row == 1 {
			pane = "topRight"
		}
		if col == 1 && row == 1 {
			return f.SetPanes(name, nil)
		}
		return f.SetPanes(name, &excelize.Panes{Freeze: true, XSplit: col - 1, YSplit: row - 1, TopLeftCell: o.Cell, ActivePane: pane})
	case "validation":
		if len(o.Rows) != 1 || len(o.Rows[0]) == 0 {
			return errors.New("provide one row of dropdown choices")
		}
		dv := excelize.NewDataValidation(true)
		dv.SetSqref(areaRef)
		if err := dv.SetDropList(o.Rows[0]); err != nil {
			return err
		}
		return f.AddDataValidation(name, dv)
	case "conditional":
		if o.Fill == "" || o.Value == "" {
			return errors.New("conditional needs fill and value")
		}
		idx, err := f.NewConditionalStyle(&excelize.Style{Fill: excelize.Fill{Type: "pattern", Pattern: 1, Color: []string{o.Fill}}})
		if err != nil {
			return err
		}
		return f.SetConditionalFormat(name, areaRef, []excelize.ConditionalFormatOptions{{Type: "cell", Criteria: o.Criteria, Format: &idx, Value: o.Value}})
	case "sparkline":
		if col != endCol && row != endRow {
			return errors.New("sparkline needs one row or column")
		}
		if _, _, err := b.cell(o.Target); err != nil {
			return err
		}
		if o.Kind == "" {
			o.Kind = "line"
		}
		return f.AddSparkline(name, &excelize.SparklineOptions{Location: []string{o.Target}, Range: []string{name + "!" + areaRef}, Type: o.Kind})
	case "pivot":
		a, z, ok := strings.Cut(o.Target, ":")
		if !ok || o.Group == "" || o.Value == "" {
			return errors.New("pivot needs target range and group/value headers")
		}
		x, y, err := b.cell(a)
		if err != nil {
			return err
		}
		u, v, err := b.cell(z)
		if err != nil {
			return err
		}
		if x >= u || y >= v || x <= endCol && u >= col && y <= endRow && v >= row {
			return errors.New("invalid or overlapping pivot target")
		}
		if o.Kind == "" {
			o.Kind = "Sum"
		}
		if o.Kind != "Sum" && o.Kind != "Count" && o.Kind != "Average" {
			return errors.New("unknown pivot aggregation")
		}
		return f.AddPivotTable(&excelize.PivotTableOptions{DataRange: name + "!" + areaRef, PivotTableRange: name + "!" + o.Target, Rows: []excelize.PivotTableField{{Data: o.Group}}, Data: []excelize.PivotTableField{{Data: o.Value, Subtotal: o.Kind, Name: o.Kind + " of " + o.Value}}, RowGrandTotals: true, ColGrandTotals: true})

	case "write":
		if len(o.Rows) == 0 {
			return errors.New("write requires rows")
		}
		for y, values := range o.Rows {
			if len(values) == 0 {
				return errors.New("empty input row")
			}
			if y%64 == 0 {
				if err = b.checkpoint(); err != nil {
					return err
				}
			}
			for x, value := range values {
				ref, err := excelize.CoordinatesToCellName(col+x, row+y)
				if err != nil {
					return err
				}
				if _, _, err = b.cell(ref); err != nil {
					return err
				}
				if utf8.RuneCountInString(value) > 32767 {
					return fmt.Errorf("cell %s is too long", ref)
				}
				if o.Numbers {
					if n, e := strconv.ParseFloat(value, 64); e == nil && !math.IsInf(n, 0) && !math.IsNaN(n) {
						if err = f.SetCellFloat(name, ref, n, -1, 64); err != nil {
							return err
						}
						continue
					}
				}
				if err = f.SetCellStr(name, ref, value); err != nil {
					return err
				}
			}
		}
		return nil
	case "image":
		data, mime, err := b.image(o.Image)
		if err != nil {
			return err
		}
		ext := ".png"
		if mime == "image/jpeg" {
			ext = ".jpg"
		}
		return f.AddPictureFromBytes(name, o.Cell, &excelize.Picture{File: data, Extension: ext, Format: &excelize.GraphicOptions{AltText: o.Text}})
	case "formula":
		formula := strings.TrimPrefix(o.Text, "=")
		if formula == "" {
			return errors.New("empty formula")
		}
		return f.SetCellFormula(name, o.Cell, formula)
	case "merge":
		return f.MergeCell(name, o.Cell, o.End)
	case "unmerge":
		return f.UnmergeCell(name, o.Cell, o.End)
	case "width":
		from, _ := excelize.ColumnNumberToName(col)
		to, _ := excelize.ColumnNumberToName(endCol)
		return f.SetColWidth(name, from, to, float64(o.Width))
	case "style":
		style := excelize.Style{Font: &excelize.Font{Bold: o.Bold, Italic: o.Italic, Color: o.Color, Size: float64(o.Size)}}
		if o.Fill != "" {
			style.Fill = excelize.Fill{Type: "pattern", Pattern: 1, Color: []string{o.Fill}}
		}
		if o.Text != "" {
			style.CustomNumFmt = &o.Text
		}
		id, err := f.NewStyle(&style)
		if err != nil {
			return err
		}
		return f.SetCellStyle(name, o.Cell, o.End, id)
	case "table":
		if row == endRow {
			return errors.New("table requires header and data rows")
		}
		return f.AddTable(name, &excelize.Table{Range: o.Cell + ":" + o.End, Name: o.Title, StyleName: "TableStyleMedium2"})
	case "chart":
		if endCol <= col || endRow <= row {
			return errors.New("chart needs a header row and category column")
		}
		anchor := o.Text
		if _, _, err = b.cell(anchor); err != nil {
			return fmt.Errorf("chart anchor: %w", err)
		}
		prefix := "'" + strings.ReplaceAll(name, "'", "''") + "'!"
		ref := func(c, r int) string { v, _ := excelize.CoordinatesToCellName(c, r, true); return v }
		ct, ok := map[string]excelize.ChartType{"": excelize.Col, "column": excelize.Col, "bar": excelize.Bar, "line": excelize.Line, "area": excelize.Area, "pie": excelize.Pie, "doughnut": excelize.Doughnut, "scatter": excelize.Scatter}[o.Kind]
		if !ok {
			return errors.New("unknown chart kind")
		}
		if ct == excelize.Pie && endCol != col+1 {
			return errors.New("pie chart needs one series")
		}
		chart := excelize.Chart{Type: ct, Title: excelize.ChartTitle{Paragraph: []excelize.RichTextRun{{Text: o.Title}}}}
		for c := col + 1; c <= endCol; c++ {
			chart.Series = append(chart.Series, excelize.ChartSeries{Name: prefix + ref(c, row), Categories: prefix + ref(col, row+1) + ":" + ref(col, endRow), Values: prefix + ref(c, row+1) + ":" + ref(c, endRow)})
		}
		return f.AddChart(name, anchor, &chart)
	}
	return fmt.Errorf("unknown XLSX operation %q", o.Op)
}
