package tests

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/rock-lab/fedlite/internal/affect"
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/orchestrator"
	"github.com/rock-lab/fedlite/internal/react"
	"github.com/rock-lab/fedlite/internal/tui"
)

// This is the representation Bubble Tea v1 supplies for an unhandled CSI key.
type csiKey string

func (k csiKey) String() string { return fmt.Sprintf("?CSI%+v?", []byte(k)) }

func newChatTestModel(t *testing.T) (tui.Model, *orchestrator.Orchestrator, *tui.Hooks) {
	t.Helper()
	orch, hooks := newChatTestOrchestrator(t)
	if err := orch.Keystore.Unlock("test passphrase"); err != nil {
		t.Fatal(err)
	}
	if err := orch.Agents.SaveAgent(config.DefaultAgentConfig("Rita")); err != nil {
		t.Fatal(err)
	}
	orch.SelectAgent("Rita")
	return tui.NewModel(orch, hooks), orch, hooks
}

func newChatTestOrchestrator(t *testing.T) (*orchestrator.Orchestrator, *tui.Hooks) {
	t.Helper()
	hooks := tui.NewHooks()
	t.Cleanup(hooks.Close)
	return newChatTestOrchestratorWithHooks(t, hooks), hooks
}

func newChatTestOrchestratorWithHooks(t *testing.T, hooks react.Hooks) *orchestrator.Orchestrator {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	if got := config.SysDir(); got != filepath.Join(home, ".fedlite") {
		t.Fatalf("unexpected runtime directory: %s", got)
	}
	gs := config.LoadGlobalSettings()
	gs.UseOSKeychain = false
	gs.EmbeddingProvider = "disabled"
	if err := config.SaveGlobalSettings(gs); err != nil {
		t.Fatal(err)
	}

	orch, err := orchestrator.New(t.TempDir(), hooks)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = orch.Close() })
	return orch
}

func TestCancelDraftAndQuitFromModal(t *testing.T) {
	m, _, _ := newChatTestModel(t)
	m.Update(tea.WindowSizeMsg{Width: 86, Height: 24})
	typeText := func(s string) { m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)}) }
	typeText("unsent draft")
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	if frame := ansi.Strip(m.View()); !strings.Contains(frame, "unsent draft") || !strings.Contains(frame, "No AI response to copy") {
		t.Fatalf("Ctrl+C did not stay on the copy path:\n%s", frame)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlA})
	if frame := ansi.Strip(m.View()); frame == "" || strings.Contains(frame, "unsent draft") {
		t.Fatalf("Ctrl+A did not clear the draft and stay in chat:\n%s", frame)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlL})
	if frame := ansi.Strip(m.View()); !strings.Contains(frame, "Sessions") {
		t.Fatalf("saved chat modal did not open:\n%s", frame)
	}
	_, cmd := m.Update(csiKey("113;5u")) // Ctrl+Q in the Kitty keyboard protocol.
	if cmd == nil {
		t.Fatal("Ctrl+Q did not schedule quit from inside the modal")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok || m.View() != "" {
		t.Fatal("Ctrl+Q did not quit")
	}
}

