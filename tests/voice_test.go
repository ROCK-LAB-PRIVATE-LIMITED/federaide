package tests

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/rock-lab/fedlite/internal/affect"
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/voxfederaide"
)

func TestTTSWaitSpinnerEndsWhenTheFirstPCMArrives(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell playback fixture")
	}
	model, orch, hooks := newChatTestModel(t)
	allowSamples := make(chan struct{})
	requestStarted := make(chan struct{}, 1)
	ctx, cancel := context.WithCancel(t.Context())
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/audio/speech" {
			http.NotFound(w, r)
			return
		}
		wav := voxfederaide.WAV(make([]byte, 3200))
		w.Header().Set("Content-Type", "audio/wav")
		w.Write(wav[:44])
		w.(http.Flusher).Flush()
		requestStarted <- struct{}{}
		select {
		case <-allowSamples:
		case <-ctx.Done():
			return
		}
		w.Write(wav[44:])
		w.(http.Flusher).Flush()
		<-ctx.Done()
	}))
	defer server.Close()
	defer cancel()

	settings := config.LoadGlobalSettings()
	settings.VoxFederaideServer = server.URL
	if err := config.SaveGlobalSettings(settings); err != nil {
		t.Fatal(err)
	}
	if err := orch.Keystore.Set(voxfederaide.TokenKey(server.URL), "voice-test-key"); err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "ffplay"), []byte("#!/bin/sh\ncat >/dev/null\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	_, capture := startIDEWorkspaceTest(t, &model, hooks)
	agent := orch.ActiveAgent()
	enabled := true
	agent.VoxFederaideTTS = &enabled
	if err := orch.Agents.SaveAgent(agent); err != nil {
		t.Fatal(err)
	}
	const reply = "Waiting briefly for the first audio."
	hooks.OnAIMessageStart(agent.Name, agent.Color)
	hooks.OnAIMessageDelta(agent.Name, reply)
	hooks.OnAIMessageEnd(agent.Name)
	capture.waitFor(t, reply)
	offset := len(capture.contents())
	hooks.OnVoiceReply(agent, reply, nil)
	select {
	case <-requestStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("TTS request did not reach the server")
	}
	spin := regexp.MustCompile(`Rita\s*[\x{2800}-\x{28ff}]\s*─|─\s*[\x{2800}-\x{28ff}]\s*Rita`)
	capture.waitForOutput(t, func(frame string) bool {
		return spin.MatchString(ansi.Strip(frame)) && !strings.Contains(frame, "🔊")
	}, offset)

	offset = len(capture.contents())
	close(allowSamples)
	capture.waitForOutput(t, func(frame string) bool {
		return strings.Contains(frame, "🔊") && !spin.MatchString(ansi.Strip(frame))
	}, offset)
}

