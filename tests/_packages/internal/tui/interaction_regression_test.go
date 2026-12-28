package tui

import (
	"context"
	"fmt"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/rock-lab/fedlite/internal/affect"
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/orchestrator"
	"github.com/rock-lab/fedlite/internal/react"
	"strings"
	"testing"
)

func regModel(t *testing.T) *Model {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	gs := config.LoadGlobalSettings()
	gs.UseOSKeychain = false
	gs.EmbeddingProvider = "disabled"
	if err := config.SaveGlobalSettings(gs); err != nil {
		t.Fatal(err)
	}
	h := NewHooks()
	t.Cleanup(h.Close)
	o, e := orchestrator.New(t.TempDir(), h)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { o.Close() })
	if e = o.Keystore.Unlock("test password"); e != nil {
		t.Fatal(e)
	}
	if e = o.Agents.SaveAgent(config.DefaultAgentConfig("Rita")); e != nil {
		t.Fatal(e)
	}
	o.SelectAgent("Rita")
	m := NewModel(o, h)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	return &m
}
func regKey(k any) tea.KeyMsg {
	if s, ok := k.(string); ok {
		return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)}
	}
	return tea.KeyMsg{Type: k.(tea.KeyType)}
}
func regPress(m *Model, keys ...any) {
	for _, k := range keys {
		_, cmd := m.Update(regKey(k))
		if cmd != nil && (m.gitCredentials != nil && m.gitCredentials.checking || m.teamPicker.adding && m.teamPicker.step == setupTeamURL && m.teamPicker.remotes[0].checking) {
			m.Update(cmd())
		}
	}
}
func TestRegressionSlashState(t *testing.T) {
	m := regModel(t)
	for _, c := range []struct {
		cmd  string
		mode any
	}{{"/yolo", react.ModeFullAuto}, {"/mode bad", react.ModeFullAuto}, {"/safe", react.ModeSafe}, {"/arm", react.ModeSemiAuto}, {"/semi", react.ModeSemiAuto}, {"/safe", react.ModeSafe}} {
		m.handleSlashCommand(c.cmd)
		if m.orch.Mode() != c.mode {
			t.Fatal(c.cmd, m.orch.Mode())
		}
	}
	if err := m.orch.Agents.SaveAgent(config.DefaultAgentConfig("Ada")); err != nil {
		t.Fatal(err)
	}
	for _, c := range [][2]string{{"/select Ada", "Ada"}, {"/select unknown", "Ada"}, {"/delete_agent Ada", "Rita"}, {"/delete_agent Rita", "Rita"}} {
		m.handleSlashCommand(c[0])
		if m.orch.ActiveAgent().Name != c[1] {
			t.Fatal(c, m.toastText)
		}
	}
	for _, cmd := range []string{"/mode", "/width", "/width invalid", "/align wrong", "/team delete", "/select", "/delete_agent", "/load no-file", "/send_team", "/settings language nonexistent", "/settings invalid nope", "/schedule bogus", "/theme name extra", "/mcp enable", "/mcp disable", "/mcp safe_allow", "/mcp safe_remove", "/mcp del", "/mcp add"} {
		m.toastText = ""
		m.toastErrors = nil
		seq := m.toastSeq
		m.handleSlashCommand(cmd)
		if m.toastSeq == seq || m.toastType == toastSuccess || m.overlay != overlayNone {
			t.Errorf("%s: %q overlay %v", cmd, m.toastText, m.overlay)
		}
	}
	before := m.mouseOn
	for _, want := range []bool{!before, before} {
		m.handleSlashCommand("/mouse")
		if m.mouseOn != want {
			t.Fatal("mouse toggle")
		}
	}
	m.handleSlashCommand("/settings user_name Casey")
	m.handleSlashCommand("/width 72")
	if config.LoadGlobalSettings().UserName != "Casey" || GetChatWidthPercent() != 72 {
		t.Fatal(m.toastText)
	}
}
func TestRegressionPanelNavigation(t *testing.T) {
	for _, cmd := range []string{"/agents", "/settings", "/schedule", "/contractors", "/dispatch_permissions", "/background", "/tools", "/secrets", "/mcp", "/load", "/mood", "/theme"} {
		t.Run(cmd, func(t *testing.T) {
			m := regModel(t)
			load, _ := m.handleSlashCommand(cmd)
			if cmd == "/dispatch_permissions" {
				m.Update(load())
			}
			panel := m.overlay
			if panel == overlayNone {
				t.Fatalf("no panel %s", m.toastText)
			}
			for _, size := range []tea.WindowSizeMsg{{Width: 110, Height: 36}, {Width: 48, Height: 15}} {
				m.Update(size)
				regPress(m, tea.KeyDown, tea.KeyUp)
				if m.overlay != panel || strings.TrimSpace(m.View()) == "" {
					t.Fatal("lost panel after resize")
				}
			}

			regPress(m, tea.KeyEsc)
			if m.overlay != overlayNone || m.orch.ActiveAgent().Name != "Rita" {
				t.Fatal("escape failed", m.overlay)
			}
		})
	}
}
func TestRegressionSettingsRegistry(t *testing.T) {
	m := regModel(t)
	ks := m.orch.Keystore
	gs := config.LoadGlobalSettings()
	var limits affect.AffectLimits
	seen := map[string]bool{}
	for i, s := range globalSettingSpecs {
		if seen[s.key] {
			t.Fatal("duplicate key", s.key)
		}
		seen[s.key] = true
		if l := s.limit; l != nil {
			value := fmt.Sprint(i + 1)
			if _, ok := l.apply(&limits, value); !ok || l.desc() == "" {
				t.Fatal(s.key)
			}
			if _, ok := l.apply(&limits, "invalid"); ok {
				t.Fatal(s.key)
			}
			continue
		}
		if s.completion != nil {
			node := s.completion(gs)
			if node.Desc == "" {
				t.Errorf("missing completion %q", s.key)
			}
		}
		if s.format != nil && strings.Contains(s.format(gs, ks), "%!") {
			t.Errorf("empty setting %q", s.key)
		}
	}
	for i, s := range globalSettingSpecs {
		if l := s.limit; l != nil && fmt.Sprint(l.get(&limits)) != fmt.Sprint(i+1) {
			t.Fatal("aliased limit", s.key)
		}
	}
	for _, key := range strings.Fields("max_search_results scraper_max_bytes scraper_timeout scraper_max_tokens max_api_retries api_retry_delay quota_retry_delay stream_retry_delay mesh_poll_interval mesh_dispatch_wait_seconds tool_output_context_lines keep_verbatim_count search_pacing_delay") {
		if msg, ok := applyGlobalSettingKV(key, "oops", ks); ok || msg == "" {
			t.Error(key, msg)
		}
		value := "8"
		if strings.HasPrefix(key, "mesh_") {
			value = "15"
		}
		if key == "scraper_max_tokens" || key == "scraper_max_bytes" {
			value = "2048"
		}
		if msg, ok := applyGlobalSettingKV(key, value, ks); !ok {
			t.Error(key, msg)
		}
	}
}
func TestRegressionCSVEditor(t *testing.T) {
	m := regModel(t)
	ctx := context.Background()
	parse := func(input string) *ideTable {
		tbl, e := parseIDETable(ctx, input)
		if e != nil {
			t.Fatal(e)
		}
		return tbl
	}
	a := parse("id,name\n1,Old\n2,Bob\n3,Dan\n")
	b := parse("id,city,name\n1,Paris,New\n2,Rome,Bob\n4,Lima,Ann\n3,Oslo,Dan\n")
	for _, reverse := range []bool{false, true} {
		d := diffIDETables(a, b)
		if d.addedColumns+d.removedColumns != 1 || d.addedRows+d.removedRows != 1 || d.firstColumn != 1 || d.addedRows == 1 && reverse {
			t.Fatal(d.summary())
		}
		s := &ideScreen{change: &ideExternalChange{csv: d}}
		for _, border := range []bool{true, false} {
			out := strings.Join(s.renderCSVChanges(m.sty, 100, 15, border), "\n")
			for _, v := range []string{"Old", "New", "Ann", "Dan", "Paris"} {
				if !strings.Contains(out, v) {
					t.Fatal(v, out)
				}
			}
			s.diffOffset = 100
			s.diffColumn = 99
			if lines := s.renderCSVChanges(m.sty, 38, 4, border); len(lines) > 4 || len(lines) == 0 {
				t.Fatal(lines)
			}
			s.diffOffset = 0
			s.diffColumn = 0
		}
		a, b = b, a
	}
	tbl := parse("id,name,extra\n1,\"a,b\",x\n2\n")
	m.ide = &ideScreen{table: tbl, ctx: ctx}
	for _, tc := range []struct {
		keys []any
		want string
	}{
		{[]any{tea.KeyDown, tea.KeyRight}, "a,b"}, {[]any{"r"}, "1,\"a,b\",x\n"}, {[]any{"c"}, "name\n\"a,b\"\n\n"}, {[]any{tea.KeyPgDown, tea.KeyEnd}, ""}, {[]any{tea.KeyPgUp, tea.KeyHome}, "id"}, {[]any{tea.KeySpace, tea.KeyRight, tea.KeyDown, tea.KeySpace}, "id,name\n1,\"a,b\"\n"}} {
		for _, k := range tc.keys {
			m.handleIDETableKey(regKey(k))
		}
		top, left, bottom, right := tbl.bounds()
		got, e := tbl.copyCells(ctx, top, left, bottom, right)
		if e != nil || got != tc.want {
			t.Errorf("%v got %q err %v", tc.keys, got, e)
		}
		if !strings.Contains(strings.Join(tbl.render(m.sty, 100, 20, true), ""), "a,b") {
			t.Fatal("quoted field hidden")
		}
	}
}

