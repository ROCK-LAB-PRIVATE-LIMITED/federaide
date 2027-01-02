package tui

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/atotto/clipboard"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/elevenlabs"
	"github.com/rock-lab/fedlite/internal/voxfederaide"
)

type agentVoiceDraft struct {
	agent, id, sample string
	audio             []byte
	request           uint64
	team              string
	designing         bool
	accepting         bool
	cancel            context.CancelFunc
}

type agentVoiceDraftMsg struct {
	draft agentVoiceDraft
	err   error
}

type agentVoiceAcceptMsg struct {
	agentVoiceDraft
	err error
}

func voiceDraftKey(agent string) string {
	return strings.ToLower(strings.TrimSpace(agent))
}

func (m *Model) getVoiceDraft(agent string) *agentVoiceDraft {
	if m.voiceDrafts == nil {
		return nil
	}
	return m.voiceDrafts[voiceDraftKey(agent)]
}

func (m *Model) setVoiceDraft(d *agentVoiceDraft) {
	if m.voiceDrafts == nil {
		m.voiceDrafts = make(map[string]*agentVoiceDraft)
	}
	m.voiceDraftTeam = d.team
	m.voiceDrafts[voiceDraftKey(d.agent)] = d
	m.voiceDraft = *d
}

func (m *Model) clearVoiceDraft(agent string) {
	if m.voiceDrafts != nil {
		if old := m.voiceDrafts[voiceDraftKey(agent)]; old != nil && old.cancel != nil {
			old.cancel()
		}
		delete(m.voiceDrafts, voiceDraftKey(agent))
	}
	if strings.EqualFold(m.voiceDraft.agent, agent) {
		m.voiceDraft = agentVoiceDraft{}
	}
}

func (m *Model) clearAllVoiceDrafts() {
	for k, d := range m.voiceDrafts {
		if d != nil && d.cancel != nil {
			d.cancel()
		}
		delete(m.voiceDrafts, k)
	}
	m.voiceDrafts = nil
	m.voiceDraft = agentVoiceDraft{}
	m.voiceDraftTeam = ""
}

func (m *Model) hasVoiceTask() bool {
	if m.voiceListLoading {
		return true
	}
	for _, d := range m.voiceDrafts {
		if d != nil && (d.designing || d.accepting) {
			return true
		}
	}
	return false
}

func (m *Model) voiceTaskHeading(width int) string {
	for _, d := range m.voiceDrafts {
		if d == nil {
			continue
		}
		if d.designing {
			label := fmt.Sprintf(uiText("agent_voice_designing"), d.id, d.agent)
			return m.sty.DialogTitle.Render(TruncateANSI(brailleFrames[m.voiceWaitSpinner]+" "+label, width, "…"))
		}
		if d.accepting {
			label := fmt.Sprintf(uiText("agent_voice_saving"), d.id, d.agent)
			return m.sty.DialogTitle.Render(TruncateANSI(brailleFrames[m.voiceWaitSpinner]+" "+label, width, "…"))
		}
	}
	if m.voiceListLoading {
		return m.sty.DialogTitle.Render(TruncateANSI(brailleFrames[m.voiceWaitSpinner]+" "+uiText("agent_voice_loading"), width, "…"))
	}
	return ""
}

// parseVoiceDesignArgs defaults the voice ID to voxfederaide.AgentVoiceID(agentName)
// so natural-language descriptions never hijack the first word as the ID.
// Power users may pass an explicit leading id=<custom_id>.
func parseVoiceDesignArgs(agentName, raw string) (id, directions string, err error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", "", errors.New(uiText("agent_voice_design_empty"))
	}
	id = voxfederaide.AgentVoiceID(agentName)
	directions = trimmed
	if first, rest, ok := strings.Cut(trimmed, " "); ok && strings.HasPrefix(strings.ToLower(first), "id=") {
		custom := strings.TrimSpace(first[3:])
		if custom == "" || !voiceID.MatchString(custom) || strings.Contains(custom, "/") {
			return "", "", errors.New(uiText("agent_voice_design_bad_id"))
		}
		directions = strings.TrimSpace(rest)
		if directions == "" {
			return "", "", errors.New(uiText("agent_voice_design_empty_after_id"))
		}
		id = custom
	}
	return id, directions, nil
}