func TestHoldToTalkTranscribesOnRelease(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell capture fixture")
	}
	model, orch, hooks := newChatTestModel(t)
	called := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/audio/transcriptions" || r.Header.Get("Authorization") != "Bearer voice-test-key" {
			t.Errorf("unexpected VoxFederaide request: %s", r.URL.Path)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if err := r.ParseMultipartForm(16384); err != nil || r.FormValue("model") != "tiny" {
			t.Errorf("invalid transcription payload: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if r.MultipartForm != nil {
			defer r.MultipartForm.RemoveAll()
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"text":"synthetic microphone transcript"}`)
		called <- struct{}{}
	}))
	defer server.Close()

	settings := config.LoadGlobalSettings()
	settings.VoxFederaideServer = server.URL
	settings.VoxFederaideSTTEnabled = true
	if err := config.SaveGlobalSettings(settings); err != nil {
		t.Fatal(err)
	}
	if err := orch.Keystore.Set(voxfederaide.TokenKey(server.URL), "voice-test-key"); err != nil {
		t.Fatal(err)
	}
	fakeBin := t.TempDir()
	audio := filepath.Join(fakeBin, "audio.pcm")
	ready := filepath.Join(fakeBin, "ready")
	if err := os.WriteFile(audio, make([]byte, 9600), 0o600); err != nil {
		t.Fatal(err)
	}
	const script = "#!/bin/sh\ncat \"$FEDLITE_TEST_MIC_AUDIO\"\ntouch \"$FEDLITE_TEST_MIC_READY\"\nexec sleep 30\n"
	if err := os.WriteFile(filepath.Join(fakeBin, "ffmpeg"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FEDLITE_TEST_MIC_AUDIO", audio)
	t.Setenv("FEDLITE_TEST_MIC_READY", ready)
	t.Setenv("PATH", fakeBin+string(os.PathListSeparator)+os.Getenv("PATH"))
	program, capture := startIDEWorkspaceTest(t, &model, hooks)
	program.Send(tea.KeyMsg{Type: tea.KeyF12})
	if !waitForIDECondition(t.Context(), func() bool {
		_, err := os.Stat(ready)
		return err == nil
	}) {
		t.Fatal("F12 did not start capture")
	}
	// Some terminal stacks emit release/press pairs during autorepeat.
	for range 12 {
		program.Send(csiKey("24;1:3~"))
		program.Send(csiKey("24;1:2~"))
		time.Sleep(90 * time.Millisecond)
	}
	select {
	case <-called:
		t.Fatal("capture submitted before the hold key was released")
	default:
	}
	program.Send(csiKey("24;1:3~"))
	capture.waitFor(t, "synthetic microphone transcript")
	select {
	case <-called:
	default:
		t.Fatal("release did not send the microphone recording")
	}
}

func TestHotwordStopTranscribesWhileWakewordStreamContinues(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell capture fixture")
	}
	t.Run("general", func(t *testing.T) { testHotwordStop(t, false) })
	t.Run("named after general partial", func(t *testing.T) { testHotwordStop(t, true) })
}

func testHotwordStop(t *testing.T, named bool) {
	model, orch, hooks := newChatTestModel(t)
	firstWord, transcript, expected := "Computer", "Computer, draft from hotword. Pause dictation!", "draft from hotword."
	if named {
		firstWord, transcript, expected = "Agent", "Agent Rita, draft from hotword. Pause dictation!", "@Rita draft from hotword."
	}
	ctx, cancel := context.WithCancel(t.Context())
	allowTranscript := make(chan struct{})
	listeningDuringSTT := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/audio/wakeword":
			conn, err := websocket.Accept(w, r, nil)
			if err != nil {
				return
			}
			defer conn.CloseNow()
			var settings struct{ Triggers map[string]string }
			if err := wsjson.Read(ctx, conn, &settings); err != nil || settings.Triggers["stop"] != "PAUSE DICTATION" ||
				named && settings.Triggers["agent"] != "AGENT" {
				t.Errorf("custom wakeword configuration: %+v, %v", settings, err)
				return
			}
			for frames := 0; ; {
				kind, data, err := conn.Read(ctx)
				if err != nil {
					return
				}
				if kind != websocket.MessageBinary {
					if named && frames < 5 && string(data) == "reset" {
						t.Error("the general wakeword reset the recognizer before the name arrived")
					}
					continue
				}
				frames++
				switch frames {
				case 2:
					err = wsjson.Write(ctx, conn, voxfederaide.WakewordEvent{Action: "start", Text: firstWord})
				case 5:
					if named {
						err = wsjson.Write(ctx, conn, voxfederaide.WakewordEvent{Action: "start", Target: "RITA", Text: "Agent Rita"})
					}
				case 10:
					err = wsjson.Write(ctx, conn, voxfederaide.WakewordEvent{Action: "stop", Text: "Pause dictation"})
				case 16:
					close(listeningDuringSTT)
				}
				if err != nil {
					return
				}
			}
		case "/v1/audio/transcriptions":
			select {
			case <-allowTranscript:
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]string{"text": transcript})
			case <-ctx.Done():
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	defer cancel()

	settings := config.LoadGlobalSettings()
	settings.VoxFederaideServer, settings.VoxFederaideSTTEnabled, settings.VoxFederaideHotword = server.URL, true, true
	settings.VoxFederaideTriggers = map[string]string{"stop": "PAUSE DICTATION"}
	if named {
		settings.VoxFederaideTriggers["agent"] = "AGENT"
	}
	if err := config.SaveGlobalSettings(settings); err != nil {
		t.Fatal(err)
	}
	if err := orch.Keystore.Set(voxfederaide.TokenKey(server.URL), "voice-test-key"); err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	script := "#!/bin/sh\nwhile :; do head -c 3200 /dev/zero; sleep 0.1; done\n"
	if err := os.WriteFile(filepath.Join(bin, "ffmpeg"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	program, capture := startIDEWorkspaceTest(t, &model, hooks)
	defer program.Quit()
	inlineSpinner := regexp.MustCompile(`🎙[^\n]*[\x{2800}-\x{28ff}]`)
	responseSpinner := regexp.MustCompile(`Rita\s*[\x{2800}-\x{28ff}]\s*─|─\s*[\x{2800}-\x{28ff}]\s*Rita`)
	capture.waitForOutput(t, func(frame string) bool {
		plain := ansi.Strip(frame)
		return inlineSpinner.MatchString(plain) && !responseSpinner.MatchString(plain)
	}, 0)
	select {
	case <-listeningDuringSTT:
	case <-time.After(5 * time.Second):
		t.Fatal("wakeword stream stopped receiving audio during transcription")
	}

	offset := len(capture.contents())
	close(allowTranscript)
	capture.waitForOutput(t, func(frame string) bool {
		plain := ansi.Strip(frame)
		// A spinner repaint may race the transcript response. Only frames
		// drawn after the transcript appears should be idle.
		_, after, shown := strings.Cut(plain, ">>> "+expected)
		return shown && strings.Contains(after, "🎙") && !strings.Contains(plain, "Pause dictation") && !inlineSpinner.MatchString(after)
	}, offset)
}

func TestWakewordSettingsModalSavesCustomPhrases(t *testing.T) {
	model, _, hooks := newChatTestModel(t)
	program, capture := startIDEWorkspaceTest(t, &model, hooks)
	sendIDEWorkspaceText(program, "/voice triggers")
	program.Send(tea.KeyMsg{Type: tea.KeyEnter})
	capture.waitFor(t, "Wakeword settings")

	program.Send(tea.KeyMsg{Type: tea.KeyEnd})
	program.Send(tea.KeyMsg{Type: tea.KeyCtrlU})
	sendIDEWorkspaceText(program, "Hey FedLite, Begin")
	program.Send(tea.KeyMsg{Type: tea.KeyEnter})
	program.Send(tea.KeyMsg{Type: tea.KeyEnd})
	program.Send(tea.KeyMsg{Type: tea.KeyCtrlU})
	sendIDEWorkspaceText(program, "Pause dictation")
	for range 4 {
		program.Send(tea.KeyMsg{Type: tea.KeyEnter})
	}
	if !waitForIDECondition(t.Context(), func() bool {
		gs := config.LoadGlobalSettings()
		return gs.VoxFederaideTriggers["start"] == "HEY FEDLITE, BEGIN" && gs.VoxFederaideTriggers["stop"] == "PAUSE DICTATION"
	}) {
		t.Fatalf("modal did not save edited wakewords: %+v", config.LoadGlobalSettings().VoxFederaideTriggers)
	}
}

func TestReadbackAndAutomaticVocalisation(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell playback fixture")
	}
	model, orch, hooks := newChatTestModel(t)
	const original = "The build is ready."
	var calls = make(chan string, 12)
	var acceptsDirections atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/chat/completions":
			var req struct {
				Messages []struct{ Role, Content string }
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Messages) != 2 ||
				req.Messages[0].Role != "system" || !strings.Contains(req.Messages[1].Content, "Reply: "+original) ||
				!strings.Contains(req.Messages[1].Content, `"acute":{"joy":0.8}`) {
				t.Error("vocalisation did not use a separate request with the completed reply")
			}
			calls <- "vocalisation"
			response := map[string]any{"choices": []map[string]any{
				{"message": map[string]string{"content": `{"speech":"The build is ready!","instructions":"Quiet enthusiasm"}`}},
			}}
			_ = json.NewEncoder(w).Encode(response)
		case "/v1/capabilities":
			calls <- "capabilities"
			profile := "qwen3-base"
			if acceptsDirections.Load() {
				profile = "voxcpm2"
			}
			fmt.Fprintf(w, `{"speech":{"model":"%s","directions":%t}}`, profile, acceptsDirections.Load())
		case "/v1/audio/speech", "/v1/audio/speech/guided":
			var req voxfederaide.Speech
			wantInstructions := ""
			if strings.HasSuffix(r.URL.Path, "/guided") {
				wantInstructions = "Quiet enthusiasm"
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Voice != "shared/Rita" || req.Instructions != wantInstructions {
				t.Error("TTS request did not use the reply's voice and the server's advertised direction support")
			}
			if strings.HasSuffix(r.URL.Path, "/guided") {
				calls <- "guided: " + req.Input
			} else {
				calls <- req.Input
			}
			w.Header().Set("Content-Type", "audio/wav")
			w.Write(voxfederaide.WAV(make([]byte, 3200)))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	settings := config.LoadGlobalSettings()
	settings.VoxFederaideServer = server.URL
	if err := config.SaveGlobalSettings(settings); err != nil {
		t.Fatal(err)
	}
	if err := orch.Keystore.Set(voxfederaide.TokenKey(server.URL), "voice-test-key"); err != nil {
		t.Fatal(err)
	}
	agent := orch.ActiveAgent()
	agent.BaseURL = server.URL + "/v1"
	enabled := true
	agent.VoxFederaideTTS = &enabled
	if err := orch.Agents.SaveAgent(agent); err != nil {
		t.Fatal(err)
	}
	if err := orch.Keystore.SetAgentAPIKey(agent.Name, false, "model-test-key"); err != nil {
		t.Fatal(err)
	}
	fakeBin := t.TempDir()
	if err := os.WriteFile(filepath.Join(fakeBin, "ffplay"), []byte("#!/bin/sh\ncat >/dev/null\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", fakeBin+string(os.PathListSeparator)+os.Getenv("PATH"))
	program, capture := startIDEWorkspaceTest(t, &model, hooks)
	hooks.OnAIMessageStart(agent.Name, agent.Color)
	hooks.OnAIMessageDelta(agent.Name, original)
	hooks.OnAIMessageEnd(agent.Name)
	snapshot := &affect.AffectSnapshot{Acute: map[string]float64{"joy": 0.8}}
	hooks.OnVoiceReply(agent, original, snapshot)
	expectCall := func(want string) {
		t.Helper()
		select {
		case got := <-calls:
			if got != want {
				t.Fatalf("voice request = %q, want %q", got, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("timed out waiting for %q", want)
		}
	}
	expectCall(original)
	capture.waitFor(t, original)
	settings.VoxFederaideGuidance = true
	if err := config.SaveGlobalSettings(settings); err != nil {
		t.Fatal(err)
	}
	hooks.OnVoiceReply(agent, original, snapshot)
	expectCall("capabilities")
	expectCall(original)

	acceptsDirections.Store(true)
	hooks.OnVoiceReply(agent, original, snapshot)
	expectCall("capabilities")
	expectCall("vocalisation")
	expectCall("guided: " + original)

	sendIDEWorkspaceText(program, "/readback")
	program.Send(tea.KeyMsg{Type: tea.KeyEnter})
	expectCall(original)
	if strings.Contains(capture.contents(), "Quiet enthusiasm") {
		t.Fatal("voice directions were shown in the transcript")
	}
}
