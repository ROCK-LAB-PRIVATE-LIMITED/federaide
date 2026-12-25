package tools

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"image"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/beevik/etree"
	"github.com/xuri/excelize/v2"
)

func TestOfficeRoundTrip(t *testing.T) {
	for _, tc := range []struct {
		kind         string
		create, edit []officeOp
		old, new     string
	}{
		{"docx", []officeOp{{Op: "heading", Level: 1, Text: "Test"}, {Op: "paragraph", Text: "AT&T <東京>", Bold: true, Size: 14}, {Op: "page_break"}, {Op: "table", Rows: [][]string{{"a", "b"}, {"c", "d"}}}}, []officeOp{{Op: "replace", Find: "東京", Text: "Delhi"}, {Op: "paragraph", Text: "Appendix"}}, "AT&T <東京>", "AT&T <Delhi>"},
		{"xlsx", []officeOp{{Op: "rename_sheet", Text: "Sales"}, {Op: "write", Cell: "A1", Rows: [][]string{{"Name", "Sales"}, {"One", "20"}, {"Two", "30"}}, Numbers: true}, {Op: "formula", Cell: "C2", Text: "=SUM(B2:B3)"}, {Op: "style", Cell: "A1", End: "B1", Bold: true, Fill: "113344", Color: "FFFFFF"}, {Op: "chart", Title: "Sales", Cell: "A1", End: "B3", Text: "E1"}, {Op: "add_sheet", Sheet: "Archive"}}, []officeOp{{Op: "write", Sheet: "Sales", Cell: "A2", Rows: [][]string{{"Revised"}}}, {Op: "write", Sheet: "Archive", Cell: "C3", Rows: [][]string{{"=NOT_A_FORMULA()"}}}}, "One", "Revised"},
		{"pptx", []officeOp{{Op: "slide", Title: "Test", Text: "Quarter 1"}, {Op: "notes", Slide: 1, Text: "Notes"}, {Op: "slide", Title: "More"}, {Op: "table", Slide: 2, X: 10, Y: 100, Width: 300, Height: 140, Rows: [][]string{{"a", "b"}, {"c", "d"}}}}, []officeOp{{Op: "replace", Slide: 1, Find: "Quarter 1", Text: "Quarter 2"}, {Op: "text", Slide: 2, X: 10, Y: 260, Width: 180, Height: 60, Text: "Footer", Bold: true, Color: "123456", Size: 15}, {Op: "move", Slide: 2, To: 1}}, "Quarter 1", "Quarter 2"},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			work := t.TempDir()
			file := "reports/report." + tc.kind
			write := func(action, dst string, ops []officeOp) string {
				return WriteOffice(t.Context(), work, tc.kind, map[string]any{"path": file, "action": action, "output_path": dst, "operations": ops})
			}
			read := func(file string) string { return ReadPath(t.Context(), work, file, 0, 0, 0, 0, nil) }
			if msg := write("create", "", tc.create); !strings.HasPrefix(msg, "Successfully") {
				t.Fatal(msg)
			}
			if msg := read(file); !strings.Contains(msg, tc.old) {
				t.Fatal(msg)
			}
			if msg := ExpandAmpersandRefsContext(t.Context(), work, "See &"+file, nil); !strings.Contains(msg, tc.old) {
				t.Fatal(msg)
			}
			path := filepath.Join(work, file)
			original, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if msg := write("create", "", tc.create); !strings.HasPrefix(msg, "Error") {
				t.Fatal("overwrote file", msg)
			}
			bad := append(append([]officeOp(nil), tc.edit...), officeOp{Op: "bogus"})
			if msg := write("edit", "", bad); !strings.HasPrefix(msg, "Error") {
				t.Fatal(msg)
			}
			dst := "copy." + tc.kind
			if msg := write("edit", dst, tc.edit); !strings.HasPrefix(msg, "Successfully") {
				t.Fatal(msg)
			}
			if data, err := os.ReadFile(path); err != nil || !bytes.Equal(data, original) {
				t.Fatal("original changed")
			}
			if msg := write("edit", "", tc.edit); !strings.HasPrefix(msg, "Successfully") {
				t.Fatal(msg)
			}
			for _, name := range []string{file, dst} {
				if msg := read(name); !strings.Contains(msg, tc.new) || strings.Contains(msg, tc.old) {
					t.Fatal(msg)
				}
				var text bytes.Buffer
				if err := (officeJob{Path: name}).execute(t.Context(), work, &text, true); err != nil || !strings.Contains(text.String(), tc.new) {
					t.Fatal("worker read", err, text.String())
				}
			}
			switch tc.kind {
			case "docx":
				z, err := zip.OpenReader(path)
				if err != nil {
					t.Fatal(err)
				}
				defer z.Close()
				part, err := z.Open("word/document.xml")
				if err != nil {
					t.Fatal(err)
				}
				defer part.Close()
				raw, err := io.ReadAll(part)
				if err != nil || bytes.Count(raw, []byte("<w:gridCol ")) != 2 || !bytes.Contains(raw, []byte("Appendix")) {
					t.Fatal("missing table grid or paragraph", err)
				}
			case "xlsx":
				if preview := read(file); !strings.Contains(preview, "=SUM(B2:B3)") || !strings.Contains(preview, "chart=E1") {
					t.Fatal(preview)
				}
				f, err := excelize.OpenFile(path)
				if err != nil {
					t.Fatal(err)
				}
				defer f.Close()
				if value, err := f.GetCellFormula("Archive", "C3"); err != nil || value != "" {
					t.Fatal("formula injection", value, err)
				}
				if typ, err := f.GetCellType("Sales", "B2"); err != nil || typ == excelize.CellTypeSharedString {
					t.Fatal("not numeric", typ, err)
				}
			case "pptx":
				if msg := ReadPath(t.Context(), work, file, 0, 0, 1, 1, nil); !strings.Contains(msg, "Footer") || strings.Contains(msg, tc.new) {
					t.Fatal(msg)
				}
			}
		})
	}
}

