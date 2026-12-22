package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func TestMarkdownTableWrapsWordsAndFitsTerminal(t *testing.T) {
	input := "| Column | Status |\n| --- | ---: |\n| alpha\tbeta gamma delta | Ready |\n| abcdefghijklmnopqrstuvwxyz | Done |\n| 漢字を文章として表示 | Wide |"
	for _, render := range []func(Styles, string, int) string{RenderMarkdown, RenderQuietMarkdown} {
		table := ansi.Strip(render(LoadTheme("kitt"), input, 26))
		lines := strings.Split(table, "\n")
		if !strings.Contains(table, "│ alpha beta") || !strings.Contains(table, "│ gamma delta") ||
			!strings.Contains(table, "│ abcdefghijklm") || !strings.Contains(table, "│ nopqrstuvwxyz") ||
			!strings.Contains(table, "      │") || strings.Contains(table, "…") {
			t.Errorf("table lost content or broke words unnecessarily:\n%s", table)
		}
		for _, line := range lines {
			if w := ansi.StringWidth(line); w != 26 {
				t.Errorf("row width %d, want 26: %q", w, line)
			}
		}
	}
}

func TestMarkdownTableStacksColumnsWhenGridCannotFit(t *testing.T) {
	input := "| First | Second | Third | Fourth | Fifth | Sixth |\n| --- | --- | --- | --- | --- | --- |\n| One | Two | Three | Four | Five | Six |"
	table := ansi.Strip(RenderMarkdown(LoadTheme("kitt"), input, 16))
	for _, cell := range []string{"First\nOne", "Second\nTwo", "Third\nThree", "Fourth\nFour", "Fifth\nFive", "Sixth\nSix"} {
		if !strings.Contains(table, cell) {
			t.Errorf("missing label and value %q:\n%s", cell, table)
		}
	}
	for line := range strings.SplitSeq(table, "\n") {
		if w := ansi.StringWidth(line); w > 16 {
			t.Errorf("line width %d exceeds 16: %q", w, line)
		}
	}
}

func TestWrappedMarkdownTableCellClosesAndReopensANSI(t *testing.T) {
	link := ansi.SetHyperlink("https://example.com")
	color := "\x1b[31m"
	lines := wrapTableCell(link+color+"one two three"+ansi.ResetStyle+ansi.ResetHyperlink(), 5)
	if len(lines) != 3 {
		t.Fatalf("want three lines, got %q", lines)
	}
	for i, line := range lines {
		if !strings.Contains(line, link) || !strings.Contains(line, color) ||
			!strings.Contains(line, ansi.ResetHyperlink()) || !strings.Contains(line, ansi.ResetStyle) {
			t.Errorf("line %d is missing styling or its reset: %q", i, line)
		}
	}
}
