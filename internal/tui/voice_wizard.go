package tui

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/atotto/clipboard"
	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/elevenlabs"
	"github.com/rock-lab/fedlite/internal/voxfederaide"
)

type voiceWizardELClient interface {
	DefaultVoices(ctx context.Context) ([]elevenlabs.Voice, error)
	ResolveVoice(ctx context.Context, id, pronouns string) (string, error)
	Synthesize(ctx context.Context, text, voice, model string, speed float64) ([]byte, error)
}

type voiceWizardVFClient interface {
	Capabilities(ctx context.Context) (voxfederaide.Capability, error)
	Design(ctx context.Context, sample, directions string) ([]byte, error)
	SaveVoice(ctx context.Context, name string, wav []byte, sample string) error
	Close()
}

var (
	newVoiceWizardELClient = func(key, endpoint string) (voiceWizardELClient, error) {
		return elevenlabs.NewClientAt(key, endpoint)
	}
	newVoiceWizardVFClient = func(address, caPath, token string) (voiceWizardVFClient, error) {
		return voxfederaide.NewClient(address, caPath, token)
	}
	playWAVAudio      = voxfederaide.Play
	playMP3Audio      = voxfederaide.PlayMP3
	readClipboardText = clipboard.ReadAll
)

type voiceWizardStep int

const (
	vwStepProvider voiceWizardStep = iota
	vwStepELKey
	vwStepELVoice
	vwStepVFServer
	vwStepVFAccount
	vwStepVFKey
	vwStepVFDesign
	vwStepVFPreview
	vwStepAlwaysUse
)

type voiceWizard struct {
	agent       config.AgentConfig
	team        string
	settings    config.GlobalSettings
	step        voiceWizardStep
	providerIdx int // 0 = voxfederaide, 1 = elevenlabs
	alwaysIdx   int // 0 = yes, 1 = no

	input       textinput.Model
	designInput textarea.Model
	elVoices    []elevenlabs.Voice
	elVoiceIdx  int

	elKey       string
	elValidated string
	vfServer    string
	vfAccount   string
	vfCert      string
	vfKey       string
	vfKeySource string

	voiceID     string
	draftSample string
	draftAudio  []byte
	previewed   bool
	previewOK   bool

	busy       bool
	busyLabel  string
	spinner    int
	err        string
	status     string
	reqID      uint64
	cancel     context.CancelFunc
	playCancel context.CancelFunc
}

type voiceWizardResultMsg struct {
	wizard *voiceWizard
	reqID  uint64
	kind   string
	text   string
	voices []elevenlabs.Voice
	audio  []byte
	sample string
	err    error
}

func (vw *voiceWizard) cancelAll() {
	if vw.cancel != nil {
		vw.cancel()
		vw.cancel = nil
	}
	if vw.playCancel != nil {
		vw.playCancel()
		vw.playCancel = nil
	}
	vw.busy = false
	vw.busyLabel = ""
}

func (m *Model) openVoiceWizard(agent config.AgentConfig) tea.Cmd {
	m.stopVoice()
	m.stopMic()
	if m.voiceWizard != nil {
		m.voiceWizard.cancelAll()
	}
	settings := config.LoadGlobalSettings()
	stt := sttSettings(settings)
	team := m.orch.Paths.TeamDir()

	providerIdx := 0
	if agent.VoiceProvider == elevenlabs.Provider {
		providerIdx = 1
	}
	alwaysIdx := 0
	if agent.VoxFederaideTTS != nil && !*agent.VoxFederaideTTS {
		alwaysIdx = 1
	}

	vfCfg := agent
	if vfCfg.VoiceProvider == elevenlabs.Provider {
		vfCfg = switchSpeechProvider(vfCfg, "voxfederaide")
	}
	vfServer := vfCfg.VoiceTTSEndpoint
	if vfServer == "" {
		vfServer = settings.VoxFederaideServer
	}
	if vfServer == "" {
		vfServer = stt.VoxFederaideServer
	}
	if vfServer == "" {
		vfServer = voxfederaide.DefaultServer
	}
	vfAccount := vfCfg.VoiceTTSAccount
	if vfAccount == "" && vfCfg.VoiceTTSEndpoint == "" {
		vfAccount = settings.VoxFederaideAccount
		if vfAccount == "" {
			vfAccount = stt.VoxFederaideAccount
		}
	}
	vfCert := vfCfg.VoiceTTSCertificate
	if vfCert == "" && vfCfg.VoiceTTSEndpoint == "" {
		vfCert = settings.VoxFederaideCertificate
		if vfCert == "" {
			vfCert = stt.VoxFederaideCertificate
		}
	}

	ti := textinput.New()
	ti.CharLimit = 2048
	ta := textarea.New()
	ta.ShowLineNumbers = false
	ta.Prompt = ""
	ta.CharLimit = 2000
	ta.SetHeight(4)
	ta.Placeholder = uiText("vw_design_placeholder")

	vw := &voiceWizard{
		agent:       agent,
		team:        team,
		settings:    settings,
		step:        vwStepProvider,
		providerIdx: providerIdx,
		alwaysIdx:   alwaysIdx,
		input:       ti,
		designInput: ta,
		vfServer:    vfServer,
		vfAccount:   vfAccount,
		vfCert:      vfCert,
		voiceID:     voxfederaide.AgentVoiceID(agent.Name),
	}
	if elKey, err := elevenLabsSpeechKey(m.orch.Keystore, agent, settings, team); err == nil && elKey != "" {
		vw.elKey = elKey
	}
	vw.prefillVFKey(m.orch.Keystore)

	m.voiceWizard = vw
	m.overlay = overlayVoiceWizard
	m.compOpen = false
	m.syncLayout()
	return nil
}

