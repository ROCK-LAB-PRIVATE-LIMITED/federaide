package tui

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/rock-lab/fedlite/internal/config"
)

//go:embed themes/base16.json
var base16ThemeData string

var bundledThemes = sync.OnceValue(func() map[string]struct{ Colors string } {
	var catalog struct {
		Schemes map[string]struct{ Colors string }
	}
	if err := json.Unmarshal([]byte(base16ThemeData), &catalog); err != nil {
		panic("invalid bundled theme catalog: " + err.Error())
	}
	// Keep the original FedLite names and expose colliding Base16 variants
	// under a separate name.
	for name := range builtinPalettes {
		if scheme, found := catalog.Schemes[name]; found {
			catalog.Schemes["base16-"+name] = scheme
			delete(catalog.Schemes, name)
		}
	}
	return catalog.Schemes
})

var builtinThemeNames = sync.OnceValue(func() []string {
	themes := bundledThemes()
	names := make([]string, 0, len(builtinPalettes)+len(themes))
	for name := range builtinPalettes {
		names = append(names, name)
	}
	for name := range themes {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
})

func BuiltinThemeNames() []string {
	return slices.Clone(builtinThemeNames())
}

func lookupTheme(name string, custom map[string]ThemePalette) (ThemePalette, bool) {
	name = strings.ToLower(strings.TrimSpace(name))
	if name == "" {
		name = "tokyo-night"
	}
	if palette, ok := custom[name]; ok {
		return palette, true
	}
	if palette, ok := builtinPalettes[name]; ok {
		return palette, true
	}
	if scheme, ok := bundledThemes()[name]; ok {
		var colors [16]string
		for i := range colors {
			colors[i] = "#" + scheme.Colors[6*i:6*(i+1)]
		}
		return base16Palette(name, colors), true
	}
	return ThemePalette{}, false
}

func themePalette(name string, custom map[string]ThemePalette) ThemePalette {
	if palette, ok := lookupTheme(name, custom); ok {
		return palette
	}
	return builtinPalettes["charmtone-panther"]
}

func base16Palette(name string, c [16]string) ThemePalette {
	bg, text := c[0], c[5]
	return ThemePalette{
		Name:             name,
		Primary:          c[0xD],
		Secondary:        c[0xE],
		Accent:           c[0xC],
		UnderlineColor:   c[0xD],
		BoldColor:        c[0xE],
		ItalicColor:      c[0xF],
		Keyword:          c[0xE],
		FgBase:           text,
		FgSubtle:         BlendHex(bg, text, 0.85),
		FgMoreSubtle:     BlendHex(bg, text, 0.72),
		FgMostSubtle:     BlendHex(bg, text, 0.60),
		OnPrimary:        bg,
		BgBase:           bg,
		BgLeastVisible:   c[1],
		BgLessVisible:    BlendHex(c[1], c[2], 0.5),
		BgMostVisible:    c[2],
		Separator:        c[3],
		Destructive:      c[0x8],
		Error:            c[0x8],
		Warning:          c[0xA],
		Attention:        c[0x9],
		Busy:             c[0xA],
		Info:             c[0xD],
		Success:          c[0xB],
		Plan:             c[0xD],
		DiffInsertFg:     c[0xB],
		DiffInsertCodeBg: BlendHex(bg, c[0xB], 0.14),
		DiffInsertGutBg:  BlendHex(bg, c[0xB], 0.24),
		DiffDeleteFg:     c[0x8],
		DiffDeleteCodeBg: BlendHex(bg, c[0x8], 0.14),
		DiffDeleteGutBg:  BlendHex(bg, c[0x8], 0.24),
	}
}

type customThemeFile struct {
	Background string `json:"background"`
	Foreground string `json:"foreground"`
	Accent     string `json:"accent"`
	Primary    string `json:"primary"`
	Secondary  string `json:"secondary"`
}

func validThemeName(name string) bool {
	if len(name) == 0 || len(name) > 80 || strings.HasPrefix(name, "-") {
		return false
	}
	for _, r := range name {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '_' {
			continue
		}
		return false
	}
	return true
}

func loadCustomTheme(path, name string) (ThemePalette, error) {
	f, err := os.Open(path)
	if err != nil {
		return ThemePalette{}, err
	}
	defer f.Close()
	const limit = 16 << 10
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return ThemePalette{}, err
	}
	if len(data) > limit {
		return ThemePalette{}, errors.New(uiText("theme_exceeds_16_kib"))
	}
	var spec customThemeFile
	if err := json.Unmarshal(data, &spec); err != nil {
		return ThemePalette{}, err
	}
	if spec.Primary == "" {
		spec.Primary = spec.Accent
	}
	if spec.Secondary == "" {
		spec.Secondary = spec.Accent
	}
	for _, color := range []struct{ field, value string }{
		{"background", spec.Background}, {"foreground", spec.Foreground}, {"accent", spec.Accent},
		{"primary", spec.Primary}, {"secondary", spec.Secondary},
	} {
		if _, _, _, ok := parseHexRGB(color.value); !ok || len(color.value) != 7 || color.value[0] != '#' {
			return ThemePalette{}, fmt.Errorf(uiText("s_must_be_a_rrggbb_color"), color.field)
		}
	}
	if strings.EqualFold(spec.Background, spec.Foreground) {
		return ThemePalette{}, errors.New(uiText("background_and_foreground_must_differ"))
	}
	bg, fg := spec.Background, spec.Foreground
	red, orange, yellow, green := "#f7768e", "#ff9e64", "#e0af68", "#9ece6a"
	if luminance(bg) > luminance(fg) {
		red, orange, yellow, green = "#a5263d", "#934000", "#796020", "#376521"
	}
	colors := [16]string{
		0: bg, 1: BlendHex(bg, fg, 0.08), 2: BlendHex(bg, fg, 0.17),
		3: BlendHex(bg, fg, 0.32), 5: fg,
		8: red, 9: orange, 10: yellow, 11: green,
		12: spec.Accent, 13: spec.Primary, 14: spec.Secondary,
	}
	palette := base16Palette(name, colors)
	palette.UnderlineColor = spec.Accent
	palette.BoldColor = spec.Primary
	palette.ItalicColor = spec.Secondary
	return palette, nil
}

