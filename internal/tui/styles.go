/*
 * FEDERaiDE-Lite is a TUI agent harness that runs (almost) everywhere.
 * Copyright (C) 2026-2027  ROCK LAB PRIVATE LIMITED
 *
 * This program is free software: you can redistribute it and/or modify
 * it under the terms of the GNU Affero General Public License as published
 * by the Free Software Foundation, either version 3 of the License, or
 * (at your option) any later version.
 *
 * This program is distributed in the hope that it will be useful,
 * but WITHOUT ANY WARRANTY; without even the implied warranty of
 * MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
 * GNU Affero General Public License for more details.
 *
 * You should have received a copy of the GNU Affero General Public License
 * along with this program.  If not, see <https://www.gnu.org/licenses/>.
 */

package tui

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/rock-lab/fedlite/internal/config"
)

func composerBorder(style string) lipgloss.Border {
	switch style {
	case config.InputBorderBold:
		return lipgloss.ThickBorder()
	case config.InputBorderDouble:
		return lipgloss.DoubleBorder()
	default:
		return lipgloss.RoundedBorder()
	}
}

type ThemePalette struct {
	Name             string
	Primary          string
	Secondary        string
	Accent           string
	UnderlineColor   string
	BoldColor        string
	ItalicColor      string
	Keyword          string
	FgBase           string
	FgSubtle         string
	FgMoreSubtle     string
	FgMostSubtle     string
	OnPrimary        string
	BgBase           string
	BgLeastVisible   string
	BgLessVisible    string
	BgMostVisible    string
	Separator        string
	Destructive      string
	Error            string
	Warning          string
	Attention        string
	Busy             string
	Info             string
	Success          string
	Plan             string
	DiffInsertFg     string
	DiffInsertCodeBg string
	DiffInsertGutBg  string
	DiffDeleteFg     string
	DiffDeleteCodeBg string
	DiffDeleteGutBg  string
}

type Styles struct {
	indentGuide lipgloss.Style
	ideFileName lipgloss.Style
	ThemeName   string
	Palette     ThemePalette
	gitChanged  lipgloss.Style

	HeaderTitle    lipgloss.Style
	HeaderMeta     lipgloss.Style
	HeaderSubtle   lipgloss.Style
	HeaderSep      lipgloss.Style
	HeaderBadge    lipgloss.Style
	Divider        lipgloss.Style
	SectionTitle   lipgloss.Style
	StatusHelpKey  lipgloss.Style
	StatusHelpDesc lipgloss.Style
	StatusHelpSep  lipgloss.Style

	ModePlanBadge lipgloss.Style
	ModeSemiBadge lipgloss.Style
	ModeYoloBadge lipgloss.Style

	ToastSuccess lipgloss.Style
	ToastWarn    lipgloss.Style
	ToastError   lipgloss.Style
	ToastInfo    lipgloss.Style

	UserMeta      lipgloss.Style
	AIMeta        lipgloss.Style
	AIFooter      lipgloss.Style
	ThinkingBox   lipgloss.Style
	ThinkingLabel lipgloss.Style

	CodeBox    lipgloss.Style
	CodeHeader lipgloss.Style
	CodeChip   lipgloss.Style
	QuoteBar   lipgloss.Style
	QuoteText  lipgloss.Style
	H1Badge    lipgloss.Style
	H2Style    lipgloss.Style
	H3Style    lipgloss.Style
	LinkStyle  lipgloss.Style

	ToolPending  lipgloss.Style
	ToolSuccess  lipgloss.Style
	ToolError    lipgloss.Style
	ToolCanceled lipgloss.Style
	ToolName     lipgloss.Style
	ToolParam    lipgloss.Style
	ToolBody     lipgloss.Style
	ToolTree     lipgloss.Style
	ToolErrTag   lipgloss.Style
	ToolWarnTag  lipgloss.Style

	ComposerBox    lipgloss.Style
	ComposerFill   lipgloss.Style
	ComposerPrompt lipgloss.Style
	Panel          lipgloss.Style
	PopupBox       lipgloss.Style
	PopupNormal    lipgloss.Style
	PopupSelected  lipgloss.Style
	PopupMatch     lipgloss.Style
	PopupDesc      lipgloss.Style

	DialogBox   lipgloss.Style
	DialogTitle lipgloss.Style
	DialogWarn  lipgloss.Style
	DialogErr   lipgloss.Style
	DialogHint  lipgloss.Style

	userMessageHighlight  string
	userMessageFill       lipgloss.Style
	agentMessageHighlight string
	agentMessageFill      lipgloss.Style
	agentMessageInk       string
}

