package tui

import (
	"errors"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/gitrepo"
	"slices"
	"strings"
	"testing"
)

func TestRegressionDictation(t *testing.T) {
	m := regModel(t)
	m.setActiveInputValue("typed")
	event := func(action, text string) {
		m.Update(micEvent{generation: m.mic.generation, action: action, text: text})
	}
	event("ready", "")
	event("trigger-start", "")
	event("stt-start", "")
	if m.mic.phase != "hotword" || !m.mic.transcribing || !m.mic.dictating {
		t.Fatal("capture state")
	}
	event("stt-end", "")
	event("trigger-stop", "")
	event("append", "hello")
	if m.mic.transcribing || m.mic.dictating || m.activeInputValue() != "typed hello" {
		t.Fatal(m.activeInputValue())
	}
	event("delete", "")
	if m.activeInputValue() != "typed" {
		t.Fatal("typed prefix lost")
	}
	event("append", "new")
	m.setActiveInputValue("typed new edits")
	event("delete", "")
	if m.activeInputValue() != "typed new edits" {
		t.Fatal("manual edit removed")
	}
	m.setActiveInputValue("/mode")
	before := m.orch.Mode()
	event("submit", "full")
	if m.orch.Mode() != before || m.activeInputValue() != "/mode" {
		t.Fatal("voice modified slash command")
	}
	m.micTest = true
	for _, action := range strings.Fields("signal partial trigger-start trigger-stop trigger-send delete append submit") {
		n := len(m.items)
		event(action, "sample")
		if len(m.items) <= n || m.activeInputValue() != "/mode" {
			t.Fatal(action)
		}
	}
	gen := m.mic.generation
	m.Update(micEvent{generation: gen, action: "ended", err: errors.New("disconnected")})
	if !m.mic.paused {
		t.Fatal("restarted after failure")
	}
	m.Update(micEvent{generation: gen, action: "ready"})
	if m.mic.phase == "hotword" {
		t.Fatal("accepted stale event")
	}
}
func TestRegressionLinks(t *testing.T) {
	const url = "https://example.invalid/page(foo)"
	for _, end := range []string{"\a", "\033\\"} {
		open := "\033]8;;" + url + end
		close := "\033]8;;" + end
		line := "A" + open + "\033[32m界hello\033[0m" + close + "!"
		if stripAllANSIAndOSC(line) != "A界hello!" {
			t.Fatal("escape sequences leaked")
		}
		lines := []string{"A" + open + "\033[32m界", "hello\033[0m" + close + "!"}
		if detectClickedURL(lines, 1, 1) != url || detectClickedURL(lines, 5, 1) != "" || detectClickedURL(lines, 0, 0) != "" {
			t.Fatal("wrong hitbox")
		}
		clipped := TruncateANSI(line, 5, "…")
		if stripAllANSIAndOSC(clipped) != "A界h…" || detectClickedURL([]string{clipped, "outside"}, 1, 1) != "" {
			t.Fatal("unclosed or incorrect truncation", clipped)
		}
	}
	for _, tail := range []string{").", "]!", "},", "?!", "'"} {
		u, suffix := trimTrailingURLPunct(url + tail)
		if u != url || suffix != tail {
			t.Fatal(u, suffix)
		}
	}
}
func TestRegressionScheduleToolEditor(t *testing.T) {
	m := regModel(t)
	m.Update(m.openSchedulePanel()())
	p := m.schedulePanel
	regPress(m, tea.KeyEnter)
	m.Update(m.openScheduleTools(p)())
	picker := m.toolPicker
	find := func(id string) {
		t.Helper()
		for i, item := range picker.items {
			if item.id == id {
				picker.cursor = i
				return
			}
		}
		t.Fatal("tool missing", id)
	}
	find("read")
	regPress(m, tea.KeySpace)
	if !slices.Contains(picker.job.tools, "read") || slices.Contains(p.draft.Tools, "read") {
		t.Fatal("draft changed prematurely")
	}
	find("fetch_url")
	regPress(m, "e")
	if picker.job.editing == nil || m.renderScheduledArguments(picker, 95, 32) == "" {
		t.Fatal("no fixed argument form")
	}
	submit := func(text string) {
		picker.job.input.SetValue(text)
		cmd := m.editScheduledArguments(picker, regKey(tea.KeyEnter))
		m.Update(cmd())
	}
	submit(`{"url":"file:///tmp/local"}`)
	if picker.job.editing == nil || len(picker.job.grants) != 0 {
		t.Fatal("invalid grant")
	}
	submit(`{"url":"https://example.invalid/one"}`)
	if picker.job.editing != nil || picker.job.grants["fetch_url"].Fingerprint == "" {
		t.Fatal("valid grant missing")
	}
	m.closeScheduleTools(true)
	if !slices.Contains(p.draft.Tools, "read") || !strings.Contains(p.draft.ExternalTools["fetch_url"].Arguments, "/one") {
		t.Fatal(p.draft.Tools)
	}
	m.Update(m.openScheduleTools(p)())
	picker = m.toolPicker
	find("fetch_url")
	regPress(m, tea.KeySpace, tea.KeyEsc)
	if !slices.Contains(p.draft.Tools, "fetch_url") {
		t.Fatal("cancelled removal")
	}
}
func TestRegressionTeamSwitch(t *testing.T) {
	m := regModel(t)
	o := m.orch
	prior := o.Paths.TeamDir()
	name := o.Paths.TeamName()
	m.handleTeamCmd([]string{"create", "Research"})
	if o.Paths.TeamDir() == prior || o.Paths.TeamName() != "Research" {
		t.Fatal(m.toastText)
	}
	if err := o.Agents.SaveAgent(config.DefaultAgentConfig("Ada")); err != nil {
		t.Fatal(err)
	}
	o.SelectAgent("Ada")
	m.handleTeamCmd([]string{"workspace", "whitelist", ".md", "Makefile"})
	if !slices.Contains(gitrepo.WorkspaceAllowlist(o.Paths.LoadTeamSettings()), "Makefile") {
		t.Fatal(m.toastText)
	}
	m.handleTeamCmd([]string{"workspace", "whitelist"})
	m.handleTeamCmd([]string{"list"})
	m.handleTeamCmd([]string{"switch", name})
	if o.Paths.TeamDir() != prior || o.ActiveAgent().Name != "Rita" {
		t.Fatal("wrong team", o.Paths.TeamDir(), prior, m.toastText)
	}
	if _, ok := o.Agents.GetAgent("Ada"); ok {
		t.Fatal("other team's agent leaked")
	}
	m.handleTeamCmd([]string{"switch", "Research"})
	if o.ActiveAgent().Name != "Ada" {
		t.Fatal("agent not restored")
	}
}
