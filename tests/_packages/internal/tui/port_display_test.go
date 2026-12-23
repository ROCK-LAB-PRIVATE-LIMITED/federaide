package tui

import (
	"os"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/react"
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
		{"research_report_attempts", "15", "9"},
	} {
		if msg, ok := applyGlobalSettingKV(test.key, test.valid, nil); !ok {
			t.Fatal(msg)
		}
		if _, ok := applyGlobalSettingKV(test.key, test.invalid, nil); ok {
			t.Fatal(test.key)
		}
	}
	gs := config.LoadGlobalSettings()
	if gs.MaxResearchAgents != 6 || gs.ResearchContextTokens != 52000 || gs.ResearchMinLength != 2600 || gs.ResearchReportAttempts != 15 {
		t.Fatal("research settings not persisted")
	}
}

func TestResearchPanel(t *testing.T) {
	if config.DefaultGlobalSettings().ResearchContextTokens != 10000 {
		t.Fatal("unexpected default")
	}
	m := regModel(t)
	m.subagents = map[uint64]react.SubagentProgress{
		4: {WorkerID: "B", ResearchTask: "Markets", EvidenceTokens: 15000, EvidenceTarget: 10000, Phase: react.SubagentComplete},
		2: {WorkerID: "A", ResearchTask: "Long\n世界 task", EvidenceTokens: 5300, EvidenceTarget: 10000, Phase: react.SubagentTool, Tool: "search_web", Detail: "annual statistics"},
	}
	lines := m.appendActivity(nil, 80, m.activityRows())
	if len(lines) != 3 || !strings.Contains(ansi.Strip(lines[0]), "2 research workers · 1 complete") || !strings.Contains(ansi.Strip(lines[1]), "53%") || !strings.Contains(ansi.Strip(lines[1]), "5300/10000") || !strings.Contains(ansi.Strip(lines[1]), "Search") || !strings.Contains(ansi.Strip(lines[2]), "100%") {
		t.Fatal(lines)
	}
	m.expanded = true
	lines = m.appendActivity(nil, 80, m.activityRows())
	if len(lines) != 5 || !strings.Contains(lines[2], "annual statistics") {
		t.Fatal(lines)
	}
	for _, width := range []int{1, 12, 25, 40, 45, 60, 80, 120} {
		lines = m.appendActivity(nil, width, 3)
		if len(lines) != 3 || !strings.HasPrefix(ansi.Strip(lines[2]), "B") {
			t.Fatal(lines)
		}
		for _, line := range lines {
			if ansi.StringWidth(line) > width || strings.Contains(line, "\n") {
				t.Fatalf("width %d: %q", width, line)
			}
		}
	}
}
func TestResearchExpandedChat(t *testing.T) {
	m := regModel(t)
	ev := react.SubagentProgress{ID: 1, WorkerID: "A", ResearchTask: "Market share", EvidenceTarget: 10000, EvidenceTokens: 3500, Phase: react.SubagentTool, Tool: "fetch_url", Detail: "https://example.org/source"}
	m.Update(ev)
	view := ansi.Strip(m.View())
	if !strings.Contains(view, "35%") || strings.Contains(view, ev.Detail) {
		t.Fatal(view)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlE})
	if view = ansi.Strip(m.View()); !strings.Contains(view, ev.Detail) {
		t.Fatal(view)
	}
	bg := &backgroundChat{expanded: true, subagents: m.subagents}
	if view = ansi.Strip(m.renderBackgroundChat(bg)); !strings.Contains(view, ev.Detail) {
		t.Fatal(view)
	}
	ev.Phase = react.SubagentDone
	m.Update(ev)
	if strings.Contains(ansi.Strip(m.View()), ev.Detail) {
		t.Fatal("stale progress")
	}
}

func TestIDEFileThemeContrast(t *testing.T) {
	old := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(old) })
	m := regModel(t)
	m.idePreferences = &idePreferences{NerdIcons: true}
	b := &ideBrowser{cursor: 1, marks: map[string]bool{"notes": true}, dir: &ideDirectory{entries: []ideBrowserEntry{
		{name: "src", directory: true}, {name: "main.go", path: "main.go", fileGlyph: "G"}, {name: "notes", path: "notes", fileGlyph: "N"},
	}}}
	for key, p := range builtinPalettes {
		m.applyTheme(key)
		_, _, lines := m.renderIDEBrowser(b, 60, 10)
		for i, want := range []string{m.sty.DialogTitle.Render("src/"), m.sty.ideFileName.Render("G main.go"), m.sty.ideFileName.Render("N notes")} {
			if !strings.Contains(lines[i], want) {
				t.Errorf("%s row %d: %q want %q", key, i, lines[i], want)
			}
		}
		for _, bg := range []string{p.BgBase, p.BgLessVisible} {
			a, b := luminance(ideFileInk(p)), luminance(bg)
			if (max(a, b)+0.05)/(min(a, b)+0.05) < 4.5 {
				t.Errorf("%s insufficient contrast on %s", key, bg)
			}
		}
	}
}
