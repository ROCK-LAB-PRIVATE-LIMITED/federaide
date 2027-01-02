package tui

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/atotto/clipboard"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/rock-lab/fedlite/internal/affect"
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/elevenlabs"
	"github.com/rock-lab/fedlite/internal/session"
	"github.com/rock-lab/fedlite/internal/voxfederaide"
)

type voiceReplyMsg struct {
	agent  config.AgentConfig
	text   string
	affect *affect.AffectSnapshot
}

func (h *Hooks) OnVoiceReply(agent config.AgentConfig, text string, snapshot *affect.AffectSnapshot) {
	if !iphoneMode.Load() {
		h.send(voiceReplyMsg{agent, text, snapshot})
	}
}

type voiceItem struct {
	id, agent, text string
	session         *session.SessionManager
	team            string
	background      bool
	vocalize        *config.AgentConfig
	affect          *affect.AffectSnapshot
	reply           *AIMsgItem
	paragraphs      *voiceParagraphQueue
}

type voicePlayback struct {
	session    *session.SessionManager
	team       string
	cancel     context.CancelFunc
	generation uint64
	agent      string
	color      string
	waiting    bool
	response   *AIMsgItem
	queue      []voiceItem
}

type voicePlaybackProgress struct {
	generation uint64
	waiting    bool
}

type voicePlaybackDone struct {
	generation uint64
	agent      string
	err        error
}

type voiceOutputMsg struct {
	text       string
	transcript bool
	preview    bool
	previewGen uint64
	list       bool
	newAccount bool
	err        error
}

var voiceID = regexp.MustCompile(`^(?:shared/)?[a-zA-Z0-9][a-zA-Z0-9._-]{0,79}$`)

func (m *Model) queueVoice(id, agent, text string) tea.Cmd {
	return m.enqueueVoice(id, agent, text, nil, nil)
}

func (m *Model) enqueueVoice(id, agent, text string, vocalize *config.AgentConfig, snapshot *affect.AffectSnapshot) tea.Cmd {
	return m.enqueueScopedVoice(m.orch.Sessions.Scope(), false, id, agent, text, vocalize, snapshot)
}

func (m *Model) enqueueScopedVoice(scope *session.SessionManager, background bool, id, agent, text string,
	vocalize *config.AgentConfig, snapshot *affect.AffectSnapshot) tea.Cmd {
	team := scope.TeamDir()
	if !scope.IsCurrent() || team != m.orch.Paths.TeamDir() {
		return nil
	}
	raw := m.orch.RedactChatText(text)
	text = voxfederaide.SpokenText(raw)
	if text == "" {
		return nil
	}
	if id == "" {
		id = "shared/" + voxfederaide.AgentVoiceID(agent)
	}
	agentConfig, _ := m.orch.Agents.GetAgent(agent)
	if agentConfig.VoiceProvider != elevenlabs.Provider && !voiceID.MatchString(id) {
		return m.showToast(toastWarn, fmt.Sprintf(uiText("voice_agent_missing"), agent))
	}
	item := voiceItem{id: id, agent: agent, text: text, vocalize: vocalize, affect: snapshot,
		session: scope, team: team, background: background}
	if agentConfig.VoiceTTSSentences {
		item.paragraphs = newVoiceParagraphQueue()
		item.paragraphs.push(voxfederaide.SpeechParagraphs(raw, true), true)
	}
	m.voice.queue = append(m.voice.queue, item)
	return m.nextVoicePlayback()
}

func (m *Model) backgroundVoice(scope *session.SessionManager, msg tea.Msg) tea.Cmd {
	var name, text string
	var snapshot *affect.AffectSnapshot
	var reply bool
	switch event := msg.(type) {
	case toolCallMsg:
		name, text = event.agent, fmt.Sprintf(uiText("background_tool_voice"), event.agent, PrettyToolName(event.toolName))
	case voiceReplyMsg:
		name, text, snapshot, reply = event.agent.Name, event.text, event.affect, true
	default:
		return nil
	}
	if m.orch == nil || scope == nil || iphoneMode.Load() || m.micTest || m.voicePreview || m.mic.phase == "hold" || m.mic.phase == "transcribing" ||
		scope.TeamDir() != m.orch.Paths.TeamDir() {
		return nil
	}
	agent, ok := m.orch.Agents.GetAgent(name)
	if !ok || !agentVoiceEnabled(agent, config.LoadGlobalSettings()) {
		return nil
	}
	var vocalize *config.AgentConfig
	if reply {
		vocalize = &agent
	}
	return m.enqueueScopedVoice(scope, true, agent.VoxFederaide, agent.Name, text, vocalize, snapshot)
}