func TestChatInputBorderSettings(t *testing.T) {
	m, orch, hooks := newChatTestModel(t)
	size := tea.WindowSizeMsg{Width: 100, Height: 30}
	m.Update(size)
	submit := func(command string) {
		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(command)})
		m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	}
	checkBorder := func(model *tui.Model, edge string) {
		t.Helper()
		if !strings.Contains(ansi.Strip(model.View()), edge) {
			t.Fatalf("composer did not render the %q edge", edge)
		}
	}
	checkBorder(&m, "╭────")
	_, options := tui.ComputeCompletions("/settings input_border ", tui.CompletionContext{})
	if len(options) != 4 {
		t.Fatalf("expected four input border options, got %v", options)
	}

	for _, tc := range []struct{ style, edge string }{
		{config.InputBorderBold, "┏━━━━"},
		{config.InputBorderDouble, "╔════"},
		{config.InputBorderRounded, "╭────"},
	} {
		submit("/settings input_border " + tc.style)
		checkBorder(&m, tc.edge)
		if got := config.LoadGlobalSettings().InputBorder; got != tc.style {
			t.Fatalf("saved input border %q, want %q", got, tc.style)
		}
	}
	submit("/settings input_border invalid")
	checkBorder(&m, "╭────")
	submit("/theme rose-pine")
	checkBorder(&m, "╭────")
	submit("/settings input_border double")
	restarted := tui.NewModel(orch, hooks)
	restarted.Update(size)
	checkBorder(&restarted, "╔════")
	submit("/settings")
	frame := ansi.Strip(m.View())
	if !strings.Contains(frame, "Input Border") || !strings.Contains(frame, "Input Highlight") {
		t.Fatal("settings form did not show the input appearance controls")
	}
}

func TestChatShortcutsAndTeamSwitch(t *testing.T) {
	m, orch, _ := newChatTestModel(t)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})

	first := orch.Sessions.CurrentSessionID()
	orch.Sessions.InitAgentSession(orch.ActiveAgent(), orch.Agents.AllAgents())
	orch.Sessions.BroadcastMessage("User", "Saved conversation", false, nil, nil, nil)

	m.Update(csiKey("107;6u"))
	nomem := orch.Sessions.CurrentSessionID()
	if nomem == first || !orch.Sessions.IsNoMemory() {
		t.Fatalf("Ctrl+Shift+K didn't start a fresh no-memory chat: %s", nomem)
	}

	m.Update(tea.KeyMsg{Type: tea.KeyCtrlL})
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if got := orch.Sessions.CurrentSessionID(); got != first {
		t.Fatalf("Ctrl+L then Enter didn't load the saved chat: got %s, want %s", got, first)
	}

	m.Update(csiKey("107;5u"))
	normal := orch.Sessions.CurrentSessionID()
	if normal == first || orch.Sessions.IsNoMemory() {
		t.Fatalf("Ctrl+K didn't start a fresh normal chat: %s", normal)
	}

	orch.Sessions.InitAgentSession(orch.ActiveAgent(), orch.Agents.AllAgents())
	orch.Sessions.BroadcastMessage("User", "Prior team's chat", false, nil, nil, nil)
	destination := filepath.Join(config.HomeDir(), "another-team")
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/team switch " + destination)})
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if got := orch.Paths.TeamDir(); got != destination {
		t.Fatalf("team did not switch: %s", got)
	}
	if got := orch.Sessions.CurrentSessionID(); got == normal || orch.Sessions.IsNoMemory() ||
		len(orch.Sessions.ActiveAgentNames()) != 0 {
		t.Fatalf("team switch retained the previous chat: %s", got)
	}
	checkOnboarding(t, &m, "SETUP 1/6", "Google Gemini")
}

func TestAgentsMenuSavesDefaultWithoutSwitchingActiveAgent(t *testing.T) {
	m, orch, hooks := newChatTestModel(t)
	if err := orch.Agents.SaveAgent(config.DefaultAgentConfig("Nova")); err != nil {
		t.Fatal(err)
	}
	m.Update(tea.WindowSizeMsg{Width: 104, Height: 28})
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/agents")})
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m.Update(tea.KeyMsg{Type: tea.KeyUp}) // Move from the active Rita to Nova.
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("d")})
	if got := orch.ActiveAgent().Name; got != "Rita" {
		t.Fatalf("setting the default switched the current chat to %q", got)
	}
	if frame := ansi.Strip(m.View()); !strings.Contains(frame, "Nova [default]") {
		t.Fatalf("the agent picker did not mark the saved default:\n%s", frame)
	}

	for _, row := range strings.Split(ansi.Strip(m.View()), "\n") {
		if strings.Contains(row, "Nova [default]") && !strings.Contains(row, "*") {
			t.Fatalf("default asterisk did not move immediately: %q", row)
		}
		if strings.Contains(row, "Rita [active]") && strings.Contains(row, "*") {
			t.Fatalf("active agent still has the default asterisk: %q", row)
		}
	}

	reopened, err := orchestrator.New(orch.Paths.WorkspaceDir(), hooks)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if got := reopened.ActiveAgent().Name; got != "Nova" {
		t.Fatalf("reopening did not select the saved default, got %q", got)
	}
}