func agentVoiceEnabled(agent config.AgentConfig, settings config.GlobalSettings) bool {
	if agent.VoxFederaideTTS != nil {
		return *agent.VoxFederaideTTS
	}
	return settings.VoxFederaideEnabled
}

func agentVoiceNode(ag config.AgentConfig, gs config.GlobalSettings) cmdNode {
	enabled := settingBoolText(agentVoiceEnabled(ag, gs))
	provider := speechProviderName(ag.VoiceProvider)
	endpoint := agentVoxFederaideEndpoint(ag, gs)
	server, voice, model := voiceServer(endpoint), ag.VoxFederaide, ""
	serverLabel := endpointLabel(server)
	if ag.VoiceTTSEndpoint == "" && ag.VoiceProvider != elevenlabs.Provider {
		serverLabel = fmt.Sprintf(uiText("agent_voice_server_global"), serverLabel)
	}
	if ag.VoiceProvider == elevenlabs.Provider {
		server, voice, model = ag.VoiceTTSEndpoint, ag.ElevenLabsVoice, ag.ElevenLabsSpeechModel
		if server == "" {
			server = elevenlabs.DefaultEndpoint
		}
		if voice == "" {
			voice = "default"
		}
		if model == "" {
			model = elevenlabs.DefaultSpeechModel
		}
		serverLabel = endpointLabel(server)
		endpoint.VoxFederaideAccount, endpoint.VoxFederaideCertificate = ag.VoiceTTSAccount, ag.VoiceTTSCertificate
	}
	guidance := "default"
	if ag.VoiceTTSGuidance != nil {
		guidance = settingBoolText(*ag.VoiceTTSGuidance)
	}
	chunk := "whole"
	if ag.VoiceTTSSentences {
		chunk = "paragraph"
	}
	providers := voiceProviderOptions()
	markCurrent(providers, provider)
	options := settingBoolOptions(uiText("agent_voice_yes"), uiText("agent_voice_no"))
	markCurrent(options, enabled)
	return cmdNode{Name: "voice", Desc: currentDesc(uiText("agent_voice_settings"), enabled), NeedsArg: true, Children: append(
		options,
		cmdNode{Name: "use", Desc: currentDesc(uiText("agent_voice_use"), voice), NeedsArg: true},
		cmdNode{Name: "provider", Desc: currentDesc(uiText("agent_voice_provider"), provider), NeedsArg: true, Children: providers},
		cmdNode{Name: "design", Desc: currentDesc(uiText("agent_voice_design"), voxfederaide.AgentVoiceID(ag.Name)), NeedsArg: true,
			Children: []cmdNode{{Name: "<directions...>", Desc: uiText("agent_voice_design_hint"), HintOnly: true, Variadic: true}}},
		cmdNode{Name: "preview", Desc: uiText("voice_preview_description"), AutoGo: true},
		cmdNode{Name: "accept", Desc: uiText("agent_voice_accept"), AutoGo: true},
		cmdNode{Name: "discard", Desc: uiText("agent_voice_discard"), AutoGo: true},
		cmdNode{Name: "list", Desc: uiText("voice_voices_description"), AutoGo: true},
		cmdNode{Name: "stop", Desc: uiText("voice_stop_speech"), AutoGo: true},
		cmdNode{Name: "guidance", Desc: currentDesc(uiText("voice_guidance_on"), guidance), NeedsArg: true,
			Children: markCurrent(append(settingBoolOptions(uiText("voice_guidance_on"), uiText("voice_guidance_off")),
				cmdNode{Name: "default", Desc: uiText("agent_tts_guidance_default")}), guidance)},
		cmdNode{Name: "chunk", Desc: currentDesc(uiText("agent_tts_chunk"), chunk), NeedsArg: true, Children: markCurrent([]cmdNode{
			{Name: "whole", Desc: uiText("agent_tts_whole")}, {Name: "paragraph", Desc: uiText("agent_tts_paragraph")},
		}, chunk)},
		cmdNode{Name: "model", Desc: currentDesc(uiText("elevenlabs_speech_model"), model), NeedsArg: true},
		cmdNode{Name: "server", Desc: currentDesc(uiText("agent_tts_server"), serverLabel), NeedsArg: true},
		cmdNode{Name: "account", Desc: currentDesc(uiText("voice_account_description"), credentialStatus(endpoint.VoxFederaideAccount != "")), NeedsArg: true},
		cmdNode{Name: "cert", Desc: currentDesc(uiText("voice_cert_description"), credentialStatus(endpoint.VoxFederaideCertificate != "")), NeedsArg: true},
		cmdNode{Name: "key", Desc: uiText("voice_key_description"), AutoGo: true},
	)}
}