func (m *Model) readback() tea.Cmd {
	if iphoneMode.Load() {
		return m.showToast(toastWarn, uiText("voice_iphone_unavailable"))
	}
	for i := len(m.items) - 1; i >= 0; i-- {
		reply, ok := m.items[i].(*AIMsgItem)
		if !ok || reply.Streaming || strings.TrimSpace(reply.Content) == "" {
			continue
		}
		agent, _ := m.orch.Agents.GetAgent(reply.AgentName)
		if voxfederaide.SpokenText(reply.Content) == "" {
			break
		}
		return m.queueVoice(agent.VoxFederaide, reply.AgentName, reply.Content)
	}
	return m.showToast(toastWarn, uiText("voice_no_readback"))
}

func (m *Model) stopVoice() {
	if m.voice.cancel != nil {
		m.voice.cancel()
	}
	if m.voicePreviewCancel != nil {
		m.voicePreviewCancel()
		m.voicePreviewCancel = nil
	}
	m.voicePreview = false
	m.voicePreviewGen++
	m.setVoiceWaiting(false)
	m.voice = voicePlayback{generation: m.voice.generation + 1}
}

func (m *Model) cancelStaleVoice() {
	if m.voice.cancel != nil && m.voice.session != nil &&
		(!m.voice.session.IsCurrent() || m.voice.team != m.orch.Paths.TeamDir()) {
		// Let the old playback report completion before starting the next item.
		m.voice.cancel()
	}
}

func (m *Model) setVoiceWaiting(waiting bool) {
	m.voice.waiting = waiting
	if item := m.voice.response; item != nil {
		item.speechWaitMark = ""
		if waiting {
			item.speechWaitMark = brailleFrames[m.voiceWaitSpinner]
		}
		if m.chatViewport != nil {
			m.chatViewport.dirty = true
		}
	}
}

func (m *Model) voiceResponse(item voiceItem) *AIMsgItem {
	if item.reply != nil {
		return item.reply
	}
	if item.background {
		return nil
	}
	for i := len(m.items) - 1; i >= 0; i-- {
		msg, ok := m.items[i].(*AIMsgItem)
		if ok && strings.EqualFold(msg.AgentName, item.agent) && voxfederaide.SpokenText(msg.Content) == item.text {
			return msg
		}
	}
	return nil
}