func TestSettingsRegistryUpdatesAffectSchemaAndAgentAliases(t *testing.T) {
	m, orch, _ := newChatTestModel(t)
	m.Update(tea.WindowSizeMsg{Width: 110, Height: 25})
	submit := func(command string) {
		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(command)})
		m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	}
	before, err := os.ReadFile(config.GlobalSettingsFile())
	if err != nil {
		t.Fatal(err)
	}
	submit("/settings affect_max_active_desires 12")
	submit("/settings affect_max_active_desires 0")
	if got := affect.LoadAffectSchema(true).Limits.MaxActiveDesires; got != 12 {
		t.Fatalf("persisted max active desires = %d, want 12", got)
	}
	after, err := os.ReadFile(config.GlobalSettingsFile())
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("editing an affect limit changed global_settings.json: %v", err)
	}

	submit("/edit_agent vision yes")
	submit("/edit_agent streaming yes")
	submit("/edit_agent chars_per_token 4.5")
	submit("/edit_agent enabled_tools add read")
	agent, ok := orch.Agents.GetAgent("Rita")
	if !ok || !agent.IsCapableVision || !agent.StreamingEnabled() || agent.TokenEquivalentCharNumber != 4.5 {
		t.Fatalf("agent updates through CLI aliases did not persist: %+v", agent)
	}
	if len(agent.EnabledTools) != 1 || agent.EnabledTools[0] != "read" {
		t.Fatalf("enabled tools = %v, want [read]", agent.EnabledTools)
	}
}

func TestInnerLifeKeysCannotModifyAffectState(t *testing.T) {
	m, o, _ := newChatTestModel(t)
	agent := o.ActiveAgent()
	sessionID := o.Sessions.CurrentSessionID()
	state := affect.LoadInnerState(o.Paths, agent.Name, false, sessionID)
	state.Mood["anger"] = 0.7
	affect.SaveInnerState(o.Paths, agent.Name, state, false, sessionID)
	file := filepath.Join(o.Paths.AgentsDir(), "memory", config.SafeAgentName(agent.Name), "INNER_STATE.json")
	before, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/inner_life")})
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	for _, key := range "+=-_[]sx" {
		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{key}})
	}
	after, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("inspector shortcuts modified the saved affect state")
	}
}

