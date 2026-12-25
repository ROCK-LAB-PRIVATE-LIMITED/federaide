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
		ops = "heading paragraph table page_break replace image header footer toc hyperlink bullet number margins page format format_image format_table"
		fields = "text find level size bold italic color rows image width height url top right bottom left align font underline strike highlight space_before space_after line_spacing first_line wrap caption numbered border fill vertical columns paper orientation page_number paragraph before after effects style_id run_style shading"
		description = "Word. read returns current 1-based paragraph numbers including images, captions and table cells. Insert blocks at end or use before/after paragraph number. For multiple images work from highest paragraph number down as captions shift later indices. Target one picture per paragraph. For edits target paragraph N via format, format_image or format_table (any cell). heading uses text and level 0 title or 1-9. paragraph, bullet and number use text (list level 0-8). Use style_id for existing paragraph or table style IDs, run_style for character style ID, shading for text background. effects accepts caps, small_caps, double_strike, outline, shadow, emboss, imprint, hidden, no_proof, snap_to_grid. Prefix an effect or bold/italic/underline/strike with - to disable. Formatting: align left/center/right/justify, font, size in points, bold, italic, underline, strike, color, highlight (Word name e.g. yellow), space_before/space_after and first_line in points (negative hanging), line_spacing multiplier. image uses workspace PNG/JPEG image and text for alt. image and format_image support align left/center/right, width or height in points (one keeps ratio, both exact, omitted fits new images to page), wrap inline/square/tight/top_bottom, caption for visible text, numbered for Figure field. Use inline for attached captions. table uses rows; columns is an array of widths in points, border and fill are colors, align controls cell text, vertical top/center/bottom. page sets paper a3/a4/letter/legal and orientation portrait/landscape. margins sets top/right/bottom/left in points. header/footer set default text for final section with optional page_number. toc inserts a Word field. Refresh fields in Word. hyperlink uses url and text. page_break starts a page. replace changes literal find to text across runs in body and tables."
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
		case "effects":
			props[field] = map[string]any{"type": "array", "items": map[string]any{"type": "string"}}
			continue
		case "columns":
			props[field] = map[string]any{"type": "array", "items": map[string]any{"type": "integer"}}
			continue
		case "line_spacing":
			typ = "number"
		case "numbers", "bold", "italic", "underline", "strike", "numbered", "page_number":
			typ = "boolean"
		case "paragraph", "before", "after", "first_line", "space_before", "space_after", "x", "y", "size", "width", "height", "top", "right", "bottom", "left", "layout", "shape", "slide", "to", "level":
			typ = "integer"
		}
		props[field] = map[string]any{"type": typ}
	}
	return llm.ToolDefinition{Type: "function", Function: llm.FunctionDefinition{
		Name: kind, Description: "Create or edit a workspace ." + kind + " file. Prefer this native tool over Bash for supported edits. Inspect with read before editing. When read is allowed, the result includes the configured first and last lines of the saved structure. Check the relevant fields before claiming success. Use read for omitted ranges. Set feedback=false for save status only. Create needs a new path. edit updates path in place or saves a copy to a new output_path. Operations run in order, all or nothing. rows is a matrix of strings. Colors are RRGGBB. " + description,
		Parameters: map[string]any{
			"type": "object", "required": []string{"action", "path", "operations"},
			"properties": map[string]any{
				"action":      map[string]any{"type": "string", "enum": []string{"create", "edit"}},
				"path":        map[string]any{"type": "string"},
				"feedback":    map[string]any{"type": "boolean"},
				"output_path": map[string]any{"type": "string"},
				"operations":  map[string]any{"type": "array", "items": map[string]any{"type": "object", "properties": props, "required": []string{"op"}}},
			},
		},
	}}
}
