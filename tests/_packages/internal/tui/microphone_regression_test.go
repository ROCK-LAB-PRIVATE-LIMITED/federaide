package tui

import (
	"errors"
	"strings"
	"testing"
)

func TestRegressionMicTestIsolation(t *testing.T) {
	m := regModel(t)
	defer m.stopMic()
	m.mode = modeChat
	m.input.SetValue("draft")
	m.handleSlashCommand("/mictest")
	if !m.micTest {
		t.Fatal("mic test not enabled")
	}
	send := func(s string) { m.Update(micEvent{generation: m.mic.generation, action: s, text: "speech fixture"}) }
	send("ready")
	send("stt-start")
	if !m.mic.transcribing || m.mic.phase != "hotword" {
		t.Fatal("recognition state")
	}
	send("stt-end")
	for _, a := range strings.Fields("signal partial trigger-start trigger-stop trigger-send delete append submit") {
		n := len(m.items)
		send(a)
		if len(m.items) != n+1 || !strings.Contains(m.items[n].(*SystemLogItem).Text, "speech fixture") || m.input.Value() != "draft" || m.orch.IsBusy() {
			t.Fatal(a, m.input.Value())
		}
	}
	m.handleSlashCommand("/mictest stop")
	if m.micTest || m.mic.transcribing || m.mic.dictating {
		t.Fatal("mic test did not end")
	}
	m.Update(micEvent{generation: m.mic.generation + 1, action: "append", text: "late"})
	if m.input.Value() != "draft" {
		t.Fatal("late result")
	}
	send("append")
	send("delete")
	if strings.TrimSpace(m.input.Value()) != "draft" {
		t.Fatal("deleted typed content")
	}
	m.input.SetValue("/team")
	send("submit")
	if m.input.Value() != "/team" || m.orch.IsBusy() {
		t.Fatal("speech submitted a slash command")
	}
	m.Update(micEvent{generation: m.mic.generation, action: "ended", err: errors.New("device unavailable")})
	if !m.mic.paused {
		t.Fatal("failed microphone kept restarting")
	}
	m.handleVoiceCommand([]string{"stt-provider", "elevenlabs"})
	m.handleSlashCommand("/mictest")
	if !strings.Contains(m.items[len(m.items)-1].(*SystemLogItem).Text, uiText("voice_elevenlabs_mictest")) {
		t.Fatal("wrong provider hint")
	}
}
