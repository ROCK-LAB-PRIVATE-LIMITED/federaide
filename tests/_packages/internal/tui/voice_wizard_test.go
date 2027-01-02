package tui

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/bubbles/textarea"
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/elevenlabs"
	"github.com/rock-lab/fedlite/internal/mcp"
	"github.com/rock-lab/fedlite/internal/orchestrator"
	"github.com/rock-lab/fedlite/internal/session"
	"github.com/rock-lab/fedlite/internal/voxfederaide"
)

func newVoiceWizardTestModel(t *testing.T) *Model {
	t.Helper()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	config.SetDisableOSKeychain(true)
	t.Cleanup(func() { config.SetDisableOSKeychain(false) })
	paths := config.NewPaths(filepath.Join(tmp, "ws"))
	ks := config.NewKeystore(paths, false)
	if err := ks.ResetFallbackKeystore("testpass"); err != nil {
		t.Fatal(err)
	}
	am := session.NewAgentManager(paths, ks)
	sm := session.NewDetachedSession(paths, nil, am, nil)
	for _, name := range []string{"Leila", "Mateo"} {
		if err := am.SaveAgent(config.DefaultAgentConfig(name)); err != nil {
			t.Fatal(err)
		}
	}
	orch := &orchestrator.Orchestrator{Paths: paths, Keystore: ks, Agents: am, Sessions: sm, MCP: mcp.NewManager(paths, ks)}
	orch.SelectAgent("Leila")
	return &Model{
		orch:        orch,
		sty:         LoadTheme("tokyo-night"),
		input:       textarea.New(),
		width:       100,
		height:      30,
		sizeReady:   true,
		hooks:       NewHooks(),
		activeAI:    map[string]*AIMsgItem{},
		activeTools: map[string][]*ToolCallItem{},
		agentTurns:  map[string]*agentTurnState{},
	}
}

func testFakeWAV() []byte {
	var b bytes.Buffer
	b.WriteString("RIFF")
	b.Write([]byte{36, 0, 0, 0})
	b.WriteString("WAVEfmt ")
	b.Write([]byte{16, 0, 0, 0, 1, 0, 1, 0, 0x80, 0x3e, 0, 0, 0, 0x7d, 0, 0, 2, 0, 16, 0})
	b.WriteString("data")
	b.Write([]byte{0, 0, 0, 0})
	return b.Bytes()
}

type fakeELClient struct {
	voices []elevenlabs.Voice
	badID  string
	called []string
}

func (f *fakeELClient) DefaultVoices(context.Context) ([]elevenlabs.Voice, error) {
	return f.voices, nil
}
func (f *fakeELClient) ResolveVoice(_ context.Context, id, _ string) (string, error) {
	if id == "" {
		return f.voices[0].ID, nil
	}
	if id == f.badID {
		return "", elevenlabs.ErrVoice
	}
	return id, nil
}
func (f *fakeELClient) Synthesize(_ context.Context, _, voice, _ string, _ float64) ([]byte, error) {
	f.called = append(f.called, voice)
	return []byte("ID3fake"), nil
}

func TestParseVoiceDesignArgsDefaultsToAgentID(t *testing.T) {
	id, dirs, err := parseVoiceDesignArgs("Leila", "a warm calm young woman")
	if err != nil || id != "Leila" || dirs != "a warm calm young woman" {
		t.Fatalf("got (%q, %q, %v), want (Leila, full description, nil)", id, dirs, err)
	}
	id, dirs, err = parseVoiceDesignArgs("Mateo", "an energetic male voice")
	if err != nil || id != "Mateo" || dirs != "an energetic male voice" {
		t.Fatalf("got (%q, %q, %v), want (Mateo, full description, nil)", id, dirs, err)
	}
	id, dirs, err = parseVoiceDesignArgs("Leila", "id=narrator warm storyteller")
	if err != nil || id != "narrator" || dirs != "warm storyteller" {
		t.Fatalf("custom id failed: (%q, %q, %v)", id, dirs, err)
	}
	if _, _, err := parseVoiceDesignArgs("Leila", "id=bad/name warm"); err == nil {
		t.Fatal("expected error for slash in custom id")
	}
	if _, _, err := parseVoiceDesignArgs("Leila", "   "); err == nil {
		t.Fatal("expected error for empty description")
	}
	id, _, err = parseVoiceDesignArgs("Dr Who", "calm British tone")
	if err != nil || id != voxfederaide.AgentVoiceID("Dr Who") {
		t.Fatalf("expected AgentVoiceID for spaced name, got %q (%v)", id, err)
	}
}

