package tui

import (
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/elevenlabs"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func TestRegressionSpeechEndpoint(t *testing.T) {
	m := regModel(t)
	defer m.stopVoice()
	a := m.orch.ActiveAgent()
	a.VoiceProvider = elevenlabs.Provider
	a.VoiceTTSEndpoint = "https://speech.invalid"
	ks, team := m.orch.Keystore, m.orch.Paths.TeamDir()
	if err := ks.Set(elevenlabs.KeyName(team), "team-fixture"); err != nil {
		t.Fatal(err)
	}
	prev := http.DefaultTransport
	defer func() { http.DefaultTransport = prev }()
	calls := 0
	list := "{}"
	http.DefaultTransport = regBridge(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Header.Get("xi-api-key") != "endpoint-fixture" || r.URL.Host != "speech.invalid" {
			t.Fatal("wrong credential scope")
		}
		body := list
		switch r.URL.Path {
		case "/v2/voices":
		case "/v1/text-to-speech/bright":
			body = "ID3fixture"
		default:
			t.Fatal(r.URL)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	voices := func() voiceOutputMsg {
		msg := m.agentVoiceAction(a, []string{"list"})()
		if batch, ok := msg.(tea.BatchMsg); ok {
			for _, cmd := range batch {
				if cmd == nil {
					continue
				}
				if hook, ok := cmd().(sessionHookMsg); ok {
					return hook.msg.(voiceOutputMsg)
				}
			}
		}
		return msg.(sessionHookMsg).msg.(voiceOutputMsg)
	}
	if out := voices(); out.err == nil || calls != 0 {
		t.Fatal("team key sent to custom endpoint")
	}
	if err := ks.Set(agentSpeechKey(a, config.LoadGlobalSettings(), team), "endpoint-fixture"); err != nil {
		t.Fatal(err)
	}
	if out := voices(); out.err != elevenlabs.ErrVoice {
		t.Fatal(out.err)
	}
	list = `{"voices":[{"name":"Sunny","voice_id":"bright"},{"name":"Invalid","voice_id":"../invalid"}]}`
	if out := voices(); out.err != nil || out.text != `"Sunny"  bright` {
		t.Fatal(out)
	}
	for _, id := range []string{"bad/id", "default", "bright"} {
		m.agentVoiceAction(a, []string{"preview", id})
		if m.voice.waiting != (id != "bad/id") {
			t.Fatal(id)
		}
		m.stopVoice()
	}
	if runtime.GOOS == "windows" {
		return
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "ffplay"), []byte("#!/bin/sh\n/bin/cat > \"$CAPTURE\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	t.Setenv("CAPTURE", filepath.Join(dir, "audio"))
	a.ElevenLabsVoice = "bright"
	var states []bool
	err := playElevenLabs(t.Context(), "endpoint-fixture", a, voiceItem{text: "spoken"}, false, func(b bool) { states = append(states, b) })
	audio, e := os.ReadFile(os.Getenv("CAPTURE"))
	if err != nil || e != nil || string(audio) != "ID3fixture" || !slices.Equal(states, []bool{true, false}) {
		t.Fatal(err, e, states)
	}
}
