package tools

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"

	"github.com/beevik/etree"
)

const wordNS = "http://schemas.openxmlformats.org/wordprocessingml/2006/main"
const relNS = "http://schemas.openxmlformats.org/officeDocument/2006/relationships"

type wordExtras struct {
	body        *etree.Element
	rels, types *etree.Document
	parts       officeParts
	next        int
	numbering   *etree.Document
	lists       map[string]string
	drawingID   int
}

func (e *wordExtras) prepare(b *officeFile) error {
	if e.rels != nil {
		return nil
	}
	var err error
	e.types, err = partXML(b.pkg, "[Content_Types].xml")
	if err != nil {
		return err
	}
	e.rels, err = partXML(b.pkg, "word/_rels/document.xml.rels")
	if errors.Is(err, os.ErrNotExist) {
		e.rels = etree.NewDocument()
		child(&e.rels.Element, "Relationships", "xmlns", "http://schemas.openxmlformats.org/package/2006/relationships")
	} else if err != nil {
		return err
	}
	e.body.CreateAttr("xmlns:r", relNS)
	return nil
}

func (e *wordExtras) link(kind, target string) string {
	for {
		e.next++
		id := fmt.Sprintf("rIdFed%d", e.next)
		if e.rels.FindElement("//Relationship[@Id='"+id+"']") != nil {
			continue
		}
		link := child(e.rels.Root(), "Relationship", "Id", id, "Type", relNS+"/"+kind, "Target", target)
		if kind == "hyperlink" {
			link.CreateAttr("TargetMode", "External")
		}
		return id
	}
}

func (e *wordExtras) newPart(b *officeFile, prefix, suffix, content string) string {
	for {
		e.next++
		name := fmt.Sprintf("%s%d.%s", prefix, e.next, suffix)
		if existing, err := b.pkg.Open("word/" + name); err == nil {
			existing.Close()
			continue
		}
		child(e.types.Root(), "Override", "PartName", "/word/"+name, "ContentType", content)
		return name
	}
}

func wordText(parent *etree.Element, text string) {
	child(child(parent, "w:r"), "w:t", "xml:space", "preserve").SetText(text)
}

func (e *wordExtras) add(b *officeFile, o officeOp) error {
	if o.Op == "format" || o.Op == "format_image" || o.Op == "format_table" {
		return e.edit(b, o)
	}
	sec := e.body.SelectElement("sectPr")
	if o.Op == "header" || o.Op == "footer" || o.Op == "margins" || o.Op == "page" {
		if sec == nil {
			sec = child(e.body, "w:sectPr")
		}
		if o.Op == "page" {
			return wordPage(sec, o)
		}
		if o.Op == "margins" {
			m := sec.SelectElement("pgMar")
			if m == nil {
				m = child(sec, "w:pgMar", "w:header", "720", "w:footer", "720", "w:gutter", "0")
				if size := sec.SelectElement("pgSz"); size != nil {
					sec.InsertChildAt(size.Index()+1, m)
				}
			}
			for key, v := range map[string]int{"top": o.Top, "right": o.Right, "bottom": o.Bottom, "left": o.Left} {
				if v < 0 || v > 1440 {
					return errors.New("margin outside 0..1440 points")
				}
				m.CreateAttr("w:"+key, fmt.Sprint(v*20))
			}
			return nil
		}
		if err := e.prepare(b); err != nil {
			return err
		}
		name := e.newPart(b, o.Op, "xml", "application/vnd.openxmlformats-officedocument.wordprocessingml."+o.Op+"+xml")
		doc := etree.NewDocument()
		tag := "w:hdr"
		if o.Op == "footer" {
			tag = "w:ftr"
		}
		root := doc.CreateElement(tag)
		root.CreateAttr("xmlns:w", wordNS)
		hp := child(root, "w:p")
		wordText(hp, o.Text)
		if o.PageNumber {
			wordField(hp, "PAGE", "1")
		}
		formatWordParagraph(hp, o)
		if err := e.parts.xml("word/"+name, doc); err != nil {
			return err
		}
		ref := sec.FindElement("./" + o.Op + "Reference[@w:type='default']")
		if ref == nil {
			ref = etree.NewElement("w:" + o.Op + "Reference")
			ref.CreateAttr("w:type", "default")
			sec.InsertChildAt(0, ref)
		}
		ref.CreateAttr("r:id", e.link(o.Op, name))
		return nil
	}
	p := etree.NewElement("w:p")
	if err := e.place(p, o); err != nil {
		return err
	}
	switch o.Op {
	case "bullet", "number":
		if err := e.list(b, p, o); err != nil {
			return err
		}
		wordText(p, o.Text)
	case "toc":
		child(child(p, "w:r"), "w:fldChar", "w:fldCharType", "begin", "w:dirty", "true")
		child(child(p, "w:r"), "w:instrText", "xml:space", "preserve").SetText(" TOC \\o \"1-3\" \\h \\z \\u ")
		child(child(p, "w:r"), "w:fldChar", "w:fldCharType", "separate")
		wordText(p, "Update this field to generate the table of contents.")
		child(child(p, "w:r"), "w:fldChar", "w:fldCharType", "end")
	case "hyperlink":
		u, err := url.Parse(o.URL)
		if err != nil || u.Hostname() == "" || u.User != nil || !(u.Scheme == "http" || u.Scheme == "https") {
			return errors.New("expected HTTP(S) hyperlink")
		}
		if err = e.prepare(b); err != nil {
			return err
		}
		link := child(p, "w:hyperlink", "r:id", e.link("hyperlink", o.URL))
		run := child(link, "w:r")
		props := child(run, "w:rPr")
		child(props, "w:color", "w:val", "0563C1")
		child(props, "w:u", "w:val", "single")
		if o.Text == "" {
			o.Text = o.URL
		}
		child(run, "w:t").SetText(o.Text)
	case "image":

		if err := e.prepare(b); err != nil {
			return err
		}
		data, mime, err := b.image(o.Image)
		if err != nil {
			return err
		}
		name := e.newPart(b, "media/fed", strings.TrimPrefix(mime, "image/"), mime)
		e.parts["word/"+name] = data
		id := e.link("image", name)
		w, h, err := e.imageSize(data, o)
		if err != nil {
			return err
		}
		drawing := child(child(p, "w:r"), "w:drawing")
		const ns = "http://schemas.openxmlformats.org/drawingml/2006/"
		inline := child(drawing, "wp:inline", "xmlns:wp", ns+"wordprocessingDrawing", "xmlns:a", ns+"main", "xmlns:pic", ns+"picture")
		child(inline, "wp:extent", "cx", w, "cy", h)
		child(inline, "wp:docPr", "id", e.nextDrawingID(), "name", name, "descr", o.Text)
		pic := child(child(child(inline, "a:graphic"), "a:graphicData", "uri", ns+"picture"), "pic:pic")
		nv := child(pic, "pic:nvPicPr")
		child(nv, "pic:cNvPr", "id", "0", "name", name)
		child(nv, "pic:cNvPicPr")
		fill := child(pic, "pic:blipFill")
		child(fill, "a:blip", "r:embed", id)
		child(child(fill, "a:stretch"), "a:fillRect")
		props := child(pic, "pic:spPr")
		x := child(props, "a:xfrm")
		child(x, "a:off", "x", "0", "y", "0")
		child(x, "a:ext", "cx", w, "cy", h)
		child(child(props, "a:prstGeom", "prst", "rect"), "a:avLst")
		return formatWordImage(p, inline, o)
	}
	formatWordParagraph(p, o)
	return nil
}
