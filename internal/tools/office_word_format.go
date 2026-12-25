package tools

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/beevik/etree"
)

var wordEffects = map[string]string{
	"caps": "caps", "small_caps": "smallCaps", "double_strike": "dstrike", "outline": "outline", "shadow": "shadow", "emboss": "emboss", "imprint": "imprint", "hidden": "vanish", "no_proof": "noProof", "snap_to_grid": "snapToGrid",
	"bold": "b", "italic": "i", "strike": "strike", "underline": "u",
}

func (o officeOp) checkWord() error {
	if (o.Caption != "" || o.Numbered || o.Wrap != "") && o.Op != "image" && o.Op != "format_image" {
		return errors.New("use image or format_image for captions and wrapping")
	}
	if o.Op == "format_image" && o.Align == "" && o.Caption == "" && !o.Numbered && o.Wrap == "" && o.Text == "" && o.Width == 0 && o.Height == 0 {
		return errors.New("specify a picture change")
	}
	for _, effect := range o.Effects {
		if wordEffects[strings.TrimPrefix(effect, "-")] == "" {
			return fmt.Errorf("unknown text effect %q", effect)
		}
	}
	if len(o.StyleID) > 253 || len(o.RunStyle) > 253 {
		return errors.New("style identifier too long")
	}
	switch o.Align {
	case "", "left", "right", "center", "justify":
	default:
		return errors.New("invalid alignment")
	}
	switch o.Wrap {
	case "", "inline", "square", "tight", "top_bottom":
	default:
		return errors.New("invalid image wrap")
	}
	switch o.Vertical {
	case "", "top", "center", "bottom":
	default:
		return errors.New("invalid cell vertical alignment")
	}
	switch o.Highlight {
	case "", "black", "blue", "cyan", "green", "magenta", "red", "yellow", "white", "darkBlue", "darkCyan", "darkGreen", "darkMagenta", "darkRed", "darkYellow", "darkGray", "lightGray", "none":
	default:
		return errors.New("invalid Word highlight color")
	}
	if o.LineSpacing < 0 || o.LineSpacing > 20 || o.LineSpacing > 0 && o.LineSpacing < 0.1 {
		return errors.New("invalid line spacing")
	}
	for _, v := range []*int{o.SpaceBefore, o.SpaceAfter, o.FirstLine} {
		if v != nil && (*v > 1440 || *v < 0 && (v != o.FirstLine || *v < -1440)) {
			return errors.New("invalid spacing or indentation")
		}
	}
	if o.Before < 0 || o.After < 0 || o.Before != 0 && o.After != 0 {
		return errors.New("use either before or after with a positive paragraph number")
	}
	if o.Before != 0 || o.After != 0 {
		switch o.Op {
		case "format", "format_table", "format_image", "header", "footer", "page", "replace", "margins":
			return errors.New("before and after only apply to inserted blocks")
		}
	}
	if o.Paragraph != 0 && o.Op != "format" && o.Op != "format_image" && o.Op != "format_table" {
		return errors.New("use format, format_image or format_table for a paragraph target")
	}
	if len(o.Font) > 128 {
		return errors.New("font name too long")
	}
	return nil
}

