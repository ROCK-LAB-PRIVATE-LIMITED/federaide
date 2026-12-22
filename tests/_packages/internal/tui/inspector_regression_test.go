package tui

import (
	tea "github.com/charmbracelet/bubbletea"
	"github.com/rock-lab/fedlite/internal/config"
	"strings"
	"testing"
)

func TestRegressionInspectorNavigation(t *testing.T) {
	m := regModel(t)
	if err := m.orch.Agents.SaveAgent(config.DefaultAgentConfig("Zed")); err != nil {
		t.Fatal(err)
	}
	m.ilAgentIdx, m.ilAxisIdx, m.ilEntityIdx = 999, 999, 999
	key := func(k any) { m.handleInnerLifeKey(regKey(k)) }
	view := m.renderInnerLifeOverlay(120, 50)
	if m.ilAgentIdx+m.ilAxisIdx+m.ilEntityIdx != 0 || !strings.Contains(view, m.orch.Agents.AllAgents()[0].Name) {
		t.Fatal("stale inspector selection", view)
	}
	for i := 0; i < 2; i++ {
		key("e")
		a := m.orch.Agents.AllAgents()[0]
		v := m.renderInnerLifeOverlay(100, 35)
		if strings.Contains(v, uiText("press_e_to_enable_emotions")) == a.EnableEmotions {
			t.Fatal("toggle not reflected", v)
		}
	}
	for i := 0; i < 3; i++ {
		a := m.orch.Agents.AllAgents()[0]
		key("v")
		if m.orch.Agents.AllAgents()[0].EmotionalExpressiveness == a.EmotionalExpressiveness {
			t.Fatal("setting unchanged")
		}
	}
	key("h")
	if m.ilAxisIdx == 0 {
		t.Fatal("no wrap")
	}
	key("l")
	if m.ilAxisIdx != 0 {
		t.Fatal("no reverse wrap")
	}
	key("t")
	key("j")
	key(tea.KeyPgDown)
	key("k")
	if m.ilScroll != 8 {
		t.Fatal(m.ilScroll)
	}
	key(tea.KeyPgUp)
	key("k")
	if m.ilScroll != 0 {
		t.Fatal("negative scroll")
	}
	key("G")
	m.renderInnerLifeOverlay(40, 15)
	if m.ilScroll >= 999999 {
		t.Fatal("not clamped")
	}
	key("g")
	key("l")
	key("a")
	if m.ilAgentIdx != 1 || m.ilAxisIdx+m.ilEntityIdx+m.ilScroll != 0 {
		t.Fatal("selection leaked across agents")
	}
	key("q")
	if m.overlay != overlayNone {
		t.Fatal("stuck")
	}
}
func TestRegressionThemePickerCancel(t *testing.T) {
	m := regModel(t)
	orig := m.sty.ThemeName
	m.openThemePicker()
	n := len(m.themeList)
	if n < 2 {
		t.Fatal("themes absent")
	}
	regPress(m, tea.KeyHome, tea.KeyUp)
	if m.overlayCursor != n-1 {
		t.Fatal("wrap")
	}
	regPress(m, tea.KeyDown)
	if m.overlayCursor != 0 {
		t.Fatal("reverse wrap")
	}
	regPress(m, tea.KeyPgDown, tea.KeyPgUp, tea.KeyEnd)
	if m.overlayCursor != n-1 {
		t.Fatal("end")
	}
	regPress(m, "雪", tea.KeyBackspace)
	if m.themeFilter != "" || len(m.themeList) != n {
		t.Fatal(m.themeFilter)
	}
	regPress(m, "a", tea.KeySpace, tea.KeyCtrlU, tea.KeyEsc)
	if m.sty.ThemeName != orig || m.overlay != overlayNone {
		t.Fatal("preview persisted")
	}
}