func (vw *voiceWizard) globalVFEndpoint() (server, account, cert string) {
	server = vw.settings.VoxFederaideServer
	account = vw.settings.VoxFederaideAccount
	cert = vw.settings.VoxFederaideCertificate
	if server == "" {
		stt := sttSettings(vw.settings)
		server, account, cert = stt.VoxFederaideServer, stt.VoxFederaideAccount, stt.VoxFederaideCertificate
	}
	if server == "" {
		server = voxfederaide.DefaultServer
	}
	return server, account, cert
}

func (vw *voiceWizard) prefillVFKey(keys *config.Keystore) {
	vw.vfKey = ""
	vw.vfKeySource = ""
	if keys == nil {
		return
	}
	addr, err := voxfederaide.ServerAddress(vw.vfServer)
	if err != nil {
		return
	}
	probe := vw.agent
	probe.VoiceProvider = ""
	if probe.VoiceTTSEndpoint == "" && vw.agent.VoiceProvider != elevenlabs.Provider {
		probe.VoiceProvider = vw.agent.VoiceProvider
	}
	probe.VoiceTTSEndpoint = addr
	probe.VoiceTTSAccount = vw.vfAccount
	if k, err := keys.Get(agentSpeechKey(probe, vw.settings, vw.team)); err == nil && k != "" {
		vw.vfKey = k
		vw.vfKeySource = "agent"
		return
	}
	gServer, gAccount, _ := vw.globalVFEndpoint()
	gAddr, gErr := voxfederaide.ServerAddress(gServer)
	if gErr == nil && gAddr == addr && (vw.vfAccount == "" || vw.vfAccount == gAccount) {
		if k, err := keys.Get(voxfederaide.TokenKey(gAddr)); err == nil && k != "" {
			vw.vfKey = k
			vw.vfKeySource = "global"
			return
		}
	}
}

func (vw *voiceWizard) goTo(step voiceWizardStep) tea.Cmd {
	vw.step = step
	vw.err = ""
	vw.status = ""
	vw.input.Blur()
	vw.designInput.Blur()
	vw.input.EchoMode = textinput.EchoNormal
	vw.input.Placeholder = ""
	switch step {
	case vwStepELKey:
		vw.input.EchoMode = textinput.EchoPassword
		vw.input.EchoCharacter = '•'
		vw.input.SetValue(vw.elKey)
		vw.input.CursorEnd()
		return vw.input.Focus()
	case vwStepELVoice:
		vw.input.Placeholder = uiText("vw_el_voice_placeholder")
		vw.input.SetValue(vw.agent.ElevenLabsVoice)
		vw.input.CursorEnd()
		return vw.input.Focus()
	case vwStepVFServer:
		vw.input.Placeholder = voxfederaide.DefaultServer
		vw.input.SetValue(vw.vfServer)
		vw.input.CursorEnd()
		return vw.input.Focus()
	case vwStepVFAccount:
		vw.input.Placeholder = uiText("vw_vf_account_placeholder")
		vw.input.SetValue(vw.vfAccount)
		vw.input.CursorEnd()
		return vw.input.Focus()
	case vwStepVFKey:
		vw.input.EchoMode = textinput.EchoPassword
		vw.input.EchoCharacter = '•'
		vw.input.SetValue(vw.vfKey)
		vw.input.CursorEnd()
		return vw.input.Focus()
	case vwStepVFDesign:
		return vw.designInput.Focus()
	}
	return nil
}