var builtinPalettes = map[string]ThemePalette{
	"charmtone-panther": {
		Name:             "charmtone-panther",
		Primary:          "#6B50FF",
		Secondary:        "#FF60FF",
		Accent:           "#68FFD6",
		Keyword:          "#FF75B5",
		FgBase:           "#F1EFEF",
		FgSubtle:         "#D8D5E0",
		FgMoreSubtle:     "#9E9AA8",
		FgMostSubtle:     "#6E6B7B",
		OnPrimary:        "#FFFDF0",
		BgBase:           "#201F26",
		BgLeastVisible:   "#272630",
		BgLessVisible:    "#32303D",
		BgMostVisible:    "#434052",
		Separator:        "#3A3943",
		Destructive:      "#FF577D",
		Error:            "#EB4268",
		Warning:          "#E8FE96",
		Attention:        "#FF9B54",
		Busy:             "#E8FE96",
		Info:             "#00A4FF",
		Success:          "#12C78F",
		Plan:             "#6B50FF",
		DiffInsertFg:     "#62D697",
		DiffInsertCodeBg: "#1D332B",
		DiffInsertGutBg:  "#172922",
		DiffDeleteFg:     "#FF6B8B",
		DiffDeleteCodeBg: "#362028",
		DiffDeleteGutBg:  "#2B1920",
	},
	"tokyo-night": {
		Name:             "tokyo-night",
		Primary:          "#7AA2F7",
		Secondary:        "#BB9AF7",
		Accent:           "#7DCFFF",
		Keyword:          "#FF9E64",
		FgBase:           "#C0CAF5",
		FgSubtle:         "#A9B1D6",
		FgMoreSubtle:     "#787C99",
		FgMostSubtle:     "#565F89",
		OnPrimary:        "#1A1B26",
		BgBase:           "#1A1B26",
		BgLeastVisible:   "#1F2335",
		BgLessVisible:    "#24283B",
		BgMostVisible:    "#3B4261",
		Separator:        "#292E42",
		Destructive:      "#F7768E",
		Error:            "#DB4B4B",
		Warning:          "#E0AF68",
		Attention:        "#FF9E64",
		Busy:             "#E0AF68",
		Info:             "#7AA2F7",
		Success:          "#9ECE6A",
		Plan:             "#7AA2F7",
		DiffInsertFg:     "#9ECE6A",
		DiffInsertCodeBg: "#20303B",
		DiffInsertGutBg:  "#1A2630",
		DiffDeleteFg:     "#F7768E",
		DiffDeleteCodeBg: "#37222C",
		DiffDeleteGutBg:  "#2C1B23",
	},
	"gruvbox-dark": {
		Name:             "gruvbox-dark",
		Primary:          "#FABD2F",
		Secondary:        "#D3869B",
		Accent:           "#B8BB26",
		Keyword:          "#FE8019",
		FgBase:           "#EBDBB2",
		FgSubtle:         "#BDAE93",
		FgMoreSubtle:     "#A89984",
		FgMostSubtle:     "#928374",
		OnPrimary:        "#282828",
		BgBase:           "#282828",
		BgLeastVisible:   "#3C3836",
		BgLessVisible:    "#504945",
		BgMostVisible:    "#665C54",
		Separator:        "#504945",
		Destructive:      "#FB4934",
		Error:            "#CC241D",
		Warning:          "#D79921",
		Attention:        "#FE8019",
		Busy:             "#FABD2F",
		Info:             "#83A598",
		Success:          "#B8BB26",
		Plan:             "#D3869B",
		DiffInsertFg:     "#B8BB26",
		DiffInsertCodeBg: "#343B27",
		DiffInsertGutBg:  "#2D3323",
		DiffDeleteFg:     "#FB4934",
		DiffDeleteCodeBg: "#422726",
		DiffDeleteGutBg:  "#382322",
	},
	"rose-pine": {
		Name:             "rose-pine",
		Primary:          "#C4A7E7",
		Secondary:        "#EBBCBA",
		Accent:           "#9CCFD8",
		Keyword:          "#EB6F92",
		FgBase:           "#E0DEF4",
		FgSubtle:         "#908CAA",
		FgMoreSubtle:     "#6E6A86",
		FgMostSubtle:     "#524F67",
		OnPrimary:        "#191724",
		BgBase:           "#191724",
		BgLeastVisible:   "#23212E",
		BgLessVisible:    "#2F2D3B",
		BgMostVisible:    "#3F3D4C",
		Separator:        "#2F2D3B",
		Destructive:      "#EB6F92",
		Error:            "#EB6F92",
		Warning:          "#F6C177",
		Attention:        "#F6C177",
		Busy:             "#F6C177",
		Info:             "#9CCFD8",
		Success:          "#31748F",
		Plan:             "#C4A7E7",
		DiffInsertFg:     "#9CCFD8",
		DiffInsertCodeBg: "#21313D",
		DiffInsertGutBg:  "#1C2832",
		DiffDeleteFg:     "#EB6F92",
		DiffDeleteCodeBg: "#382230",
		DiffDeleteGutBg:  "#2D1C27",
	},
	"rose-pine-moon": {
		Name:             "rose-pine-moon",
		Primary:          "#C4A7E7",
		Secondary:        "#EA9A97",
		Accent:           "#9CCFD8",
		Keyword:          "#EB6F92",
		FgBase:           "#E0DEF4",
		FgSubtle:         "#908CAA",
		FgMoreSubtle:     "#6E6A86",
		FgMostSubtle:     "#56526E",
		OnPrimary:        "#232136",
		BgBase:           "#232136",
		BgLeastVisible:   "#2C2A40",
		BgLessVisible:    "#38364B",
		BgMostVisible:    "#47455A",
		Separator:        "#38364B",
		Destructive:      "#EB6F92",
		Error:            "#EB6F92",
		Warning:          "#F6C177",
		Attention:        "#F6C177",
		Busy:             "#F6C177",
		Info:             "#9CCFD8",
		Success:          "#3E8FB0",
		Plan:             "#C4A7E7",
		DiffInsertFg:     "#9CCFD8",
		DiffInsertCodeBg: "#283749",
		DiffInsertGutBg:  "#242F40",
		DiffDeleteFg:     "#EB6F92",
		DiffDeleteCodeBg: "#3E293E",
		DiffDeleteGutBg:  "#342438",
	},
	"rose-pine-dawn": {
		Name:             "rose-pine-dawn",
		Primary:          "#907AA9",
		Secondary:        "#D7827E",
		Accent:           "#56949F",
		Keyword:          "#B4637A",
		FgBase:           "#464261",
		FgSubtle:         "#575279",
		FgMoreSubtle:     "#797593",
		FgMostSubtle:     "#9893A5",
		OnPrimary:        "#FAF4ED",
		BgBase:           "#FAF4ED",
		BgLeastVisible:   "#F2E9E1",
		BgLessVisible:    "#DFDAD9",
		BgMostVisible:    "#CECACD",
		Separator:        "#CECACD",
		Destructive:      "#B4637A",
		Error:            "#B4637A",
		Warning:          "#EA9D34",
		Attention:        "#9C6A2B",
		Busy:             "#EA9D34",
		Info:             "#286983",
		Success:          "#56949F",
		Plan:             "#907AA9",
		DiffInsertFg:     "#286983",
		DiffInsertCodeBg: "#DFE5E0",
		DiffInsertGutBg:  "#E8EBE7",
		DiffDeleteFg:     "#B4637A",
		DiffDeleteCodeBg: "#EDE0DE",
		DiffDeleteGutBg:  "#F2E8E5",
	},
	"keanu": {
		Name:             "keanu",
		Primary:          "#00FF41",
		Secondary:        "#7DFFA6",
		Accent:           "#00D78F",
		Keyword:          "#C8FF4D",
		FgBase:           "#00FF41",
		FgSubtle:         "#00D447",
		FgMoreSubtle:     "#00A838",
		FgMostSubtle:     "#008A30",
		OnPrimary:        "#001507",
		BgBase:           "#000000",
		BgLeastVisible:   "#0E2415",
		BgLessVisible:    "#183C22",
		BgMostVisible:    "#24572F",
		Separator:        "#183C22",
		Destructive:      "#FF5252",
		Error:            "#D43D3D",
		Warning:          "#B8D43D",
		Attention:        "#FF9F43",
		Busy:             "#C8FF4D",
		Info:             "#00D9C3",
		Success:          "#00FF41",
		Plan:             "#4DFFB8",
		DiffInsertFg:     "#00FF41",
		DiffInsertCodeBg: "#0B2914",
		DiffInsertGutBg:  "#071C0D",
		DiffDeleteFg:     "#FF5252",
		DiffDeleteCodeBg: "#2E0E10",
		DiffDeleteGutBg:  "#210A0B",
	},
	"kitt": {
		Name:             "kitt",
		Primary:          "#FF3535",
		Secondary:        "#FFBF47",
		Accent:           "#FF8A38",
		Keyword:          "#FF6969",
		FgBase:           "#F7F4F2",
		FgSubtle:         "#D0C2C2",
		FgMoreSubtle:     "#A18989",
		FgMostSubtle:     "#806565",
		OnPrimary:        "#160000",
		BgBase:           "#080609",
		BgLeastVisible:   "#1E1015",
		BgLessVisible:    "#35151C",
		BgMostVisible:    "#592028",
		Separator:        "#7A2933",
		Destructive:      "#FF4545",
		Error:            "#FF6565",
		Warning:          "#FFC247",
		Attention:        "#FF8A38",
		Busy:             "#FFC247",
		Info:             "#FFBF47",
		Success:          "#6EE5A4",
		Plan:             "#6EE5A4",
		DiffInsertFg:     "#8AEFB4",
		DiffInsertCodeBg: "#10291D",
		DiffInsertGutBg:  "#19402B",
		DiffDeleteFg:     "#FF7777",
		DiffDeleteCodeBg: "#391319",
		DiffDeleteGutBg:  "#572028",
	},
}

