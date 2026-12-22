package tests

import (
	"encoding/csv"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestUITextCatalog(t *testing.T) {
	const internal = "../internal"
	f, err := os.Open(filepath.Join(internal, "tui", "ui_text.csv"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	reader := csv.NewReader(f)
	reader.FieldsPerRecord = 4
	rows, err := reader.ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) == 0 || !slices.Equal(rows[0], []string{"id", "en", "bn", "hi"}) {
		t.Fatal("expected UI catalog columns id, en, bn, hi")
	}

	verbs := regexp.MustCompile(`%(?:%|(?:\[[0-9]+\])?[+#0-]*(?:[0-9]+|\*)?(?:\.(?:[0-9]+|\*))?(?:\[[0-9]+\])?[vTtbcdoOqxXUeEfFgGspw])`)
	catalog := make(map[string]bool, len(rows)-1)
	for _, row := range rows[1:] {
		id, en := row[0], row[1]
		if id == "" || strings.TrimSpace(en) == "" {
			t.Errorf("empty ID or English text for %q", id)
		}
		if catalog[id] {
			t.Errorf("duplicate ID %q", id)
		}
		catalog[id] = true
		for col, translated := range row[2:] {
			if translated != "" && !slices.Equal(verbs.FindAllString(en, -1), verbs.FindAllString(translated, -1)) {
				t.Errorf("%s: %s format verbs differ from English", id, rows[0][col+2])
			}
		}
	}

	// The relationship chips and language names are looked up using a key at runtime.
	used := map[string]bool{}
	for _, id := range []string{"language_name", "release_ready", "release_afterglow"} {
		if !catalog[id] {
			t.Errorf("missing dynamic UI catalog key %q", id)
		}
		used[id] = true
	}
	// These values are concatenated at runtime. Check each supported value
	// explicitly so a missing translation key fails just like a literal lookup.
	for prefix, values := range map[string]string{
		"contractor_state_":         "timed_out cancelled waiting completed running rate_limited failed permission_unavailable",
		"contractor_harness_":       "codex custom unknown acp hermes claude",
		"contractor_approval_mode_": "defer yolo ask stop",
		"contractor_approval_view_": "compact full",
		"schedule_repeat_":          "once weekly monthly hourly annually daily",
		"schedule_invalid_":         "date prompt time agent contractor_resume folder_access folder",
	} {
		for _, value := range strings.Fields(values) {
			id := prefix + value
			if !catalog[id] {
				t.Errorf("missing dynamic UI catalog key %q", id)
			}
			used[id] = true
		}
	}
	files := token.NewFileSet()
	err = filepath.WalkDir(internal, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || filepath.Ext(path) != ".go" || strings.HasSuffix(path, "_test.go") {
			return err
		}
		file, err := parser.ParseFile(files, path, nil, 0)
		if err != nil {
			return err
		}
		ast.Inspect(file, func(node ast.Node) bool {
			// Panel field tables, presets and status variables contain literal
			// keys that are passed to uiText through an index or local variable.
			if literal, ok := node.(*ast.BasicLit); ok && literal.Kind == token.STRING {
				if id, err := strconv.Unquote(literal.Value); err == nil && catalog[id] && strings.Contains(id, "_") {
					used[id] = true
				}
			}
			call, ok := node.(*ast.CallExpr)
			if !ok || len(call.Args) == 0 || !isUITextLookup(call.Fun) {
				return true
			}
			literal, ok := call.Args[0].(*ast.BasicLit)
			if !ok || literal.Kind != token.STRING {
				return true
			}
			id, err := strconv.Unquote(literal.Value)
			if err != nil {
				t.Errorf("%s: %v", files.Position(literal.Pos()), err)
			} else if !catalog[id] {
				t.Errorf("%s: missing UI catalog key %q", files.Position(literal.Pos()), id)
			}
			used[id] = true
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for id := range catalog {
		if !used[id] && !strings.HasPrefix(id, "mood_") {
			t.Errorf("unused UI catalog key %q", id)
		}
	}
}

func isUITextLookup(fn ast.Expr) bool {
	switch fn := fn.(type) {
	case *ast.Ident:
		return fn.Name == "uiText"
	case *ast.SelectorExpr:
		pkg, ok := fn.X.(*ast.Ident)
		return ok && pkg.Name == "i18n" && (fn.Sel.Name == "T" || fn.Sel.Name == "Tf")
	}
	return false
}
