/*
 * FEDERaiDE-Lite is a TUI agent harness that runs (almost) everywhere.
 * Copyright (C) 2026-2027  ROCK LAB PRIVATE LIMITED
 *
 * This program is free software: you can redistribute it and/or modify
 * it under the terms of the GNU Affero General Public License as published
 * by the Free Software Foundation, either version 3 of the License, or
 * (at your option) any later version.
 *
 * This program is distributed in the hope that it will be useful,
 * but WITHOUT ANY WARRANTY; without even the implied warranty of
 * MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
 * GNU Affero General Public License for more details.
 *
 * You should have received a copy of the GNU Affero General Public License
 * along with this program.  If not, see <https://www.gnu.org/licenses/>.
 */

package tui

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/llm"
	"github.com/rock-lab/fedlite/internal/session"
)

type presetDef struct {
	id      string
	label   string
	baseURL string
	model   string
}

var providerPresets = []presetDef{
	{id: "openrouter", label: "OpenRouter", baseURL: "https://openrouter.ai/api/v1", model: "google/gemini-2.5-flash"},
	{id: "openai", label: "OpenAI", baseURL: "https://api.openai.com/v1", model: "gpt-6-luna"},
	{id: "anthropic", label: "Anthropic", baseURL: "https://api.anthropic.com/v1", model: "claude-sonnet-4-20250514"},
	{id: "gemini", label: "Google Gemini", baseURL: config.DefaultAgentBaseURL, model: config.DefaultAgentModel},
	{id: "gemini_openai", label: "Google Gemini (OpenAI Compat)", baseURL: "https://generativelanguage.googleapis.com/v1beta/openai/", model: config.DefaultAgentModel},
	{id: "oauth", label: "ChatGPT Subscription (OAuth)", baseURL: "https://chatgpt.com/backend-api/codex", model: "gpt-6-luna"},
	{id: "custom", label: "Custom / Local (Ollama/vLLM)", baseURL: "http://localhost:11434/v1", model: "qwen2.5:7b"},
}

type onboardingStep int

const (
	onbStepProvider onboardingStep = iota
	onbStepModel
	onbStepBaseURL
	onbStepAPIKey
	onbStepName
	onbStepBackstory
	onbStepVoice
	onbStepColor
)

type onboardingState struct {
	step         onboardingStep
	provider     int
	existingName string
	draft        config.AgentConfig
	inputs       map[onboardingStep]string
	apiKey       string
	authorized   bool
	auth         *onboardingAuth
	colorPicker  *rgbColorPicker
	saving       bool
}

type onboardingAuth struct {
	cancel context.CancelFunc
	url    string
	code   string
}

type onboardingAuthPromptMsg struct {
	auth *onboardingAuth
	url  string
	code string
}

type onboardingAuthDoneMsg struct {
	auth *onboardingAuth
	err  error
}

type onboardingSavedMsg struct {
	state *onboardingState
	err   error
}

func (o *onboardingState) usesOAuth() bool {
	return providerPresets[o.provider].id == "oauth" ||
		llm.IsChatGPTOAuthAgent(config.AgentConfig{BaseURL: o.draft.BaseURL})
}

func (o *onboardingState) usesCustomEndpoint() bool {
	return providerPresets[o.provider].id == "custom"
}

func (o *onboardingState) cancelAuth() {
	if o.auth != nil {
		o.auth.cancel()
		o.auth = nil
	}
}

