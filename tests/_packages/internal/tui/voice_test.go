package tui

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/elevenlabs"
	"github.com/rock-lab/fedlite/internal/orchestrator"
	"github.com/rock-lab/fedlite/internal/session"
	"github.com/rock-lab/fedlite/internal/shortcuts"
	"github.com/rock-lab/fedlite/internal/voxfederaide"
)

func TestOffscreenBackgroundSpeechSharesForegroundQueue(t *testing.T) {
	previousPhoneMode := iphoneMode.Swap(false)
	t.Cleanup(func() { iphoneMode.Store(previousPhoneMode) })
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	paths := config.NewPaths(dir)
	keys := config.NewKeystore(paths, false)
	if err := keys.Unlock("password"); err != nil {
		t.Fatal(err)
	}
	agents := session.NewAgentManager(paths, keys)
	enabled := true
	for _, name := range []string{"Foreground", "Rita", "Mateo"} {
		if err := agents.SaveAgent(config.AgentConfig{Name: name, VoxFederaideTTS: &enabled}); err != nil {
			t.Fatal(err)
		}
	}
	main := session.NewDetachedSession(paths, nil, agents, nil)
	first := session.NewDetachedSession(paths.Snapshot(), nil, agents, nil).Scope()
	second := session.NewDetachedSession(paths.Snapshot(), nil, agents, nil).Scope()
	_, cancel := context.WithCancel(t.Context())
	defer cancel()
	m := &Model{orch: &orchestrator.Orchestrator{Paths: paths, Agents: agents, Keystore: keys, Sessions: main},
		sty: LoadTheme("kitt"), voice: voicePlayback{cancel: cancel, session: main.Scope(), team: paths.TeamDir(), agent: "Foreground"}}
	m.openBackgroundChat(openBackgroundChatMsg{session: first, title: "First", agent: "Rita"})
	m.openBackgroundChat(openBackgroundChatMsg{session: second, title: "Second", agent: "Mateo"})
	m.Update(sessionHookMsg{session: first, background: true, msg: toolCallMsg{agent: "Rita", toolName: "search_web", args: map[string]any{"query": "sensitive argument"}}})
	m.Update(sessionHookMsg{session: second, background: true, msg: toolCallMsg{agent: "Mateo", toolName: "read"}})
	m.Update(sessionHookMsg{session: first, background: true, msg: voiceReplyMsg{agent: config.AgentConfig{Name: "Rita"}, text: "Done."}})
	if len(m.voice.queue) != 3 || m.voice.agent != "Foreground" || m.activeBackgroundChat() != nil {
		t.Fatal("offscreen speech did not queue behind foreground playback")
	}
	if text := m.voice.queue[0].text; !strings.Contains(text, "Rita") || strings.Contains(text, "sensitive argument") {
		t.Fatalf("tool announcement lacked the speaker or exposed arguments: %q", text)
	}
	main.ClearAllContexts(false)
	for _, want := range []*session.SessionManager{first, second, first} {
		if item, ok := m.voice.takeNext(paths.TeamDir()); !ok || item.session != want {
			t.Fatal("background playback order changed when the foreground session was replaced")
		}
	}
}

func TestVoiceServerInputInfersHTTPOnlyForLAN(t *testing.T) {
	for _, test := range []struct{ input, want string }{
		{"voxfederaide", "http://voxfederaide:8090"},
		{"voxfederaide.local:8080", "http://voxfederaide.local:8080"},
		{"192.168.1.20:8080", "http://192.168.1.20:8080"},
		{"https://192.168.1.20:8080", "https://192.168.1.20:8080"},
		{"voice.example.com", "https://voice.example.com"},
	} {
		got, err := voxfederaide.UserServerAddress(test.input)
		if err != nil || got != test.want {
			t.Errorf("%q produced %q, %v; want %q", test.input, got, err, test.want)
		}
	}
}