func TestNSFWAffectCanOnlyBeEnabledInAgentJSON(t *testing.T) {
	m, orch, _ := newChatTestModel(t)
	agent := orch.ActiveAgent()
	agent.EnableEmotions = true
	agent.Pronouns = "she/her"
	if err := orch.Agents.SaveAgent(agent); err != nil {
		t.Fatal(err)
	}
	m.Update(tea.WindowSizeMsg{Width: 110, Height: 25})
	_, candidates := tui.ComputeCompletions("/edit_agent enable_nsfw", tui.CompletionContext{ActiveAgent: agent})
	for _, candidate := range candidates {
		if candidate.Insert == "enable_nsfw_affect" {
			t.Fatal("manual-only setting appeared in slash command completions")
		}
	}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/edit_agent Rita enable_nsfw_affect yes")})
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if saved, _ := orch.Agents.GetAgent(agent.Name); saved.EnableNSFWAffect {
		t.Fatal("slash command enabled the manual-only setting")
	}

	path := filepath.Join(orch.Paths.AgentsDir(), agent.Name+".json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	edited := bytes.Replace(raw, []byte(`"enable_nsfw_affect": false`), []byte(`"enable_nsfw_affect": true`), 1)
	if err := config.AtomicWriteFile(path, edited, 0o644); err != nil {
		t.Fatal(err)
	}
	orch.Agents.LoadAgents()
	if saved, _ := orch.Agents.GetAgent(agent.Name); !affect.IsNSFWAffectEnabled(saved, false) {
		t.Fatal("agent JSON could not enable the manual-only setting")
	}
}

func TestDisplayLanguageSwitchAndPersistence(t *testing.T) {
	for _, iphone := range []bool{false, true} {
		t.Run(fmt.Sprintf("iphone=%v", iphone), func(t *testing.T) {
			tui.SetIPhoneMode(iphone)
			t.Cleanup(func() { tui.SetIPhoneMode(false) })
			_, orch, hooks := newChatTestModel(t)
			if err := orch.Keystore.SetAgentAPIKey(orch.ActiveAgent().Name, false, "test-key"); err != nil {
				t.Fatal(err)
			}
			m := tui.NewModel(orch, hooks)
			t.Cleanup(func() { tui.NewModel(orch, hooks) })
			size := tea.WindowSizeMsg{Width: 110, Height: 25}
			m.Update(size)
			for _, lang := range []struct{ code, placeholder string }{
				{"bn", "বার্তা"},
				{"hi", "संदेश"},
				{"en", "Message"},
			} {
				m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/settings language " + lang.code)})
				m.Update(tea.KeyMsg{Type: tea.KeyEnter})
				if got := config.LoadGlobalSettings().UILanguage; got != lang.code {
					t.Fatalf("saved language %q, want %q", got, lang.code)
				}
				if frame := ansi.Strip(m.View()); !strings.Contains(frame, lang.placeholder) || !strings.Contains(frame, "&file") {
					t.Fatalf("missing localized composer or literal attachment command: %q", frame)
				}
				for range 4 {
					frame := ansi.Strip(m.View())
					if strings.Count(frame, lang.placeholder) != 1 || strings.Count(frame, "\n") >= size.Height || (!iphone && strings.Count(frame, "\n") != size.Height-1) {
						t.Fatalf("composer duplicated or frame height changed in %q", lang.code)
					}
				}

				reopened := tui.NewModel(orch, hooks)
				reopened.Update(size)
				if !strings.Contains(ansi.Strip(reopened.View()), lang.placeholder) {
					t.Fatalf("language %q was lost on reopen", lang.code)
				}
			}
		})
	}
}

func TestUninstallRequiresRequestedModeAndConfirmation(t *testing.T) {
	for _, tc := range []struct {
		mode            string
		data, workspace bool
	}{
		{"", false, false},
		{" thorough", true, false},
		{" extreme", true, true},
	} {
		t.Run(strings.TrimSpace(tc.mode), func(t *testing.T) {
			m, _, _ := newChatTestModel(t)
			m.Update(tea.WindowSizeMsg{Width: 140, Height: 30})
			submit := func(command string) {
				m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(command)})
				m.Update(tea.KeyMsg{Type: tea.KeyEnter})
			}
			submit("/uninstall confirm")
			if m.View() == "" {
				t.Fatal("confirmation without a preview quit the app")
			}
			submit("/uninstall" + tc.mode)
			frame := ansi.Strip(m.View())
			if !strings.Contains(frame, "These paths will be deleted") ||
				strings.Contains(frame, strconv.Quote(config.SysDir())) != tc.data ||
				strings.Contains(frame, "FedLiteWorkspace\"") != tc.workspace {
				t.Fatalf("wrong uninstall preview:\n%s", frame)
			}
			submit("/uninstall cancel")
			submit("/uninstall confirm")
			if m.View() == "" {
				t.Fatal("confirmation after cancellation quit the app")
			}
			submit("/uninstall" + tc.mode)
			submit("/uninstall confirm")
			if m.View() != "" {
				t.Fatal("confirmed uninstall did not quit")
			}
		})
	}
}
