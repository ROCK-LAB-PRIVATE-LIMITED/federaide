package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
)

func TestMarkdownEmphasisUsesThemeColors(t *testing.T) {
	profile := lipgloss.ColorProfile()
	t.Cleanup(func() { lipgloss.SetColorProfile(profile) })
	lipgloss.SetColorProfile(termenv.TrueColor)

	scheme := bundledThemes()["nord"].Colors
	style := LoadTheme("nord")
	bold := lipgloss.NewStyle().Foreground(lipgloss.Color("#" + scheme[84:90])).Bold(true)
	italic := lipgloss.NewStyle().Foreground(lipgloss.Color("#" + scheme[90:96])).Italic(true)
	underline := lipgloss.NewStyle().Foreground(lipgloss.Color("#" + scheme[78:84])).Underline(true)
	input := "**bold text** _italic text_ ***combined text*** <u>underlined text</u>"
	for _, quiet := range []bool{false, true} {
		rendered := renderInlineSpans(style, input, quiet)
		for _, want := range []string{bold.Render("bold text"), italic.Render("italic text"), bold.Italic(true).Render("combined text"), underline.Render("underlined text")} {
			if !strings.Contains(rendered, want) {
				t.Errorf("missing colored emphasis %q in %q", want, rendered)
			}
		}
	}
	for _, input := range []string{"# **heading**", "| **heading** | Column |\n| --- | --- |"} {
		if got := RenderMarkdown(style, input, 50); !strings.Contains(got, bold.Render("heading")) {
			t.Errorf("heading lost its emphasis: %q", got)
		}
	}

	linkTheme := LoadTheme("kitt")
	url := "https://example.com"
	if got := renderInlineSpans(linkTheme, url, false); got != osc8Link(url, linkTheme.LinkStyle.Render(url)) {
		t.Errorf("hyperlink lost its dedicated color: %q", got)
	}

	lipgloss.SetColorProfile(termenv.ANSI)
	if got := renderInlineSpans(style, "<u>underline</u>", false); got != underline.Render("underline") || got == "underline" {
		t.Errorf("limited-color profile lost the underline color: %q", got)
	}

	lipgloss.SetColorProfile(termenv.Ascii)
	if got := renderInlineSpans(style, input, false); got != "bold text italic text combined text underlined text" {
		t.Errorf("plain profile lost readable text: %q", got)
	}
}

func TestMarkdownEmphasisInLegacyAndCustomThemes(t *testing.T) {
	profile := lipgloss.ColorProfile()
	t.Cleanup(func() { lipgloss.SetColorProfile(profile) })
	lipgloss.SetColorProfile(termenv.TrueColor)

	path := filepath.Join(t.TempDir(), "fixture.json")
	if err := os.WriteFile(path, []byte(`{"background":"#123456","foreground":"#ffffff","accent":"#aaaaaa","primary":"#123456","secondary":"#aabbcc"}`), 0600); err != nil {
		t.Fatal(err)
	}
	custom, err := loadCustomTheme(path, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	legacy := LoadTheme("kitt")
	for _, tc := range []struct {
		style                   Styles
		bold, italic, underline string
	}{
		{legacy, legacy.Palette.Primary, legacy.Palette.Secondary, legacy.Palette.Accent},
		{buildStyles(custom), "#ffffff", "#aabbcc", "#aaaaaa"},
	} {
		bold := lipgloss.NewStyle().Foreground(lipgloss.Color(tc.bold)).Bold(true).Render("strong")
		italic := lipgloss.NewStyle().Foreground(lipgloss.Color(tc.italic)).Italic(true).Render("emphasis")
		underline := lipgloss.NewStyle().Foreground(lipgloss.Color(tc.underline)).Underline(true).Render("underline")
		got := renderInlineSpans(tc.style, "__strong__ *emphasis* <u>underline</u>", false)
		for _, want := range []string{bold, italic, underline} {
			if !strings.Contains(got, want) {
				t.Errorf("theme %s lost emphasis %q in %q", tc.style.ThemeName, want, got)
			}
		}
	}
}