func TestAgentSpeechCredentialsAreScopedToRoute(t *testing.T) {
	settings := config.GlobalSettings{VoxFederaideServer: "http://voxfederaide:8090", VoxFederaideAccount: "owner"}
	agent := config.AgentConfig{Name: "Rita", VoiceProvider: "voxfederaide", VoiceTTSEndpoint: "https://voice.example", VoiceTTSAccount: "rita"}
	key := agentSpeechKey(agent, settings, "/team")
	effective := agentVoxFederaideEndpoint(agent, settings)
	if effective.VoxFederaideServer != agent.VoiceTTSEndpoint || effective.VoxFederaideAccount != "rita" {
		t.Fatalf("unexpected effective speech route: %s, %s", effective.VoxFederaideServer, effective.VoxFederaideAccount)
	}
	sameRoute := agent
	sameRoute.Name = "Gary"
	if agentSpeechKey(sameRoute, settings, "/team") != key {
		t.Fatal("same speech route should share its credential scope across agents")
	}
	variants := []config.AgentConfig{agent, agent, agent, agent}
	variants[0].VoiceTTSEndpoint = "https://other.example"
	variants[1].VoiceTTSAccount = "owner"
	variants[2].VoiceProvider = "elevenlabs"
	variants[3].VoiceTTSEndpoint = ""
	for _, variant := range variants {
		if agentSpeechKey(variant, settings, "/team") == key {
			t.Fatal("different speech route reused Rita's key")
		}
	}
	if agentSpeechKey(agent, settings, "/other-team") == key {
		t.Fatal("another team reused Rita's key")
	}
}

func TestVoiceKeySaveVerifiesGatewayAndKeepsPreviousKeyOnRejection(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	keys := config.NewKeystore(nil, false)
	if err := keys.Unlock("fixture-password"); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/capabilities" {
			t.Errorf("unexpected validation path: %s", r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer expected-key" {
			http.Error(w, `{"detail":"private fixture detail"}`, http.StatusUnauthorized)
			return
		}
		_, _ = fmt.Fprint(w, `{"account":"owner","speech":{"model":"voxcpm2"}}`)
	}))
	defer server.Close()
	gs := config.GlobalSettings{VoxFederaideServer: server.URL}
	agent := config.AgentConfig{Name: "Rita", VoiceProvider: "voxfederaide", VoiceTTSEndpoint: server.URL}
	keyName := agentSpeechKey(agent, gs, "team")
	message, err := verifyAndSaveVoiceKeyAs(t.Context(), agentVoxFederaideEndpoint(agent, gs), keys, "expected-key", keyName)
	if err != nil || !strings.Contains(message, "owner") || !strings.Contains(message, server.URL) {
		t.Fatalf("validation result: %q %v", message, err)
	}
	if _, err := verifyAndSaveVoiceKeyAs(t.Context(), agentVoxFederaideEndpoint(agent, gs), keys, "wrong-key", keyName); err == nil ||
		!strings.Contains(err.Error(), "401") || strings.Contains(err.Error(), "private fixture detail") {
		t.Fatalf("unexpected rejection: %v", err)
	}
	if got, err := keys.Get(keyName); err != nil || got != "expected-key" {
		t.Fatalf("rejected key replaced the saved key: %v", err)
	}
}

type voiceTestCSI string

func (s voiceTestCSI) String() string { return fmt.Sprintf("?CSI%v?", []byte(s)) }

func TestSpokenTextSpacesEmDashes(t *testing.T) {
	for _, test := range []struct{ input, want string }{
		{"One-two—three", "One-two — three"},
		{"One —two- three", "One — two- three"},
		{"One - two — three", "One - two — three"},
		{"এক—দুই-তিন", "এক — দুই-তিন"},
		{"**One-two** [three—four](https://example.org/a-b)", "One-two three — four"},
		{"-5 and pre-release", "-5 and pre-release"},
	} {
		if got := voxfederaide.SpokenText(test.input); got != test.want {
			t.Errorf("voxfederaide.SpokenText(%q) = %q, want %q", test.input, got, test.want)
		}
	}
}

func TestMicrophoneKeyRelease(t *testing.T) {
	for _, test := range []struct {
		sequence string
		want     tea.KeyType
	}{
		{"24;1:3~", tea.KeyF12},
		{"57375;1:3u", tea.KeyF12},
		{"114;5:3u", tea.KeyCtrlR},
	} {
		if got := normalizeTerminalKey(voiceTestCSI(test.sequence), false); got != microphoneReleaseKey(test.want) {
			t.Errorf("%q = %v, want microphone release %v", test.sequence, got, test.want)
		}
	}
	for _, test := range []struct {
		sequence string
		want     microphonePressKey
	}{
		{"24;1:2~", microphonePressKey{key: tea.KeyF12, repeat: true}},
		{"57375;1:1u", microphonePressKey{key: tea.KeyF12}},
		{"114;5:2u", microphonePressKey{key: tea.KeyCtrlR, repeat: true}},
	} {
		if got := normalizeTerminalKey(voiceTestCSI(test.sequence), false); got != test.want {
			t.Errorf("%q = %v, want %v", test.sequence, got, test.want)
		}
	}
}