func readCustomThemes() (map[string]ThemePalette, map[string]error) {
	dir := filepath.Join(config.SysDir(), "themes")
	entries, _ := os.ReadDir(dir)
	themes := make(map[string]ThemePalette)
	problems := make(map[string]error)
	for _, entry := range entries {
		if !entry.Type().IsRegular() || filepath.Ext(entry.Name()) != ".json" {
			continue
		}
		name := strings.TrimSuffix(entry.Name(), ".json")
		if !validThemeName(name) {
			continue
		}
		if palette, err := loadCustomTheme(filepath.Join(dir, entry.Name()), name); err != nil {
			problems[name] = err
		} else {
			themes[name] = palette
		}
		if iphoneMode.Load() {
			runtime.Gosched()
		}
	}
	return themes, problems
}

func themeNames(custom map[string]ThemePalette) []string {
	names := BuiltinThemeNames()
	for name := range custom {
		if _, builtIn := builtinPalettes[name]; builtIn {
			continue
		}
		if _, bundled := bundledThemes()[name]; bundled {
			continue
		}
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

type themeRefreshMsg struct {
	sequence uint64
	team     string
	name     string
	themes   map[string]ThemePalette
	problems map[string]error
}

func (m *Model) refreshThemes(name string) tea.Cmd {
	m.themeRefresh++
	sequence, team := m.themeRefresh, m.orch.Paths.TeamDir()
	return func() tea.Msg {
		themes, problems := readCustomThemes()
		return themeRefreshMsg{sequence: sequence, team: team, name: name, themes: themes, problems: problems}
	}
}

func (m *Model) setThemeFilter(filter string) {
	m.themeFilter = filter
	m.themeList = m.themeList[:0]
	terms := strings.Fields(strings.ToLower(filter))
	for _, name := range m.themeNames {
		match := true
		for _, term := range terms {
			if !strings.Contains(name, term) {
				match = false
				break
			}
		}
		if match {
			m.themeList = append(m.themeList, name)
		}
	}
	m.overlayCursor = max(0, slices.Index(m.themeList, m.sty.ThemeName))
}

func (m *Model) openThemePicker() tea.Cmd {
	m.origTheme = m.sty.Palette
	m.setThemeFilter("")
	m.overlay = overlayTheme
	return m.refreshThemes("")
}

func (m *Model) finishThemeRefresh(msg themeRefreshMsg) tea.Cmd {
	if msg.sequence != m.themeRefresh || msg.team != m.orch.Paths.TeamDir() {
		return nil
	}
	m.customThemes = msg.themes
	m.themeNames = themeNames(m.customThemes)
	if m.overlay == overlayTheme {
		m.setThemeFilter(m.themeFilter)
		if len(m.themeList) > 0 && m.themeList[m.overlayCursor] != m.sty.ThemeName {
			m.previewTheme(m.overlayCursor)
		}
	}
	if msg.name == "" || m.overlay != overlayNone || m.mode != modeChat {
		return nil
	}
	if err := msg.problems[msg.name]; err != nil {
		return m.showToast(toastError, fmt.Sprintf(uiText("theme_s_v"), msg.name, err))
	}
	return m.saveTheme(msg.name)
}

func (m *Model) previewTheme(index int) {
	if len(m.themeList) > 0 {
		m.overlayCursor = min(max(0, index), len(m.themeList)-1)
		m.applyTheme(m.themeList[m.overlayCursor])
	}
}

func (m *Model) editThemeFilter(filter string) {
	m.setThemeFilter(filter)
	m.previewTheme(m.overlayCursor)
}

func (m *Model) appendThemeFilter(text string) {
	text = strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' ||
			r == '-' || r == '_' || r == ' ' {
			return r
		}
		return -1
	}, text)
	if len(m.themeFilter)+len(text) <= 80 {
		m.editThemeFilter(m.themeFilter + text)
	}
}

func (m *Model) saveTheme(name string) tea.Cmd {
	palette, ok := lookupTheme(name, m.customThemes)
	if !ok {
		return m.showToast(toastError, uiText("theme_not_found")+name)
	}
	ts := m.orch.Paths.LoadTeamSettings()
	ts.Theme = palette.Name
	if err := m.orch.Paths.SaveTeamSettings(ts); err != nil {
		return m.showToast(toastError, uiText("could_not_save_theme")+err.Error())
	}
	m.applyThemePalette(palette)
	m.syncLayout()
	return m.showToast(toastSuccess, uiText("theme")+palette.Name)
}
