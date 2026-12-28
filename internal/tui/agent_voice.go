package tui

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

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
}

type agentVoiceDraftMsg struct {
	draft agentVoiceDraft
	err   error
}

type agentVoiceAcceptMsg struct {
	agentVoiceDraft
	err error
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
		cmdNode{Name: "server", Desc: currentDesc(uiText("agent_tts_server"), endpointLabel(server)), NeedsArg: true},
		cmdNode{Name: "account", Desc: currentDesc(uiText("voice_account_description"), credentialStatus(endpoint.VoxFederaideAccount != "")), NeedsArg: true},
		cmdNode{Name: "cert", Desc: currentDesc(uiText("voice_cert_description"), credentialStatus(endpoint.VoxFederaideCertificate != "")), NeedsArg: true},
		cmdNode{Name: "key", Desc: uiText("voice_key_description"), AutoGo: true},
		cmdNode{Name: "guidance", Desc: currentDesc(uiText("voice_guidance_on"), guidance), NeedsArg: true,
			Children: markCurrent(append(settingBoolOptions(uiText("voice_guidance_on"), uiText("voice_guidance_off")),
				cmdNode{Name: "default", Desc: uiText("agent_tts_guidance_default")}), guidance)},
		cmdNode{Name: "chunk", Desc: currentDesc(uiText("agent_tts_chunk"), chunk), NeedsArg: true, Children: markCurrent([]cmdNode{
			{Name: "whole", Desc: uiText("agent_tts_whole")}, {Name: "paragraph", Desc: uiText("agent_tts_paragraph")},
		}, chunk)},
		cmdNode{Name: "model", Desc: currentDesc(uiText("elevenlabs_speech_model"), model), NeedsArg: true},
		cmdNode{Name: "list", Desc: uiText("voice_voices_description"), AutoGo: true},
		cmdNode{Name: "stop", Desc: uiText("voice_stop_speech"), AutoGo: true},
		cmdNode{Name: "preview", Desc: uiText("voice_preview_description"), AutoGo: true},
		cmdNode{Name: "design", Desc: uiText("agent_voice_design"), NeedsArg: true},
		cmdNode{Name: "accept", Desc: uiText("agent_voice_accept"), AutoGo: true},
		cmdNode{Name: "discard", Desc: uiText("agent_voice_discard"), AutoGo: true},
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
		m.appendLog(uiText("voice"), fmt.Sprintf(uiText("agent_voice_usage"), agent.Name))
		settings := config.LoadGlobalSettings()
		endpoint := voiceServer(agentVoxFederaideEndpoint(agent, settings))
		if agent.VoiceProvider == elevenlabs.Provider {
			endpoint, _ = elevenlabs.SpeechEndpoint(agent.VoiceTTSEndpoint)
		}
		m.appendLog(uiText("voice"), fmt.Sprintf(uiText("voice_tts_current_provider"), agent.Name, speechProviderName(agent.VoiceProvider),
			settingBoolText(agentVoiceEnabled(agent, settings))))
		m.appendLog(uiText("voice"), fmt.Sprintf(uiText("agent_tts_current"), agent.Name, endpoint))
		m.syncLayout()
		return nil
	}
	settings, keys := config.LoadGlobalSettings(), m.orch.Keystore
	team := m.orch.Paths.TeamDir()
	open := func(ctx context.Context) (*voxfederaide.Client, error) {
		return openAgentVoiceClient(ctx, agent, settings, keys, team)
	}
	value := strings.TrimSpace(strings.Join(args[1:], " "))
	localDraft := m.voiceDraft
	if !strings.EqualFold(localDraft.agent, agent.Name) {
		localDraft = agentVoiceDraft{}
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
		}
		return m.saveAgentVoiceRoute(agent)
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
				return m.saveAgentVoiceRoute(agent)
			case operation == "cert" && value != "":
				agent.VoiceTTSCertificate = ""
				if value != "default" {
					agent.VoiceTTSCertificate = config.ExpandPath(value)
				}
				return m.saveAgentVoiceRoute(agent)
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
			return m.saveAgentVoiceRoute(agent)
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
		if agent.VoiceProvider == elevenlabs.Provider {
			return m.voiceCommand(func(ctx context.Context) voiceOutputMsg {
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
			})
		}
		return m.listVoiceOptionsWith(open, true)
	case "preview":
		if agent.VoiceProvider == elevenlabs.Provider {
			if value == "default" {
				agent.ElevenLabsVoice = ""
			} else if value != "" {
				if !elevenlabs.ValidVoiceID(value) {
					break
				}
				agent.ElevenLabsVoice = value
			}
			return m.enqueueVoice("preview", agent.Name, uiText("voice_sample"), &agent, nil)
		}
		if len(localDraft.audio) != 0 {
			m.stopVoice()
			m.stopMic()
			m.voicePreview = true
			return m.voiceCommand(func(ctx context.Context) voiceOutputMsg {
				return voiceOutputMsg{text: uiText("agent_voice_draft_ready"), preview: true, err: voxfederaide.Play(ctx, bytes.NewReader(localDraft.audio))}
			})
		}
		if value == "" {
			value = agent.VoxFederaide
		}
		return m.queueVoice(value, agent.Name, uiText("voice_sample"))
	case "discard":
		m.voiceDraftRequests++
		if localDraft.agent != "" {
			m.voiceDraft = agentVoiceDraft{}
		}
		return m.showToast(toastInfo, uiText("agent_voice_discarded"))
	case "accept":
		if len(localDraft.audio) != 0 {
			return m.scopedVoiceTask(func(ctx context.Context) tea.Msg {
				client, err := open(ctx)
				if err == nil {
					defer client.Close()
					err = client.SaveVoice(ctx, localDraft.id, localDraft.audio, localDraft.sample)
				}
				return agentVoiceAcceptMsg{localDraft, err}
			})
		}
	case "design":
		if agent.VoiceProvider == elevenlabs.Provider {
			return m.showToast(toastInfo, uiText("voice_elevenlabs_design"))
		}
		id, content, found := strings.Cut(value, " ")
		if !found || !voiceID.MatchString(id) || strings.Contains(id, "/") {
			break
		}
		draft := agentVoiceDraft{agent: agent.Name, id: id}
		m.voiceDraftRequests++
		draft.request = m.voiceDraftRequests
		return m.scopedVoiceTask(func(ctx context.Context) tea.Msg {
			client, err := open(ctx)
			if err == nil {
				defer client.Close()
				draft.sample = uiText("voice_sample")
				draft.audio, err = client.Design(ctx, draft.sample, strings.TrimSpace(content))
			}
			return agentVoiceDraftMsg{draft, err}
		})
	}
	return m.showToast(toastInfo, fmt.Sprintf(uiText("agent_voice_usage"), agent.Name))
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
	m.voiceDraftRequests++
	if strings.EqualFold(m.voiceDraft.agent, agent.Name) {
		m.voiceDraft = agentVoiceDraft{}
	}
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
	if msg.err != nil {
		return m.finishVoiceOutput(voiceOutputMsg{err: msg.err})
	}
	agent, ok := m.orch.Agents.GetAgent(msg.agent)
	if !ok {
		return m.showToast(toastWarn, uiText("agent_not_found_052")+msg.agent)
	}
	if m.voiceDraft.agent == msg.agent && m.voiceDraft.id == msg.id && bytes.Equal(m.voiceDraft.audio, msg.audio) {
		m.voiceDraft = agentVoiceDraft{}
	}
	agent.VoxFederaide = msg.id
	if m.onb != nil && m.onb.step == onbStepVoice && strings.EqualFold(m.onb.draft.Name, msg.agent) {
		m.onb.draft.VoxFederaide = msg.id
		m.showOnboardingStep(onbStepVoice)
		return m.showToast(toastSuccess, uiText("agent_voice_accepted"))
	}
	return m.saveAgentVoice(agent)
}