func (m *Model) startGuidedOnboarding(agentName string, isNew bool) tea.Cmd {
	var cfg config.AgentConfig
	existingName, apiKey := "", ""
	if isNew {
		if agentName == "" {
			cfg = m.suggestOnboardingAgent()
		} else {
			if err := m.orch.Agents.CheckNewAgentName(agentName); err != nil {
				return m.showToast(toastWarn, err.Error())
			}
			cfg = config.DefaultAgentConfig(agentName)
		}
	} else {
		var exists bool
		cfg, exists = m.orch.Agents.GetAgent(agentName)
		if !exists {
			return m.showToast(toastWarn, uiText("agent_not_found_053")+agentName)
		}
		existingName = cfg.Name
		apiKey = m.orch.Keystore.GetAgentAPIKey(cfg.Name, false)
	}
	cfg.Color = normalizeAgentColor(cfg.Color, "#00FFFF")
	if strings.TrimSpace(cfg.Backstory) == "" {
		cfg.Backstory = config.DefaultAgentConfig(cfg.Name).Backstory
	}
	if strings.TrimSpace(cfg.BaseURL) == "" {
		cfg.BaseURL = providerPresets[0].baseURL
	}

	provider := len(providerPresets) - 1
	for i, p := range providerPresets {
		if strings.EqualFold(strings.TrimRight(cfg.BaseURL, "/"), strings.TrimRight(p.baseURL, "/")) {
			provider = i
			break
		}
	}
	if strings.TrimSpace(cfg.Model) == "" {
		cfg.Model = providerPresets[provider].model
	}
	if isNew && cfg.EnableStreaming == nil {
		streaming := false
		cfg.EnableStreaming = &streaming
	}
	m.onb = &onboardingState{
		provider:     provider,
		existingName: existingName,
		draft:        cfg,
		inputs:       make(map[onboardingStep]string),
		apiKey:       apiKey,
	}
	m.mode = modeOnboarding
	m.compOpen = false
	m.showOnboardingStep(onbStepProvider)
	return nil
}

func (m *Model) showOnboardingStep(step onboardingStep) {
	o := m.onb
	o.step = step
	m.resetActiveInput()
	m.refreshPromptAndSuggestions()
	if step == onbStepColor {
		if o.colorPicker == nil {
			o.colorPicker = newRGBColorPicker(o.draft.Color)
		}
		m.syncLayout()
		return
	}
	value, edited := o.inputs[step]
	if !edited {
		switch step {
		case onbStepProvider:
			value = providerPresets[o.provider].label
		case onbStepModel:
			value = o.draft.Model
		case onbStepBaseURL:
			value = o.draft.BaseURL
		case onbStepAPIKey:
			if !o.usesOAuth() {
				value = o.apiKey
				if value == "" && llm.IsLocalEndpoint(o.draft.BaseURL) {
					value = "ollama"
				}
			}
		case onbStepName:
			value = o.draft.Name
		case onbStepBackstory:
			value = o.draft.Backstory
		case onbStepVoice:
			value = settingBoolText(agentVoiceEnabled(o.draft, config.LoadGlobalSettings()))
			if o.draft.VoxFederaide != "" {
				value += " " + o.draft.VoxFederaide
			}
		}
	}
	m.setActiveInputValue(value)
	m.syncLayout()
}

func onboardingProvider(value string) (int, bool) {
	value = strings.TrimSpace(value)
	if i, err := strconv.Atoi(value); err == nil && i > 0 && i <= len(providerPresets) {
		return i - 1, true
	}
	for i, p := range providerPresets {
		if strings.EqualFold(p.id, value) || strings.EqualFold(p.label, value) {
			return i, true
		}
	}
	return 0, false
}

func (m *Model) cancelGuidedOnboarding() tea.Cmd {
	m.onb.cancelAuth()
	m.onb = nil
	m.mode = modeChat
	m.pendingInitialPrompt = ""
	m.resetActiveInput()
	m.refreshPromptAndSuggestions()
	m.syncLayout()
	return m.showToast(toastInfo, uiText("canceled_onboarding_run_onboarding_to"))
}

func (m *Model) handleOnboardingKey(msg tea.KeyMsg) (tea.Model, tea.Cmd, bool) {
	o := m.onb
	if o.step == onbStepColor {
		return m, m.handleOnboardingColorKey(msg), true
	}
	value := m.activeInputValue()
	switch msg.String() {
	case "esc":
		return m, m.cancelGuidedOnboarding(), true
	case "ctrl+p":
		if o.step != onbStepProvider {
			o.inputs[o.step] = value
			o.cancelAuth()
			prev := o.step - 1
			if prev == onbStepBaseURL && !o.usesCustomEndpoint() {
				prev = onbStepModel
			}
			m.showOnboardingStep(prev)
		}
		return m, nil, true
	case "ctrl+n", "enter":
		return m, m.advanceOnboarding(value), true
	case "tab":
		if o.step == onbStepName {
			switch o.draft.Pronouns {
			case "she/her":
				o.draft.Pronouns = "he/him"
			case "he/him":
				o.draft.Pronouns = "neither"
			default:
				o.draft.Pronouns = "she/her"
			}
			m.syncLayout()
			return m, nil, true
		}
	case "up", "down":
		if o.step == onbStepName && o.existingName == "" {
			return m, m.cyclePersona(msg.String() == "up"), true
		}
		if o.step == onbStepProvider {
			i, ok := onboardingProvider(value)
			if !ok {
				i = o.provider
			}
			delta := 1
			if msg.String() == "up" {
				delta = -1
			}
			i = (i + delta + len(providerPresets)) % len(providerPresets)
			m.setActiveInputValue(providerPresets[i].label)
			m.syncLayout()
			return m, nil, true
		}
	case "shift+enter", "alt+enter", "ctrl+j":
		if o.step == onbStepBackstory {
			m.input.SetHeight(5)
			m.input.InsertString("\n")
			m.syncLayout()
			return m, nil, true
		}
	}
	return m, nil, false
}