func LoadTheme(name string) Styles {
	return buildStyles(themePalette(name, nil))
}

func buildStyles(p ThemePalette) Styles {
	planInk := ContrastInk(p.Plan, p.OnPrimary, p.FgBase)
	semiInk := ContrastInk(p.Attention, p.OnPrimary, p.FgBase)
	h1Ink := ContrastInk(p.Primary, p.OnPrimary, p.FgBase)

	return Styles{
		ThemeName:   p.Name,
		Palette:     p,
		ideFileName: lipgloss.NewStyle().Foreground(lipgloss.Color(ideFileInk(p))),
		indentGuide: lipgloss.NewStyle().Foreground(lipgloss.Color(BlendHex(p.BgBase, p.Primary, 0.6))),
		gitChanged:  lipgloss.NewStyle().Foreground(lipgloss.Color(ContrastInk(p.BgBase, "#62D697", "#26753A"))),

		HeaderTitle:    lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color(p.FgBase)),
		HeaderMeta:     lipgloss.NewStyle().Foreground(lipgloss.Color(p.FgSubtle)),
		HeaderSubtle:   lipgloss.NewStyle().Foreground(lipgloss.Color(p.FgMoreSubtle)),
		HeaderSep:      lipgloss.NewStyle().Foreground(lipgloss.Color(p.FgMostSubtle)),
		HeaderBadge:    lipgloss.NewStyle().Foreground(lipgloss.Color(p.Accent)).Bold(true),
		Divider:        lipgloss.NewStyle().Foreground(lipgloss.Color(p.Separator)),
		SectionTitle:   lipgloss.NewStyle().Foreground(lipgloss.Color(p.FgMostSubtle)).Bold(true),
		StatusHelpKey:  lipgloss.NewStyle().Foreground(lipgloss.Color(p.FgMoreSubtle)).Bold(true),
		StatusHelpDesc: lipgloss.NewStyle().Foreground(lipgloss.Color(p.FgMostSubtle)),
		StatusHelpSep:  lipgloss.NewStyle().Foreground(lipgloss.Color(p.Separator)),

		ModePlanBadge: lipgloss.NewStyle().Foreground(lipgloss.Color(planInk)).Background(lipgloss.Color(p.Plan)).Padding(0, 1).Bold(true),
		ModeSemiBadge: lipgloss.NewStyle().Foreground(lipgloss.Color(semiInk)).Background(lipgloss.Color(p.Attention)).Padding(0, 1).Bold(true),
		ModeYoloBadge: lipgloss.NewStyle().Foreground(lipgloss.Color("#000000")).Background(lipgloss.Color("#FF5522")).Padding(0, 1).Bold(true),

		ToastSuccess: lipgloss.NewStyle().Foreground(lipgloss.Color(ContrastInk(p.Success, p.OnPrimary, p.FgBase))).Background(lipgloss.Color(p.Success)).Padding(0, 1).Bold(true),
		ToastWarn:    lipgloss.NewStyle().Foreground(lipgloss.Color(ContrastInk(p.Warning, p.OnPrimary, p.FgBase))).Background(lipgloss.Color(p.Warning)).Padding(0, 1).Bold(true),
		ToastError:   lipgloss.NewStyle().Foreground(lipgloss.Color(ContrastInk(p.Destructive, p.OnPrimary, p.FgBase))).Background(lipgloss.Color(p.Destructive)).Padding(0, 1).Bold(true),
		ToastInfo:    lipgloss.NewStyle().Foreground(lipgloss.Color(ContrastInk(p.Info, p.OnPrimary, p.FgBase))).Background(lipgloss.Color(p.Info)).Padding(0, 1).Bold(true),

		UserMeta:      lipgloss.NewStyle().Foreground(lipgloss.Color(p.FgMoreSubtle)),
		AIMeta:        lipgloss.NewStyle().Foreground(lipgloss.Color(p.FgMoreSubtle)),
		AIFooter:      lipgloss.NewStyle().Foreground(lipgloss.Color(p.FgMostSubtle)),
		ThinkingBox:   filledStyle(p.BgLeastVisible).Foreground(lipgloss.Color(p.FgMoreSubtle)).Padding(0, 1),
		ThinkingLabel: lipgloss.NewStyle().Foreground(lipgloss.Color(p.FgMostSubtle)).Italic(true),

		CodeBox:    filledStyle(p.BgLeastVisible).Foreground(lipgloss.Color(p.FgSubtle)),
		CodeHeader: filledStyle(p.BgLessVisible).Foreground(lipgloss.Color(p.FgMoreSubtle)).Padding(0, 1),
		CodeChip:   filledStyle(p.BgLessVisible).Foreground(lipgloss.Color(p.Destructive)),
		QuoteBar:   lipgloss.NewStyle().Foreground(lipgloss.Color(p.Primary)),
		QuoteText:  lipgloss.NewStyle().Foreground(lipgloss.Color(p.FgSubtle)).Italic(true),
		H1Badge:    lipgloss.NewStyle().Background(lipgloss.Color(p.Primary)).Foreground(lipgloss.Color(h1Ink)).Padding(0, 1).Bold(true),
		H2Style:    lipgloss.NewStyle().Foreground(lipgloss.Color(p.Info)).Bold(true),
		H3Style:    lipgloss.NewStyle().Foreground(lipgloss.Color(p.Secondary)).Bold(true),
		LinkStyle:  lipgloss.NewStyle().Foreground(lipgloss.Color(p.Info)).Underline(true),

		ToolPending:  lipgloss.NewStyle().Foreground(lipgloss.Color(p.Accent)),
		ToolSuccess:  lipgloss.NewStyle().Foreground(lipgloss.Color(p.Success)),
		ToolError:    lipgloss.NewStyle().Foreground(lipgloss.Color(p.Error)),
		ToolCanceled: lipgloss.NewStyle().Foreground(lipgloss.Color(p.FgMoreSubtle)),
		ToolName:     lipgloss.NewStyle().Foreground(lipgloss.Color(p.Info)).Bold(true),
		ToolParam:    lipgloss.NewStyle().Foreground(lipgloss.Color(p.FgMoreSubtle)),
		ToolBody:     lipgloss.NewStyle().Foreground(lipgloss.Color(p.FgSubtle)),
		ToolTree:     lipgloss.NewStyle().Foreground(lipgloss.Color(p.FgMostSubtle)),
		ToolErrTag:   lipgloss.NewStyle().Background(lipgloss.Color(p.Destructive)).Foreground(lipgloss.Color(ContrastInk(p.Destructive, p.OnPrimary, p.FgBase))).Padding(0, 1).Bold(true),
		ToolWarnTag:  lipgloss.NewStyle().Background(lipgloss.Color(p.Attention)).Foreground(lipgloss.Color(ContrastInk(p.Attention, p.OnPrimary, p.FgBase))).Padding(0, 1).Bold(true),

		ComposerBox:    lipgloss.NewStyle().Padding(1),
		ComposerFill:   filledStyle(p.BgLessVisible).Padding(1),
		ComposerPrompt: lipgloss.NewStyle().Bold(true),
		Panel:          filledStyle(p.BgBase).Foreground(lipgloss.Color(p.FgBase)),
		PopupBox:       filledStyle(p.BgLeastVisible).Border(lipgloss.RoundedBorder()).BorderForeground(lipgloss.Color(p.Primary)).Padding(0, 1),
		PopupNormal:    filledStyle(p.BgLeastVisible).Foreground(lipgloss.Color(p.FgBase)).Padding(0, 1),
		PopupSelected:  filledStyle(p.Primary).Foreground(lipgloss.Color(h1Ink)).Padding(0, 1).Bold(true),
		PopupMatch:     lipgloss.NewStyle().Underline(true).Bold(true),
		PopupDesc:      lipgloss.NewStyle().Foreground(lipgloss.Color(p.FgMoreSubtle)),

		DialogBox:   filledStyle(p.BgBase).Border(lipgloss.RoundedBorder()).BorderForeground(lipgloss.Color(p.Primary)).Padding(1, 2),
		DialogTitle: lipgloss.NewStyle().Foreground(lipgloss.Color(p.Primary)).Bold(true),
		DialogWarn:  lipgloss.NewStyle().Foreground(lipgloss.Color(p.Warning)).Bold(true),
		DialogErr:   lipgloss.NewStyle().Foreground(lipgloss.Color(p.Destructive)).Bold(true),
		DialogHint:  lipgloss.NewStyle().Foreground(lipgloss.Color(p.FgMoreSubtle)),
	}
}

