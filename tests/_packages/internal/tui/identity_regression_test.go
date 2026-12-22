package tui

import (
	"context"
	"github.com/rock-lab/fedlite/internal/config"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestRegressionAgentRenameAndTools(t *testing.T) {
	m := regModel(t)
	o := m.orch
	if err := o.Agents.SaveAgent(config.DefaultAgentConfig("Other")); err != nil {
		t.Fatal(err)
	}
	for backup, key := range map[bool]string{false: "fixture-first", true: "fixture-second"} {
		if err := o.Keystore.SetAgentAPIKey("Rita", backup, key); err != nil {
			t.Fatal(err)
		}
	}
	m.handleSlashCommand("/edit Rita name Other")
	if m.toastType != toastError || o.ActiveAgent().Name != "Rita" {
		t.Fatal("duplicate rename", m.toastText)
	}
	m.handleSlashCommand("/edit Rita name Nora")
	if _, ok := o.Agents.GetAgent("Rita"); ok || o.ActiveAgent().Name != "Nora" {
		t.Fatal("rename", m.toastText)
	}
	for backup, key := range map[bool]string{false: "fixture-first", true: "fixture-second"} {
		if o.Keystore.GetAgentAPIKey("Rita", backup) != "" || o.Keystore.GetAgentAPIKey("Nora", backup) != key {
			t.Fatal("key ownership", backup)
		}
	}
	for _, tc := range [][2]string{{"set save_file,read,read", "read save_file"}, {"add read edit_file", "edit_file read save_file"}, {"remove save_file", "edit_file read"}, {"list", "edit_file read"}, {"clear", ""}} {
		m.handleSlashCommand("/edit Nora disabled_tools " + tc[0])
		if !slices.Equal(o.ActiveAgent().DisabledTools, strings.Fields(tc[1])) {
			t.Fatal(tc, m.toastText, o.ActiveAgent().DisabledTools)
		}
	}
}
func TestRegressionStreamedSpeechQueue(t *testing.T) {
	m := regModel(t)
	defer m.stopVoice()
	for _, s := range []string{"provider elevenlabs", "chunk sentence", "yes"} {
		m.agentVoiceAction(m.orch.ActiveAgent(), strings.Fields(s))
	}
	a := NewAIMsgItem(m.sty, "Rita", "red", "fixture")
	a.pendingContent = "first line"
	if m.queueStreamParagraphs(a, false) != nil {
		t.Fatal("partial line played early")
	}
	a.pendingContent += "\r\nsecond"
	cmd := m.queueStreamParagraphs(a, false)
	if cmd == nil || m.voice.agent != "Rita" || a.speechLines != 1 {
		t.Fatal("no playback", a.speechLines)
	}
	a.pendingContent += " line\nthird"
	if m.queueStreamParagraphs(a, false) != nil || m.queueStreamParagraphs(a, true) != nil {
		t.Fatal("multiple player processes")
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	q := a.speechParagraphs
	for _, want := range []string{"first line", "second line", "third"} {
		if got, ok := q.next(ctx); !ok || got != want {
			t.Fatal(want, got)
		}
	}
	if _, ok := q.next(ctx); ok || ctx.Err() != nil {
		t.Fatal("queue did not finish")
	}
	done := cmd().(voicePlaybackDone)
	if done.err == nil || !strings.Contains(done.err.Error(), uiText("elevenlabs_key_needed")) {
		t.Fatal(done.err)
	}
	m.Update(done)
	if m.voice.cancel != nil {
		t.Fatal("player still busy")
	}
}