func (m *Model) advanceOnboarding(raw string) tea.Cmd {
	o := m.onb
	value := strings.TrimSpace(raw)
	if strings.EqualFold(value, "/skip") {
		return m.cancelGuidedOnboarding()
	}

	next := o.step + 1
	switch o.step {
	case onbStepProvider:
		i, ok := onboardingProvider(value)
		if !ok {
			return m.showToast(toastWarn, uiText("choose_a_listed_provider_with"))
		}
		if i != o.provider {
			o.provider = i
			p := providerPresets[i]
			o.draft.BaseURL, o.draft.Model = p.baseURL, p.model
			o.apiKey = ""
			delete(o.inputs, onbStepModel)
			delete(o.inputs, onbStepBaseURL)
			delete(o.inputs, onbStepAPIKey)
		}
		delete(o.inputs, onbStepProvider)
	case onbStepModel:
		if value == "" {
			return m.showToast(toastWarn, uiText("enter_a_model_identifier"))
		}
		o.draft.Model = value
		if !o.usesCustomEndpoint() {
			next = onbStepAPIKey
		}
	case onbStepBaseURL:
		endpoint, err := url.Parse(value)
		if err != nil || endpoint.Hostname() == "" || (endpoint.Scheme != "https" && endpoint.Scheme != "http") {
			return m.showToast(toastWarn, uiText("enter_an_http_or_https"))
		}
		if strings.TrimRight(value, "/") != strings.TrimRight(o.draft.BaseURL, "/") {
			o.apiKey = ""
			delete(o.inputs, onbStepAPIKey)
		}
		o.draft.BaseURL = value
	case onbStepAPIKey:
		if o.usesOAuth() {
			if !o.authorized {
				return m.authorizeOnboarding()
			}
			o.apiKey = llm.ChatGPTOAuthMarkerKey
		} else {
			switch {
			case strings.EqualFold(value, "skip"):
				o.apiKey = ""
			case value == "":
				return m.showToast(toastWarn, uiText("enter_an_api_key_or"))
			default:
				o.apiKey = value
			}
			o.inputs[onbStepAPIKey] = value
		}
	case onbStepName:
		if value == "" || strings.ContainsAny(value, "/\\:\r\n") {
			return m.showToast(toastWarn, uiText("enter_a_name_without_path"))
		}
		if o.existingName != "" {
			if !strings.EqualFold(value, o.existingName) {
				return m.showToast(toastWarn, uiText("this_setup_is_for")+o.existingName+uiText("onboarding_use_for_different_agent"))
			}
			value = o.existingName
		} else if err := m.orch.Agents.CheckNewAgentName(value); err != nil {
			return m.showToast(toastWarn, err.Error())
		}
		oldDefault := onboardingBackstory(o.draft.Name, o.draft.OnboardingPersona)
		newDefault := onboardingBackstory(value, o.draft.OnboardingPersona)
		if o.draft.Backstory == oldDefault {
			o.draft.Backstory = newDefault
		}
		if o.inputs[onbStepBackstory] == oldDefault {
			o.inputs[onbStepBackstory] = newDefault
		}
		o.draft.Name = value
	case onbStepBackstory:
		o.draft.Backstory = value
		if value == "" {
			o.draft.Backstory = onboardingBackstory(o.draft.Name, o.draft.OnboardingPersona)
		}
		if iphoneMode.Load() || o.existingName == "" {
			next = onbStepColor
		}
	case onbStepVoice:
		fields := strings.Fields(value)
		if len(fields) == 0 {
			return m.showToast(toastInfo, uiText("agent_voice_edit_hint"))
		}
		if enabled, ok := parseBoolFlag(fields[0]); ok {
			if len(fields) > 2 || len(fields) == 2 && !voiceID.MatchString(fields[1]) {
				return m.showToast(toastInfo, uiText("agent_voice_edit_hint"))
			}
			o.draft.VoxFederaideTTS = &enabled
			if len(fields) == 2 {
				o.draft.VoxFederaide = fields[1]
			}
		} else if strings.EqualFold(fields[0], "use") && len(fields) == 2 && voiceID.MatchString(fields[1]) {
			o.draft.VoxFederaide = fields[1]
			m.showOnboardingStep(onbStepVoice)
			return nil
		} else {
			m.showOnboardingStep(onbStepVoice)
			return m.agentVoiceAction(o.draft, fields)
		}
	case onbStepColor:
		o.draft.Color = o.colorPicker.value
		return m.finishGuidedOnboarding()
	}
	if o.step != onbStepAPIKey {
		delete(o.inputs, o.step)
	}
	m.showOnboardingStep(next)
	return nil
}

