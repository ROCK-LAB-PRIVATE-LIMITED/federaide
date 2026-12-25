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
		ops = "heading paragraph table page_break replace"
		fields = "text find level size bold italic color rows"
		description = "Word. Append heading (text, level 0 title or 1-9), paragraph (text, optional bold, italic, size in points, color), table (rows), or page_break. On edit, replace all literal find with text within body paragraphs including table cells, even across runs."
	case "xlsx":
		ops = "add_sheet rename_sheet write formula style width merge unmerge table chart image"
		fields = "sheet cell end text title rows numbers size bold italic color fill width image"
		description = "Excel. Starts with Sheet1. sheet defaults to first. add_sheet uses sheet; rename_sheet uses sheet and new name in text. write rows starting at cell (A1 notation); numbers=true converts numeric strings. formula sets cell from text. image places a workspace PNG/JPEG at cell using image path and optional alt text in text. For inclusive cell to end: style (bold, italic, size, color, fill, optional number format in text), width (column width), merge, unmerge, table (optional title as table name), chart (column chart, header row and first column categories; anchor cell in text, title optional)."
	case "pptx":
		ops = "slide text table chart image notes replace move delete"
		fields = "slide title text find size color bold italic rows x y width height image to"
		description = "PowerPoint. Append slide with optional title and body text. Other ops require slide (1-based in current order). Add text (text, size, bold, italic, color), table (rows), column chart (title, rows with header row and category column) or image (workspace PNG/JPEG path in image, alt text in text), with x,y,width,height in points from top left. notes sets speaker notes from text. replace substitutes find with text in shapes and tables. move uses to (1-based). delete removes a slide."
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
		case "x", "y", "size", "width", "height", "slide", "to", "level":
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
