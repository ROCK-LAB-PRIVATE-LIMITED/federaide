package tests

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/tui"
)

func TestBundledThemesIncludeNativeAndBase16Palettes(t *testing.T) {
	names := tui.BuiltinThemeNames()
	if len(names) < 350 || !slices.Contains(names, "nord") || !slices.Contains(names, "base16-rose-pine") {
		t.Fatalf("unexpected theme catalog with %d names", len(names))
	}
	if nord := tui.LoadTheme("nord").Palette; nord.BgBase != "#2e3440" || nord.FgBase != "#e5e9f0" {
		t.Fatalf("Nord colors were mapped incorrectly: %s, %s", nord.BgBase, nord.FgBase)
	}
	for _, name := range names {
		if got := tui.LoadTheme(name).ThemeName; got != name {
			t.Fatalf("theme %q resolved to %q", name, got)
		}
	}
}

func TestThemePickerFindsCustomThemesAndSavesSelection(t *testing.T) {
	model, orch, hooks := newChatTestModel(t)
	original := orch.Paths.LoadTeamSettings().Theme
	dir := filepath.Join(config.SysDir(), "themes")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	// The file is created after the model initializes to exercise live discovery.
	if err := os.WriteFile(filepath.Join(dir, "local-test-colors.json"),
		[]byte(`{"background":"#101522","foreground":"#e2e8f6","accent":"#80d0e5"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "invalid-theme.json"), []byte(`{"background":"red"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	capture := &terminalCapture{changed: make(chan struct{}, 1)}
	p := tea.NewProgram(&model, tea.WithInput(nil), tea.WithOutput(capture), tea.WithoutSignalHandler())
	hooks.SetProgram(p)
	done := make(chan error, 1)
	go func() { _, err := p.Run(); done <- err }()
	t.Cleanup(func() {
		p.Quit()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	press := func(key tea.KeyType) { p.Send(tea.KeyMsg{Type: key}) }
	write := func(s string) { p.Send(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)}) }
	submit := func(s string) { write(s); press(tea.KeyEnter) }
	p.Send(tea.WindowSizeMsg{Width: 100, Height: 28})

	submit("/theme")
	write("local test")
	output := capture.waitFor(t, "› local-test-colors")
	press(tea.KeyEsc)
	output = capture.waitForAfter(t, "FEDERaiDE", len(output))
	if got := orch.Paths.LoadTeamSettings().Theme; got != original {
		t.Fatalf("preview saved theme %q, expected %q", got, original)
	}
	submit("/theme")
	write("local test")
	output = capture.waitForAfter(t, "› local-test-colors", len(output))
	press(tea.KeyEnter)
	output = capture.waitForAfter(t, "Theme: local-test-colors", len(output))
	if got := orch.Paths.LoadTeamSettings().Theme; got != "local-test-colors" {
		t.Fatalf("saving theme selected %q", got)
	}
	submit("/theme invalid-theme")
	capture.waitForAfter(t, "Theme invalid-theme", len(output))
	if got := orch.Paths.LoadTeamSettings().Theme; got != "local-test-colors" {
		t.Fatalf("invalid theme changed selection to %q", got)
	}
}