func (s *Styles) setMessageHighlights(user, agent string) bool {
	if user == config.HighlightColorOff {
		user = ""
	}
	if agent == config.HighlightColorOff {
		agent = ""
	}
	changed := false
	if s.userMessageHighlight != user {
		s.userMessageHighlight = user
		style, _ := messageHighlightStyle(s.Palette, user)
		s.userMessageFill = style.Bold(true)
		changed = true
	}
	if s.agentMessageHighlight != agent {
		s.agentMessageHighlight = agent
		s.agentMessageFill, s.agentMessageInk = messageHighlightStyle(s.Palette, agent)
		changed = true
	}
	return changed
}

func messageHighlightStyle(p ThemePalette, color string) (lipgloss.Style, string) {
	if color == "" || color == config.HighlightColorOff {
		return lipgloss.NewStyle(), p.FgBase
	}
	if color == config.HighlightColorTheme {
		return filledStyle(p.BgLessVisible).Foreground(lipgloss.Color(p.FgBase)), p.FgBase
	}
	ink := ContrastInk(color, "#000000", "#ffffff")
	return filledStyle(color).Foreground(lipgloss.Color(ink)), ink
}

func parseHexRGB(h string) (r, g, b float64, ok bool) {
	s := strings.TrimPrefix(strings.TrimSpace(h), "#")
	if len(s) == 3 {
		s = string([]byte{s[0], s[0], s[1], s[1], s[2], s[2]})
	}
	if len(s) != 6 {
		return 0, 0, 0, false
	}
	v, err := strconv.ParseUint(s, 16, 32)
	if err != nil {
		return 0, 0, 0, false
	}
	return float64((v>>16)&0xFF) / 255.0, float64((v>>8)&0xFF) / 255.0, float64(v&0xFF) / 255.0, true
}