func (m *Model) updateVoiceWizardInput(msg tea.Msg) tea.Cmd {
	vw := m.voiceWizard
	if vw == nil || vw.busy {
		return nil
	}
	switch vw.step {
	case vwStepVFDesign:
		var cmd tea.Cmd
		vw.designInput, cmd = vw.designInput.Update(msg)
		return cmd
	case vwStepELKey, vwStepELVoice, vwStepVFServer, vwStepVFAccount, vwStepVFKey:
		var cmd tea.Cmd
		vw.input, cmd = vw.input.Update(msg)
		return cmd
	}
	return nil
}

func (m *Model) voiceWizardKey(key tea.KeyMsg) tea.Cmd {
	vw := m.voiceWizard
	if vw == nil {
		return nil
	}
	if !key.Paste && key.Type == tea.KeyEsc {
		if vw.busy {
			vw.cancelAll()
			vw.status = uiText("vw_cancelled")
			return nil
		}
		vw.cancelAll()
		m.voiceWizard = nil
		m.overlay = overlayNone
		m.syncLayout()
		return nil
	}
	if vw.busy {
		return nil
	}

	if !key.Paste && key.String() == "ctrl+p" {
		switch vw.step {
		case vwStepELKey, vwStepVFServer:
			return vw.goTo(vwStepProvider)
		case vwStepELVoice:
			return vw.goTo(vwStepELKey)
		case vwStepVFAccount:
			return vw.goTo(vwStepVFServer)
		case vwStepVFKey:
			return vw.goTo(vwStepVFAccount)
		case vwStepVFDesign:
			return vw.goTo(vwStepVFKey)
		case vwStepVFPreview:
			return vw.goTo(vwStepVFDesign)
		case vwStepAlwaysUse:
			if vw.providerIdx == 1 {
				return vw.goTo(vwStepELVoice)
			}
			return vw.goTo(vwStepVFPreview)
		}
	}

	switch vw.step {
	case vwStepProvider:
		switch key.String() {
		case "up", "k", "down", "j", "tab":
			vw.providerIdx = 1 - vw.providerIdx
		case "enter":
			provider := "voxfederaide"
			if vw.providerIdx == 1 {
				provider = elevenlabs.Provider
			}
			vw.agent = switchSpeechProvider(vw.agent, provider)
			if vw.providerIdx == 1 {
				return vw.goTo(vwStepELKey)
			}
			return vw.goTo(vwStepVFServer)
		}
		return nil

	case vwStepELKey:
		switch key.Type {
		case tea.KeyTab:
			return m.wizardClipboardPaste(vw)
		case tea.KeyEnter:
			val := strings.TrimSpace(vw.input.Value())
			if !validVoiceKey(val) {
				vw.err = uiText("elevenlabs_clipboard_invalid")
				return nil
			}
			vw.elKey = val
			keyName := elevenlabs.KeyName(config.TeamStorageDir(vw.team))
			if vw.agent.VoiceTTSEndpoint != "" && vw.agent.VoiceTTSEndpoint != elevenlabs.DefaultEndpoint {
				keyName = agentSpeechKey(vw.agent, vw.settings, vw.team)
			}
			if err := m.orch.Keystore.Set(keyName, val); err != nil {
				vw.err = fmt.Sprintf(uiText("voice_operation_failed"), err)
				return nil
			}
			vw.err = ""
			cmd := vw.goTo(vwStepELVoice)
			return tea.Batch(cmd, m.startWizardELVoices(vw))
		}
		var cmd tea.Cmd
		vw.input, cmd = vw.input.Update(key)
		return cmd

	case vwStepELVoice:
		switch key.Type {
		case tea.KeyUp:
			if len(vw.elVoices) > 0 {
				vw.elVoiceIdx = (vw.elVoiceIdx - 1 + len(vw.elVoices)) % len(vw.elVoices)
				vw.input.SetValue(vw.elVoices[vw.elVoiceIdx].ID)
				vw.input.CursorEnd()
				vw.err = ""
			}
			return nil
		case tea.KeyDown:
			if len(vw.elVoices) > 0 {
				vw.elVoiceIdx = (vw.elVoiceIdx + 1) % len(vw.elVoices)
				vw.input.SetValue(vw.elVoices[vw.elVoiceIdx].ID)
				vw.input.CursorEnd()
				vw.err = ""
			}
			return nil
		case tea.KeyTab:
			return m.startWizardELPreview(vw)
		case tea.KeyEnter:
			raw := strings.TrimSpace(vw.input.Value())
			if raw == "default" {
				raw = ""
			}
			if raw != "" && !elevenlabs.ValidVoiceID(raw) {
				vw.err = uiText("vw_el_voice_invalid")
				return nil
			}
			vw.agent.ElevenLabsVoice = raw
			return vw.goTo(vwStepAlwaysUse)
		}
		var cmd tea.Cmd
		vw.input, cmd = vw.input.Update(key)
		return cmd

	case vwStepVFServer:
		if key.Type == tea.KeyEnter {
			addr, err := voxfederaide.UserServerAddress(vw.input.Value())
			if err != nil {
				vw.err = err.Error()
				return nil
			}
			if addr != vw.vfServer {
				vw.vfServer = addr
				vw.prefillVFKey(m.orch.Keystore)
			}
			return vw.goTo(vwStepVFAccount)
		}
		var cmd tea.Cmd
		vw.input, cmd = vw.input.Update(key)
		return cmd

	case vwStepVFAccount:
		if key.Type == tea.KeyEnter {
			acct := strings.TrimSpace(vw.input.Value())
			if acct != "" && !voxfederaide.ValidIdentifier(acct) {
				vw.err = uiText("vw_vf_account_invalid")
				return nil
			}
			if acct != vw.vfAccount {
				vw.vfAccount = acct
				vw.prefillVFKey(m.orch.Keystore)
			}
			return vw.goTo(vwStepVFKey)
		}
		var cmd tea.Cmd
		vw.input, cmd = vw.input.Update(key)
		return cmd

	case vwStepVFKey:
		switch key.Type {
		case tea.KeyTab:
			return m.wizardClipboardPaste(vw)
		case tea.KeyEnter:
			val := strings.TrimSpace(vw.input.Value())
			if !validVoiceKey(val) {
				vw.err = uiText("voice_clipboard_invalid")
				return nil
			}
			vw.vfKey = val
			return m.startWizardVFVerify(vw)
		}
		var cmd tea.Cmd
		vw.input, cmd = vw.input.Update(key)
		return cmd

	case vwStepVFDesign:
		switch key.String() {
		case "shift+enter", "alt+enter", "ctrl+j":
			var cmd tea.Cmd
			vw.designInput.InsertString("\n")
			return cmd
		case "enter", "ctrl+s":
			desc := strings.TrimSpace(vw.designInput.Value())
			if desc == "" {
				vw.err = uiText("agent_voice_design_empty")
				return nil
			}
			return m.startWizardVFDesign(vw, desc)
		}
		var cmd tea.Cmd
		vw.designInput, cmd = vw.designInput.Update(key)
		return cmd

	case vwStepVFPreview:
		switch key.String() {
		case "tab", "r", "p":
			return m.startWizardVFPreview(vw)
		case "enter", "a":
			if !vw.previewed {
				vw.status = uiText("vw_preview_required")
				return m.startWizardVFPreview(vw)
			}
			return m.startWizardVFAccept(vw)
		}
		return nil

	case vwStepAlwaysUse:
		switch key.String() {
		case "up", "k", "down", "j", "tab":
			vw.alwaysIdx = 1 - vw.alwaysIdx
		case "enter":
			enabled := vw.alwaysIdx == 0
			vw.agent.VoxFederaideTTS = &enabled
			if !enabled {
				m.stopAgentSpeech(vw.agent.Name)
			}
			saved := vw.agent
			vw.cancelAll()
			m.voiceWizard = nil
			m.overlay = overlayNone
			return m.saveAgentVoice(saved)
		}
		return nil
	}
	return nil
}