func TestOriginalFunctionKeysDecodeToSharedBindings(t *testing.T) {
	previousPhoneMode := iphoneMode.Swap(false)
	t.Cleanup(func() { iphoneMode.Store(previousPhoneMode) })
	actions := []string{"/team", "/load", "/settings", "/edit", "/agents", shortcuts.CycleView,
		shortcuts.CreateFolder, shortcuts.ChangeFolder, "/runsettings", shortcuts.PythonVenv, "", shortcuts.HoldMic}
	bindings := shortcuts.FunctionKeys()
	if len(bindings) != len(actions)-1 {
		t.Fatalf("expected all eleven original shortcuts, got %v", bindings)
	}
	for i, action := range actions {
		name := fmt.Sprintf("F%d", i+1)
		encoded := voiceTestCSI(fmt.Sprintf("%d;1:1u", 57364+i))
		var key tea.KeyType
		switch decoded := normalizeTerminalKey(encoded, false).(type) {
		case tea.KeyMsg:
			key = decoded.Type
		case microphonePressKey:
			key = decoded.key
		default:
			t.Fatalf("%s decoded as %T", name, decoded)
		}
		if strings.ToUpper(key.String()) != name || bindings[name] != action ||
			shortcuts.FunctionKeyAction(name) != action {
			t.Errorf("%s decoded as %v with binding %q, expected %q", name, key, bindings[name], action)
		}
	}
}

func TestAgentVoiceOverrideAndTriggerCleanup(t *testing.T) {
	legacy := config.GlobalSettings{VoxFederaideEnabled: true}
	disabled, enabled := false, true
	if agentVoiceEnabled(config.AgentConfig{VoxFederaideTTS: &disabled}, legacy) ||
		!agentVoiceEnabled(config.AgentConfig{VoxFederaideTTS: &enabled}, config.GlobalSettings{}) ||
		!agentVoiceEnabled(config.AgentConfig{}, legacy) {
		t.Fatal("per-agent choice did not override the legacy default")
	}
	if text := trimVoiceTrigger(config.GlobalSettings{}, "Computer, check the build. Send it!"); text != "check the build." {
		t.Fatalf("control phrases leaked into dictation: %q", text)
	}
}

func TestGlobalSTTDoesNotChangeSpeechEndpoint(t *testing.T) {
	settings := config.GlobalSettings{VoxFederaideServer: "https://speech.example", VoxFederaideAccount: "speaker",
		STTEndpoint: &config.SpeechEndpoint{Server: "https://dictation.example", Account: "listener"}}
	dictation := sttSettings(settings)
	if dictation.VoxFederaideServer != "https://dictation.example" || dictation.VoxFederaideAccount != "listener" ||
		agentVoxFederaideEndpoint(config.AgentConfig{}, settings).VoxFederaideServer != "https://speech.example" {
		t.Fatal("dictation changed the legacy speech route")
	}
}

func TestVoiceGuidanceUsesOnlyInstructions(t *testing.T) {
	if got := voxfederaide.ParseVocalisation(`{"speech":"Altered reply","instructions":"Steady and reassuring."}`); got != "Steady and reassuring." {
		t.Fatalf("unexpected direction: %q", got)
	}
	if got := voxfederaide.ParseVocalisation(`{"speech":"Altered reply"}`); got != "" {
		t.Fatalf("model-supplied speech became a direction: %q", got)
	}
}

func TestMicMeterTracksActualSoundPower(t *testing.T) {
	var meter micMeter
	updateMicLevel(&meter, 0)
	silent := meter.glyphs(time.Now())
	updateMicLevel(&meter, 0.015)
	quiet := meter.glyphs(time.Now())
	updateMicLevel(&meter, 0.11)
	loud := meter.glyphs(time.Now())
	if silent != "·····" || silent == quiet || quiet == loud || lipgloss.Width(loud) != 5 {
		t.Fatalf("expected different heights at each RMS level, got %q / %q / %q", silent, quiet, loud)
	}
	if stale := meter.glyphs(time.Now().Add(time.Second)); stale != silent {
		t.Fatal("stale microphone samples did not clear")
	}
}