func BlendHex(hexA, hexB string, t float64) string {
	if t <= 0 {
		return hexA
	}
	if t >= 1 {
		return hexB
	}
	r1, g1, b1, ok1 := parseHexRGB(hexA)
	r2, g2, b2, ok2 := parseHexRGB(hexB)
	if !ok1 || !ok2 {
		return hexA
	}
	r := int(math.Round((r1 + (r2-r1)*t) * 255.0))
	g := int(math.Round((g1 + (g2-g1)*t) * 255.0))
	b := int(math.Round((b1 + (b2-b1)*t) * 255.0))
	return fmt.Sprintf("#%02x%02x%02x", clampByte(r), clampByte(g), clampByte(b))
}

func clampByte(v int) int {
	if v < 0 {
		return 0
	}
	if v > 255 {
		return 255
	}
	return v
}

func luminance(hex string) float64 {
	r, g, b, ok := parseHexRGB(hex)
	if !ok {
		return 0
	}
	lin := func(c float64) float64 {
		if c <= 0.04045 {
			return c / 12.92
		}
		return math.Pow((c+0.055)/1.055, 2.4)
	}
	return 0.2126*lin(r) + 0.7152*lin(g) + 0.0722*lin(b)
}

// Keep the secondary hue where possible, including over marked rows.
// Compute once per theme so scrolling does no contrast calculations.
func ideFileInk(p ThemePalette) string {
	base, marked := luminance(p.BgBase), luminance(p.BgLessVisible)
	ink := p.Secondary
	for step := 1; step <= 10; step++ {
		l := luminance(ink)
		contrast := func(bg float64) float64 { return (max(l, bg) + 0.05) / (min(l, bg) + 0.05) }
		if min(contrast(base), contrast(marked)) >= 4.5 {
			break
		}
		ink = BlendHex(p.Secondary, p.FgBase, float64(step)/10)
	}
	return ink
}