func validVoiceKey(key string) bool {
	return len(key) > 0 && len(key) <= 256 && !strings.ContainsFunc(key, func(r rune) bool { return r < 33 || r > 126 })
}

func (m *Model) wizardClipboardPaste(vw *voiceWizard) tea.Cmd {
	vw.reqID++
	reqID := vw.reqID
	return func() tea.Msg {
		txt, err := readClipboardText()
		return voiceWizardResultMsg{wizard: vw, reqID: reqID, kind: "clipboard", text: strings.TrimSpace(txt), err: err}
	}
}

func (m *Model) startWizardELVoices(vw *voiceWizard) tea.Cmd {
	vw.reqID++
	reqID := vw.reqID
	key, endpoint := vw.elKey, vw.agent.VoiceTTSEndpoint
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		client, err := newVoiceWizardELClient(key, endpoint)
		if err != nil {
			return voiceWizardResultMsg{wizard: vw, reqID: reqID, kind: "el_voices", err: err}
		}
		voices, err := client.DefaultVoices(ctx)
		return voiceWizardResultMsg{wizard: vw, reqID: reqID, kind: "el_voices", voices: voices, err: err}
	}
}

func (m *Model) startWizardELPreview(vw *voiceWizard) tea.Cmd {
	raw := strings.TrimSpace(vw.input.Value())
	if raw == "default" {
		raw = ""
	}
	if raw != "" && !elevenlabs.ValidVoiceID(raw) {
		vw.err = uiText("vw_el_voice_invalid")
		return nil
	}
	vw.cancelAll()
	vw.reqID++
	reqID := vw.reqID
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	vw.cancel = cancel
	vw.busy = true
	vw.busyLabel = uiText("vw_el_previewing")
	vw.err = ""
	vw.status = ""
	key, endpoint, pronouns, model := vw.elKey, vw.agent.VoiceTTSEndpoint, vw.agent.Pronouns, vw.agent.ElevenLabsSpeechModel
	sample := uiText("voice_sample")
	return func() tea.Msg {
		defer cancel()
		client, err := newVoiceWizardELClient(key, endpoint)
		if err != nil {
			return voiceWizardResultMsg{wizard: vw, reqID: reqID, kind: "el_preview", err: err}
		}
		resolved, err := client.ResolveVoice(ctx, raw, pronouns)
		if err != nil {
			return voiceWizardResultMsg{wizard: vw, reqID: reqID, kind: "el_preview", err: err}
		}
		audio, err := client.Synthesize(ctx, sample, resolved, model, 1.0)
		if err != nil {
			return voiceWizardResultMsg{wizard: vw, reqID: reqID, kind: "el_preview", err: err}
		}
		playErr := playMP3Audio(ctx, bytes.NewReader(audio))
		return voiceWizardResultMsg{wizard: vw, reqID: reqID, kind: "el_preview", text: resolved, err: playErr}
	}
}