func speechProviderName(provider string) string {
	if provider == elevenlabs.Provider {
		return "ElevenLabs"
	}
	return "VoxFederaide"
}

func voiceProviderOptions() []cmdNode {
	return []cmdNode{{Name: "voxfederaide", Desc: uiText("voice_provider_voxfederaide")},
		{Name: elevenlabs.Provider, Desc: uiText("voice_provider_elevenlabs")}}
}

func (m *Model) editAgentVoice(args []string) (tea.Cmd, bool) {
	target := m.orch.ActiveAgent()
	if len(args) == 1 {
		if _, ok := m.orch.Agents.GetAgent(args[0]); ok {
			return nil, false
		}
	}
	for i, word := range args {
		if !strings.EqualFold(word, "voice") {
			continue
		}
		if i > 0 {
			var ok bool
			target, ok = m.orch.Agents.GetAgent(strings.Trim(strings.Join(args[:i], " "), "\"'"))
			if !ok {
				continue
			}
		}
		return m.agentVoiceAction(target, args[i+1:]), true
	}
	return nil, false
}

func (m *Model) agentVoiceAction(agent config.AgentConfig, args []string) tea.Cmd {
	if agent.Name == "" {
		return m.showToast(toastWarn, uiText("agent_not_found_052"))
	}
	if len(args) == 0 {
		if m.onb != nil && m.onb.step == onbStepVoice {
			m.appendLog(uiText("voice"), fmt.Sprintf(uiText("agent_voice_usage"), agent.Name))
			m.syncLayout()
			return nil
		}
		return m.openVoiceWizard(agent)
	}
	settings, keys := config.LoadGlobalSettings(), m.orch.Keystore
	team := m.orch.Paths.TeamDir()
	open := func(ctx context.Context) (*voxfederaide.Client, error) {
		return openAgentVoiceClient(ctx, agent, settings, keys, team)
	}
	value := strings.TrimSpace(strings.Join(args[1:], " "))
	var localDraft agentVoiceDraft
	if d := m.getVoiceDraft(agent.Name); d != nil && (d.team == "" || d.team == team) {
		localDraft = *d
	} else if strings.EqualFold(m.voiceDraft.agent, agent.Name) {
		localDraft = m.voiceDraft
	}
	operation := strings.ToLower(args[0])
	switch operation {
	case "server":
		endpoint, err := agentVoiceServer(agent.VoiceProvider, value)
		if err != nil {
			return m.showToast(toastError, fmt.Sprintf(uiText("voice_operation_failed"), err))
		}
		if endpoint != agent.VoiceTTSEndpoint {
			agent.VoiceTTSEndpoint, agent.VoiceTTSAccount, agent.VoiceTTSCertificate = endpoint, "", ""
			m.clearVoiceDraft(agent.Name)
		}
		return m.saveAgentVoice(agent)
	case "account", "cert", "key":
		if agent.VoiceTTSEndpoint == "" && !(operation == "key" && agent.VoiceProvider == elevenlabs.Provider) {
			return m.showToast(toastInfo, uiText("agent_tts_set_server_first"))
		}
		if operation == "key" && value == "" {
			return m.voiceCommand(func(ctx context.Context) voiceOutputMsg {
				key, err := clipboard.ReadAll()
				if err != nil {
					return voiceOutputMsg{err: err}
				}
				key = strings.TrimSpace(key)
				if len(key) == 0 || len(key) > 256 || strings.ContainsFunc(key, func(r rune) bool { return r < 33 || r > 126 }) {
					if agent.VoiceProvider == elevenlabs.Provider {
						return voiceOutputMsg{err: fmt.Errorf("%s", uiText("elevenlabs_clipboard_invalid"))}
					}
					return voiceOutputMsg{err: fmt.Errorf("%s", uiText("voice_clipboard_invalid"))}
				}
				keyName := agentSpeechKey(agent, settings, team)
				if agent.VoiceProvider == elevenlabs.Provider {
					return voiceOutputMsg{text: uiText("elevenlabs_key_saved"), err: keys.Set(keyName, key)}
				}
				message, err := verifyAndSaveVoiceKeyAs(ctx, agentVoxFederaideEndpoint(agent, settings), keys, key, keyName)
				return voiceOutputMsg{text: message, err: err}
			})
		}
		if agent.VoiceProvider != elevenlabs.Provider {
			switch {
			case operation == "account" && (value == "default" || voxfederaide.ValidIdentifier(value)):
				agent.VoiceTTSAccount = value
				if value == "default" {
					agent.VoiceTTSAccount = ""
				}
				return m.saveAgentVoice(agent)
			case operation == "cert" && value != "":
				agent.VoiceTTSCertificate = ""
				if value != "default" {
					agent.VoiceTTSCertificate = config.ExpandPath(value)
				}
				return m.saveAgentVoice(agent)
			}
		}
	case "guidance":
		if value == "default" {
			agent.VoiceTTSGuidance = nil
			return m.saveAgentVoice(agent)
		}
		if enabled, ok := parseBoolFlag(value); ok {
			agent.VoiceTTSGuidance = &enabled
			return m.saveAgentVoice(agent)
		}
	case "provider":
		if value == "voxfederaide" || value == elevenlabs.Provider {
			agent = switchSpeechProvider(agent, value)
			m.stopAgentSpeech(agent.Name)
			m.clearVoiceDraft(agent.Name)
			return m.saveAgentVoice(agent)
		}
	case "chunk":
		if value == "whole" || value == "paragraph" || value == "sentence" {
			agent.VoiceTTSSentences = value != "whole"
			return m.saveAgentVoice(agent)
		}
	case "model":
		if agent.VoiceProvider == elevenlabs.Provider && len(value) <= 200 {
			agent.ElevenLabsSpeechModel = value
			return m.saveAgentVoice(agent)
		}
	case "yes", "no":
		enabled := operation == "yes"
		agent.VoxFederaideTTS = &enabled
		if !enabled {
			m.stopAgentSpeech(agent.Name)
		}
		return m.saveAgentVoice(agent)
	case "stop":
		m.stopAgentSpeech(agent.Name)
		return nil
	case "use":
		if agent.VoiceProvider == elevenlabs.Provider {
			if value != "default" && !elevenlabs.ValidVoiceID(value) {
				break
			}
			if value == "default" {
				value = ""
			}
			agent.ElevenLabsVoice = value
			return m.saveAgentVoice(agent)
		}
		if voiceID.MatchString(value) {
			agent.VoxFederaide = value
			return m.saveAgentVoice(agent)
		}
	case "list":
		m.voiceListLoading = true
		if agent.VoiceProvider == elevenlabs.Provider {
			return tea.Batch(
				m.showToast(toastInfo, uiText("agent_voice_loading")),
				m.voiceCommand(func(ctx context.Context) voiceOutputMsg {
					key, err := elevenLabsSpeechKey(keys, agent, settings, team)
					if err != nil {
						if errors.Is(err, config.ErrSecretNotFound) {
							err = errors.New(uiText("elevenlabs_key_needed"))
							if agent.VoiceTTSEndpoint != "" && agent.VoiceTTSEndpoint != elevenlabs.DefaultEndpoint {
								err = fmt.Errorf(uiText("agent_tts_key_needed"), agent.Name, agent.VoiceTTSEndpoint)
							}
						}
						return voiceOutputMsg{err: err}
					}
					client, err := elevenlabs.NewClientAt(key, agent.VoiceTTSEndpoint)
					if err != nil {
						return voiceOutputMsg{err: err}
					}
					voices, err := client.DefaultVoices(ctx)
					if err != nil {
						return voiceOutputMsg{err: err}
					}
					if len(voices) == 0 {
						return voiceOutputMsg{err: elevenlabs.ErrVoice}
					}
					lines := make([]string, 0, len(voices))
					for _, voice := range voices {
						lines = append(lines, fmt.Sprintf("%q  %s", voice.Name, voice.ID))
					}
					return voiceOutputMsg{text: strings.Join(lines, "\n")}
				}),
			)
		}
		return tea.Batch(
			m.showToast(toastInfo, uiText("agent_voice_loading")),
			m.listVoiceOptionsWith(open, true),
		)
	case "preview":
		if localDraft.designing {
			return m.showToast(toastInfo, fmt.Sprintf(uiText("agent_voice_designing"), localDraft.id, agent.Name))
		}
		if agent.VoiceProvider == elevenlabs.Provider {
			if value == "default" {
				agent.ElevenLabsVoice = ""
			} else if value != "" {
				if !elevenlabs.ValidVoiceID(value) {
					break
				}
				agent.ElevenLabsVoice = value
			}
			m.stopVoice()
			m.stopMic()
			return m.enqueueVoice("preview", agent.Name, uiText("voice_sample"), &agent, nil)
		}
		if len(localDraft.audio) != 0 {
			m.stopVoice()
			m.stopMic()
			m.voicePreview = true
			m.voicePreviewGen++
			gen := m.voicePreviewGen
			audioCopy := bytes.Clone(localDraft.audio)
			id := localDraft.id
			return tea.Batch(
				m.showToast(toastInfo, fmt.Sprintf(uiText("agent_voice_previewing"), agent.Name, id)),
				func() tea.Msg {
					ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
					defer cancel()
					err := playWAVAudio(ctx, bytes.NewReader(audioCopy))
					return voiceOutputMsg{text: uiText("agent_voice_draft_ready"), preview: true, previewGen: gen, err: err}
				},
			)
		}
		if value == "" {
			value = agent.VoxFederaide
		}
		m.stopVoice()
		m.stopMic()
		return m.enqueueVoice(value, agent.Name, uiText("voice_sample"), &agent, nil)
	case "discard":
		m.voiceDraftRequests++
		m.clearVoiceDraft(agent.Name)
		return m.showToast(toastInfo, uiText("agent_voice_discarded"))
	case "accept":
		if localDraft.designing {
			return m.showToast(toastInfo, fmt.Sprintf(uiText("agent_voice_designing"), localDraft.id, agent.Name))
		}
		if localDraft.accepting {
			return m.showToast(toastInfo, fmt.Sprintf(uiText("agent_voice_saving"), localDraft.id, agent.Name))
		}
		if len(localDraft.audio) != 0 {
			draftCopy := localDraft
			draftCopy.accepting = true
			draftCopy.cancel = nil
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			draftCopy.cancel = cancel
			m.setVoiceDraft(&draftCopy)
			return tea.Batch(
				m.showToast(toastInfo, fmt.Sprintf(uiText("agent_voice_saving"), draftCopy.id, agent.Name)),
				func() tea.Msg {
					defer cancel()
					client, err := open(ctx)
					if err == nil {
						defer client.Close()
						err = client.SaveVoice(ctx, draftCopy.id, draftCopy.audio, draftCopy.sample)
					}
					return agentVoiceAcceptMsg{draftCopy, err}
				},
			)
		}
	case "design":
		if agent.VoiceProvider == elevenlabs.Provider {
			return m.showToast(toastInfo, uiText("voice_elevenlabs_design"))
		}
		id, directions, err := parseVoiceDesignArgs(agent.Name, value)
		if err != nil {
			return m.showToast(toastWarn, err.Error())
		}
		m.clearVoiceDraft(agent.Name)
		m.voiceDraftRequests++
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		draft := agentVoiceDraft{
			agent:     agent.Name,
			id:        id,
			team:      team,
			request:   m.voiceDraftRequests,
			sample:    uiText("voice_sample"),
			designing: true,
			cancel:    cancel,
		}
		m.setVoiceDraft(&draft)
		return tea.Batch(
			m.showToast(toastInfo, fmt.Sprintf(uiText("agent_voice_designing"), id, agent.Name)),
			func() tea.Msg {
				defer cancel()
				result := draft
				result.cancel = nil
				client, err := open(ctx)
				if err == nil {
					defer client.Close()
					result.audio, err = client.Design(ctx, result.sample, directions)
				}
				result.designing = false
				return agentVoiceDraftMsg{result, err}
			},
		)
	}
	return m.showToast(toastInfo, fmt.Sprintf(uiText("agent_voice_usage"), agent.Name))
}