func ContrastInk(bgHex, candA, candB string) string {
	lbg := luminance(bgHex)
	la := luminance(candA)
	lb := luminance(candB)
	ca := (math.Max(lbg, la) + 0.05) / (math.Min(lbg, la) + 0.05)
	cb := (math.Max(lbg, lb) + 0.05) / (math.Min(lbg, lb) + 0.05)
	if ca >= cb {
		return candA
	}
	return candB
}

func RenderGradient(text, fromHex, toHex string) string {
	runes := []rune(text)
	n := len(runes)
	if n == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("\x1b[1m")
	for i, r := range runes {
		t := 0.0
		if n > 1 {
			t = float64(i) / float64(n-1)
		}
		c := BlendHex(fromHex, toHex, t)
		if rf, gf, bf, ok := parseHexRGB(c); ok {
			ri := clampByte(int(math.Round(rf * 255.0)))
			gi := clampByte(int(math.Round(gf * 255.0)))
			bi := clampByte(int(math.Round(bf * 255.0)))
			sb.WriteString(fmt.Sprintf("\x1b[38;2;%d;%d;%dm%c", ri, gi, bi, r))
		} else {
			sb.WriteRune(r)
		}
	}
	sb.WriteString("\x1b[39;22m")
	return sb.String()
}