func TestAgentSpeechKeySharedByServerAndAccount(t *testing.T) {
	gs := config.GlobalSettings{}
	a1 := config.AgentConfig{Name: "Leila", VoiceTTSEndpoint: "https://v.example", VoiceTTSAccount: "team-acct"}
	a2 := config.AgentConfig{Name: "Mateo", VoiceTTSEndpoint: "https://v.example", VoiceTTSAccount: "team-acct"}
	otherAcct := config.AgentConfig{Name: "Mateo", VoiceTTSEndpoint: "https://v.example", VoiceTTSAccount: "mateo-acct"}
	otherSrv := config.AgentConfig{Name: "Mateo", VoiceTTSEndpoint: "https://other.example", VoiceTTSAccount: "team-acct"}

	if agentSpeechKey(a1, gs, "/team") != agentSpeechKey(a2, gs, "/team") {
		t.Fatal("agents sharing server+account should share credential key")
	}
	if agentSpeechKey(a1, gs, "/team") == agentSpeechKey(otherAcct, gs, "/team") {
		t.Fatal("different accounts must use different credential keys")
	}
	if agentSpeechKey(a1, gs, "/team") == agentSpeechKey(otherSrv, gs, "/team") {
		t.Fatal("different endpoints must use different credential keys")
	}
}

func TestPerAgentVoiceDraftsDoNotCollide(t *testing.T) {
	m := newVoiceWizardTestModel(t)
	team := m.orch.Paths.TeamDir()
	d1 := &agentVoiceDraft{agent: "Leila", id: "Leila", team: team, request: 1, designing: true}
	d2 := &agentVoiceDraft{agent: "Mateo", id: "Mateo", team: team, request: 2, audio: testFakeWAV()}
	m.setVoiceDraft(d1)
	m.setVoiceDraft(d2)

	// Switching chat session must not wipe team-scoped drafts.
	m.orch.Sessions.ClearAllContexts(false)
	_, _ = m.Update(tea.KeyMsg{})
	if m.getVoiceDraft("Leila") == nil || m.getVoiceDraft("Mateo") == nil {
		t.Fatal("chat session switch wiped team-scoped voice drafts")
	}

	// Preview while designing must NOT fall through to old saved voice.
	leila, _ := m.orch.Agents.GetAgent("Leila")
	_ = m.agentVoiceAction(leila, []string{"preview"})
	if m.voice.cancel != nil || len(m.voice.queue) != 0 {
		t.Fatal("preview should not queue old voice while design is in flight")
	}

	// Discarding Mateo leaves Leila intact.
	mateo, _ := m.orch.Agents.GetAgent("Mateo")
	_ = m.agentVoiceAction(mateo, []string{"discard"})
	if m.getVoiceDraft("Mateo") != nil || m.getVoiceDraft("Leila") == nil {
		t.Fatal("discarding Mateo affected Leila's draft")
	}
}

func TestStopVoiceClearsStuckPreviewAndIgnoresStale(t *testing.T) {
	m := newVoiceWizardTestModel(t)
	m.voicePreview = true
	m.voicePreviewGen = 1
	m.stopVoice()
	if m.voicePreview {
		t.Fatal("stopVoice did not clear voicePreview")
	}
	m.voicePreview = true
	m.voicePreviewGen = 2
	_ = m.finishVoiceOutput(voiceOutputMsg{preview: true, previewGen: 1})
	if !m.voicePreview {
		t.Fatal("stale preview completion cleared active preview flag")
	}
}

func TestOpenAgentVoiceClientFallsBackToGlobalKey(t *testing.T) {
	m := newVoiceWizardTestModel(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer global-tok" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"account": "owner", "speech": map[string]any{"model": "voxcpm2"}})
	}))
	defer srv.Close()

	gs := config.LoadGlobalSettings()
	gs.VoxFederaideServer = srv.URL
	gs.VoxFederaideAccount = "owner"
	if err := m.orch.Keystore.Set(voxfederaide.TokenKey(srv.URL), "global-tok"); err != nil {
		t.Fatal(err)
	}
	agent := config.DefaultAgentConfig("Leila")
	agent.VoiceTTSEndpoint = srv.URL
	client, err := openAgentVoiceClient(context.Background(), agent, gs, m.orch.Keystore, m.orch.Paths.TeamDir())
	if err != nil {
		t.Fatalf("expected fallback to global key, got %v", err)
	}
	defer client.Close()
	if _, err := client.Capabilities(context.Background()); err != nil {
		t.Fatalf("capabilities failed with global key: %v", err)
	}
}