func (m *Model) authorizeOnboarding() tea.Cmd {
	o := m.onb
	if o.auth != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	auth := &onboardingAuth{cancel: cancel}
	o.auth = auth
	store, hooks := m.orch.OAuth, m.hooks
	return func() tea.Msg {
		defer cancel()
		if store.HasValidToken(ctx) {
			return onboardingAuthDoneMsg{auth: auth}
		}
		err := ctx.Err()
		if err == nil {
			err = store.RunAuth(ctx, "", func(link, code string) {
				hooks.send(onboardingAuthPromptMsg{auth: auth, url: link, code: code})
			})
		}
		return onboardingAuthDoneMsg{auth: auth, err: err}
	}
}

func (m *Model) renderOnboardingCard(o *onboardingState, typed string, width, height int) string {
	sty := m.sty
	style := sty.DialogBox
	if o.step == onbStepColor && height < 16 {
		style = style.Padding(0, 1)
	}
	card, innerW := fullWidthDialog(style, width)
	number := int(o.step) + 1
	if o.step >= onbStepAPIKey {
		number--
	}
	if o.step == onbStepColor {
		number--
	}
	header := sty.ToastInfo.Render(fmt.Sprintf(uiText("setup_d_6"), number)) + " " + sty.DialogTitle.Render(uiText("onboarding"))
	if o.step == onbStepVoice {
		header = sty.DialogTitle.Render(uiText("agent_voice_settings"))
	}

	var title, hint string
	var options []string
	switch o.step {
	case onbStepProvider:
		title = uiText("provider")
		active, ok := onboardingProvider(typed)
		if !ok {
			active = o.provider
		}
		count := min(len(providerPresets), max(1, height-12))
		start := min(max(0, active-count/2), len(providerPresets)-count)
		for i := start; i < start+count; i++ {
			label := fmt.Sprintf("%d. %s", i+1, providerPresets[i].label)
			if i == active {
				options = append(options, sty.DialogTitle.Render("› "+m.rollLine("onboarding.provider", label, innerW-2, false)))
			} else {
				options = append(options, TruncateANSI("  "+label, innerW, "…"))
			}
		}
		hint = uiText("choose_a_provider")
	case onbStepModel:
		title = uiText("model_name")
		hint = uiText("use_the_provider_s_exact")
	case onbStepBaseURL:
		title = uiText("custom_api_endpoint")
		hint = uiText("enter_the_openai_compatible_api")
	case onbStepAPIKey:
		title = uiText("api_key")
		hint = uiText("hidden_input_type_skip_to")
		if o.usesOAuth() {
			title = "ChatGPT OAuth"
			hint = uiText("continue_to_sign_in_with")
			switch {
			case o.authorized:
				hint = uiText("signed_in_continue_to_the")
			case o.auth != nil && o.auth.url != "":
				if o.auth.code != "" {
					hint = uiText("code") + o.auth.code + "\n" + o.auth.url
				} else {
					hint = o.auth.url
				}
			case o.auth != nil:
				hint = uiText("waiting_for_authorization")
			}
		}
	case onbStepName:
		title = uiText("agent_name")
		if o.existingName != "" {
			hint = uiText("configuring_this_agent_in_place")
		} else {
			hint = uiText("cycle_agent_preset")
		}
		hint += "\n" + fmt.Sprintf(uiText("cycle_agent_pronouns"), o.draft.Pronouns)
	case onbStepBackstory:
		title = uiText("agent_backstory")
		hint = uiText("shift_enter_adds_a_new")
	case onbStepVoice:
		hint = uiText("agent_voice_edit_hint")
	case onbStepColor:
		title = uiText("agent_color")
		options = renderOnboardingColor(sty, o.colorPicker, o.draft.Name, innerW, height)
	}

	body := []string{header}
	if title != "" {
		body = append(body, sty.DialogTitle.Render(title))
	}
	body = append(body, options...)
	if hint != "" {
		body = append(body, sty.DialogHint.Width(innerW).Render(hint))
	}
	footer := uiText("ctrl_p_back_enter_next")
	if o.step == onbStepProvider {
		footer = uiText("enter_next_esc_cancel")
	} else if o.step == onbStepColor {
		if o.saving {
			footer = uiText("saving_agent")
		} else if o.colorPicker.channel < 0 {
			footer = uiText("colors_tab_rgb_ctrl_p")
		} else {
			footer = uiText("channel_adjust_fine_tab_colors")
			if innerW < 44 {
				footer = uiText("rgb_adjust_tab_colors_ctrl")
			}
		}
	}
	if o.step != onbStepProvider && o.step != onbStepColor && (!o.usesOAuth() || o.step != onbStepAPIKey) {
		footer += uiText("move_cursor")
	}
	body = append(body, sty.DialogHint.Width(innerW).Render(footer))
	return card.Render(strings.Join(body, "\n"))
}