func TestMicMeterRescalesWhenExtremesLeaveWindow(t *testing.T) {
	for _, test := range []struct {
		extreme, low, high, sample float64
		before, after              string
	}{
		{1, 0.01, 0.1, 0.1, "▄", "█"},
		{0.01, 0.1, 1, 0.1, "▄", "·"},
	} {
		var meter micMeter
		updateMicLevel(&meter, test.extreme)
		for i := 0; i < micLevelWindow-2; i++ {
			if i%2 == 0 {
				updateMicLevel(&meter, test.low)
			} else {
				updateMicLevel(&meter, test.high)
			}
		}
		updateMicLevel(&meter, test.sample)
		if got := meter.glyphs(time.Now()); !strings.HasSuffix(got, test.before) {
			t.Fatalf("meter with previous extreme: %q, want it to end with %q", got, test.before)
		}
		updateMicLevel(&meter, test.sample)
		if got := meter.glyphs(time.Now()); !strings.HasSuffix(got, test.after) {
			t.Fatalf("meter after previous extreme expired: %q, want it to end with %q", got, test.after)
		}
	}
}

func TestTTSSpinnerPreservesResponseHeadingWidth(t *testing.T) {
	for _, width := range []int{14, 48} {
		for _, right := range []bool{false, true} {
			plain, _ := responseHeading(Styles{}, "Agent", "#5ceabc", "", right, width)
			frame := brailleFrames[0]
			spin, _ := responseHeading(Styles{}, "Agent", "#5ceabc", frame, right, width)
			if lipgloss.Width(plain) != lipgloss.Width(spin) {
				t.Errorf("spinner changed heading width: %d → %d", lipgloss.Width(plain), lipgloss.Width(spin))
			}
			want := "Agent  " + frame + " ─"
			if right {
				want = "─ " + frame + "  Agent"
			}
			if got := ansi.Strip(spin); !strings.Contains(got, want) {
				t.Errorf("heading %q should contain %q", got, want)
			}
		}
	}
}

func TestMicrophoneStatusShowsDictationColorAndIndependentSTTSpinner(t *testing.T) {
	profile := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(profile) })
	m := Model{sty: LoadTheme("kitt"), mic: micCapture{phase: "hotword", level: new(micMeter)}}
	standby := m.microphoneStatus(true)
	m.mic.dictating = true
	dictating := m.microphoneStatus(true)
	if standby == dictating || ansi.Strip(standby) != ansi.Strip(dictating) {
		t.Fatalf("starting dictation should change only the mic color, got %q / %q", standby, dictating)
	}

	m.mic.dictating, m.mic.transcribing = false, true
	m.sttSpinner, m.voiceWaitSpinner = 2, 5
	frame := brailleFrames[m.sttSpinner]
	if got := ansi.Strip(m.microphoneStatus(true)); got != ansi.Strip(standby)+" "+frame {
		t.Fatalf("expected an STT spinner next to the hotword meter, got %q", got)
	}
	m.mic.phase = "transcribing"
	if got := ansi.Strip(m.microphoneStatus(true)); got != " 🎤 "+frame {
		t.Fatalf("expected the STT spinner to replace the hold-to-talk meter, got %q", got)
	}
}

func TestSwitchSpeechProviderRestoresLegacyCredentialScope(t *testing.T) {
	guidance := true
	agent := config.AgentConfig{Name: "Rita", VoiceTTSEndpoint: "http://voxfederaide:8090", VoiceTTSAccount: "owner",
		VoiceTTSCertificate: "cert.pem", VoiceTTSGuidance: &guidance, VoxFederaide: "rita", ElevenLabsVoice: "another"}
	settings := config.GlobalSettings{}
	key := agentSpeechKey(agent, settings, "team")
	agent = switchSpeechProvider(agent, "elevenlabs")
	agent.VoiceTTSEndpoint = "https://eleven.example"
	elevenKey := agentSpeechKey(agent, settings, "team")
	agent = switchSpeechProvider(agent, "voxfederaide")
	if agent.VoiceTTSEndpoint != "http://voxfederaide:8090" || agent.VoiceTTSAccount != "owner" ||
		agent.VoiceTTSCertificate != "cert.pem" || agent.VoiceTTSGuidance == nil || !*agent.VoiceTTSGuidance ||
		agentSpeechKey(agent, settings, "team") != key || agent.VoxFederaide != "rita" {
		t.Fatal("switching back lost a legacy VoxFederaide setting or its key scope")
	}
	agent = switchSpeechProvider(agent, "elevenlabs")
	if agent.VoiceTTSEndpoint != "https://eleven.example" || agentSpeechKey(agent, settings, "team") != elevenKey ||
		agent.ElevenLabsVoice != "another" {
		t.Fatal("switching back lost ElevenLabs settings")
	}
}