func TestToolPickerCyclesWithoutSelectingAgent(t *testing.T) {
	m := regModel(t)
	am := m.orch.Agents
	if err := am.SaveAgent(config.DefaultAgentConfig("Theo")); err != nil {
		t.Fatal(err)
	}
	regPress(m, tea.KeyCtrlO, tea.KeyCtrlG, tea.KeyDown, "d")
	if m.toolPicker.agent != "Theo" || m.orch.ActiveAgent().Name != "Rita" || !strings.Contains(m.renderToolPicker(100, 30), "Theo") {
		t.Fatal("wrong tool target")
	}
	regPress(m, tea.KeyCtrlG, "d", tea.KeyCtrlG)
	if m.toolPicker.agent != "Theo" || m.toolPicker.draft.ConfiguredToolPermission("read") == config.ToolDisabled {
		t.Fatal("cycling retained unsaved edits")
	}
	regPress(m, tea.KeyEsc)
	for _, a := range am.AllAgents() {
		if a.ConfiguredToolPermission("read") == config.ToolDisabled || a.ConfiguredToolPermission("dispatch_subagent") == config.ToolDisabled {
			t.Fatal("cancel saved changes")
		}
	}
	regPress(m, tea.KeyCtrlO, "d", tea.KeyCtrlG, tea.KeyDown, "d")
	_, cmd := m.Update(regKey(tea.KeyCtrlS))
	msg := cmd().(toolPickerSavedMsg)
	if msg.err != nil {
		t.Fatal(msg.err)
	}
	m.Update(msg)
	am.LoadAgents()
	if m.toolPicker != nil || m.orch.ActiveAgent().Name != "Rita" {
		t.Fatal("chat selection changed")
	}
	for _, a := range am.AllAgents() {
		if (a.ConfiguredToolPermission("read") == config.ToolDisabled) != (a.Name == "Theo") || a.ConfiguredToolPermission("dispatch_subagent") == config.ToolDisabled {
			t.Fatal("wrong permissions for", a.Name)
		}
	}
}