func TestOfficeRejectedInput(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"../out.docx", "file.txt"} {
		msg := WriteOffice(t.Context(), dir, "docx", map[string]any{"action": "create", "path": name, "operations": []officeOp{{Op: "paragraph", Text: "test"}}})
		if !strings.HasPrefix(msg, "Error") {
			t.Fatal(msg)
		}
	}
	bad := filepath.Join(dir, "bad.xlsx")
	if err := os.WriteFile(bad, []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	if msg := ReadPath(t.Context(), dir, "bad.xlsx", 0, 0, 0, 0, nil); !strings.HasPrefix(msg, "Error") {
		t.Fatal(msg)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := (officeJob{Path: "bad.xlsx"}).execute(ctx, dir, io.Discard, true); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	b := officeFile{officeJob: officeJob{Path: "file.xlsx"}, low: true, ctx: t.Context()}
	for _, s := range []string{"<!DOCTYPE root><root/>", "<c r=\"XFD1048576\"/>", strings.Repeat("<a>", 129)} {
		n := 1000
		if err := b.scanXML(strings.NewReader(s), &n); err == nil {
			t.Fatal("accepted", s)
		}
	}
}

func TestOfficeGraphics(t *testing.T) {
	dir := t.TempDir()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 4, 4))); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "blue.png"), buf.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	for kind, ops := range map[string][]officeOp{
		"xlsx": {{Op: "image", Cell: "G12", Image: "blue.png"}},
		"pptx": {{Op: "slide", Title: "Data"}, {Op: "chart", Title: "Weekly", Rows: [][]string{{"Name", "Count"}, {"A", "42"}, {"B", "20"}}, Slide: 1, X: 20, Y: 140, Width: 400, Height: 200}},
	} {
		path := "data." + kind
		msg := WriteOffice(t.Context(), dir, kind, map[string]any{"action": "create", "path": path, "operations": ops})
		if !strings.HasPrefix(msg, "Successfully") {
			t.Fatal(msg)
		}
		if kind == "xlsx" && !strings.Contains(msg, "image=G12") || kind == "pptx" && !strings.Contains(msg, "chart") {
			t.Fatal(msg)
		}
		ar, err := zip.OpenReader(filepath.Join(dir, path))
		if err != nil {
			t.Fatal(err)
		}
		defer ar.Close()
		prefix := map[string]string{"xlsx": "xl/media/", "pptx": "ppt/charts/chart"}[kind]
		found := false
		for _, f := range ar.File {
			if strings.HasPrefix(f.Name, prefix) && f.UncompressedSize64 > 0 {
				found = true
			}
		}
		if !found {
			t.Fatal("missing", prefix)
		}
	}
	b := officeFile{low: true}
	if _, _, err := b.cell("IV1"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := b.cell("A8192"); err == nil {
		t.Fatal("accepted sparse sheet")
	}
}

func TestWordSplitRuns(t *testing.T) {
	d := etree.NewDocument()
	if err := d.ReadFromString("<body><p><r><t>afo</t></r><r><t>o fo</t></r><r><t>o!</t></r></p></body>"); err != nil {
		t.Fatal(err)
	}
	if ok, err := new(officeFile).replaceWord(d.Root(), "foo", "bar"); err != nil || !ok {
		t.Fatal("missed match")
	}
	_, text := wordRuns(d.Root().SelectElement("p"))
	if text != "abar bar!" {
		t.Fatal(text)
	}
}