func (m *Model) finishAgentVoiceDraft(msg agentVoiceDraftMsg) tea.Cmd {
	d := m.getVoiceDraft(msg.draft.agent)
	if d == nil || d.request != msg.draft.request || (d.team != "" && m.orch != nil && d.team != m.orch.Paths.TeamDir()) {
		return nil
	}
	if errors.Is(msg.err, context.Canceled) {
		m.clearVoiceDraft(msg.draft.agent)
		return nil
	}
	if msg.err != nil {
		m.clearVoiceDraft(msg.draft.agent)
		return m.finishVoiceOutput(voiceOutputMsg{err: msg.err})
	}
	updated := msg.draft
	updated.designing = false
	updated.cancel = nil
	m.setVoiceDraft(&updated)
	m.voiceDraftScope = m.orch.Sessions.Scope()
	return m.showToast(toastSuccess, fmt.Sprintf(uiText("agent_voice_draft_ready_id"), updated.id, updated.agent))
}

func switchSpeechProvider(agent config.AgentConfig, provider string) config.AgentConfig {
	if agent.VoiceProvider == "" && provider == "voxfederaide" || agent.VoiceProvider == provider {
		// Preserve the implicit VoxFederaide provider, which is also part of older key names.
		return agent
	}
	if agent.VoiceTTSRoutes == nil {
		agent.VoiceTTSRoutes = make(map[string]config.VoiceTTSRoute)
	} else {
		agent.VoiceTTSRoutes = maps.Clone(agent.VoiceTTSRoutes)
	}
	agent.VoiceTTSRoutes[agent.VoiceProvider] = config.VoiceTTSRoute{
		Endpoint: agent.VoiceTTSEndpoint, Account: agent.VoiceTTSAccount,
		Certificate: agent.VoiceTTSCertificate, Guidance: agent.VoiceTTSGuidance,
	}
	if provider == "voxfederaide" {
		if _, explicit := agent.VoiceTTSRoutes[provider]; !explicit {
			if _, implicit := agent.VoiceTTSRoutes[""]; implicit {
				provider = ""
			}
		}
	}
	route := agent.VoiceTTSRoutes[provider]
	delete(agent.VoiceTTSRoutes, provider)
	agent.VoiceProvider = provider
	agent.VoiceTTSEndpoint, agent.VoiceTTSAccount = route.Endpoint, route.Account
	agent.VoiceTTSCertificate, agent.VoiceTTSGuidance = route.Certificate, route.Guidance
	return agent
}

