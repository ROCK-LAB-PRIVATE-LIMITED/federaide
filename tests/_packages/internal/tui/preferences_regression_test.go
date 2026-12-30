package tui

import (
	tea "github.com/charmbracelet/bubbletea"
	"github.com/rock-lab/fedlite/internal/config"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestRegressionFormAndEdits(t *testing.T) {
	m := regModel(t)
	m.startSettingsForm()
	sf := m.settingsForm
	sf.userName = "  Robin  "
	sf.chatWidthPctStr = "71"
	sf.embeddingProvider = "disabled"
	sf.maxSearchStr = "11"
	sf.maxRetriesStr = "4"
	sf.meshDispatchStr = "59"
	sf.scraperMaxBytes = "4096"
	sf.searchPacingStr = "3.5"
	sf.searxngURL = "https://search.invalid"
	sf.embeddingBaseURL = "http://localhost:1234"
	m.finishSettingsForm()
	g := config.LoadGlobalSettings()
	if g.UserName != "Robin" || g.MaxSearchResults != 11 || g.MaxAPIRetries != 4 || g.MeshDispatchWaitSeconds != 59 || g.ScraperMaxBytes != 4096 || g.SearchPacingDelay != 3.5 || GetChatWidthPercent() != 71 || m.overlay != overlayNone {
		t.Fatal("form settings missing", m.toastText)
	}
	m.startSettingsForm()
	m.settingsForm.userName = "discard"
	regPress(m, tea.KeyEsc)
	if config.LoadGlobalSettings().UserName != "Robin" {
		t.Fatal("escape saved")
	}
	for _, edit := range []string{"model fixture", "base_url https://fixture.invalid/v1", "provider openai", "pronouns she/her", "color #abcdef", "is_capable_vision yes", "enable_streaming no", "reasoning_effort high", "temperature 0.31", "max_tokens 3599", "subagent_max_tokens 1678", "token_equivalent_char_number 3", "enable_emotions no", "local_skills yes", "emotional_expressiveness subtle", "emotional_sensitivity 0.41", "mood_resilience 0.82", "disable_all_tools yes", "backup_model fallback", "backup_base_url https://backup.invalid/v1", "use_backup yes"} {
		before := m.orch.ActiveAgent()
		m.toastText = ""
		m.handleSlashCommand("/edit Rita " + edit)
		after, ok := m.orch.Agents.GetAgent("Rita")
		if !ok || m.toastType != toastSuccess || !reflect.DeepEqual(after, m.orch.ActiveAgent()) {
			t.Errorf("edit %s: %s", edit, m.toastText)
		}
		if edit == "local_skills yes" && !after.LocalSkills {
			t.Fatal("local skill setting was not saved")
		}
		if !reflect.DeepEqual(before, after) && after.Name != before.Name {
			t.Fatal("unexpected rename")
		}
	}
	for _, key := range strings.Fields("temperature max_tokens subagent_max_tokens token_equivalent_char_number local_skills enable_emotions enable_streaming is_capable_vision disable_all_tools emotional_sensitivity mood_resilience use_backup") {
		before := m.orch.ActiveAgent()
		m.handleSlashCommand("/edit " + key + " invalid")
		if !reflect.DeepEqual(before, m.orch.ActiveAgent()) {
			t.Fatal("bad edit saved", key)
		}
	}
}
func TestRegressionCompletionContext(t *testing.T) {
	m := regModel(t)
	dir := m.orch.Paths.WorkspaceDir()
	if err := os.Mkdir(filepath.Join(dir, "long folder"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"long folder/text.txt", "long folder/image.png", "long folder/report.pdf"} {
		if err := os.WriteFile(filepath.Join(dir, file), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	ctx := CompletionContext{Agents: m.orch.Agents.AllAgents(), ActiveAgent: m.orch.ActiveAgent(), WorkspaceDir: dir, Global: config.LoadGlobalSettings(), GetTeams: func() []string { return []string{"research"} }, GetPeerTeams: func() []string { return []string{"lab"} }, GetMCPServs: func() []string { return []string{"notes"} }, MCPTools: []string{"notes_read"}, Themes: []string{"ocean"}}
	for input, want := range map[string]string{"open &long\\ folder/": "report.pdf", "open &long\\ folder/im": "image.png", "ask @ri": "Rita", "ask @@ri": "Rita", "/edit ": "model", "/settings ": "embedding_provider", "/theme ": "ocean", "/team switch ": "research", "/mcp del ": "notes", "/edit enabled_tools add ": "read", "/sem": "/semi", "/yol": "/yolo", "/voice ": "model", "/edit voice ": "provider", "/select ": "Rita"} {
		start, items := ComputeCompletions(input, ctx)
		found := false
		for _, item := range items {
			if strings.Contains(item.Label, want) {
				found = true
			}
			if strings.Contains(item.Desc, "%!") {
				t.Error("bad formatting", input, item.Label)
			}
		}
		if !found || start < 0 || start > len(input) {
			t.Errorf("%s missing %s (%d)", input, want, len(items))
			continue
		}
		m.input.SetValue(input)
		m.compItems, m.compCursor, m.height = items, 0, 12
		if m.renderChatCompletions(72, nil, 0) == "" {
			t.Fatal("missing first suggestion", input)
		}
		m.compCursor = len(items) - 1
		if m.renderChatCompletions(75, nil, 0) == "" {
			t.Fatal("hidden suggestions", input)
		}
	}
	if _, items := ComputeCompletions("open &../", ctx); len(items) != 0 {
		t.Fatal("outside workspace suggestions")
	}
}
func TestRegressionMCPRawEditor(t *testing.T) {
	m := regModel(t)
	mgr := m.orch.MCP
	for _, args := range [][]string{{"add", "local", "fixture", "arg"}, {"add", "remote", "https://example.invalid/mcp"}, {"del", "local"}} {
		if err := editMCPServer(mgr, args); err != nil {
			t.Fatal(err)
		}
	}
	m.Update(m.openMCPPanel(false)())
	p := m.mcpPanel
	if !p.loaded || !strings.Contains(p.editor.buffer.fileText(), "remote") || strings.Contains(p.editor.buffer.fileText(), "fixture") {
		t.Fatal(p.status)
	}
	regPress(m, tea.KeyCtrlT)
	if !p.showTools || m.renderMCPPanel(100) == "" {
		t.Fatal("missing tool report")
	}
	regPress(m, tea.KeyCtrlT, tea.KeyCtrlA, "{")
	save := func() {
		cmd := m.handleMCPPanelKey(regKey(tea.KeyCtrlS))
		if cmd == nil {
			t.Fatal("no save")
		}
		m.Update(cmd())
	}
	save()
	if raw, err := mgr.LoadConfigRaw(); err != nil || !strings.Contains(raw, "remote") || p.status == "" {
		t.Fatal("bad JSON overwrote settings", err)
	}
	regPress(m, tea.KeyCtrlA, `{"mcpServers":{}}`)
	save()
	if raw, err := mgr.LoadConfigRaw(); err != nil || strings.Contains(raw, "remote") || p.savedRevision != p.editor.buffer.revision {
		t.Fatal("save failed", p.status)
	}
	regPress(m, tea.KeyEsc)
	if m.overlay != overlayNone {
		t.Fatal("clean editor prompted")
	}
}

func TestImageProviderSetting(t *testing.T) {
	m := regModel(t)
	before := config.LoadGlobalSettings()
	if before.ImageSearchProvider != "openverse" {
		t.Fatal(before.ImageSearchProvider)
	}
	m.handleSlashCommand("/settings image_search_provider google")
	gs := config.LoadGlobalSettings()
	if gs.ImageSearchProvider != "google" || gs.SearchProvider != before.SearchProvider || m.toastType != toastWarn || m.toastText != uiText("google_images_warning") {
		t.Fatal(gs.ImageSearchProvider, m.toastText)
	}
	if _, ok := applyGlobalSettingKV("image_search_provider", "wrong", nil); ok {
		t.Fatal("accepted invalid provider")
	}
	m.startSettingsForm()
	if m.settingsForm.imageSearchProvider != "google" {
		t.Fatal("lost provider")
	}
	m.settingsForm.imageSearchProvider = "openverse"
	m.finishSettingsForm()
	if config.LoadGlobalSettings().ImageSearchProvider != "openverse" {
		t.Fatal("form save")
	}
}

func TestLocalSkillsSlashOptIn(t *testing.T) {
	m := regModel(t)
	dir := filepath.Join(m.orch.Paths.WorkspaceDir(), ".agents", "skills", "example")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("private body"), 0600); err != nil {
		t.Fatal(err)
	}
	if m.orch.ActiveAgent().LocalSkills {
		t.Fatal("unexpected opt-in")
	}
	m.handleSlashCommand("/edit local_skills yes")
	for _, command := range []string{"/skills", "/memory"} {
		run, _ := m.handleSlashCommand(command)
		if run == nil {
			t.Fatal("no discovery command")
		}
		text := run().(cmdOutputMsg).text
		if !strings.Contains(text, "workspace:example") || strings.Contains(text, "private body") {
			t.Fatal(text)
		}
	}
	m.handleSlashCommand("/edit local_skills no")
	if m.orch.ActiveAgent().LocalSkills {
		t.Fatal("failed to disable")
	}
}