func TestOfficeAdvanced(t *testing.T) {
	for _, tc := range []struct {
		kind   string
		ops    []officeOp
		checks map[string][]string
	}{
		{"docx", []officeOp{{Op: "header", Text: "Header"}, {Op: "footer", Text: "Footer"}, {Op: "margins", Top: 30, Bottom: 40, Left: 50, Right: 60}, {Op: "toc"}, {Op: "bullet", Text: "Item"}, {Op: "hyperlink", Text: "Link", URL: "https://example.org"}, {Op: "image", Image: "red.png", Width: 120, Height: 60}}, map[string][]string{"word/document.xml": {"ListBullet", "TOC", "hyperlink", "drawing", "headerReference", "footerReference", "w:top=\"600\""}, "word/_rels/document.xml.rels": {"https://example.org", "media/fed"}}},
		{"pptx", []officeOp{{Op: "theme", Color: "882200", Font: "Arial"}, {Op: "slide", Title: "Example"}, {Op: "background", Slide: 1, Fill: "33CC55"}, {Op: "shape", Slide: 1, Kind: "ellipse", Fill: "448822", Width: 60, Height: 60}, {Op: "transition", Slide: 1, Kind: "push"}, {Op: "animation", Slide: 1, Shape: 2, Kind: "fade"}, {Op: "slide", Layout: 2, Title: "Layout test", Text: "Slide content"}, {Op: "background", Slide: 2, Image: "red.png"}}, map[string][]string{"ppt/slides/slide1.xml": {"animEffect", "ellipse", "33CC55", "transition", "push"}, "ppt/theme/theme1.xml": {"882200", "Arial"}}},
		{"xlsx", []officeOp{{Op: "write", Cell: "A1", Numbers: true, Rows: [][]string{{"Name", "Amount"}, {"A", "3"}, {"B", "4"}}}, {Op: "freeze", Cell: "B2"}, {Op: "conditional", Cell: "B2", End: "B3", Criteria: "greater than", Value: "3", Fill: "FFCC00"}, {Op: "validation", Cell: "A2", End: "A3", Rows: [][]string{{"A", "B"}}}, {Op: "sparkline", Cell: "B2", End: "B3", Target: "D2"}, {Op: "pivot", Cell: "A1", End: "B3", Group: "Name", Value: "Amount", Target: "G2:K20"}, {Op: "chart", Kind: "line", Cell: "A1", End: "B3", Text: "A10"}}, map[string][]string{"xl/worksheets/sheet1.xml": {"sparkline", "conditionalFormatting", "dataValidation", "frozen"}, "xl/pivotTables/pivotTable1.xml": {"pivotTableDefinition"}, "xl/charts/chart1.xml": {"lineChart"}}},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			work := t.TempDir()
			var pngData bytes.Buffer
			if err := png.Encode(&pngData, image.NewRGBA(image.Rect(0, 0, 4, 4))); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(work, "red.png"), pngData.Bytes(), 0600); err != nil {
				t.Fatal(err)
			}
			var out bytes.Buffer
			job := officeJob{Path: "sample." + tc.kind, Create: true, Ops: tc.ops}
			if err := job.execute(t.Context(), work, &out, true); err != nil {
				t.Fatal(err)
			}
			z, err := zip.NewReader(bytes.NewReader(out.Bytes()), int64(out.Len()))
			if err != nil {
				t.Fatal(err)
			}
			for name, checks := range tc.checks {
				data, err := io.ReadAll(mustOfficePart(t, z, name))
				if err != nil {
					t.Fatal(err)
				}
				for _, key := range checks {
					if !bytes.Contains(data, []byte(key)) {
						t.Errorf("%s missing %q", name, key)
					}
				}
			}
		})
	}
}

func mustOfficePart(t *testing.T, z *zip.Reader, name string) io.Reader {
	t.Helper()
	f, err := z.Open(name)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	return f
}

