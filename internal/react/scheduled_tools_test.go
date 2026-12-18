package react

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rock-lab/fedlite/internal/config"
)

func TestScheduledToolNameAndFixedNumbers(t *testing.T) {
	prefix := scheduledSkillPrefix + strings.Repeat("a", 63)
	if a, b := scheduledToolModelName(prefix+"b"), scheduledToolModelName(prefix+"c"); a == b || len(a) > 64 || len(b) > 64 {
		t.Fatalf("long tool names collided or exceeded the provider limit: %s, %s", a, b)
	}
	args, err := decodeScheduledArguments(`{"account_id":9007199254740993}`)
	value, ok := args["account_id"].(json.Number)
	if err != nil || !ok || value.String() != "9007199254740993" {
		t.Fatalf("fixed arguments lost number precision: %v, %v", args, err)
	}
	for _, invalid := range []string{`{}` + `{}`, `null`, `[]`} {
		if _, err := decodeScheduledArguments(invalid); err == nil {
			t.Errorf("accepted invalid fixed arguments %s", invalid)
		}
	}
}

func TestScheduledPDFRendersAndPublishesOnlyWithGrant(t *testing.T) {
	folder, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	paths := &config.Paths{}
	paths.SetWorkspaceDir(folder)
	args := map[string]any{"markdown": "# A scheduled report\n\nEverything passed.", "output_path": "report.pdf"}
	if _, err := renderScheduledPDF(t.Context(), paths, args, func() bool { return true }); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(folder, "report.pdf"))
	if err != nil || !bytes.HasPrefix(got, []byte("%PDF-")) {
		t.Fatalf("scheduled renderer did not publish a PDF: %v", err)
	}
	args["output_path"] = "denied.pdf"
	if _, err := renderScheduledPDF(t.Context(), paths, args, func() bool { return false }); err == nil {
		t.Fatal("revoked grant still published a PDF")
	}
	if _, err := os.Stat(filepath.Join(folder, "denied.pdf")); !os.IsNotExist(err) {
		t.Fatalf("revoked grant changed the workspace: %v", err)
	}
}
