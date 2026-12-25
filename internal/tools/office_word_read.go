package tools

import (
	"fmt"
	"github.com/beevik/etree"
	"strings"
)

// Report direct formatting only. Style inheritance and pagination depend on
// the viewer and installed fonts. Paragraph IDs follow the current XML order.
func (b *officeFile) inspectWord(body *etree.Element) error {
	if sec := body.SelectElement("sectPr"); sec != nil {
		if size := sec.SelectElement("pgSz"); size != nil {
			if !b.line(0, fmt.Sprintf("[page %s %gx%g pt]", size.SelectAttrValue("w:orient", "portrait"), float64(wordInt(size, "w:w", 12240))/20, float64(wordInt(size, "w:h", 15840))/20)) {
				return nil
			}
		}
	}
	for i, p := range wordParagraphs(body) {
		if i+1 < b.Start {
			continue
		}
		if b.End > 0 && i+1 > b.End {
			break
		}
		if i%128 == 0 {
			if err := b.checkpoint(); err != nil {
				return err
			}
		}
		_, s := wordRuns(p)
		var meta []string
		add := func(key, value string) {
			if value != "" {
				meta = append(meta, key+"="+value)
			}
		}
		if pr := p.SelectElement("pPr"); pr != nil {
			if st := pr.SelectElement("pStyle"); st != nil {
				add("style", st.SelectAttrValue("w:val", ""))
			}
			if jc := pr.SelectElement("jc"); jc != nil {
				a := jc.SelectAttrValue("w:val", "")
				if a == "both" {
					a = "justify"
				}
				add("align", a)
			}
			if n := pr.FindElement("./numPr/ilvl"); n != nil {
				add("level", n.SelectAttrValue("w:val", ""))
			}
			if sp := pr.SelectElement("spacing"); sp != nil {
				for _, k := range []string{"before", "after", "line"} {
					if n := wordInt(sp, "w:"+k, -1); n >= 0 {
						if k == "line" && sp.SelectAttrValue("w:lineRule", "auto") == "auto" {
							add("line_spacing", fmt.Sprint(float64(n)/240))
						} else {
							add("space_"+k, fmt.Sprint(float64(n)/20))
						}
					}
				}
			}
			if ind := pr.SelectElement("ind"); ind != nil {
				if n := wordInt(ind, "w:firstLine", -1); n >= 0 {
					add("first_line", fmt.Sprint(float64(n)/20))
				}
				if n := wordInt(ind, "w:hanging", -1); n >= 0 {
					add("first_line", fmt.Sprint(-float64(n)/20))
				}
			}
		}
		if cell := p.Parent(); cell.Tag == "tc" {
			meta = append(meta, "cell")
			if fill := cell.FindElement("./tcPr/shd"); fill != nil {
				add("fill", fill.SelectAttrValue("w:fill", ""))
			}
			if v := cell.FindElement("./tcPr/vAlign"); v != nil {
				add("vertical", v.SelectAttrValue("w:val", ""))
			}
			if tw := cell.FindElement("./tcPr/tcW"); tw != nil && tw.SelectAttrValue("w:type", "") == "dxa" {
				add("width", fmt.Sprint(float64(wordInt(tw, "w:w", 0))/20))
			}
			if row := cell.Parent(); row != nil && row.Parent() != nil {
				if border := row.Parent().FindElement("./tblPr/tblBorders/top"); border != nil {
					add("border", border.SelectAttrValue("w:color", ""))
				}
			}
		}
		// Avoid repeating attributes for every run in long paragraphs.
		if runs := wordDescendants(p, "r"); len(runs) > 0 && runs[0].SelectElement("rPr") != nil {
			pr := runs[0].SelectElement("rPr")
			for _, v := range pr.ChildElements() {
				val := v.SelectAttrValue("w:val", "")
				switch v.Tag {
				case "rStyle":
					add("run_style", val)
				case "shd":
					add("shading", v.SelectAttrValue("w:fill", ""))
				case "rFonts":
					add("font", v.SelectAttrValue("w:ascii", ""))
				case "sz":
					add("size", fmt.Sprint(float64(wordInt(v, "w:val", 0))/2))
				case "color", "highlight":
					add(v.Tag, val)
				default:
					if val != "0" && val != "false" && val != "none" {
						for name, tag := range wordEffects {
							if tag == v.Tag {
								meta = append(meta, name)
								break
							}
						}
					}
				}
			}
		}
		for _, pic := range wordPictures(p) {
			meta = append(meta, "image")
			if ext := pic.SelectElement("extent"); ext != nil {
				for _, k := range []string{"cx", "cy"} {
					var n int64
					if _, err := fmt.Sscan(ext.SelectAttrValue(k, ""), &n); err == nil {
						key := "width"
						if k == "cy" {
							key = "height"
						}
						add(key, fmt.Sprintf("%.2f", float64(n)/12700))
					}
				}
			}
			if d := pic.SelectElement("docPr"); d != nil {
				add("alt", d.SelectAttrValue("descr", ""))
			}
			if pic.Tag == "inline" {
				add("wrap", "inline")
			} else {
				for _, v := range pic.ChildElements() {
					switch v.Tag {
					case "wrapSquare":
						add("wrap", "square")
					case "wrapTight":
						add("wrap", "tight")
					case "wrapTopAndBottom":
						add("wrap", "top_bottom")
					}
				}
				if a := pic.FindElement("./positionH/align"); a != nil {
					add("anchor", a.Text())
				}
			}
		}
		if f := p.SelectElement("fldSimple"); f != nil {
			add("field", strings.TrimSpace(f.SelectAttrValue("w:instr", "")))
		}
		if len(meta) > 0 {
			s += " [" + strings.Join(meta, " ") + "]"
		}
		if !b.line(i+1, s) {
			break
		}
	}
	return nil
}
