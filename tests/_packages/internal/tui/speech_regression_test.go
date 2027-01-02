package tui

import (
	"bytes"
	"encoding/json"
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/voxfederaide"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func TestRegressionGateway(t *testing.T) {
	m := regModel(t)
	ks := m.orch.Keystore
	wav := voxfederaide.WAV(make([]byte, 3200))
	var saved atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture-key" {
			http.Error(w, "invalid credential", 401)
			return
		}
		switch r.URL.Path {
		case "/v1/capabilities":
			w.Write([]byte(`{"account":"reader","speech":{"model":"local","design":true},"voices":["sample"],"transcription":[{"id":"ready","available":true},{"id":"missing","available":false}]}`))
		case "/v1/audio/design":
			w.Header().Set("Content-Type", "audio/wav")
			w.Write(wav)
		case "/v1/voices/bright/design":
			var payload struct {
				Audio  []byte
				Sample string
			}
			if json.NewDecoder(r.Body).Decode(&payload) != nil || r.Method != "PUT" || payload.Sample == "" || !bytes.Equal(payload.Audio, wav) {
				http.Error(w, "invalid preview", 400)
				return
			}
			saved.Add(1)
		case "/v1/audio/transcriptions":
			if err := r.ParseMultipartForm(1 << 20); err != nil || r.FormValue("model") != "ready" {
				http.Error(w, "model required", 400)
				return
			}
			w.Write([]byte(`{"text":"spoken words"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	g := config.LoadGlobalSettings()
	g.VoxFederaideServer = server.URL
	g.VoxFederaideSTTModel = "ready"
	g.VoxFederaideAccount = "wrong"
	ctx := t.Context()
	keyName := agentSpeechKey(m.orch.ActiveAgent(), g, m.orch.Paths.TeamDir())
	if _, err := verifyAndSaveVoiceKeyAs(ctx, g, ks, "fixture-key", keyName); err == nil {
		t.Fatal("account mismatch accepted")
	}
	g.VoxFederaideAccount = "reader"
	if _, err := verifyAndSaveVoiceKeyAs(ctx, g, ks, "fixture-key", keyName); err != nil {
		t.Fatal(err)
	}
	if _, err := verifyAndSaveVoiceKeyAs(ctx, g, ks, "bad", keyName); err == nil {
		t.Fatal("bad key accepted")
	}
	if err := config.SaveGlobalSettings(g); err != nil {
		t.Fatal(err)
	}
	output := func(event sessionHookMsg) string {
		t.Helper()
		out := event.msg.(voiceOutputMsg)
		if out.err != nil {
			t.Fatal(out.err)
		}
		m.Update(event)
		return out.text
	}
	for _, key := range []string{"contains space", strings.Repeat("a", 257), "bad"} {
		event := m.handleVoiceCommand([]string{"key", key})().(sessionHookMsg)
		if event.msg.(voiceOutputMsg).err == nil {
			t.Fatal("invalid key accepted")
		}
	}
	if event := m.handleVoiceCommand([]string{"key", "fixture-key"})().(sessionHookMsg); !event.msg.(voiceOutputMsg).newAccount {
		t.Fatal(event.msg)
	}
	if got, err := ks.Get("stt_" + voxfederaide.TokenKey(voiceServer(g))); err != nil || got != "fixture-key" {
		t.Fatal("dictation credential missing", err)
	}
	if models := output(m.handleVoiceCommand([]string{"models"})().(sessionHookMsg)); !strings.Contains(models, "ready") || strings.Contains(models, "missing") {
		t.Fatal(models)
	}
	file := filepath.Join(t.TempDir(), "speech.wav")
	if err := os.WriteFile(file, wav, 0600); err != nil {
		t.Fatal(err)
	}
	output(m.handleVoiceCommand([]string{"transcribe", file})().(sessionHookMsg))
	if !strings.Contains(expandPastedBlocks(m.input.Value(), m.pastedBlocks, false), "spoken words") {
		t.Fatal("transcript missing")
	}
	action := func(args string) tea.Msg {
		msg := m.agentVoiceAction(m.orch.ActiveAgent(), strings.Fields(args))()
		if batch, ok := msg.(tea.BatchMsg); ok {
			for _, cmd := range batch {
				if cmd == nil {
					continue
				}
				switch res := cmd().(type) {
				case sessionHookMsg, agentVoiceDraftMsg, agentVoiceAcceptMsg:
					return res
				}
			}
		}
		return msg
	}
	if got := output(action("list").(sessionHookMsg)); got != "sample" {
		t.Fatal(got)
	}
	m.agentVoiceAction(m.orch.ActiveAgent(), []string{"use", "sample"})
	if m.orch.ActiveAgent().VoxFederaide != "sample" {
		t.Fatal("voice not saved")
	}
	m.agentVoiceAction(m.orch.ActiveAgent(), []string{"preview", "sample"})
	if !m.voice.waiting {
		t.Fatal("voice preview not queued")
	}
	m.stopVoice()
	stale := action("design id=older quiet")
	current := action("design id=bright cheerful")
	m.Update(current)
	m.Update(stale)
	draft := m.getVoiceDraft(m.orch.ActiveAgent().Name)
	if draft == nil || draft.id != "bright" || saved.Load() != 0 {
		t.Fatal("stale or prematurely saved draft", m.toastText)
	}
	m.Update(action("accept"))
	draft = m.getVoiceDraft(m.orch.ActiveAgent().Name)
	if saved.Load() != 1 || m.orch.ActiveAgent().VoxFederaide != "bright" || (draft != nil && len(draft.audio) != 0) {
		t.Fatal("accept not persisted", m.toastText)
	}
}
func TestRegressionSpeechQueue(t *testing.T) {
	m := regModel(t)
	defer m.stopVoice()
	if m.queueVoice("bright", "Rita", "first") == nil || !m.voice.waiting {
		t.Fatal("did not start")
	}
	first := m.voice.generation
	m.queueVoice("bright", "Rita", "second")
	if len(m.voice.queue) != 1 {
		t.Fatal("playback overlapped")
	}
	m.finishVoicePlayback(voicePlaybackDone{generation: first})
	if m.voice.generation == first || !m.voice.waiting || len(m.voice.queue) != 0 {
		t.Fatal("queue stalled")
	}
	m.finishVoicePlayback(voicePlaybackDone{generation: first})
	if !m.voice.waiting {
		t.Fatal("stale completion stopped current playback")
	}
	m.stopVoice()
	if m.voice.waiting || m.voice.cancel != nil {
		t.Fatal("stop did not reset")
	}
}