func (m *Model) startWizardVFVerify(vw *voiceWizard) tea.Cmd {
	vw.cancelAll()
	vw.reqID++
	reqID := vw.reqID
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	vw.cancel = cancel
	vw.busy = true
	vw.busyLabel = uiText("vw_vf_verifying")
	vw.err = ""
	vw.status = ""
	server, account, cert, key := vw.vfServer, vw.vfAccount, vw.vfCert, vw.vfKey
	team, settings := vw.team, vw.settings
	agentCopy := vw.agent
	keys := m.orch.Keystore
	return func() tea.Msg {
		defer cancel()
		addr, err := voxfederaide.ServerAddress(server)
		if err != nil {
			return voiceWizardResultMsg{wizard: vw, reqID: reqID, kind: "vf_verify", err: err}
		}
		client, err := newVoiceWizardVFClient(addr, cert, key)
		if err != nil {
			return voiceWizardResultMsg{wizard: vw, reqID: reqID, kind: "vf_verify", err: err}
		}
		defer client.Close()
		caps, err := client.Capabilities(ctx)
		if err != nil {
			var status voxfederaide.HTTPError
			if errors.As(err, &status) {
				status.Detail = ""
				err = status
			}
			return voiceWizardResultMsg{wizard: vw, reqID: reqID, kind: "vf_verify", err: fmt.Errorf(uiText("voice_key_verification_failed"), addr, err)}
		}
		if caps.Speech.Model == "" {
			return voiceWizardResultMsg{wizard: vw, reqID: reqID, kind: "vf_verify", err: fmt.Errorf(uiText("voice_key_not_a_gateway"), addr)}
		}
		if err := voiceAccountMismatch(account, caps.Account); err != nil {
			return voiceWizardResultMsg{wizard: vw, reqID: reqID, kind: "vf_verify", err: err}
		}
		gServer, gAccount, _ := vw.globalVFEndpoint()
		gAddr, _ := voxfederaide.ServerAddress(gServer)
		keyName := voxfederaide.TokenKey(addr)
		if addr != gAddr || (account != "" && account != gAccount) {
			probe := agentCopy
			probe.VoiceTTSEndpoint = addr
			probe.VoiceTTSAccount = account
			keyName = agentSpeechKey(probe, settings, team)
		}
		if err := keys.Set(keyName, key); err != nil {
			return voiceWizardResultMsg{wizard: vw, reqID: reqID, kind: "vf_verify", err: err}
		}
		return voiceWizardResultMsg{wizard: vw, reqID: reqID, kind: "vf_verify", text: addr}
	}
}

