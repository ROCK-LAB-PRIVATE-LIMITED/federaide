package tools

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/rock-lab/fedlite/internal/config"
)

func TestOfficeFeedback(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	cases := []struct {
		kind string
		ops  []officeOp
		want []string
	}{
		{"docx", []officeOp{{Op: "paragraph", Text: "Hello", Align: "center"}}, []string{"Hello", "align=center"}},
		{"pptx", []officeOp{{Op: "slide", Title: "Agenda"}, {Op: "text", Slide: 1, X: 25, Y: 80, Width: 200, Height: 70, Text: "Planning"}, {Op: "notes", Slide: 1, Text: "First"}}, []string{"Slide 1", "Agenda", "x=25.0 y=80.0 w=200.0 h=70.0 pt", "Planning", "Notes: First"}},
		{"xlsx", []officeOp{{Op: "write", Cell: "A1", Rows: [][]string{{"Item", "Price"}, {"Tea", "5"}}}, {Op: "style", Cell: "A1", End: "B1", Bold: true, Fill: "113344"}, {Op: "merge", Cell: "C1", End: "D1"}, {Op: "width", Cell: "B1", End: "B1", Width: 24}, {Op: "formula", Cell: "C2", Text: "=SUM(B2:B3)"}}, []string{"Sheet 1", "A1:B1", "bold", "fill=113344", "merge=C1:D1", "columns=B:B width=24", "=SUM(B2:B3)"}},
	}
	for _, tc := range cases {
		t.Run(tc.kind, func(t *testing.T) {
			dir := t.TempDir()
			args := map[string]any{"action": "create", "operations": tc.ops, "path": "report." + tc.kind}
			got := WriteOffice(t.Context(), dir, tc.kind, args)
			for _, want := range tc.want {
				if !strings.Contains(got, want) {
					t.Errorf("missing %q in %s", want, got)
				}
			}
			args["feedback"] = false
			args["path"] = "silent." + tc.kind
			if got := WriteOffice(t.Context(), dir, tc.kind, args); got != "Successfully saved silent."+tc.kind {
				t.Fatal(got)
			}
		})
	}
}

func TestOfficeFeedbackEndsAndRanges(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	dir := t.TempDir()
	ops := make([]officeOp, 65)
	for i := range ops {
		ops[i] = officeOp{Op: "paragraph", Text: fmt.Sprintf("item-%02d ", i+1) + strings.Repeat("東京", 200)}
	}
	name := "long.docx"
	got := WriteOffice(t.Context(), dir, "docx", map[string]any{"action": "create", "path": name, "operations": ops})
	if strings.Count(got, "item-") != 39 || !strings.Contains(got, "[page ") || !strings.Contains(got, "item-19") || !strings.Contains(got, "item-46") || !strings.Contains(got, "item-65") || strings.Contains(got, "item-32") || !strings.Contains(got, "start_line") || !utf8.ValidString(got) {
		t.Fatal(len(got), got[:min(260, len(got))])
	}
	if middle := ReadPath(t.Context(), dir, name, 32, 32, 0, 0, nil); !strings.Contains(middle, "item-32") || strings.Contains(middle, "item-33") {
		t.Fatal(middle)
	}
	gs := config.DefaultGlobalSettings()
	gs.ToolOutputContextLines = 2
	if err := config.SaveGlobalSettings(gs); err != nil {
		t.Fatal(err)
	}
	got = WriteOffice(t.Context(), dir, "docx", map[string]any{"action": "edit", "path": name, "output_path": "copy.docx", "operations": []officeOp{{Op: "paragraph", Text: "actual tail"}}})
	if !strings.Contains(got, "actual tail") || !strings.Contains(got, "copy.docx") || strings.Contains(got, "item-64") {
		t.Fatal(got)
	}
	var out bytes.Buffer
	if err := (officeJob{Path: name, PerEnd: 2}).execute(t.Context(), dir, &out, true); err != nil || !strings.Contains(out.String(), "item-65") || strings.Contains(out.String(), "actual tail") {
		t.Fatal(err, out.String())
	}
	if got := officeSaveResult(t.Context(), dir, "absent.docx", 1, true); !strings.Contains(got, "inspection failed") {
		t.Fatal(got)
	}
}