// Keep property children in schema order even when updating an existing run.
func wordProp(parent *etree.Element, tag string) *etree.Element {
	if p := parent.SelectElement(tag); p != nil {
		return p
	}
	order := "pPr rPr tblPr tcPr"
	switch parent.Tag {
	case "pPr":
		order = "pStyle keepNext keepLines pageBreakBefore framePr widowControl numPr suppressLineNumbers pBdr shd tabs suppressAutoHyphens kinsoku wordWrap overflowPunct topLinePunct autoSpaceDE autoSpaceDN bidi adjustRightInd snapToGrid spacing ind contextualSpacing mirrorIndents suppressOverlap jc textDirection textAlignment textboxTightWrap outlineLvl divId cnfStyle rPr sectPr pPrChange"
	case "rPr":
		order = "rStyle rFonts b bCs i iCs caps smallCaps strike dstrike outline shadow emboss imprint noProof snapToGrid vanish webHidden color spacing w kern position sz szCs highlight u effect bdr shd fitText vertAlign rtl cs em lang eastAsianLayout specVanish oMath rPrChange"
	case "tblPr":
		order = "tblStyle tblpPr tblOverlap bidiVisual tblStyleRowBandSize tblStyleColBandSize tblW jc tblCellSpacing tblInd tblBorders shd tblLayout tblCellMar tblLook tblCaption tblDescription tblPrChange"
	case "tcPr":
		order = "cnfStyle tcW gridSpan hMerge vMerge tcBorders shd noWrap tcMar textDirection tcFitText vAlign hideMark tcPrChange"
	case "sectPr":
		order = "headerReference footerReference footnotePr endnotePr type pgSz pgMar paperSrc pgBorders lnNumType pgNumType cols formProt vAlign noEndnote titlePg textDirection bidi rtlGutter docGrid"
	}
	rank := func(k string) int { return strings.Index(" "+order+" ", " "+k+" ") }
	at := rank(tag)
	p := etree.NewElement("w:" + tag)
	for _, c := range parent.ChildElements() {
		if r := rank(c.Tag); r < 0 || r > at {
			parent.InsertChildAt(c.Index(), p)
			return p
		}
	}
	parent.AddChild(p)
	return p
}

func wordValue(parent *etree.Element, tag, value string) {
	wordProp(parent, tag).CreateAttr("w:val", value)
}
func wordField(p *etree.Element, code, cached string) {
	f := child(p, "w:fldSimple", "w:instr", " "+code+" ", "w:dirty", "true")
	wordText(f, cached)
}

// etree's descendant queries are breadth-first. Word requires document
// order for table cells, hyperlinks and field results nested inside a run.
func wordDescendants(root *etree.Element, tag string) []*etree.Element {
	var found []*etree.Element
	ns := root.NamespaceURI()
	var visit func(*etree.Element)
	visit = func(parent *etree.Element) {
		for _, token := range parent.Child {
			e, ok := token.(*etree.Element)
			if !ok {
				continue
			}
			if e.Tag == tag && e.NamespaceURI() == ns {
				found = append(found, e)
			}
			if root.Tag == "p" && e.Tag == "p" {
				continue
			}
			visit(e)
		}
	}
	visit(root)
	return found
}
func wordParagraphs(body *etree.Element) []*etree.Element { return wordDescendants(body, "p") }

func (e *wordExtras) at(n int) (*etree.Element, error) {
	ps := wordParagraphs(e.body)
	if n < 1 || n > len(ps) {
		return nil, fmt.Errorf("paragraph %d does not exist (1..%d)", n, len(ps))
	}
	return ps[n-1], nil
}
func (e *wordExtras) place(item *etree.Element, o officeOp) error {
	if n := max(o.Before, o.After); n > 0 {
		p, err := e.at(n)
		if err != nil {
			return err
		}
		i := p.Index()
		if o.After > 0 {
			i++
		}
		if item.Tag == "tbl" && p.Parent() != e.body {
			return errors.New("insert tables next to body paragraphs")
		}
		p.Parent().InsertChildAt(i, item)
	} else if sec := e.body.SelectElement("sectPr"); sec != nil {
		e.body.InsertChildAt(sec.Index(), item)
	} else {
		e.body.AddChild(item)
	}
	return nil
}

// Direct formatting can multiply a small request across thousands of runs.
// Charge estimated XML growth before creating any properties in the worker.
func (b *officeFile) checkWordGrowth(target *etree.Element, o officeOp) error {
	if !b.low {
		return nil
	}
	perRun := len(o.Font)*4 + len(o.RunStyle) + len(o.Effects)*32
	for _, enabled := range []bool{o.Bold, o.Italic, o.Strike, o.Underline, o.Size > 0, o.Color != "", o.Highlight != "", o.Shading != "", o.Font != "", o.RunStyle != ""} {
		if enabled {
			perRun += 48
		}
	}
	if perRun > 0 {
		b.growth += int64(perRun+16) * int64(len(wordDescendants(target, "r")))
	}
	if target.Tag == "tbl" {
		b.growth += int64(len(wordDescendants(target, "tc"))) * 256
	}
	if b.growth > 1<<20 {
		return errors.New("split large Word formatting edits on iSH")
	}
	return nil
}