func (m *Model) startWizardVFDesign(vw *voiceWizard, directions string) tea.Cmd {
	vw.cancelAll()
	vw.reqID++
	reqID := vw.reqID
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	vw.cancel = cancel
	vw.busy = true
	vw.busyLabel = fmt.Sprintf(uiText("agent_voice_designing"), vw.voiceID, vw.agent.Name)
	vw.err = ""
	vw.status = ""
	server, cert, key := vw.vfServer, vw.vfCert, vw.vfKey
	sample := uiText("voice_sample")
	return func() tea.Msg {
		defer cancel()
		client, err := newVoiceWizardVFClient(server, cert, key)
		if err != nil {
			return voiceWizardResultMsg{wizard: vw, reqID: reqID, kind: "vf_design", err: err}
		}
		defer client.Close()
		audio, err := client.Design(ctx, sample, directions)
		return voiceWizardResultMsg{wizard: vw, reqID: reqID, kind: "vf_design", audio: audio, sample: sample, err: err}
	}
}

func (m *Model) startWizardVFPreview(vw *voiceWizard) tea.Cmd {
	if len(vw.draftAudio) == 0 {
		vw.err = uiText("vw_no_draft")
		return nil
	}
	vw.cancelAll()
	vw.reqID++
	reqID := vw.reqID
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	vw.playCancel = cancel
	vw.busy = true
	vw.busyLabel = fmt.Sprintf(uiText("agent_voice_previewing"), vw.agent.Name, vw.voiceID)
	vw.err = ""
	vw.status = ""
	audio := bytes.Clone(vw.draftAudio)
	return func() tea.Msg {
		defer cancel()
		err := playWAVAudio(ctx, bytes.NewReader(audio))
		return voiceWizardResultMsg{wizard: vw, reqID: reqID, kind: "vf_preview", err: err}
	}
}

func (m *Model) startWizardVFAccept(vw *voiceWizard) tea.Cmd {
	vw.cancelAll()
	vw.reqID++
	reqID := vw.reqID
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	vw.cancel = cancel
	vw.busy = true
	vw.busyLabel = fmt.Sprintf(uiText("agent_voice_saving"), vw.voiceID, vw.agent.Name)
	vw.err = ""
	vw.status = ""
	server, cert, key := vw.vfServer, vw.vfCert, vw.vfKey
	id, audio, sample := vw.voiceID, bytes.Clone(vw.draftAudio), vw.draftSample
	return func() tea.Msg {
		defer cancel()
		client, err := newVoiceWizardVFClient(server, cert, key)
		if err != nil {
			return voiceWizardResultMsg{wizard: vw, reqID: reqID, kind: "vf_accept", err: err}
		}
		defer client.Close()
		err = client.SaveVoice(ctx, id, audio, sample)
		return voiceWizardResultMsg{wizard: vw, reqID: reqID, kind: "vf_accept", err: err}
	}
}