func TestVoiceWizardElevenLabsFlow(t *testing.T) {
	m := newVoiceWizardTestModel(t)
	fake := &fakeELClient{
		voices: []elevenlabs.Voice{{ID: "voice_abc", Name: "Rachel"}},
		badID:  "bad_id",
	}
	oldEL, oldMP3, oldClip := newVoiceWizardELClient, playMP3Audio, readClipboardText
	t.Cleanup(func() {
		newVoiceWizardELClient, playMP3Audio, readClipboardText = oldEL, oldMP3, oldClip
	})
	newVoiceWizardELClient = func(string, string) (voiceWizardELClient, error) { return fake, nil }
	played := 0
	playMP3Audio = func(context.Context, io.Reader) error { played++; return nil }
	readClipboardText = func() (string, error) { return "el-clip-key", nil }

	leila, _ := m.orch.Agents.GetAgent("Leila")
	cmd, handled := m.editAgentVoice([]string{"Leila", "voice"})
	if !handled || m.overlay != overlayVoiceWizard || m.voiceWizard.step != vwStepProvider {
		t.Fatalf("expected wizard on provider step, handled=%v overlay=%v", handled, m.overlay)
	}
	_ = cmd
	// Select ElevenLabs
	m.voiceWizardKey(tea.KeyMsg{Type: tea.KeyDown})
	m.voiceWizardKey(tea.KeyMsg{Type: tea.KeyEnter})
	if m.voiceWizard.step != vwStepELKey {
		t.Fatalf("expected vwStepELKey, got %v", m.voiceWizard.step)
	}
	// Tab pulls key from clipboard
	clipMsg := m.voiceWizardKey(tea.KeyMsg{Type: tea.KeyTab})()
	m.finishVoiceWizard(clipMsg.(voiceWizardResultMsg))
	if m.voiceWizard.input.Value() != "el-clip-key" {
		t.Fatalf("expected clipboard key, got %q", m.voiceWizard.input.Value())
	}
	// Enter saves key and moves to voice ID step
	m.voiceWizardKey(tea.KeyMsg{Type: tea.KeyEnter})
	if m.voiceWizard.step != vwStepELVoice {
		t.Fatalf("expected vwStepELVoice, got %v", m.voiceWizard.step)
	}
	// Invalid ID preview via Tab shows error
	m.voiceWizard.input.SetValue("bad_id")
	res := m.voiceWizardKey(tea.KeyMsg{Type: tea.KeyTab})().(voiceWizardResultMsg)
	m.finishVoiceWizard(res)
	if m.voiceWizard.err == "" || played != 0 {
		t.Fatalf("expected validation error for bad_id, err=%q played=%d", m.voiceWizard.err, played)
	}
	// Valid ID preview via Tab succeeds
	m.voiceWizard.input.SetValue("voice_abc")
	res = m.voiceWizardKey(tea.KeyMsg{Type: tea.KeyTab})().(voiceWizardResultMsg)
	m.finishVoiceWizard(res)
	if m.voiceWizard.err != "" || played != 1 || m.voiceWizard.elValidated != "voice_abc" {
		t.Fatalf("expected validated preview, err=%q played=%d val=%q", m.voiceWizard.err, played, m.voiceWizard.elValidated)
	}
	// Finish wizard
	m.voiceWizardKey(tea.KeyMsg{Type: tea.KeyEnter})
	if m.voiceWizard.step != vwStepAlwaysUse {
		t.Fatalf("expected vwStepAlwaysUse, got %v", m.voiceWizard.step)
	}
	m.voiceWizardKey(tea.KeyMsg{Type: tea.KeyEnter})
	savedLeila, _ := m.orch.Agents.GetAgent("Leila")
	savedMateo, _ := m.orch.Agents.GetAgent("Mateo")
	if savedLeila.VoiceProvider != elevenlabs.Provider || savedLeila.ElevenLabsVoice != "voice_abc" || savedLeila.VoxFederaideTTS == nil || !*savedLeila.VoxFederaideTTS {
		t.Fatalf("Leila not saved properly: %+v", savedLeila)
	}
	if savedMateo.VoiceProvider == elevenlabs.Provider || savedMateo.ElevenLabsVoice != "" {
		t.Fatalf("Mateo was contaminated: %+v", savedMateo)
	}
	_ = leila
}

