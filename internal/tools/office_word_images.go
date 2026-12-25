package tools

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"strconv"

	"github.com/beevik/etree"
)

func (e *wordExtras) nextDrawingID() string {
	if e.drawingID == 0 {
		for _, pr := range e.body.FindElements(".//docPr") {
			if id, err := strconv.Atoi(pr.SelectAttrValue("id", "")); err == nil {
				e.drawingID = max(e.drawingID, id)
			}
		}
	}
	e.drawingID++
	return strconv.Itoa(e.drawingID)
}

func (e *wordExtras) imageSize(data []byte, o officeOp) (string, string, error) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width < 1 || cfg.Height < 1 {
		return "", "", errors.New("invalid picture dimensions")
	}
	if o.Width == 0 && o.Height == 0 {
		size := e.body.FindElement("./sectPr/pgSz")
		margins := e.body.FindElement("./sectPr/pgMar")
		usable := func(key, a, b string, def int) float64 {
			return float64(max(20, wordInt(size, key, def)-wordInt(margins, a, 1440)-wordInt(margins, b, 1440))) / 20
		}
		maxW, maxH := usable("w:w", "w:left", "w:right", 12240), usable("w:h", "w:top", "w:bottom", 15840)
		scale := min(0.75, maxW/float64(cfg.Width), maxH/float64(cfg.Height))
		return fmt.Sprint(max(1, int(float64(cfg.Width)*scale*12700))), fmt.Sprint(max(1, int(float64(cfg.Height)*scale*12700))), nil
	}
	return wordExtent(o, float64(cfg.Width), float64(cfg.Height))
}

func wordExtent(o officeOp, x, y float64) (string, string, error) {
	if x <= 0 || y <= 0 {
		return "", "", errors.New("invalid picture aspect ratio")
	}
	w, h := float64(o.Width), float64(o.Height)
	if w == 0 {
		w = h * x / y
	}
	if h == 0 {
		h = w * y / x
	}
	if !(w > 0 && w <= 10000 && h > 0 && h <= 10000) {
		return "", "", errors.New("invalid resized image dimensions")
	}
	return strconv.Itoa(max(1, int(w*12700+0.5))), strconv.Itoa(max(1, int(h*12700+0.5))), nil
}

func wordPictures(p *etree.Element) []*etree.Element {
	var pictures []*etree.Element
	for _, drawing := range p.FindElements(".//drawing") {
		for _, pic := range drawing.ChildElements() {
			if (pic.Tag == "inline" || pic.Tag == "anchor") && pic.FindElement(".//blip") != nil {
				pictures = append(pictures, pic)
			}
		}
	}
	return pictures
}

func formatWordImage(p, pic *etree.Element, o officeOp) error {
	if o.Align == "justify" {
		return errors.New("images use left, center or right alignment")
	}
	extent := pic.SelectElement("extent")
	if extent == nil {
		return errors.New("missing picture extent")
	}
	if o.Op == "format_image" {
		if o.Text != "" {
			if pr := pic.SelectElement("docPr"); pr != nil {
				pr.CreateAttr("descr", o.Text)
			}
		}
		if o.Width != 0 || o.Height != 0 {
			x, _ := strconv.ParseFloat(extent.SelectAttrValue("cx", ""), 64)
			y, _ := strconv.ParseFloat(extent.SelectAttrValue("cy", ""), 64)
			w, h, err := wordExtent(o, x, y)
			if err != nil {
				return err
			}
			for _, elem := range []*etree.Element{extent, pic.FindElement(".//xfrm/ext")} {
				if elem != nil {
					elem.CreateAttr("cx", w)
					elem.CreateAttr("cy", h)
				}
			}
		}
	}
	if o.Wrap != "" || pic.Tag == "anchor" && o.Align != "" {
		if err := positionPicture(pic, o); err != nil {
			return err
		}
	}
	if o.Align != "" {
		formatWordParagraph(p, officeOp{Align: o.Align})
	}
	if o.Caption != "" || o.Numbered {
		wordValue(wordProp(p, "pPr"), "keepNext", "1")
		parent := p.Parent()
		cp := etree.NewElement("w:p")
		// Reuse an adjacent caption rather than duplicating it on each edit.
		for _, n := range parent.Child[p.Index()+1:] {
			next, ok := n.(*etree.Element)
			if !ok {
				continue
			}
			if o.Op == "format_image" && next.Tag == "p" && next.FindElement("./pPr/pStyle[@w:val='Caption']") != nil {
				// A caption can carry bookmarks, comments or links referenced
				// elsewhere. Only replace plain text and simple Figure fields.
				for _, part := range next.ChildElements() {
					switch part.Tag {
					case "pPr":
						if part.SelectElement("sectPr") != nil {
							return errors.New("cannot replace a caption containing a section break")
						}
					case "r":
						for _, v := range part.ChildElements() {
							if v.Tag != "t" && v.Tag != "rPr" {
								return errors.New("cannot replace a complex caption")
							}
						}
					case "fldSimple":
						if part.SelectAttrValue("w:instr", "") != ` SEQ Figure \* ARABIC ` {
							return errors.New("cannot replace a caption containing other fields")
						}
					default:
						return errors.New("cannot replace a complex caption")
					}
				}
				cp = next
				for _, part := range cp.ChildElements() {
					if part.Tag != "pPr" {
						cp.RemoveChild(part)
					}
				}
				parent.RemoveChild(next)
			}
			break
		}
		parent.InsertChildAt(p.Index()+1, cp)
		pr := wordProp(cp, "pPr")
		wordValue(pr, "pStyle", "Caption")
		align := o.Align
		if align == "" {
			align = "center"
		}
		wordValue(pr, "jc", align)
		if o.Numbered {
			wordText(cp, "Figure ")
			wordField(cp, "SEQ Figure \\* ARABIC", "1")
			if o.Caption != "" {
				wordText(cp, ". ")
			}
		}
		wordText(cp, o.Caption)
	}
	return nil
}