func (m *Model) finishVoiceWizard(msg voiceWizardResultMsg) tea.Cmd {
	vw := m.voiceWizard
	if vw == nil || vw != msg.wizard {
		return nil
	}
	if msg.kind == "el_voices" {
		if msg.err == nil && len(msg.voices) > 0 {
			vw.elVoices = msg.voices
		}
		return nil
	}
	if msg.reqID != vw.reqID {
		return nil
	}
	if msg.kind != "clipboard" {
		vw.busy = false
		vw.busyLabel = ""
		vw.cancel = nil
		vw.playCancel = nil
	}
	if errors.Is(msg.err, context.Canceled) {
		return nil
	}
	switch msg.kind {
	case "clipboard":
		if msg.err != nil {
			vw.err = fmt.Sprintf(uiText("voice_operation_failed"), msg.err)
			return nil
		}
		if !validVoiceKey(msg.text) {
			if vw.step == vwStepELKey {
				vw.err = uiText("elevenlabs_clipboard_invalid")
			} else {
				vw.err = uiText("voice_clipboard_invalid")
			}
			return nil
		}
		vw.input.SetValue(msg.text)
		vw.input.CursorEnd()
		vw.err = ""
		vw.status = uiText("vw_clipboard_loaded")
	case "el_preview":
		if msg.err != nil {
			vw.err = fmt.Sprintf(uiText("voice_operation_failed"), msg.err)
			return nil
		}
		vw.elValidated = msg.text
		vw.err = ""
		vw.status = fmt.Sprintf(uiText("vw_el_validated"), msg.text)
	case "vf_verify":
		if msg.err != nil {
			vw.err = msg.err.Error()
			return nil
		}
		gServer, gAccount, gCert := vw.globalVFEndpoint()
		gAddr, _ := voxfederaide.ServerAddress(gServer)
		if msg.text == gAddr && (vw.vfAccount == "" || vw.vfAccount == gAccount) && (vw.vfCert == "" || vw.vfCert == gCert) {
			vw.agent.VoiceTTSEndpoint = ""
			vw.agent.VoiceTTSAccount = ""
			vw.agent.VoiceTTSCertificate = ""
		} else {
			vw.agent.VoiceTTSEndpoint = msg.text
			vw.agent.VoiceTTSAccount = vw.vfAccount
			vw.agent.VoiceTTSCertificate = vw.vfCert
		}
		return vw.goTo(vwStepVFDesign)
	case "vf_design":
		if msg.err != nil {
			vw.err = fmt.Sprintf(uiText("voice_operation_failed"), msg.err)
			return nil
		}
		vw.draftAudio = msg.audio
		vw.draftSample = msg.sample
		vw.previewed = false
		vw.previewOK = false
		vw.step = vwStepVFPreview
		return m.startWizardVFPreview(vw)
	case "vf_preview":
		vw.previewed = true
		if msg.err != nil {
			vw.previewOK = false
			vw.err = fmt.Sprintf(uiText("vw_preview_failed"), msg.err)
			return nil
		}
		vw.previewOK = true
		vw.status = fmt.Sprintf(uiText("vw_preview_done"), vw.voiceID)
	case "vf_accept":
		if msg.err != nil {
			vw.err = fmt.Sprintf(uiText("voice_operation_failed"), msg.err)
			return nil
		}
		vw.agent.VoxFederaide = vw.voiceID
		vw.draftAudio = nil
		return vw.goTo(vwStepAlwaysUse)
	}
	return nil
}