func TestVoiceWizardVoxFederaideFlowForcedPreview(t *testing.T) {
	m := newVoiceWizardTestModel(t)
	var savedPath, designDirections string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v1/capabilities":
			_ = json.NewEncoder(w).Encode(map[string]any{"account": "main", "speech": map[string]any{"model": "voxcpm2"}})
		case r.URL.Path == "/v1/audio/design":
			var body struct{ Instructions string }
			_ = json.NewDecoder(r.Body).Decode(&body)
			designDirections = body.Instructions
			w.Header().Set("Content-Type", "audio/wav")
			_, _ = w.Write(testFakeWAV())
		case strings.HasPrefix(r.URL.Path, "/v1/voices/") && r.Method == http.MethodPut:
			savedPath = r.URL.Path
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	gs := config.LoadGlobalSettings()
	gs.VoxFederaideServer = srv.URL
	gs.VoxFederaideAccount = "main"
	if err := config.SaveGlobalSettings(gs); err != nil {
		t.Fatal(err)
	}

	oldWAV, oldClip := playWAVAudio, readClipboardText
	t.Cleanup(func() { playWAVAudio, readClipboardText = oldWAV, oldClip })
	played := 0
	playWAVAudio = func(context.Context, io.Reader) error { played++; return nil }
	readClipboardText = func() (string, error) { return "vf-tok-123", nil }

	m.editAgentVoice([]string{"Mateo", "voice"})
	if m.voiceWizard.step != vwStepProvider || m.voiceWizard.providerIdx != 0 {
		t.Fatal("expected wizard to default to VoxFederaide")
	}
	m.voiceWizardKey(tea.KeyMsg{Type: tea.KeyEnter}) // server (prefilled from /voice)
	if m.voiceWizard.input.Value() != srv.URL {
		t.Fatalf("expected server prefilled from /voice, got %q", m.voiceWizard.input.Value())
	}
	m.voiceWizardKey(tea.KeyMsg{Type: tea.KeyEnter}) // account (prefilled from /voice)
	if m.voiceWizard.input.Value() != "main" {
		t.Fatalf("expected account prefilled from /voice, got %q", m.voiceWizard.input.Value())
	}
	m.voiceWizardKey(tea.KeyMsg{Type: tea.KeyEnter}) // key
	clipMsg := m.voiceWizardKey(tea.KeyMsg{Type: tea.KeyTab})().(voiceWizardResultMsg)
	m.finishVoiceWizard(clipMsg)
	verifyCmd := m.voiceWizardKey(tea.KeyMsg{Type: tea.KeyEnter})
	if !m.voiceWizard.busy || !m.hasSpinning() {
		t.Fatal("expected spinner during token verification")
	}
	m.finishVoiceWizard(verifyCmd().(voiceWizardResultMsg))
	if m.voiceWizard.step != vwStepVFDesign {
		t.Fatalf("expected vwStepVFDesign, got %v (err=%s)", m.voiceWizard.step, m.voiceWizard.err)
	}
	m.voiceWizard.designInput.SetValue("a deep warm baritone")
	designCmd := m.voiceWizardKey(tea.KeyMsg{Type: tea.KeyEnter})
	if !m.voiceWizard.busy || !m.hasSpinning() {
		t.Fatal("expected immediate spinner during voice design")
	}
	previewCmd := m.finishVoiceWizard(designCmd().(voiceWizardResultMsg))
	if designDirections != "a deep warm baritone" {
		t.Fatalf("first word was stripped from directions: %q", designDirections)
	}
	if m.voiceWizard.step != vwStepVFPreview || !m.voiceWizard.busy {
		t.Fatalf("expected forced preview auto-start, step=%v busy=%v", m.voiceWizard.step, m.voiceWizard.busy)
	}
	// Enter while preview is playing must NOT accept.
	if c := m.voiceWizardKey(tea.KeyMsg{Type: tea.KeyEnter}); c != nil {
		t.Fatal("Enter must be blocked while forced preview is running")
	}
	// Finish preview
	m.finishVoiceWizard(previewCmd().(voiceWizardResultMsg))
	if !m.voiceWizard.previewed || !m.voiceWizard.previewOK || played != 1 {
		t.Fatalf("expected completed preview, previewed=%v ok=%v played=%d", m.voiceWizard.previewed, m.voiceWizard.previewOK, played)
	}
	// Accept saves under /v1/voices/Mateo/design (NOT /v1/voices/a/design)
	acceptCmd := m.voiceWizardKey(tea.KeyMsg{Type: tea.KeyEnter})
	m.finishVoiceWizard(acceptCmd().(voiceWizardResultMsg))
	if savedPath != "/v1/voices/Mateo/design" {
		t.Fatalf("saved to wrong voice path: %q", savedPath)
	}
	if m.voiceWizard.step != vwStepAlwaysUse {
		t.Fatalf("expected vwStepAlwaysUse, got %v", m.voiceWizard.step)
	}
	m.voiceWizardKey(tea.KeyMsg{Type: tea.KeyEnter})
	savedMateo, _ := m.orch.Agents.GetAgent("Mateo")
	savedLeila, _ := m.orch.Agents.GetAgent("Leila")
	if savedMateo.VoxFederaide != "Mateo" || savedMateo.VoxFederaideTTS == nil || !*savedMateo.VoxFederaideTTS {
		t.Fatalf("Mateo not saved properly: %+v", savedMateo)
	}
	if savedLeila.VoxFederaide != "" {
		t.Fatalf("Leila was contaminated: %+v", savedLeila)
	}
	if err := errors.New(""); err == nil {
		t.Fatal("unreachable")
	}
}