func positionPicture(pic *etree.Element, o officeOp) error {
	if o.Wrap == "" {
		pos := pic.SelectElement("positionH")
		if pos == nil {
			return errors.New("missing anchor position")
		}
		for _, t := range pos.ChildElements() {
			pos.RemoveChild(t)
		}
		pic.CreateAttr("simplePos", "0")
		pos.CreateAttr("relativeFrom", "column")
		child(pos, "wp:align").SetText(o.Align)
		pic.CreateAttr("xmlns:wp", "http://schemas.openxmlformats.org/drawingml/2006/wordprocessingDrawing")
		return nil
	}
	pic.CreateAttr("xmlns:wp", "http://schemas.openxmlformats.org/drawingml/2006/wordprocessingDrawing")
	pic.Space = "wp"
	for _, t := range pic.ChildElements() {
		switch t.Tag {
		case "simplePos", "positionH", "positionV", "wrapNone", "wrapSquare", "wrapTight", "wrapThrough", "wrapTopAndBottom", "sizeRelH", "sizeRelV":
			pic.RemoveChild(t)
		}
	}
	for _, k := range []string{"simplePos", "relativeHeight", "behindDoc", "locked", "layoutInCell", "allowOverlap", "hidden"} {
		pic.RemoveAttr(k)
	}
	if o.Wrap == "inline" {
		pic.Tag = "inline"
		return nil
	}
	pic.Tag = "anchor"
	for k, v := range map[string]string{"simplePos": "0", "relativeHeight": "1", "behindDoc": "0", "locked": "0", "layoutInCell": "1", "allowOverlap": "0"} {
		pic.CreateAttr(k, v)
	}
	pic.InsertChildAt(0, child(pic, "wp:simplePos", "x", "0", "y", "0"))
	h := child(pic, "wp:positionH", "relativeFrom", "column")
	a := o.Align
	if a == "" {
		a = "left"
	}
	child(h, "wp:align").SetText(a)
	pic.InsertChildAt(1, h)
	v := child(pic, "wp:positionV", "relativeFrom", "paragraph")
	child(v, "wp:posOffset").SetText("0")
	pic.InsertChildAt(2, v)
	var wrap *etree.Element
	switch o.Wrap {
	case "square":
		wrap = child(pic, "wp:wrapSquare", "wrapText", "bothSides")
	case "tight":
		wrap = child(pic, "wp:wrapTight", "wrapText", "bothSides")
		poly := child(wrap, "wp:wrapPolygon", "edited", "0")
		child(poly, "wp:start", "x", "0", "y", "0")
		for _, pt := range [][2]string{{"0", "21600"}, {"21600", "21600"}, {"21600", "0"}, {"0", "0"}} {
			child(poly, "wp:lineTo", "x", pt[0], "y", pt[1])
		}
	case "top_bottom":
		wrap = child(pic, "wp:wrapTopAndBottom")
	default:
		return errors.New("invalid wrap")
	}
	pr := pic.SelectElement("docPr")
	if pr == nil {
		return errors.New("missing drawing properties")
	}
	pic.InsertChildAt(pr.Index(), wrap)
	return nil
}

// Caption insertion shifts paragraph numbers. Cache simple Figure fields in
// final document order, including when edits were applied in reverse.
func cacheWordFigures(body *etree.Element) {
	n := 0
	for _, field := range wordDescendants(body, "fldSimple") {
		if field.SelectAttrValue("w:instr", "") != ` SEQ Figure \* ARABIC ` {
			continue
		}
		n++
		if t := field.FindElement("./r/t"); t != nil {
			t.SetText(strconv.Itoa(n))
		}
	}
}