func (m *Model) stopAgentSpeech(agent string) {
	m.voice.queue = slices.DeleteFunc(m.voice.queue, func(item voiceItem) bool {
		return strings.EqualFold(item.agent, agent)
	})
	if m.voice.cancel != nil && strings.EqualFold(m.voice.agent, agent) {
		m.voice.cancel()
	}
}

func agentVoiceServer(provider, value string) (string, error) {
	if value == "default" {
		if provider == elevenlabs.Provider {
			return elevenlabs.SpeechEndpoint("")
		}
		return "", nil
	}
	if value == "" {
		return "", fmt.Errorf("%s", uiText("agent_tts_server"))
	}
	if provider == elevenlabs.Provider {
		endpoint, err := elevenlabs.SpeechEndpoint(value)
		if err != nil {
			return "", fmt.Errorf("%s", uiText("agent_tts_https"))
		}
		return endpoint, nil
	}
	return voxfederaide.UserServerAddress(value)
}

func (m *Model) saveAgentVoiceRoute(agent config.AgentConfig) tea.Cmd {
	m.clearVoiceDraft(agent.Name)
	return m.saveAgentVoice(agent)
}

func (m *Model) saveAgentVoice(agent config.AgentConfig) tea.Cmd {
	if err := m.orch.Agents.SaveAgent(agent); err != nil {
		return m.showToast(toastError, fmt.Sprintf(uiText("voice_operation_failed"), err))
	}
	if strings.EqualFold(m.orch.ActiveAgent().Name, agent.Name) {
		m.orch.SelectAgent(agent.Name)
	}
	m.refreshPromptAndSuggestions()
	m.syncLayout()
	return m.showToast(toastSuccess, uiText("voice_settings_saved"))
}