func TestWordExistingImageCaptions(t *testing.T) {
	dir := t.TempDir()
	var pngData bytes.Buffer
	if err := png.Encode(&pngData, image.NewRGBA(image.Rect(0, 0, 4, 2))); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "pic.png"), pngData.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	const name = "figures.docx"
	write := func(action string, ops ...officeOp) string {
		return WriteOffice(t.Context(), dir, "docx", map[string]any{"action": action, "path": name, "operations": ops})
	}
	must := func(msg string) {
		t.Helper()
		if !strings.HasPrefix(msg, "Successfully") {
			t.Fatal(msg)
		}
	}
	must(write("create", officeOp{Op: "image", Image: "pic.png", Text: "first"}, officeOp{Op: "paragraph", Text: "Body"}, officeOp{Op: "image", Image: "pic.png", Wrap: "tight"}))
	first := officeOp{Op: "format_image", Paragraph: 1, Align: "center", Caption: "One & two", Numbered: true, Width: 100}
	last := officeOp{Op: "format_image", Paragraph: 3, Align: "center", Caption: "Second", Numbered: true, Wrap: "inline"}
	must(write("edit", last, first))
	first.Caption = "Revised & verified"
	receipt := write("edit", first)
	must(receipt)
	if !strings.Contains(receipt, "align=center image width=100.00 height=50.00") || !strings.Contains(receipt, "Figure 1. Revised & verified") {
		t.Fatal(receipt)
	}
	t.Log(receipt)
	read := ReadPath(t.Context(), dir, name, 0, 0, 0, 0, nil)
	for _, want := range []string{"1:  [align=center image width=100.00 height=50.00 alt=first wrap=inline", "2: Figure 1. Revised & verified", "3: Body", "4:  [align=center image", "5: Figure 2. Second"} {
		if !strings.Contains(read, want) {
			t.Fatalf("missing %q in %s", want, read)
		}
	}
	saved := func() []byte {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	before := saved()
	z, err := zip.NewReader(bytes.NewReader(before), int64(len(before)))
	if err != nil {
		t.Fatal(err)
	}
	main, err := z.Open("word/document.xml")
	if err != nil {
		t.Fatal(err)
	}
	defer main.Close()
	doc := etree.NewDocument()
	if _, err = doc.ReadFrom(main); err != nil {
		t.Fatal(err)
	}
	ps := doc.FindElements("./document/body/p")
	if len(ps) != 5 {
		t.Fatal(len(ps))
	}
	for _, i := range []int{0, 3} {
		if ps[i].FindElement("./r/drawing/inline/graphic/graphicData/pic") == nil || ps[i].FindElement("./pPr/keepNext") == nil || ps[i+1].FindElement("./pPr/pStyle[@w:val='Caption']") == nil || ps[i+1].SelectElement("fldSimple") == nil {
			t.Fatal("missing picture or caption", i)
		}
		for _, p := range ps[i : i+2] {
			if p.FindElement("./pPr/jc[@w:val='center']") == nil {
				t.Fatal("not centered", i)
			}
		}
	}
	for _, bad := range []officeOp{{Op: "format_image", Paragraph: 3, Align: "center"}, {Op: "format", Paragraph: 1, Caption: "ignored"}, {Op: "format_image", Paragraph: 1, Align: "justify"}} {
		if msg := write("edit", officeOp{Op: "paragraph", Text: "discard"}, bad); !strings.HasPrefix(msg, "Error") || !bytes.Equal(before, saved()) {
			t.Fatal(msg)
		}
	}
}

func TestWordFormattingPreview(t *testing.T) {
	dir := t.TempDir()
	write := func(action string, ops ...officeOp) {
		t.Helper()
		if msg := WriteOffice(t.Context(), dir, "docx", map[string]any{"action": action, "path": "test.docx", "operations": ops}); !strings.HasPrefix(msg, "Successfully") {
			t.Fatal(msg)
		}
	}
	write("create", officeOp{Op: "page", Paper: "a4", Orientation: "landscape"}, officeOp{Op: "paragraph", Text: "Body", Bold: true}, officeOp{Op: "table", Rows: [][]string{{"A", "B"}}}, officeOp{Op: "number", Level: 2, Text: "End"})
	indent := -12
	write("edit", officeOp{Op: "format_table", Paragraph: 2, Columns: []int{90, 110}, Fill: "FFFFFF", Border: "112233", Vertical: "center"}, officeOp{Op: "format", Paragraph: 1, Align: "justify", Effects: []string{"-bold", "small_caps"}, Font: "Arial", Shading: "ABCDEF", Highlight: "yellow", LineSpacing: 1.5, FirstLine: &indent, Underline: true}, officeOp{Op: "heading", Text: "Intro", Before: 1, Level: 1})
	got := ReadPath(t.Context(), dir, "test.docx", 0, 0, 0, 0, nil)
	for _, want := range []string{"landscape", "1: Intro", "2: Body", "align=justify", "first_line=-12", "line_spacing=1.5", "small_caps", "underline", "font=Arial", "shading=ABCDEF", "highlight=yellow", "3: A", "vertical=center", "width=90", "border=112233", "4: B", "width=110", "5: End", "level=2"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in %s", want, got)
		}
	}
	if strings.Contains(got, "bold") {
		t.Fatal(got)
	}
}