func TestElevenLabsTeamKeyWorksForDictationAndPlayback(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	keys := config.NewKeystore(nil, false)
	if err := keys.Unlock("fixture-password"); err != nil {
		t.Fatal(err)
	}
	team := "test-team"
	name := elevenlabs.KeyName(team)
	if err := keys.Set("stt_"+name, "legacy-key"); err != nil {
		t.Fatal(err)
	}
	agent := config.AgentConfig{Name: "Rita", VoiceProvider: elevenlabs.Provider}
	settings := config.GlobalSettings{}
	if key, err := elevenLabsSpeechKey(keys, agent, settings, team); err != nil || key != "legacy-key" {
		t.Fatal("playback did not recognize the existing ElevenLabs key")
	}
	if err := keys.Set(name, "team-key"); err != nil {
		t.Fatal(err)
	}
	agent.VoiceTTSEndpoint = elevenlabs.DefaultEndpoint
	if key, err := elevenLabsSpeechKey(keys, agent, settings, team); err != nil || key != "team-key" {
		t.Fatal("the explicit ElevenLabs endpoint did not use the team key")
	}
	if key, err := teamElevenLabsKey(keys, team); err != nil || key != "team-key" {
		t.Fatal("dictation did not use the updated team key")
	}
	agent.VoiceTTSEndpoint = "https://example.test"
	if _, err := elevenLabsSpeechKey(keys, agent, settings, team); !errors.Is(err, config.ErrSecretNotFound) {
		t.Fatal("the team key would be sent to a custom endpoint")
	}
}

func TestHotwordMicToggleIgnoresKeyRepeatsAndShowsMute(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	previousPhoneMode := iphoneMode.Swap(false)
	t.Cleanup(func() { iphoneMode.Store(previousPhoneMode) })
	settings := config.DefaultGlobalSettings()
	settings.VoxFederaideSTTEnabled, settings.VoxFederaideHotword = true, true
	if err := config.SaveGlobalSettings(settings); err != nil {
		t.Fatal(err)
	}
	paths := config.NewPaths(home)
	keys := config.NewKeystore(paths, false)
	if err := keys.Unlock("password"); err != nil {
		t.Fatal(err)
	}
	capture, stop := context.WithCancel(t.Context())
	defer stop()
	m := Model{sty: LoadTheme("kitt"), orch: &orchestrator.Orchestrator{Keystore: keys},
		mic: micCapture{phase: "hotword", cancel: stop}}
	if got := ansi.Strip(m.microphoneStatus(true)); got != " 🎙️" {
		t.Fatalf("expected the emoji microphone while listening: %q", got)
	}
	m.holdMic(tea.KeyF12, true, false)
	if capture.Err() == nil || !m.hotwordMuted || ansi.Strip(m.microphoneStatus(true)) != " 🎙️×" {
		t.Fatal("F12 did not stop capture and show the muted icon")
	}
	m.holdMic(tea.KeyF12, true, true)
	if !m.hotwordMuted {
		t.Fatal("a repeated press toggled the microphone again")
	}
	if m.maybeWakeword() != nil {
		t.Fatal("muted microphone tried to restart automatically")
	}
	m.releaseMicKey(tea.KeyF12)
	m.voicePreview = true // Keep the hardware idle while exercising the toggle.
	m.holdMic(tea.KeyCtrlR, true, false)
	if m.hotwordMuted || ansi.Strip(m.microphoneStatus(true)) != " 🎙️…" {
		t.Fatal("Ctrl+R did not unmute and show the pending mic icon")
	}
}
