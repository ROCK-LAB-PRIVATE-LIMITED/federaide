package tools

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/rock-lab/fedlite/internal/config"
)

func TestAttachmentLimits(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	write := func(text string) {
		if err := os.WriteFile(filepath.Join(dir, "example.go"), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	expand := func(path string) string { return ExpandAmpersandRefsContext(t.Context(), dir, path, nil) }
	write(strings.Repeat("x\n", 3089) + "tail3090\n" + strings.Repeat("x\n", 6909) + "tail10000\n")
	if got := expand("&example.go"); !strings.Contains(got, "3090: tail3090") || !strings.Contains(got, "10000: tail10000") || strings.Contains(got, "truncated") {
		t.Fatal("short default preview")
	}
	write(strings.Repeat("x\n", 10000) + "tail10001")
	if got := expand("&example.go"); strings.Contains(got, "tail10001") || !strings.Contains(got, "Attachment truncated") {
		t.Fatal("missing line cap")
	}
	if got := ReadPath(t.Context(), dir, "example.go", 1, 10001, 0, 0, nil); !strings.Contains(got, "tail10001") {
		t.Fatal("explicit read limited")
	}
	gs := config.LoadGlobalSettings()
	gs.AttachmentMaxLines = 0
	gs.AttachmentFolderMaxKB = 1
	if err := config.SaveGlobalSettings(gs); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(expand("&example.go"), "tail10001") {
		t.Fatal("zero should disable line cap")
	}
	if strings.Contains(expand("&."), "tail10001") {
		t.Fatal("folder cap ignored")
	}
	gs.AttachmentMaxKB = 1
	if err := config.SaveGlobalSettings(gs); err != nil {
		t.Fatal(err)
	}
	write(strings.Repeat("界", 500))
	got := expand("&example.go &example.go")
	if !utf8.ValidString(got) || !strings.Contains(got, "Attachment limit reached") {
		t.Fatal("shared budget or UTF-8 broken")
	}
	if a := config.DefaultGlobalSettings().AttachmentLimits.Effective(true); a.AttachmentMaxLines != 1500 || a.AttachmentMaxKB != 512 || a.AttachmentFolderMaxKB != 120 {
		t.Fatal(a)
	}
}
