package react

import (
	"strings"

	"github.com/rock-lab/fedlite/internal/llm"
)

// Keep each schema format-specific. In particular, values are strings even
// in spreadsheets so account numbers and formula-looking text stay literal.
func officeDefinition(kind string) llm.ToolDefinition {
	var description, ops, fields string
	switch kind {
	case "docx":
		ops = "heading paragraph table page_break replace image header footer toc hyperlink bullet margins"
		fields = "text find level size bold italic color rows image width height url top right bottom left"
		description = "Word. Append heading (text, level 0 title or 1-9), paragraph (text, optional bold, italic, size in points, color), table (rows), or page_break. On edit, replace all literal find with text within body paragraphs including table cells, even across runs. image uses workspace PNG/JPEG image, width and height in points, text for alt. header/footer sets default text for final section. toc inserts a table of contents field (refresh in Word). hyperlink uses url and text. bullet uses text. margins sets top/right/bottom/left in points."
	case "xlsx":
		ops = "add_sheet rename_sheet write formula style width merge unmerge table chart image pivot conditional validation sparkline freeze"
		fields = "sheet cell end text title rows numbers size bold italic color fill width image kind target group value criteria"
		description = "Excel. Starts with Sheet1. sheet defaults to first. add_sheet uses sheet; rename_sheet uses sheet and new name in text. write rows starting at cell (A1 notation); numbers=true converts numeric strings. formula sets cell from text. image places a workspace PNG/JPEG at cell using image path and optional alt text in text. For inclusive cell to end: style (bold, italic, size, color, fill, optional number format in text), width (column width), merge, unmerge, table (optional title as table name), chart (kind column/bar/line/pie/area/doughnut/scatter, header row and first column categories; anchor cell in text, title optional). freeze uses cell as first scrolling cell. Other ops use cell through end. validation dropdown uses rows[0] choices. conditional uses criteria (greater than, less than, equal to), value threshold and fill. sparkline uses target cell, kind line/column. pivot uses group and value header names, kind Sum/Count/Average, target empty range e.g. G2:K30 on same sheet."
	case "pptx":
		ops = "slide text table chart image notes replace move delete shape background theme transition animation"
		fields = "slide title text find size color bold italic rows x y width height image to layout shape kind fill font"
		description = "PowerPoint. Append slide with optional title and body text and optional 1-based layout index. theme sets deck accent color, optional font. Other ops require slide (1-based in current order). Add text (text, size, bold, italic, color), table (rows), chart (kind column/line/pie/area, title, rows with header row and category column) or image (workspace PNG/JPEG path in image, alt text in text), with x,y,width,height in points from top left. notes sets speaker notes from text. replace substitutes find with text in shapes and tables. move uses to (1-based). delete removes a slide. shape adds kind rect/roundRect/ellipse/triangle/rightArrow/star5 with optional fill and text at x,y,width,height. background uses fill or image. transition kind fade/push/wipe/cut. animation adds on-click entrance kind fade/appear to 1-based shape in insertion order on untimed slides."
	}
	props := map[string]any{"op": map[string]any{"type": "string", "enum": strings.Fields(ops)}}
	for _, field := range strings.Fields(fields) {
		typ := "string"
		switch field {
		case "rows":
			props[field] = map[string]any{"type": "array", "items": map[string]any{"type": "array", "items": map[string]any{"type": "string"}}}
			continue
		case "numbers", "bold", "italic":
			typ = "boolean"
		case "x", "y", "size", "width", "height", "top", "right", "bottom", "left", "layout", "shape", "slide", "to", "level":
			typ = "integer"
		}
		props[field] = map[string]any{"type": typ}
	}
	return llm.ToolDefinition{Type: "function", Function: llm.FunctionDefinition{
		Name: kind, Description: "Create or edit a workspace ." + kind + " file. Inspect it with read first when editing. create needs a new path. edit updates path in place or saves a copy to a new output_path. Operations run in order, all or nothing. rows is a matrix of strings. Colors are RRGGBB. " + description,
		Parameters: map[string]any{
			"type": "object", "required": []string{"action", "path", "operations"},
			"properties": map[string]any{
				"action":      map[string]any{"type": "string", "enum": []string{"create", "edit"}},
				"path":        map[string]any{"type": "string"},
				"output_path": map[string]any{"type": "string"},
				"operations":  map[string]any{"type": "array", "items": map[string]any{"type": "object", "properties": props, "required": []string{"op"}}},
			},
		},
	}}
}