func TestToolPickerRejectsRemovedTargetBeforeSaving(t *testing.T) {
	m := regModel(t)
	am := m.orch.Agents
	if err := am.SaveAgent(config.DefaultAgentConfig("Theo")); err != nil {
		t.Fatal(err)
	}
	before := m.orch.ActiveAgent().DisableAllTools
	regPress(m, tea.KeyCtrlO, "a", tea.KeyCtrlG, "a")
	if err := am.DeleteAgent("Theo"); err != nil {
		t.Fatal(err)
	}
	msg := m.saveToolPicker()().(toolPickerSavedMsg)
	if msg.err == nil || m.orch.ActiveAgent().DisableAllTools != before {
		t.Fatal("stale target caused partial save")
	}
}

func TestToolPickerScheduleProposalAndBuiltinOrder(t *testing.T) {
	m := regModel(t)
	m.openToolPicker()
	p := m.toolPicker
	count := 0
	for i, item := range p.items {
		if i > 0 && item.heading {
			break
		}
		switch item.id {
		case "propose_schedule":
			count++
			p.cursor = i
			regPress(m, "d")
			if p.draft.ToolPermission(item.id) != config.ToolDisabled {
				t.Fatal("proposal still available")
			}
		case "prepare_active_skill", "finalize_active_skill", "fix_active_skill", "manage_active_skill":
			count++
		}
	}
	if count != 5 {
		t.Fatal("missing built-ins", count)
	}
	regPress(m, tea.KeyCtrlG)
	if m.toolPicker != p || p.draft.ToolPermission("propose_schedule") != config.ToolDisabled {
		t.Fatal("single-agent cycle dropped edits")
	}
}