func (m *Model) finishAgentVoiceAccept(msg agentVoiceAcceptMsg) tea.Cmd {
	if msg.request != 0 {
		if d := m.getVoiceDraft(msg.agent); d != nil && d.request == msg.request {
			d.accepting = false
			d.cancel = nil
		}
	}
	if msg.err != nil {
		return m.finishVoiceOutput(voiceOutputMsg{err: msg.err})
	}
	agent, ok := m.orch.Agents.GetAgent(msg.agent)
	if !ok {
		return m.showToast(toastWarn, uiText("agent_not_found_052")+msg.agent)
	}
	if d := m.getVoiceDraft(msg.agent); d != nil && d.id == msg.id && bytes.Equal(d.audio, msg.audio) {
		m.clearVoiceDraft(msg.agent)
	}
	if strings.EqualFold(m.voiceDraft.agent, msg.agent) && m.voiceDraft.id == msg.id && bytes.Equal(m.voiceDraft.audio, msg.audio) {
		m.voiceDraft = agentVoiceDraft{}
	}
	agent.VoxFederaide = msg.id
	if m.onb != nil && m.onb.step == onbStepVoice && strings.EqualFold(m.onb.draft.Name, msg.agent) {
		m.onb.draft.VoxFederaide = msg.id
		m.showOnboardingStep(onbStepVoice)
		return m.showToast(toastSuccess, fmt.Sprintf(uiText("agent_voice_saved_id"), msg.id, agent.Name))
	}
	cmd := m.saveAgentVoice(agent)
	return tea.Batch(cmd, m.showToast(toastSuccess, fmt.Sprintf(uiText("agent_voice_saved_id"), msg.id, agent.Name)))
}