func (m *Model) finishGuidedOnboarding() tea.Cmd {
	o := m.onb
	if o.saving {
		return nil
	}
	o.saving = true
	draft, apiKey, existingName := o.draft, o.apiKey, o.existingName
	agents := m.orch.Agents
	ks := m.orch.Keystore
	return func() tea.Msg {
		msg := onboardingSavedMsg{state: o}
		saveCredentials := func() error {
			if ks.GetAgentAPIKey(draft.Name, false) == apiKey {
				return nil
			}
			return ks.SetAgentAPIKey(draft.Name, false, apiKey)
		}
		if existingName == "" {
			msg.err = agents.AddAgent(draft, saveCredentials)
		} else if _, ok := agents.GetAgent(existingName); !ok {
			msg.err = fmt.Errorf(uiText("agent_no_longer_exists_s"), existingName)
		} else if err := agents.SaveAgent(draft); err != nil {
			msg.err = err
		} else {
			msg.err = saveCredentials()
		}
		if msg.err == nil {
			if _, ok := agents.GetAgent(agents.GetDefaultAgentName()); !ok {
				_ = agents.SetDefaultAgentName(draft.Name)
			}
		}
		return msg
	}
}

func (m *Model) completeGuidedOnboarding(msg onboardingSavedMsg) tea.Cmd {
	o := m.onb
	if o != msg.state {
		return nil
	}
	o.saving = false
	if msg.err != nil {
		return m.showToast(toastError, uiText("failed_to_save_agent_227")+msg.err.Error())
	}
	draft := o.draft
	verb := uiText("onboarding_added")
	if o.existingName != "" {
		verb = uiText("onboarding_configured")
	}
	m.orch.SelectAgent(draft.Name)

	m.onb = nil
	if m.mode == modeOnboarding {
		m.mode = modeChat
		m.resetActiveInput()
	}
	m.appendLog(uiText("setup"), fmt.Sprintf(uiText("s_s_with_s"), verb, draft.Name, draft.Model))
	m.refreshPromptAndSuggestions()
	m.syncLayout()

	cmds := []tea.Cmd{m.showToast(toastSuccess, verb+" "+draft.Name)}
	if o.apiKey != "" && !o.usesOAuth() {
		cmds = append(cmds, m.verifyAgentCmd(draft))
	}
	if m.pendingInitialPrompt != "" {
		p := m.pendingInitialPrompt
		m.pendingInitialPrompt = ""
		cmds = append(cmds, m.submitInitialPrompt(p))
	}
	return tea.Batch(cmds...)
}

func (m *Model) verifyAgentCmd(cfg config.AgentConfig) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		translated, err := m.orch.TranslateBackstory(ctx, cfg)
		if err == nil && translated != "" {
			cache := m.orch.Agents.LoadTranslatedBackstories()
			cache[cfg.Name] = session.BackstoryCacheEntry{
				Original:   cfg.Backstory,
				Translated: translated,
			}
			_ = m.orch.Agents.SaveTranslatedBackstories(cache)
		}
		return setupVerifiedMsg{agentName: cfg.Name, err: err}
	}
}