func RenderSection(sty Styles, title string, width int) string {
	if width <= 4 {
		return sty.SectionTitle.Render(title)
	}
	label := sty.SectionTitle.Render(title)
	lw := lipgloss.Width(label)
	rem := width - lw - 1
	if rem < 2 {
		return label
	}
	return label + " " + sty.Divider.Render(strings.Repeat("─", rem))
}

func osc8Link(rawURL, text string) string {
	u := strings.TrimSpace(rawURL)
	low := strings.ToLower(u)
	if !strings.HasPrefix(low, "http://") && !strings.HasPrefix(low, "https://") {
		return text
	}
	u = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, u)
	return "\x1b]8;;" + u + "\x07" + text + "\x1b]8;;\x07"
}

func filledStyle(color string) lipgloss.Style {
	background := lipgloss.Color(color)
	fill := lipgloss.NewStyle().Background(background)
	return fill.BorderBackground(background).Transform(func(content string) string {
		if !strings.Contains(content, "\x1b[") {
			return content
		}
		// Use Lip Gloss to encode the fill for the terminal's active color profile.
		prefix, _, _ := strings.Cut(fill.Render(" "), " ")
		if prefix == "" {
			return content
		}
		// Child styles reset the terminal after their text. Resume the panel fill
		// so the following text and padding don't pick up the terminal background.
		content = strings.ReplaceAll(content, "\x1b[0m", "\x1b[0m"+prefix)
		content = strings.ReplaceAll(content, ansi.ResetStyle, ansi.ResetStyle+prefix)
		return strings.ReplaceAll(content, "\x1b[49m", prefix)
	})
}

