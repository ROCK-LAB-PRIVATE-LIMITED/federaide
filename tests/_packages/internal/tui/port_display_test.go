package tui

import (
	"os"
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
	"github.com/rock-lab/fedlite/internal/config"
)

func TestThemeScreenBackground(t *testing.T) {
	old := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(old) })
	file, err := os.CreateTemp(t.TempDir(), "term")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	m := regModel(t)
	bg := &screenBackground{out: file}
	m.background = bg
	out := altScreenKeyboardOutput{File: file, background: bg, inline: true}
	m.applyTheme("tokyo-night")
	dark := ansi.SetBackgroundColor("#1a1b26")
	if !strings.Contains(m.View(), bg.fill) || bg.fill == "" {
		t.Fatal("no frame fill")
	}
	out.WriteString(ansi.SetAltScreenSaveCursorMode)
	m.applyTheme("rose-pine-dawn")
	light := ansi.SetBackgroundColor("#faf4ed")
	out.WriteString(ansi.ResetAltScreenSaveCursorMode)
	bg.set("#fff\x1b]11;bad")
	frame := bg.paint("alpha\x1b[0m beta\n\n界", 12)
	if !strings.Contains(frame, "\x1b[0m"+bg.fill+" beta") {
		t.Fatal("child style reset removed the background")
	}
	for _, line := range strings.Split(frame, "\n") {
		if ansi.StringWidth(line) != 12 || !strings.HasPrefix(line, bg.fill) || !strings.HasSuffix(line, ansi.ResetStyle) {
			t.Fatalf("bad row %q", line)
		}
	}
	bg.reset()
	raw, err := os.ReadFile(file.Name())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(raw), dark) != 2 || strings.Count(string(raw), light) != 2 || strings.Contains(string(raw), "bad") || !strings.HasSuffix(string(raw), ansi.ResetBackgroundColor) {
		t.Fatalf("%q", raw)
	}
}
func TestIDEGuides(t *testing.T) {
	old := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(old) })
	src := "def outer():\n    if ok:\n\t    first()\n\n        second()\n    done()\nend\n{\n    call()\n}"
	b, err := (ideDiskFile{text: src, path: "example.py", exists: true}).openBuffer(1 << 20)
	if err != nil {
		t.Fatal(err)
	}
	dark := LoadTheme("tokyo-night")
	rows := b.render(dark, 70, 12, nil)
	expected := map[int]string{1: "│   if ok:", 2: "│   │   first()", 3: "│   │   ", 4: "│   ╰─  second()", 5: "╰─  done()", 8: "│   call()"}
	for i, want := range expected {
		if !strings.HasSuffix(ansi.Strip(rows[i]), want) {
			t.Errorf("row %d: %q want %q", i, ansi.Strip(rows[i]), want)
		}
	}
	if rows[2] == b.render(LoadTheme("rose-pine-dawn"), 70, 12, nil)[2] {
		t.Fatal("guide color didn't update")
	}
	b.row, b.col = 2, 1
	b.render(dark, 12, 8, b.selection())
	b.hardWrap = true
	b.left = 3
	for _, row := range b.render(dark, 14, 8, nil) {
		if ansi.StringWidth(row) > 14 {
			t.Fatalf("overflow: %q", row)
		}
	}
	if b.fileText() != src || b.dirty {
		t.Fatal("guides modified file")
	}
}

func TestResearchSettings(t *testing.T) {
	regModel(t)
	for _, test := range []struct{ key, valid, invalid string }{
		{"max_research_agents", "6", "11"},
		{"research_context_tokens", "52000", "0"},
		{"research_min_length", "2600", "-1"},
	} {
		if msg, ok := applyGlobalSettingKV(test.key, test.valid, nil); !ok {
			t.Fatal(msg)
		}
		if _, ok := applyGlobalSettingKV(test.key, test.invalid, nil); ok {
			t.Fatal(test.key)
		}
	}
	gs := config.LoadGlobalSettings()
	if gs.MaxResearchAgents != 6 || gs.ResearchContextTokens != 52000 || gs.ResearchMinLength != 2600 {
		t.Fatal("research settings not persisted")
	}
}