func (m *Model) nextVoicePlayback() tea.Cmd {
	if m.voice.cancel != nil || len(m.voice.queue) == 0 {
		return nil
	}
	team := m.orch.Paths.TeamDir()
	item, valid := m.voice.takeNext(team)
	if !valid {
		return nil
	}
	if m.mic.phase == "hotword" || m.mic.phase == "connecting" {
		m.stopMic()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
	m.voice.cancel = cancel
	m.voice.session, m.voice.team = item.session, item.team
	m.voice.agent = item.agent
	m.voice.generation++
	m.voice.response = m.voiceResponse(item)
	agent, ok := m.orch.Agents.GetAgent(item.agent)
	if item.vocalize != nil {
		agent = *item.vocalize
	}
	if ok {
		m.voice.color = agent.Color
	}
	m.setVoiceWaiting(true)
	keys, generation, modelClient, pacer := m.orch.Keystore, m.voice.generation, m.orch.LLMClient, m.orch.Pacer
	hooks := m.hooks
	paths, agents, voiceSession := m.orch.Paths.Snapshot(), m.orch.Agents, item.session
	settings := config.LoadGlobalSettings()
	guidance := settings.VoxFederaideGuidance
	if agent.VoiceTTSGuidance != nil {
		guidance = *agent.VoiceTTSGuidance
	}
	return func() tea.Msg {
		result := voicePlaybackDone{generation: generation, agent: item.agent}
		if guidance && item.reply != nil && voiceSession != nil && voiceSession.IsCurrent() {
			item.affect = affect.GetAffectSnapshot(paths, agent, "", voiceSession.IsNoMemory(),
				voiceSession.CurrentSessionID(), "", agents.AllAgents())
		}
		if agent.VoiceProvider == elevenlabs.Provider {
			key, err := elevenLabsSpeechKey(keys, agent, settings, team)
			if err == nil {
				err = playElevenLabs(ctx, key, agent, item, guidance, func(waiting bool) {
					hooks.send(voicePlaybackProgress{generation, waiting})
				})
			}
			if errors.Is(err, config.ErrSecretNotFound) || errors.Is(err, elevenlabs.ErrKey) {
				err = errors.New(uiText("elevenlabs_key_needed"))
				if agent.VoiceTTSEndpoint != "" && agent.VoiceTTSEndpoint != elevenlabs.DefaultEndpoint {
					err = fmt.Errorf(uiText("agent_tts_key_needed"), agent.Name, agent.VoiceTTSEndpoint)
				}
			}
			result.err = err
			return result
		}
		client, err := openAgentVoiceClient(ctx, agent, settings, keys, team)
		if err == nil {
			defer client.Close()
			directions := ""
			if guidance && item.vocalize != nil {
				check, stop := context.WithTimeout(ctx, 5*time.Second)
				caps, err := client.Capabilities(check)
				stop()
				if err == nil && caps.Speech.Directions && caps.Speech.Model == "voxcpm2" {
					directions = voxfederaide.Vocalisation(ctx, modelClient, pacer, *item.vocalize, item.text, item.affect)
				}
			}
			waiting := func(on bool) { hooks.send(voicePlaybackProgress{generation, on}) }
			if item.paragraphs != nil {
				err = playVoiceParagraphs(ctx, item.paragraphs, func(ctx context.Context, text string) ([]byte, error) {
					speech := voxfederaide.Speech{Input: text, Voice: item.id, Instructions: directions}
					audio, err := client.Synthesize(ctx, speech)
					if errors.Is(err, voxfederaide.ErrGuidanceUnavailable) {
						directions, speech.Instructions = "", ""
						return client.Synthesize(ctx, speech)
					}
					return audio, err
				}, func(audio io.Reader) error { return voxfederaide.Play(ctx, audio) }, waiting)
			} else {
				speech := voxfederaide.Speech{Input: item.text, Voice: item.id, Instructions: directions}
				onAudio := func() { waiting(false) }
				err = client.SpeakWithProgress(ctx, speech, onAudio)
				if errors.Is(err, voxfederaide.ErrGuidanceUnavailable) {
					speech.Instructions = ""
					err = client.SpeakWithProgress(ctx, speech, onAudio)
				}
			}
		}
		result.err = err
		return result
	}
}

func (v *voicePlayback) takeNext(team string) (voiceItem, bool) {
	for len(v.queue) > 0 {
		item := v.queue[0]
		v.queue[0] = voiceItem{}
		v.queue = v.queue[1:]
		if item.team == team && item.session != nil && item.session.IsCurrent() {
			return item, true
		}
	}
	return voiceItem{}, false
}

func playElevenLabs(ctx context.Context, key string, agent config.AgentConfig, item voiceItem, guidance bool, waiting func(bool)) error {
	client, err := elevenlabs.NewClientAt(key, agent.VoiceTTSEndpoint)
	if err != nil {
		return err
	}
	selected, err := client.ResolveVoice(ctx, agent.ElevenLabsVoice, agent.Pronouns)
	if err != nil {
		return err
	}
	speed := 1.0
	if item.affect != nil && guidance {
		speed = elevenlabs.MoodSpeed(item.affect.Label)
	}
	if item.paragraphs != nil {
		return playVoiceParagraphs(ctx, item.paragraphs, func(ctx context.Context, text string) ([]byte, error) {
			return client.Synthesize(ctx, text, selected, agent.ElevenLabsSpeechModel, speed)
		}, func(audio io.Reader) error { return voxfederaide.PlayMP3(ctx, audio) }, waiting)
	}
	waiting(true)
	audio, err := client.Synthesize(ctx, item.text, selected, agent.ElevenLabsSpeechModel, speed)
	if err != nil {
		return err
	}
	waiting(false)
	return voxfederaide.PlayMP3(ctx, bytes.NewReader(audio))
}

func (m *Model) finishVoicePlayback(msg voicePlaybackDone) tea.Cmd {
	if msg.generation != m.voice.generation {
		return nil
	}
	if m.voice.cancel != nil {
		m.voice.cancel()
		m.voice.cancel = nil
		m.voice.agent = ""
	}
	m.setVoiceWaiting(false)
	m.voice.response = nil
	m.voice.session, m.voice.team = nil, ""
	m.voice.color = ""
	if msg.err != nil && !errors.Is(msg.err, context.Canceled) {
		m.appendLog(uiText("voice"), fmt.Sprintf(uiText("voice_playback_failed"), msg.agent, msg.err))
		m.syncLayout()
	}
	return m.nextVoicePlayback()
}

func voiceServer(gs config.GlobalSettings) string {
	if gs.VoxFederaideServer == "" {
		return voxfederaide.DefaultServer
	}
	return gs.VoxFederaideServer
}

func openVoiceClient(ctx context.Context, gs config.GlobalSettings, ks *config.Keystore) (*voxfederaide.Client, error) {
	return openVoiceClientWithKey(ctx, gs, ks, "")
}

func sttSettings(gs config.GlobalSettings) config.GlobalSettings {
	if endpoint := gs.STTEndpoint; endpoint != nil {
		gs.VoxFederaideServer, gs.VoxFederaideAccount, gs.VoxFederaideCertificate = endpoint.Server, endpoint.Account, endpoint.Certificate
	}
	return gs
}

func openSTTClient(ctx context.Context, gs config.GlobalSettings, keys *config.Keystore) (*voxfederaide.Client, error) {
	client, err := openVoiceClientWithKey(ctx, gs, keys, "stt_"+voxfederaide.TokenKey(voiceServer(gs)))
	if errors.Is(err, config.ErrSecretNotFound) {
		return openVoiceClient(ctx, gs, keys)
	}
	return client, err
}

func teamElevenLabsKey(keys *config.Keystore, team string) (string, error) {
	keyName := elevenlabs.KeyName(config.TeamStorageDir(team))
	key, err := keys.Get(keyName)
	if errors.Is(err, config.ErrSecretNotFound) {
		return keys.Get("stt_" + keyName)
	}
	return key, err
}

func elevenLabsSpeechKey(keys *config.Keystore, agent config.AgentConfig, settings config.GlobalSettings, team string) (string, error) {
	if agent.VoiceTTSEndpoint != "" {
		key, err := keys.Get(agentSpeechKey(agent, settings, team))
		if !errors.Is(err, config.ErrSecretNotFound) || agent.VoiceTTSEndpoint != elevenlabs.DefaultEndpoint {
			return key, err
		}
	}
	return teamElevenLabsKey(keys, team)
}

func agentSpeechKey(agent config.AgentConfig, settings config.GlobalSettings, team string) string {
	if agent.VoiceTTSEndpoint != "" {
		scope := strings.Join([]string{team, agent.VoiceProvider, agent.VoiceTTSEndpoint, agent.VoiceTTSAccount}, "\x00")
		return fmt.Sprintf("agent_tts_%x", sha256.Sum256([]byte(scope)))
	}
	if agent.VoiceProvider == elevenlabs.Provider {
		return elevenlabs.KeyName(config.TeamStorageDir(team))
	}
	return voxfederaide.TokenKey(voiceServer(settings))
}

func agentVoxFederaideEndpoint(agent config.AgentConfig, settings config.GlobalSettings) config.GlobalSettings {
	if agent.VoiceTTSEndpoint != "" && agent.VoiceProvider != elevenlabs.Provider {
		settings.VoxFederaideServer = agent.VoiceTTSEndpoint
		settings.VoxFederaideAccount = agent.VoiceTTSAccount
		settings.VoxFederaideCertificate = agent.VoiceTTSCertificate
	}
	return settings
}

func openAgentVoiceClient(ctx context.Context, agent config.AgentConfig, gs config.GlobalSettings, keys *config.Keystore, team string) (*voxfederaide.Client, error) {
	if agent.VoiceTTSEndpoint == "" || agent.VoiceProvider == elevenlabs.Provider {
		return openVoiceClient(ctx, gs, keys)
	}
	keyName := agentSpeechKey(agent, gs, team)
	endpointSettings := agentVoxFederaideEndpoint(agent, gs)
	client, err := openVoiceClientWithKey(ctx, endpointSettings, keys, keyName)
	if errors.Is(err, config.ErrSecretNotFound) {
		globalAddr, gErr := voxfederaide.ServerAddress(voiceServer(gs))
		agentAddr, aErr := voxfederaide.ServerAddress(agent.VoiceTTSEndpoint)
		if gErr == nil && aErr == nil && globalAddr == agentAddr &&
			(agent.VoiceTTSAccount == "" || agent.VoiceTTSAccount == gs.VoxFederaideAccount) {
			if c, fErr := openVoiceClientWithKey(ctx, endpointSettings, keys, voxfederaide.TokenKey(globalAddr)); fErr == nil {
				return c, nil
			}
		}
		return nil, fmt.Errorf(uiText("agent_tts_key_needed"), agent.Name, agent.VoiceTTSEndpoint)
	}
	return client, err
}

func openVoiceClientWithKey(ctx context.Context, gs config.GlobalSettings, ks *config.Keystore, keyName string) (*voxfederaide.Client, error) {
	address, err := voxfederaide.ServerAddress(voiceServer(gs))
	if err != nil {
		return nil, err
	}
	defaultKey := keyName == ""
	if defaultKey {
		keyName = voxfederaide.TokenKey(address)
	}
	token, err := ks.Get(keyName)
	if defaultKey && errors.Is(err, config.ErrSecretNotFound) {
		return nil, fmt.Errorf(uiText("voice_key_needed_for"), address)
	}
	if err != nil {
		return nil, err
	}
	client, err := voxfederaide.NewClient(address, gs.VoxFederaideCertificate, token)
	if err != nil || gs.VoxFederaideAccount == "" {
		return client, err
	}
	check, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	caps, err := client.Capabilities(check)
	if err == nil {
		err = voiceAccountMismatch(gs.VoxFederaideAccount, caps.Account)
	}
	if err != nil {
		client.Close()
		return nil, err
	}
	return client, nil
}

func voiceAccountMismatch(expected, actual string) error {
	if expected != "" && expected != actual {
		return fmt.Errorf(uiText("voice_account_mismatch"), expected)
	}
	return nil
}

func voiceCommandNode(saved config.GlobalSettings) cmdNode {
	gs := sttSettings(saved)
	if gs.VoxFederaideMicDevice == "" {
		gs.VoxFederaideMicDevice = "default"
	}
	vad := make([]cmdNode, 0, len(defaultVoiceVAD))
	for _, key := range []string{"energy", "silence", "preroll", "minimum"} {
		vad = append(vad, cmdNode{Name: key, Desc: fmt.Sprintf(uiText("current_s"), fmt.Sprint(micVAD(gs, key))), NeedsArg: true})
	}
	provider := speechProviderName(gs.VoiceSTTProvider)
	providers := voiceProviderOptions()
	markCurrent(providers, provider)
	toggle := func(name, description, off string, enabled bool) cmdNode {
		options := settingBoolOptions(description, off)
		markCurrent(options, settingBoolText(enabled))
		return cmdNode{Name: name, Desc: currentDesc(description, settingBoolText(enabled)), NeedsArg: true, Children: options}
	}
	return cmdNode{Name: "/voice", Desc: uiText("voice_description"), AutoGo: true, Children: []cmdNode{
		{Name: "server", Desc: currentDesc(uiText("voice_server_description"), endpointLabel(voiceServer(gs))), NeedsArg: true},
		{Name: "account", Desc: currentDesc(uiText("voice_account_description"), credentialStatus(gs.VoxFederaideAccount != "")), NeedsArg: true},
		{Name: "cert", Desc: currentDesc(uiText("voice_cert_description"), credentialStatus(gs.VoxFederaideCertificate != "")), NeedsArg: true},
		{Name: "key", Desc: uiText("voice_key_description"), AutoGo: true},
		{Name: "elevenlabs-key", Desc: uiText("elevenlabs_key_description"), AutoGo: true},
		{Name: "stt-provider", Desc: currentDesc(uiText("voice_stt_provider"), provider), NeedsArg: true, Children: providers},
		{Name: "models", Desc: uiText("voice_models_description"), AutoGo: true},
		{Name: "model", Desc: currentDesc(uiText("voice_stt_description"), microphoneModel(gs)), NeedsArg: true},
		toggle("stt", uiText("voice_stt_toggle"), uiText("voice_stt_off"), gs.VoxFederaideSTTEnabled),
		toggle("hotword", uiText("voice_hotword_toggle"), uiText("voice_hotword_off"), gs.VoxFederaideHotword),
		toggle("send", uiText("voice_send_toggle"), uiText("voice_send_off"), gs.VoxFederaideSend),
		{Name: "mic", Desc: currentDesc(uiText("voice_device_option"), gs.VoxFederaideMicDevice), NeedsArg: true},
		{Name: "triggers", Desc: uiText("voice_triggers_option"), AutoGo: true},
		{Name: "vad", Desc: uiText("voice_vad_option"), NeedsArg: true, Children: vad},
		{Name: "transcribe", Desc: uiText("voice_transcribe_description"), NeedsArg: true},
		{Name: "stop", Desc: uiText("voice_stop_mic"), AutoGo: true},
	}}
}

func (m *Model) handleVoiceCommand(args []string) tea.Cmd {
	if iphoneMode.Load() {
		return m.showToast(toastWarn, uiText("voice_iphone_unavailable"))
	}
	saved := config.LoadGlobalSettings()
	gs := sttSettings(saved)
	if len(args) == 0 {
		if gs.VoiceSTTProvider == elevenlabs.Provider {
			m.appendLog(uiText("voice"), fmt.Sprintf(uiText("voice_setup_elevenlabs"), settingBoolText(gs.VoxFederaideSTTEnabled), microphoneModel(gs)))
		} else {
			m.appendLog(uiText("voice"), fmt.Sprintf(uiText("voice_setup_summary"), voiceServer(gs),
				settingBoolText(gs.VoxFederaideSTTEnabled), settingBoolText(gs.VoxFederaideHotword), microphoneModel(gs)))
			if gs.VoxFederaideAccount != "" {
				m.appendLog(uiText("voice"), fmt.Sprintf(uiText("voice_account_current"), gs.VoxFederaideAccount))
			}
		}
		agent := m.orch.ActiveAgent()
		if agent.Name != "" {
			m.appendLog(uiText("voice"), fmt.Sprintf(uiText("voice_tts_current_provider"), agent.Name, speechProviderName(agent.VoiceProvider),
				settingBoolText(agentVoiceEnabled(agent, saved))))
		}
		m.appendLog(uiText("voice"), uiText("voice_setup_usage"))
		m.syncLayout()
		return nil
	}
	save := func() tea.Cmd {
		gs.STTEndpoint = &config.SpeechEndpoint{Server: gs.VoxFederaideServer, Account: gs.VoxFederaideAccount, Certificate: gs.VoxFederaideCertificate}
		gs.VoxFederaideServer, gs.VoxFederaideAccount, gs.VoxFederaideCertificate = saved.VoxFederaideServer, saved.VoxFederaideAccount, saved.VoxFederaideCertificate
		return m.saveVoiceSettings(gs)
	}
	arg := strings.Trim(strings.Join(args[1:], " "), "\"'")
	operation := strings.ToLower(args[0])
	switch operation {
	case "stt-provider":
		if arg == "voxfederaide" || arg == elevenlabs.Provider {
			gs.VoiceSTTProvider = arg
			return save()
		}
	case "stt", "hotword", "send":
		if value, ok := parseBoolFlag(arg); ok {
			switch operation {
			case "stt":
				gs.VoxFederaideSTTEnabled = value
			case "hotword":
				if value && gs.VoiceSTTProvider == elevenlabs.Provider {
					return m.showToast(toastInfo, uiText("voice_elevenlabs_hold_only"))
				}
				gs.VoxFederaideHotword = value
			case "send":
				gs.VoxFederaideSend = value
			}
			return save()
		}
	case "stop":
		m.micTest = false
		m.mic.paused = true
		m.stopMic()
		m.syncLayout()
		return nil
	case "server":
		if arg != "" {
			address, err := voxfederaide.UserServerAddress(arg)
			if err != nil {
				return m.showToast(toastError, fmt.Sprintf(uiText("voice_operation_failed"), err))
			}
			gs.VoxFederaideServer = address
			return save()
		}
	case "account":
		if voxfederaide.ValidIdentifier(arg) {
			gs.VoxFederaideAccount = arg
			return save()
		}
	case "cert":
		if arg != "" {
			if arg == "default" {
				gs.VoxFederaideCertificate = ""
			} else {
				gs.VoxFederaideCertificate = config.ExpandPath(arg)
			}
			return save()
		}
	case "key", "elevenlabs-key":
		if len(args) == 1 || operation == "key" && len(args) == 2 {
			keys := m.orch.Keystore
			keyName := elevenlabs.KeyName(config.TeamStorageDir(m.orch.Paths.TeamDir()))
			return m.voiceCommand(func(ctx context.Context) voiceOutputMsg {
				key := strings.Join(args[1:], " ")
				if key == "" {
					var err error
					key, err = clipboard.ReadAll()
					if err != nil {
						return voiceOutputMsg{err: err}
					}
				}
				key = strings.TrimSpace(key)
				if len(key) == 0 || len(key) > 256 || strings.ContainsFunc(key, func(r rune) bool { return r < 33 || r > 126 }) {
					if operation == "elevenlabs-key" {
						return voiceOutputMsg{err: errors.New(uiText("elevenlabs_clipboard_invalid"))}
					}
					return voiceOutputMsg{err: errors.New(uiText("voice_clipboard_invalid"))}
				}
				if operation == "elevenlabs-key" {
					return voiceOutputMsg{text: uiText("elevenlabs_key_saved"), err: keys.Set(keyName, key)}
				}
				message, err := verifyAndSaveVoiceKeyAs(ctx, gs, keys, key, "stt_"+voxfederaide.TokenKey(voiceServer(gs)))
				return voiceOutputMsg{text: message, newAccount: err == nil, err: err}
			})
		}
	case "mic":
		if arg == "default" {
			arg = ""
		}
		gs.VoxFederaideMicDevice = arg
		return save()
	case "triggers":
		if arg == "" {
			return m.openVoiceTriggers(gs)
		}
		if category, words, found := strings.Cut(arg, " "); found && defaultVoiceTriggers[category] != "" && len(words) <= 400 {
			if gs.VoxFederaideTriggers == nil {
				gs.VoxFederaideTriggers = make(map[string]string)
			}
			gs.VoxFederaideTriggers[category] = strings.ToUpper(strings.TrimSpace(words))
			return save()
		}
	case "vad":
		if key, value, found := strings.Cut(arg, " "); found && setVoiceVAD(&gs, key, value) {
			return save()
		}
	case "model":
		if arg != "" && len(args) == 2 {
			if gs.VoiceSTTProvider == elevenlabs.Provider {
				gs.ElevenLabsSTTModel = arg
			} else {
				gs.VoxFederaideSTTModel = arg
			}
			return save()
		}
	case "models":
		if gs.VoiceSTTProvider == elevenlabs.Provider {
			return m.showToast(toastInfo, fmt.Sprintf(uiText("voice_elevenlabs_model"), microphoneModel(gs)))
		}
		return m.listVoiceOptions(gs, false)
	case "transcribe":
		if arg != "" {
			keys := m.orch.Keystore
			path := config.ExpandPath(arg)
			team := m.orch.Paths.TeamDir()
			return m.voiceCommand(func(ctx context.Context) voiceOutputMsg {
				if gs.VoiceSTTProvider == elevenlabs.Provider {
					file, err := os.Open(path)
					if err != nil {
						return voiceOutputMsg{err: err}
					}
					defer file.Close()
					const limit = 16 << 20
					info, err := file.Stat()
					if err != nil || !info.Mode().IsRegular() || info.Size() > limit {
						return voiceOutputMsg{err: errors.New(uiText("voice_audio_limit"))}
					}
					audio, err := io.ReadAll(io.LimitReader(file, limit+1))
					if err != nil || len(audio) > limit {
						return voiceOutputMsg{err: errors.New(uiText("voice_audio_limit"))}
					}
					text, err := transcribeElevenLabs(ctx, gs, keys, team, audio)
					return voiceOutputMsg{text: text, transcript: true, err: err}
				}
				client, err := openSTTClient(ctx, gs, keys)
				if err != nil {
					return voiceOutputMsg{err: err}
				}
				defer client.Close()
				text, err := client.Transcribe(ctx, microphoneModel(gs), "auto", path)
				return voiceOutputMsg{text: text, transcript: true, err: err}
			})
		}
	}
	return m.showToast(toastWarn, uiText("voice_setup_usage"))
}

func (m *Model) saveVoiceSettings(gs config.GlobalSettings) tea.Cmd {
	if err := config.SaveGlobalSettings(gs); err != nil {
		return m.showToast(toastError, fmt.Sprintf(uiText("voice_operation_failed"), err))
	}
	m.micTest = false
	m.mic.paused = false
	m.stopMic()
	m.syncLayout()
	return tea.Batch(m.showToast(toastSuccess, uiText("voice_settings_saved")), m.maybeWakeword())
}

func verifyAndSaveVoiceKeyAs(ctx context.Context, gs config.GlobalSettings, keys *config.Keystore, key, keyName string) (string, error) {
	address, err := voxfederaide.ServerAddress(voiceServer(gs))
	if err != nil {
		return "", err
	}
	client, err := voxfederaide.NewClient(address, gs.VoxFederaideCertificate, key)
	if err != nil {
		return "", err
	}
	defer client.Close()
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	caps, err := client.Capabilities(ctx)
	if err != nil {
		var status voxfederaide.HTTPError
		if errors.As(err, &status) {
			status.Detail = ""
			err = status
		}
		return "", fmt.Errorf(uiText("voice_key_verification_failed"), address, err)
	}
	if caps.Speech.Model == "" {
		return "", fmt.Errorf(uiText("voice_key_not_a_gateway"), address)
	}
	if err := voiceAccountMismatch(gs.VoxFederaideAccount, caps.Account); err != nil {
		return "", err
	}
	if keyName == "" {
		keyName = voxfederaide.TokenKey(address)
	}
	if err := keys.Set(keyName, key); err != nil {
		return "", err
	}
	if caps.Account != "" {
		return fmt.Sprintf(uiText("voice_key_verified_account"), caps.Account, address), nil
	}
	return fmt.Sprintf(uiText("voice_key_verified"), address), nil
}

func (m *Model) listVoiceOptions(gs config.GlobalSettings, voices bool) tea.Cmd {
	keys := m.orch.Keystore
	return m.listVoiceOptionsWith(func(ctx context.Context) (*voxfederaide.Client, error) {
		return openSTTClient(ctx, gs, keys)
	}, voices)
}

func (m *Model) listVoiceOptionsWith(open func(context.Context) (*voxfederaide.Client, error), voices bool) tea.Cmd {
	return m.voiceCommand(func(ctx context.Context) voiceOutputMsg {
		client, err := open(ctx)
		if err != nil {
			return voiceOutputMsg{list: true, err: err}
		}
		defer client.Close()
		caps, err := client.Capabilities(ctx)
		if err != nil {
			return voiceOutputMsg{list: true, err: err}
		}
		if voices {
			return voiceOutputMsg{list: true, text: strings.Join(caps.Voices, "\n")}
		}
		var models []string
		for _, option := range append(caps.Transcription, caps.Wakeword...) {
			if option.Available {
				models = append(models, option.ID+"  "+option.Name)
			}
		}
		return voiceOutputMsg{list: true, text: strings.Join(models, "\n")}
	})
}

func (m *Model) scopedVoiceTask(fn func(context.Context) tea.Msg) tea.Cmd {
	sm := m.orch.Sessions.Scope()
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		return sessionHookMsg{session: sm, msg: fn(ctx)}
	}
}

func (m *Model) voiceCommand(fn func(context.Context) voiceOutputMsg) tea.Cmd {
	return m.scopedVoiceTask(func(ctx context.Context) tea.Msg { return fn(ctx) })
}

func (m *Model) finishVoiceOutput(msg voiceOutputMsg) tea.Cmd {
	if msg.preview {
		if msg.previewGen != 0 && msg.previewGen != m.voicePreviewGen {
			return nil
		}
		m.voicePreview = false
		m.voicePreviewCancel = nil
	}
	if msg.newAccount {
		m.mic.paused = false
		m.stopMic()
	}
	if msg.err != nil {
		return m.showToast(toastError, fmt.Sprintf(uiText("voice_operation_failed"), msg.err))
	}
	if strings.TrimSpace(msg.text) == "" {
		return m.showToast(toastInfo, uiText("voice_empty"))
	}
	if msg.transcript && m.mode == modeChat && m.overlay == overlayNone {
		m.insertPastedBlock(msg.text)
		return nil
	}
	m.appendLog(uiText("voice"), msg.text)
	m.syncLayout()
	if msg.newAccount {
		return m.maybeWakeword()
	}
	return nil
}