func TruncateANSI(s string, maxWidth int, tail string) string {
	if maxWidth <= 0 {
		return ""
	}
	if lipgloss.Width(s) <= maxWidth {
		return s
	}
	tailW := lipgloss.Width(tail)
	limit := maxWidth - tailW
	if limit < 0 {
		limit = 0
	}

	var out strings.Builder
	w := 0
	hadANSI := false
	inOSC8 := false
	for i := 0; i < len(s); {
		if s[i] == 0x1b && i+1 < len(s) && s[i+1] == '[' {
			j := i + 2
			for j < len(s) {
				c := s[j]
				if c >= 0x40 && c <= 0x7e {
					j++
					break
				}
				j++
			}
			out.WriteString(s[i:j])
			hadANSI = true
			i = j
			continue
		}
		if s[i] == 0x1b && i+1 < len(s) && s[i+1] == ']' {
			j := i + 2
			for j < len(s) {
				if s[j] == 0x07 {
					j++
					break
				}
				if s[j] == 0x1b && j+1 < len(s) && s[j+1] == '\\' {
					j += 2
					break
				}
				j++
			}
			seq := s[i:j]
			if strings.HasPrefix(seq, "\x1b]8;;") {
				inOSC8 = seq != "\x1b]8;;\x07" && seq != "\x1b]8;;\x1b\\"
			}
			out.WriteString(seq)
			i = j
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		rw := lipgloss.Width(string(r))
		if w+rw > limit {
			out.WriteString(tail)
			if inOSC8 {
				out.WriteString("\x1b]8;;\x07")
			}
			if hadANSI {
				out.WriteString("\x1b[0m")
			}
			return out.String()
		}
		out.WriteRune(r)
		w += rw
		i += size
	}
	return out.String()
}