func (e *wordExtras) edit(b *officeFile, o officeOp) error {
	p, err := e.at(o.Paragraph)
	if err != nil {
		return err
	}
	switch o.Op {
	case "format":
		if err := b.checkWordGrowth(p, o); err != nil {
			return err
		}
		formatWordParagraph(p, o)
		return nil
	case "format_table":
		for a := p.Parent(); a != nil; a = a.Parent() {
			if a.Tag == "tbl" {
				if err := b.checkWordGrowth(a, o); err != nil {
					return err
				}
				return formatWordTable(a, o)
			}
		}
		return errors.New("paragraph is outside a table")
	default:
		pictures := wordPictures(p)
		if len(pictures) != 1 {
			return errors.New("target a paragraph with exactly one picture")
		}
		return formatWordImage(p, pictures[0], o)
	}
}

func formatWordParagraph(p *etree.Element, o officeOp) {
	if o.StyleID != "" {
		wordValue(wordProp(p, "pPr"), "pStyle", o.StyleID)
	}
	if o.Align != "" || o.LineSpacing != 0 || o.SpaceBefore != nil || o.SpaceAfter != nil || o.FirstLine != nil {
		pr := wordProp(p, "pPr")
		if o.Align != "" {
			a := o.Align
			if a == "justify" {
				a = "both"
			}
			wordValue(pr, "jc", a)
		}
		if o.FirstLine != nil {
			ind := wordProp(pr, "ind")
			key, other := "firstLine", "hanging"
			v := *o.FirstLine
			if v < 0 {
				key, other = other, key
				v = -v
			}
			ind.RemoveAttr("w:" + other)
			ind.CreateAttr("w:"+key, strconv.Itoa(v*20))
		}
		if o.LineSpacing != 0 || o.SpaceBefore != nil || o.SpaceAfter != nil {
			sp := wordProp(pr, "spacing")
			if o.LineSpacing != 0 {
				sp.CreateAttr("w:line", strconv.Itoa(int(o.LineSpacing*240+0.5)))
				sp.CreateAttr("w:lineRule", "auto")
			}
			if o.SpaceBefore != nil {
				sp.CreateAttr("w:before", strconv.Itoa(*o.SpaceBefore*20))
			}
			if o.SpaceAfter != nil {
				sp.CreateAttr("w:after", strconv.Itoa(*o.SpaceAfter*20))
			}
		}
	}
	if o.RunStyle == "" && o.Shading == "" && len(o.Effects) == 0 && o.Font == "" && !o.Bold && !o.Italic && !o.Underline && !o.Strike && o.Highlight == "" && o.Size == 0 && o.Color == "" {
		return
	}
	for _, r := range wordDescendants(p, "r") {
		pr := wordProp(r, "rPr")
		if o.Font != "" {
			fonts := wordProp(pr, "rFonts")
			for _, key := range []string{"ascii", "hAnsi", "eastAsia", "cs"} {
				fonts.CreateAttr("w:"+key, o.Font)
				fonts.RemoveAttr("w:" + key + "Theme")
			}
		}
		if o.Bold {
			wordValue(pr, "b", "1")
		}
		if o.Italic {
			wordValue(pr, "i", "1")
		}
		if o.Underline {
			wordValue(pr, "u", "single")
		}
		if o.Strike {
			wordValue(pr, "strike", "1")
		}
		if o.RunStyle != "" {
			wordValue(pr, "rStyle", o.RunStyle)
		}
		if o.Shading != "" {
			sh := wordProp(pr, "shd")
			sh.CreateAttr("w:val", "clear")
			sh.CreateAttr("w:fill", o.Shading)
			sh.RemoveAttr("w:themeFill")
		}
		for _, effect := range o.Effects {
			name := strings.TrimPrefix(effect, "-")
			val := "1"
			if name != effect {
				val = "0"
			}
			if name == "underline" {
				if val == "1" {
					val = "single"
				} else {
					val = "none"
				}
			}
			wordValue(pr, wordEffects[name], val)
		}
		if o.Color != "" {
			wordValue(pr, "color", o.Color)
			wordProp(pr, "color").RemoveAttr("w:themeColor")
		}
		if o.Highlight != "" {
			wordValue(pr, "highlight", o.Highlight)
		}
		if o.Size > 0 {
			wordValue(pr, "sz", strconv.Itoa(o.Size*2))
		}
	}
}

