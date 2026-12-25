package tools

import (
	"errors"
	"os"
	"strconv"

	"github.com/beevik/etree"
)

func (e *wordExtras) list(b *officeFile, p *etree.Element, o officeOp) error {
	if o.Level < 0 || o.Level > 8 {
		return errors.New("list levels are 0 to 8")
	}
	if e.numbering == nil {
		d, err := partXML(b.pkg, "word/numbering.xml")
		if errors.Is(err, os.ErrNotExist) {
			if err = e.prepare(b); err != nil {
				return err
			}
			d = etree.NewDocument()
			d.CreateElement("w:numbering").CreateAttr("xmlns:w", wordNS)
			e.link("numbering", "numbering.xml")
			child(e.types.Root(), "Override", "PartName", "/word/numbering.xml", "ContentType", "application/vnd.openxmlformats-officedocument.wordprocessingml.numbering+xml")
		} else if err != nil {
			return err
		}
		e.numbering = d
		e.lists = map[string]string{}
	}
	id := e.lists[o.Op]
	style := "ListBullet"
	if o.Op == "number" {
		style = "ListNumber"
	}
	if id == "" {
		root := e.numbering.Root()
		root.CreateAttr("xmlns:w", wordNS)
		next := func(tag, key string) string {
			n := 0
			for _, def := range root.SelectElements(tag) {
				if existing, err := strconv.Atoi(def.SelectAttrValue("w:"+key, "")); err == nil {
					n = max(n, existing)
				}
			}
			return strconv.Itoa(n + 1)
		}
		abs := next("abstractNum", "abstractNumId")
		def := etree.NewElement("w:abstractNum")
		def.CreateAttr("w:abstractNumId", abs)
		if first := root.SelectElement("num"); first != nil {
			root.InsertChildAt(first.Index(), def)
		} else {
			root.AddChild(def)
		}
		child(def, "w:multiLevelType", "w:val", "multilevel")
		for i := 0; i < 9; i++ {
			lvl := child(def, "w:lvl", "w:ilvl", strconv.Itoa(i))
			kind, label := "bullet", []string{"•", "◦", "▪"}[i%3]
			if o.Op == "number" {
				kind, label = "decimal", "%"+strconv.Itoa(i+1)+"."
			}
			child(lvl, "w:start", "w:val", "1")
			child(lvl, "w:numFmt", "w:val", kind)
			child(lvl, "w:lvlText", "w:val", label)
			child(lvl, "w:lvlJc", "w:val", "left")
			child(child(lvl, "w:pPr"), "w:ind", "w:left", strconv.Itoa(720*(i+1)), "w:hanging", "360")
		}
		id = next("num", "numId")
		num := child(root, "w:num", "w:numId", id)
		if end := root.SelectElement("numIdMacAtCleanup"); end != nil {
			root.InsertChildAt(end.Index(), num)
		}
		child(num, "w:abstractNumId", "w:val", abs)
		e.lists[o.Op] = id
	}
	pr := child(p, "w:pPr")
	child(pr, "w:pStyle", "w:val", style)
	num := child(pr, "w:numPr")
	child(num, "w:ilvl", "w:val", strconv.Itoa(o.Level))
	child(num, "w:numId", "w:val", id)
	return nil
}