func (m *Model) renderVoiceWizard(w, h int) string {
	vw := m.voiceWizard
	if vw == nil {
		return ""
	}
	box, innerW := fullWidthDialog(m.sty.DialogBox, min(w, 74))
	vw.input.Width = max(1, innerW-4)
	vw.designInput.SetWidth(max(1, innerW-4))

	hdr := RenderGradient(fmt.Sprintf(uiText("vw_title"), vw.agent.Name), m.sty.Palette.Primary, m.sty.Palette.Secondary)
	var rows []string
	var hint, footer string

	switch vw.step {
	case vwStepProvider:
		rows = append(rows, m.sty.DialogTitle.Render(uiText("vw_step_provider")))
		opts := []string{
			uiText("vw_provider_vf"),
			uiText("vw_provider_el"),
		}
		for i, o := range opts {
			if i == vw.providerIdx {
				rows = append(rows, m.sty.PopupSelected.Render("› "+o))
			} else {
				rows = append(rows, "  "+o)
			}
		}
		footer = uiText("vw_keys_select")
	case vwStepELKey:
		rows = append(rows, m.sty.DialogTitle.Render(uiText("vw_step_el_key")))
		if vw.elKey != "" {
			hint = uiText("vw_key_prefilled")
		} else {
			hint = uiText("vw_el_key_hint")
		}
		rows = append(rows, vw.input.View())
		footer = uiText("vw_keys_el_key")
	case vwStepELVoice:
		rows = append(rows, m.sty.DialogTitle.Render(uiText("vw_step_el_voice")))
		hint = uiText("vw_el_voice_hint")
		rows = append(rows, vw.input.View())
		if len(vw.elVoices) > 0 {
			maxShow := min(6, len(vw.elVoices))
			start := min(max(0, vw.elVoiceIdx-maxShow/2), len(vw.elVoices)-maxShow)
			for i := start; i < start+maxShow; i++ {
				v := vw.elVoices[i]
				label := fmt.Sprintf("%s (%s)", v.Name, v.ID)
				if i == vw.elVoiceIdx {
					rows = append(rows, m.sty.PopupSelected.Render("› "+TruncateANSI(label, max(1, innerW-4), "…")))
				} else {
					rows = append(rows, "  "+TruncateANSI(label, max(1, innerW-4), "…"))
				}
			}
		}
		footer = uiText("vw_keys_el_voice")
	case vwStepVFServer:
		rows = append(rows, m.sty.DialogTitle.Render(uiText("vw_step_vf_server")))
		hint = uiText("vw_vf_server_hint")
		rows = append(rows, vw.input.View())
		footer = uiText("vw_keys_input")
	case vwStepVFAccount:
		rows = append(rows, m.sty.DialogTitle.Render(uiText("vw_step_vf_account")))
		hint = uiText("vw_vf_account_hint")
		rows = append(rows, vw.input.View())
		footer = uiText("vw_keys_input")
	case vwStepVFKey:
		rows = append(rows, m.sty.DialogTitle.Render(uiText("vw_step_vf_key")))
		switch vw.vfKeySource {
		case "global":
			hint = uiText("vw_vf_key_global")
		case "agent":
			hint = uiText("vw_vf_key_saved")
		default:
			hint = uiText("vw_vf_key_hint")
		}
		rows = append(rows, vw.input.View())
		footer = uiText("vw_keys_vf_key")
	case vwStepVFDesign:
		rows = append(rows, m.sty.DialogTitle.Render(fmt.Sprintf(uiText("vw_step_vf_design"), vw.agent.Name, vw.voiceID)))
		hint = uiText("vw_vf_design_hint")
		rows = append(rows, vw.designInput.View())
		footer = uiText("vw_keys_design")
	case vwStepVFPreview:
		rows = append(rows, m.sty.DialogTitle.Render(fmt.Sprintf(uiText("vw_step_vf_preview"), vw.voiceID, vw.agent.Name)))
		if !vw.previewed && !vw.busy {
			hint = uiText("vw_preview_required")
		}
		footer = uiText("vw_keys_preview")
	case vwStepAlwaysUse:
		rows = append(rows, m.sty.DialogTitle.Render(fmt.Sprintf(uiText("vw_step_always"), vw.agent.Name)))
		opts := []string{
			fmt.Sprintf(uiText("vw_always_yes"), vw.agent.Name),
			fmt.Sprintf(uiText("vw_always_no"), vw.agent.Name),
		}
		for i, o := range opts {
			if i == vw.alwaysIdx {
				rows = append(rows, m.sty.PopupSelected.Render("› "+o))
			} else {
				rows = append(rows, "  "+o)
			}
		}
		footer = uiText("vw_keys_save")
	}

	var parts []string
	parts = append(parts, hdr, m.sty.Divider.Render(strings.Repeat("─", innerW)))
	parts = append(parts, rows...)
	if hint != "" {
		parts = append(parts, m.sty.DialogHint.Width(innerW).Render(hint))
	}
	if vw.busy {
		frame := brailleFrames[vw.spinner%len(brailleFrames)]
		parts = append(parts, m.sty.ToolPending.Render(frame+" "+vw.busyLabel))
		footer = uiText("vw_keys_busy")
	}
	if vw.err != "" {
		parts = append(parts, m.sty.DialogErr.Width(innerW).Render(vw.err))
	}
	if vw.status != "" {
		parts = append(parts, m.sty.ToolSuccess.Width(innerW).Render(vw.status))
	}
	parts = append(parts, m.sty.Divider.Render(strings.Repeat("─", innerW)))
	parts = append(parts, m.sty.DialogHint.Width(innerW).Render(footer))
	_ = io.EOF
	return box.Render(strings.Join(parts, "\n"))
}
