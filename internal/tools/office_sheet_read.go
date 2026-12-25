package tools

import (
	"encoding/xml"
	"fmt"
	"io"
	"path"
	"strconv"
	"strings"

	"github.com/xuri/excelize/v2"
)

// Resolve relationships instead of assuming sheet order matches sheetN.xml.
func (b *officeFile) sheetParts() map[string]string {
	workbook, err := partXML(b.pkg, "xl/workbook.xml")
	if err != nil {
		return nil
	}
	targets := b.sheetRelationships("xl/workbook.xml", "worksheet")
	parts := map[string]string{}
	for _, s := range workbook.Root().FindElements("./sheets/sheet") {
		parts[s.SelectAttrValue("name", "")] = targets[s.SelectAttrValue("r:id", "")]
	}
	return parts
}

func (b *officeFile) sheetRelationships(part, kind string) map[string]string {
	rels, err := partXML(b.pkg, path.Join(path.Dir(part), "_rels", path.Base(part)+".rels"))
	if err != nil {
		return nil
	}
	targets := map[string]string{}
	for _, r := range rels.Root().ChildElements() {
		target := r.SelectAttrValue("Target", "")
		if !strings.HasSuffix(r.SelectAttrValue("Type", ""), "/"+kind) || r.SelectAttrValue("TargetMode", "") == "External" {
			continue
		}
		if !path.IsAbs(target) {
			target = path.Join("/", path.Dir(part), target)
		}
		targets[r.SelectAttrValue("Id", "")] = strings.TrimPrefix(target, "/")
	}
	return targets
}

func (b *officeFile) sheetDrawing(part string) error {
	if part == "" {
		return nil
	}
	file, err := b.pkg.Open(part)
	if err != nil {
		return err
	}
	defer file.Close()
	dec := xml.NewDecoder(file)
	for {
		token, err := dec.Token()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		start, ok := token.(xml.StartElement)
		if !ok || (start.Name.Local != "twoCellAnchor" && start.Name.Local != "oneCellAnchor") {
			continue
		}
		if err = b.ctx.Err(); err != nil {
			return err
		}
		var anchor struct {
			Col     int       `xml:"from>col"`
			Row     int       `xml:"from>row"`
			Picture *struct{} `xml:"pic"`
			Chart   *struct{} `xml:"graphicFrame>graphic>graphicData>chart"`
		}
		if err = dec.DecodeElement(&anchor, &start); err != nil {
			return err
		}
		kind := "drawing"
		if anchor.Picture != nil {
			kind = "image"
		} else if anchor.Chart != nil {
			kind = "chart"
		}
		ref, err := excelize.CoordinatesToCellName(anchor.Col+1, anchor.Row+1)
		if err == nil && !b.line(anchor.Row+1, kind+"="+ref) {
			return io.EOF
		}
	}
}

func sheetStyle(f *excelize.File, id int) string {
	s, err := f.GetStyle(id)
	if err != nil {
		return fmt.Sprintf("style=%d", id)
	}
	var out strings.Builder
	fmt.Fprintf(&out, "style=%d", id)
	if font := s.Font; font != nil {
		if font.Bold {
			out.WriteString(" bold")
		}
		if font.Italic {
			out.WriteString(" italic")
		}
		if font.Size > 0 {
			fmt.Fprintf(&out, " size=%g", font.Size)
		}
		if font.Color != "" {
			fmt.Fprintf(&out, " color=%s", font.Color)
		}
	}
	if len(s.Fill.Color) > 0 {
		fmt.Fprintf(&out, " fill=%s", s.Fill.Color[0])
	}
	if s.CustomNumFmt != nil {
		fmt.Fprintf(&out, " format=%q", *s.CustomNumFmt)
	}
	return out.String()
}

// Stream stored formatting, including blank styled cells. GetCellStyle would
// materialize sparse gaps. Coalesce adjacent cells with the same direct style.
func (b *officeFile) sheetLayout(f *excelize.File, part string) error {
	if part == "" {
		return nil
	}
	r, err := b.pkg.Open(part)
	if err != nil {
		return err
	}
	defer r.Close()
	dec := xml.NewDecoder(r)
	var first, last, row, id int
	styles := map[int]string{}
	flush := func() bool {
		if first == 0 {
			return true
		}
		ref, _ := excelize.CoordinatesToCellName(first, row)
		if last != first {
			end, _ := excelize.CoordinatesToCellName(last, row)
			ref += ":" + end
		}
		desc, ok := styles[id]
		if !ok {
			desc = sheetStyle(f, id)
			if len(styles) < 128 && len(desc) < 1024 {
				styles[id] = desc
			}
		}
		first = 0
		return b.line(row, ref+" ["+desc+"]")
	}
	for n := 0; ; n++ {
		if n%2048 == 0 {
			if err := b.checkpoint(); err != nil {
				return err
			}
		}
		token, err := dec.Token()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		start, ok := token.(xml.StartElement)
		if !ok {
			if end, ok := token.(xml.EndElement); ok && end.Name.Local == "row" && !flush() {
				return io.EOF
			}
			continue
		}
		attr := func(key string) string {
			for _, v := range start.Attr {
				if v.Name.Local == key {
					return v.Value
				}
			}
			return ""
		}
		var line string
		switch start.Name.Local {
		case "c":
			style, _ := strconv.Atoi(attr("s"))
			if style <= 0 {
				continue
			}
			col, y, e := excelize.CellNameToCoordinates(attr("r"))
			if e != nil || y < b.Start || b.End > 0 && y > b.End {
				continue
			}
			if first != 0 && (style != id || y != row || col != last+1) && !flush() {
				return io.EOF
			}
			if first == 0 {
				first = col
			}
			last, row, id = col, y, style
		case "drawing":
			if err := b.sheetDrawing(b.sheetRelationships(part, "drawing")[attr("id")]); err != nil {
				return err
			}
		case "mergeCell":
			line = "merge=" + attr("ref")
		case "col":
			if attr("width") == "" {
				continue
			}
			lo, _ := strconv.Atoi(attr("min"))
			hi, _ := strconv.Atoi(attr("max"))
			a, _ := excelize.ColumnNumberToName(lo)
			z, _ := excelize.ColumnNumberToName(hi)
			line = "columns=" + a + ":" + z + " width=" + attr("width")
		case "pane":
			line = "pane=" + attr("state") + " topLeft=" + attr("topLeftCell")
		case "dataValidation", "conditionalFormatting":
			line = start.Name.Local + "=" + attr("sqref")
		}
		if line != "" && !b.line(0, line) {
			return io.EOF
		}
	}
}
