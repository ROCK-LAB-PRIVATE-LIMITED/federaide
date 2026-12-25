package tools

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/beevik/etree"
	"github.com/gomutex/godocx"
	"github.com/gomutex/godocx/docx"
)

// Generate new blocks using Word's template. For an existing document only
// rewrite the main XML part, keeping relationships, media and custom parts.
func (b *officeFile) word() error {
	doc, err := godocx.NewDocument()
	if err != nil {
		return err
	}
	defer doc.Close()
	doc.Document.Body.Children = nil
	if b.Create {
		// Reuse the same insertion path for blank documents and templates.
		var blank bytes.Buffer
		if err = doc.Write(&blank); err != nil {
			return err
		}
		b.pkg, err = zip.NewReader(bytes.NewReader(blank.Bytes()), int64(blank.Len()))
		if err != nil {
			return err
		}
	}
	tree := etree.NewDocument()
	main, err := b.pkg.Open("word/document.xml")
	if err != nil {
		return err
	}
	_, err = tree.ReadFrom(main)
	main.Close()
	if err != nil {
		return err
	}
	body := tree.FindElement("./document/body")
	if body == nil {
		return errors.New("missing Word body")
	}
	if len(b.Ops) == 0 {
		return b.inspectWord(body)
	}

	if body.NamespaceURI() != "" && body.Space != "w" {
		body.CreateAttr("xmlns:w", body.NamespaceURI())
	}
	extra := wordExtras{parts: officeParts{}, body: body}
	refreshFigures := false
	for i, op := range b.Ops {
		refreshFigures = refreshFigures || op.Numbered || op.Caption != ""
		if i%16 == 0 || op.Op == "image" {
			if err = b.checkpoint(); err != nil {
				return err
			}
		}
		switch op.Op {
		case "format", "format_image", "format_table", "page", "number", "header", "footer", "image", "bullet", "toc", "margins", "hyperlink":
			if err := extra.add(b, op); err != nil {
				return fmt.Errorf("operation %d: %w", i+1, err)
			}
			continue
		}
		if op.Op == "replace" {
			if b.Create || op.Find == "" {
				return errors.New("replace needs an existing document and nonempty find")
			}
			changed, err := b.replaceWord(body, op.Find, op.Text)
			if err != nil {
				return err
			}
			if !changed {
				return fmt.Errorf("operation %d: text not found", i+1)
			}
			continue
		}
		if err = addWordBlock(doc, op); err != nil {
			return fmt.Errorf("operation %d: %w", i+1, err)
		}
		block, err := xml.Marshal(doc.Document.Body)
		if err != nil {
			return err
		}
		doc.Document.Body.Children = nil
		fragment := etree.NewDocument()
		if err = fragment.ReadFromBytes(block); err != nil {
			return err
		}

		for _, item := range fragment.Root().ChildElements() {
			if item.Tag == "sectPr" {
				continue
			}
			// GoDocx emits an empty tblGrid. Supply the column definitions
			// required by consumers that address cells via the grid.
			if item.Tag == "tbl" {
				grid := item.SelectElement("tblGrid")
				for range op.Rows[0] {
					grid.CreateElement("w:gridCol").CreateAttr("w:w", strconv.Itoa(9000/len(op.Rows[0])))
				}
			}
			if err = extra.place(item, op); err != nil {
				return fmt.Errorf("operation %d: %w", i+1, err)
			}
			if item.Tag == "tbl" {
				err = formatWordTable(item, op)
			} else {
				formatWordParagraph(item, op)
			}
			if err != nil {
				return fmt.Errorf("operation %d: %w", i+1, err)
			}
		}
	}
	if refreshFigures {
		cacheWordFigures(body)
	}
	if extra.numbering != nil {
		if err = extra.parts.xml("word/numbering.xml", extra.numbering); err != nil {
			return err
		}
	}
	if err = extra.parts.xml("word/document.xml", tree); err != nil {
		return err
	}
	if extra.rels != nil {
		if err = extra.parts.xml("word/_rels/document.xml.rels", extra.rels); err != nil {
			return err
		}
		if err = extra.parts.xml("[Content_Types].xml", extra.types); err != nil {
			return err
		}
	}
	return b.publishParts(b.pkg, extra.parts)
}

func addWordBlock(doc *docx.RootDoc, op officeOp) error {
	switch op.Op {
	case "heading":
		if op.Level < 0 || op.Level > 9 {
			return errors.New("heading level must be 0 to 9")
		}
		_, err := doc.AddHeading(op.Text, uint(op.Level))
		return err
	case "paragraph":
		p := doc.AddEmptyParagraph()
		p.AddText(op.Text)
	case "page_break":
		doc.AddPageBreak()
	case "table":
		if len(op.Rows) == 0 || len(op.Rows[0]) == 0 {
			return errors.New("table needs rows")
		}
		table := doc.AddTable()
		table.Style("TableGrid")
		for _, row := range op.Rows {
			if len(row) != len(op.Rows[0]) {
				return errors.New("inconsistent table width")
			}
			r := table.AddRow()
			for _, v := range row {
				r.AddCell().AddParagraph(v)
			}
		}
	default:
		return fmt.Errorf("unknown DOCX operation %q", op.Op)
	}
	return nil
}

func wordRuns(p *etree.Element) ([]*etree.Element, string) {
	var s strings.Builder
	var runs []*etree.Element
	for _, t := range wordDescendants(p, "t") {
		runs = append(runs, t)
		s.WriteString(t.Text())
	}
	return runs, s.String()
}

// Word often splits a visible word across runs. Match the combined paragraph
// and distribute untouched text back to its original formatting.
func (b *officeFile) replaceWord(body *etree.Element, find, repl string) (bool, error) {
	changed := false
	for _, p := range wordParagraphs(body) {
		runs, text := wordRuns(p)
		if !strings.Contains(text, find) {
			continue
		}
		if err := b.chargeReplacement(text, find, repl); err != nil {
			return false, err
		}
		changed = true
		next := strings.Index(text, find)
		start, skip := 0, 0
		for _, t := range runs {
			end := start + len(t.Text())
			pos := max(start, skip)
			var out strings.Builder
			for next >= 0 && next < end {
				out.WriteString(text[pos:next])
				out.WriteString(repl)
				skip = next + len(find)
				pos = skip
				next = strings.Index(text[skip:], find)
				if next >= 0 {
					next += skip
				}
			}
			if pos < end {
				out.WriteString(text[pos:end])
			}
			if out.String() != t.Text() {
				t.SetText(out.String())
				t.CreateAttr("xml:space", "preserve")
			}
			start = end
		}
	}
	return changed, nil
}