func wordPage(sec *etree.Element, o officeOp) error {
	size := wordProp(sec, "pgSz")
	w, h := 12240, 15840
	switch o.Paper {
	case "":
		w = wordInt(size, "w:w", w)
		h = wordInt(size, "w:h", h)
	case "a4":
		w, h = 11906, 16838
	case "a3":
		w, h = 16838, 23811
	case "letter":
	case "legal":
		h = 20160
	default:
		return errors.New("invalid paper size")
	}
	orientation := o.Orientation
	if orientation == "" {
		orientation = size.SelectAttrValue("w:orient", "portrait")
	}
	if orientation != "portrait" && orientation != "landscape" {
		return errors.New("invalid orientation")
	}
	if (orientation == "landscape") != (w > h) {
		w, h = h, w
	}
	size.CreateAttr("w:w", strconv.Itoa(w))
	size.CreateAttr("w:h", strconv.Itoa(h))
	size.CreateAttr("w:orient", orientation)
	return nil
}
func wordInt(e *etree.Element, key string, fallback int) int {
	if e != nil {
		if v, err := strconv.Atoi(e.SelectAttrValue(key, "")); err == nil && v >= 0 && v <= 31680 {
			return v
		}
	}
	return fallback
}

func formatWordTable(t *etree.Element, o officeOp) error {
	if o.StyleID != "" {
		wordValue(wordProp(t, "tblPr"), "tblStyle", o.StyleID)
		o.StyleID = ""
	}
	grid := t.SelectElement("tblGrid")
	if len(o.Columns) > 0 {
		if grid == nil || len(o.Columns) != len(grid.SelectElements("gridCol")) {
			return errors.New("provide one width in points per table column")
		}
		total := 0
		for i, col := range grid.SelectElements("gridCol") {
			width := o.Columns[i]
			if width < 1 || width > 1440 {
				return errors.New("invalid table column width")
			}
			total += width
			if total > 1584 {
				return errors.New("table wider than 22 inches")
			}
			col.CreateAttr("w:w", strconv.Itoa(width*20))
		}
		pr := wordProp(t, "tblPr")
		tw := wordProp(pr, "tblW")
		tw.CreateAttr("w:type", "dxa")
		tw.CreateAttr("w:w", strconv.Itoa(total*20))
		wordProp(pr, "tblLayout").CreateAttr("w:type", "fixed")
	}
	if o.Border != "" {
		borders := wordProp(wordProp(t, "tblPr"), "tblBorders")
		for _, side := range []string{"top", "left", "bottom", "right", "insideH", "insideV"} {
			edge := borders.SelectElement(side)
			if edge == nil {
				edge = child(borders, "w:"+side)
			}
			edge.CreateAttr("w:val", "single")
			edge.CreateAttr("w:sz", "8")
			edge.CreateAttr("w:color", o.Border)
		}
	}
	for _, row := range t.SelectElements("tr") {
		idx := 0
		for _, tc := range row.SelectElements("tc") {
			if o.Vertical != "" || o.Fill != "" || len(o.Columns) > 0 {
				pr := wordProp(tc, "tcPr")
				if o.Fill != "" {
					sh := wordProp(pr, "shd")
					sh.CreateAttr("w:val", "clear")
					sh.CreateAttr("w:fill", o.Fill)
				}
				if o.Vertical != "" {
					wordValue(pr, "vAlign", o.Vertical)
				}
				if len(o.Columns) > 0 {
					span := wordInt(pr.SelectElement("gridSpan"), "w:val", 1)
					if span == 0 || idx+span > len(o.Columns) {
						return errors.New("invalid cell span")
					}
					width := 0
					for _, v := range o.Columns[idx : idx+span] {
						width += v
					}
					idx += span
					cw := wordProp(pr, "tcW")
					cw.CreateAttr("w:type", "dxa")
					cw.CreateAttr("w:w", strconv.Itoa(width*20))
				}
			}
			for _, p := range tc.SelectElements("p") {
				formatWordParagraph(p, o)
			}
		}
	}
	return nil
}
