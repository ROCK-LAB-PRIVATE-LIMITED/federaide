package tui

import (
	"regexp"
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

func TestSharedSyntaxColors(t *testing.T) {
	old := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	defer lipgloss.SetColorProfile(old)
	sty := LoadTheme("charmtone-panther")
	line := "const result = api.fetch(items[42], \"// café 世界\") // done"
	got := highlightCodeLine(sty, line, false, ".js")
	if ansi.Strip(got) != line || lipgloss.Width(got) != lipgloss.Width(line) {
		t.Fatalf("changed source %q", got)
	}
	colors := map[string]bool{}
	for _, c := range regexp.MustCompile("38;2;[0-9]+;[0-9]+;[0-9]+").FindAllString(got, -1) {
		colors[c] = true
	}
	if len(colors) < 8 {
		t.Fatalf("only %d colors in %q", len(colors), got)
	}
	if !strings.Contains(renderFencedCode(sty, "js", line, 120, false), got) || !strings.Contains(numberedCodeLines(sty, line, 120, 1, true, false)[0].text, got) {
		t.Error("chat and preview colors differ")
	}
	for _, tc := range []struct{ lang, line, comment string }{
		{"py", "π = 20 // 2 # half", "# half"},
		{"go", "fmt.Printf(\"%#v\", x) // value", "// value"},
		{"sql", "SELECT id FROM users -- rows", "-- rows"},
	} {
		got := highlightCodeLine(sty, tc.line, false, tc.lang)
		if ansi.Strip(got) != tc.line || !strings.Contains(got, tc.comment) {
			t.Errorf("bad comment %q", got)
		}
	}
}

func TestIDEWrappedSyntax(t *testing.T) {
	old := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	defer lipgloss.SetColorProfile(old)
	sty := LoadTheme("charmtone-panther")
	line := ideLine{text: []rune("\tprint(\"abc世界 #123456789\") # return True")}
	spans := line.wrap(6)
	for i := range spans {
		line.highlightRows(sty, ".py", spans[i:i+1])
	}
	for _, s := range spans {
		want := ideDisplayText(line.text[s.start:s.end])
		if ansi.Strip(s.highlight) != want {
			t.Fatalf("row %q became %q", want, s.highlight)
		}
	}
	if got := spans[3].highlight; got != lipgloss.NewStyle().Foreground(lipgloss.Color(sty.Palette.Success)).Render(" #1234") {
		t.Fatalf("lost string color: %q", got)
	}
	line.highlightRows(sty, ".py", spans)
	last := spans[len(spans)-1]
	if last.highlight != lipgloss.NewStyle().Foreground(lipgloss.Color(sty.Palette.FgMostSubtle)).Italic(true).Render(ideDisplayText(line.text[last.start:])) {
		t.Fatalf("lost comment color: %q", last.highlight)
	}
}
