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
	"errors"
	"fmt"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/huh"
	"github.com/charmbracelet/lipgloss"
	"github.com/rock-lab/fedlite/internal/affect"
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/memory"
)

type settingsFormState struct {
	form              *huh.Form
	animationOnly     bool
	animationValues   []string
	shortcutDirection string
	flourishCurve     string
	voiceTriggers     []string

	userName             string
	userColor            string
	inputBorder          string
	inputHighlight       bool
	chatWidthPctStr      string
	chatAlignment        string
	embeddingProvider    string
	embeddingModel       string
	embeddingBaseURL     string
	embeddingAPIKey      string
	toolResultVisibility string
	precompressMode      string
	keepVerbatimStr      string
	useOSKeychain        bool

	userMessageHighlightColor  string
	agentMessageHighlightColor string

	researchAgents, researchContext, researchLength, researchAttempts string
	thinkingMode                                                      string
	interruptMode                                                     string
	imageSearchProvider                                               string
	searchProvider                                                    string
	searxngURL                                                        string
	searchPacingStr                                                   string
	maxSearchStr                                                      string
	scraperMaxBytes                                                   string
	scraperTimeoutStr                                                 string
	scraperMaxTokStr                                                  string

	maxRetriesStr   string
	retryDelayStr   string
	quotaDelayStr   string
	streamRetryStr  string
	meshRelayURL    string
	meshPollStr     string
	meshDispatchStr string

	affMaxAcuteStr   string
	affMaxDriveStr   string
	affMaxDesiresStr string
	affSentLimitStr  string
	affSalThreshStr  string
	affAcuteWStr     string
	affEpSemStr      string
	affEpAffStr      string
	affEpSalStr      string
	affTTSOffStr     string
	affContagionStr  string
	affLonelyPullStr string
	affPurpPullStr   string
	affSentBiasStr   string
}

func floatValidator(minVal *float64, maxVal *float64) func(string) error {
	return func(s string) error {
		f, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
		if err != nil {
			return errors.New(uiText("err_valid_number"))
		}
		if minVal != nil && f < *minVal {
			return fmt.Errorf(uiText("must_be_3g_2"), *minVal)
		}
		if maxVal != nil && f > *maxVal {
			return fmt.Errorf(uiText("must_be_3g"), *maxVal)
		}
		return nil
	}
}

func researchValidator(low, high int) func(string) error {
	return func(s string) error {
		n, err := strconv.Atoi(strings.TrimSpace(s))
		if err != nil || n < low || n > high {
			return fmt.Errorf(uiText("research_setting_range"), low, high)
		}
		return nil
	}
}

func intValidator(minVal int) func(string) error {
	return func(s string) error {
		n, err := strconv.Atoi(strings.TrimSpace(s))
		if err != nil || n < minVal {
			return fmt.Errorf(uiText("must_be_an_integer_d"), minVal)
		}
		return nil
	}
}

func (m *Model) startSettingsForm() tea.Cmd {
	gs := config.LoadGlobalSettings()
	schema := affect.LoadAffectSchema(false)

	embedOpts := []huh.Option[string]{
		huh.NewOption(uiText("gemini_embedding_2_online_gemini"), "gemini-embedding-2"),
		huh.NewOption(uiText("gemini_embedding_2_preview_online"), "gemini-embedding-2-preview"),
		huh.NewOption(uiText("gemini_embedding_001_online_gemini"), "gemini-embedding-001"),
		huh.NewOption(uiText("text_embedding_3_small_online"), "text-embedding-3-small"),
		huh.NewOption(uiText("text_embedding_3_large_online"), "text-embedding-3-large"),
		huh.NewOption(uiText("all_minilm_l6_v2_local"), "sentence-transformers/all-MiniLM-L6-v2"),
		huh.NewOption(uiText("all_minilm_l12_v2_local"), "sentence-transformers/all-MiniLM-L12-v2"),
		huh.NewOption(uiText("labse_local_multilingual_768d"), "setu4993/LaBSE"),
		huh.NewOption(uiText("lealla_small_local_multilingual_192d"), "setu4993/LEALLA-small"),
		huh.NewOption(uiText("lealla_base_local_multilingual_256d"), "setu4993/LEALLA-base"),
		huh.NewOption(uiText("lealla_large_local_multilingual_512d"), "setu4993/LEALLA-large"),
	}
	foundEmbed := false
	for _, opt := range embedOpts {
		if opt.Value == gs.EmbeddingModel {
			foundEmbed = true
			break
		}
	}
	if !foundEmbed && gs.EmbeddingModel != "" {
		embedOpts = append([]huh.Option[string]{huh.NewOption(gs.EmbeddingModel+uiText("custom_tag"), gs.EmbeddingModel)}, embedOpts...)
	}

	sf := &settingsFormState{
		userName:             gs.UserName,
		userColor:            gs.UserColor,
		inputBorder:          gs.InputBorder,
		inputHighlight:       gs.InputHighlight,
		chatWidthPctStr:      strconv.Itoa(gs.ChatWidthPercent),
		chatAlignment:        gs.ChatAlignment,
		embeddingProvider:    gs.EmbeddingProvider,
		embeddingModel:       gs.EmbeddingModel,
		embeddingBaseURL:     gs.EmbeddingBaseURL,
		embeddingAPIKey:      m.orch.Keystore.GetEmbeddingAPIKey(),
		toolResultVisibility: gs.ToolResultVisibility,
		precompressMode:      gs.PrecompressMode,
		keepVerbatimStr:      strconv.Itoa(gs.KeepVerbatimCount),
		useOSKeychain:        gs.UseOSKeychain,

		userMessageHighlightColor:  gs.UserMessageHighlightColor,
		agentMessageHighlightColor: gs.AgentMessageHighlightColor,

		thinkingMode:        gs.ThinkingMode,
		interruptMode:       gs.InterruptMode,
		imageSearchProvider: gs.ImageSearchProvider,
		searchProvider:      gs.SearchProvider,
		searxngURL:          gs.SearXNGURL,
		searchPacingStr:     fmt.Sprintf("%.1f", gs.SearchPacingDelay),
		researchAgents:      strconv.Itoa(gs.MaxResearchAgents), researchContext: strconv.Itoa(gs.ResearchContextTokens), researchLength: strconv.Itoa(gs.ResearchMinLength),
		researchAttempts:  strconv.Itoa(gs.ResearchReportAttempts),
		maxSearchStr:      strconv.Itoa(gs.MaxSearchResults),
		scraperMaxBytes:   strconv.FormatInt(gs.ScraperMaxBytes, 10),
		scraperTimeoutStr: fmt.Sprintf("%.1f", gs.ScraperTimeout),
		scraperMaxTokStr:  strconv.Itoa(gs.ScraperMaxTokens),

		maxRetriesStr:   strconv.Itoa(gs.MaxAPIRetries),
		retryDelayStr:   fmt.Sprintf("%.1f", gs.APIRetryDelay),
		quotaDelayStr:   fmt.Sprintf("%.1f", gs.QuotaRetryDelay),
		streamRetryStr:  fmt.Sprintf("%.1f", gs.StreamRetryDelay),
		meshRelayURL:    gs.MeshRelayURL,
		meshPollStr:     fmt.Sprintf("%.1f", gs.MeshPollInterval),
		meshDispatchStr: strconv.Itoa(gs.MeshDispatchWaitSeconds),

		affMaxAcuteStr:   fmt.Sprintf("%.3g", schema.Limits.MaxAcuteDeltaPerTurn),
		affMaxDriveStr:   fmt.Sprintf("%.3g", schema.Limits.MaxDriveDeltaPerTurn),
		affMaxDesiresStr: strconv.Itoa(schema.Limits.MaxActiveDesires),
		affSentLimitStr:  strconv.Itoa(schema.Limits.SentimentPromptLimit),
		affSalThreshStr:  fmt.Sprintf("%.3g", schema.Limits.SalienceCoreThreshold),
		affAcuteWStr:     fmt.Sprintf("%.3g", schema.Limits.AcuteEffectiveWeight),
		affEpSemStr:      fmt.Sprintf("%.3g", schema.Limits.EpisodicBlend.Semantic),
		affEpAffStr:      fmt.Sprintf("%.3g", schema.Limits.EpisodicBlend.Affect),
		affEpSalStr:      fmt.Sprintf("%.3g", schema.Limits.EpisodicBlend.Salience),
		affTTSOffStr:     fmt.Sprintf("%.3g", schema.Limits.TTSSpeedMaxOffset),
		affContagionStr:  fmt.Sprintf("%.3g", schema.Limits.IntercomContagionGain),
		affLonelyPullStr: fmt.Sprintf("%.3g", schema.Limits.LonelinessSadPull),
		affPurpPullStr:   fmt.Sprintf("%.3g", schema.Limits.LowPurposeSadPull),
		affSentBiasStr:   fmt.Sprintf("%.3g", schema.Limits.SentimentBiasCap),
	}

	fZero := 0.0
	fPos := 0.001
	fOne := 1.0
	fTen := 10.0

	sf.form = huh.NewForm(
		huh.NewGroup(
			huh.NewInput().Title(uiText("user_name")).Value(&sf.userName),
			huh.NewInput().Title(uiText("user_color")).Value(&sf.userColor),
			huh.NewSelect[string]().
				Title(uiText("input_border")).
				Options(
					huh.NewOption(uiText("double"), config.InputBorderDouble),
					huh.NewOption(uiText("bold"), config.InputBorderBold),
					huh.NewOption(uiText("thin_rounded"), config.InputBorderRounded),
					huh.NewOption(uiText("none"), config.InputBorderNone),
				).
				Value(&sf.inputBorder),
			huh.NewConfirm().
				Title(uiText("input_highlight")).
				Description(uiText("use_the_theme_background_behind")).
				Affirmative(uiText("on")).
				Negative(uiText("off")).
				Value(&sf.inputHighlight),
			sf.highlightSelect(userHighlightTarget, m.sty.Palette.BgLessVisible),
			sf.highlightSelect(agentHighlightTarget, m.sty.Palette.BgLessVisible),
			huh.NewInput().
				Title(uiText("chat_width")).
				Description(uiText("percentage_of_terminal_width_for")).
				Value(&sf.chatWidthPctStr).
				Validate(func(s string) error {
					n, err := strconv.Atoi(strings.TrimSpace(s))
					if err != nil || n < 20 || n > 100 {
						return errors.New(uiText("err_int_20_to_100"))
					}
					return nil
				}),
			huh.NewSelect[string]().
				Title(uiText("chat_alignment")).
				Description(uiText("position_of_user_vs_agent")).
				Options(
					huh.NewOption(uiText("user_right_agents_left_default_632"), "user_right"),
					huh.NewOption(uiText("user_left_agents_right_630"), "agents_right"),
					huh.NewOption(uiText("both_left"), "both_left"),
					huh.NewOption(uiText("both_right"), "both_right"),
				).
				Value(&sf.chatAlignment),
			huh.NewSelect[string]().
				Title(uiText("embedding_provider")).
				Options(
					huh.NewOption(uiText("disabled_turn_off_semantic_search"), "disabled"),
					huh.NewOption(uiText("auto_infer_from_model_url"), "auto"),
					huh.NewOption(uiText("local_offline_cybertron"), "local"),
					huh.NewOption(uiText("google_gemini_api"), "gemini"),
					huh.NewOption(uiText("openai_compatible_api"), "openai"),
				).
				Value(&sf.embeddingProvider),
			huh.NewSelect[string]().
				Title(uiText("embedding_model_episodic_memory")).
				Options(embedOpts...).
				Height(7).
				Value(&sf.embeddingModel),
			huh.NewInput().
				Title(uiText("embedding_base_url_optional")).
				Placeholder(uiText("default_google_gemini_or_openai_endpoint")).
				Value(&sf.embeddingBaseURL),
			huh.NewInput().
				Title(uiText("embedding_api_key_online_models")).
				EchoMode(huh.EchoModePassword).
				Value(&sf.embeddingAPIKey),
			huh.NewSelect[string]().
				Title(uiText("tool_result_visibility_intercom")).
				Options(
					huh.NewOption(uiText("private_token_efficient_stub"), "private"),
					huh.NewOption(uiText("public_broadcast_full_output"), "public"),
				).
				Value(&sf.toolResultVisibility),
			huh.NewSelect[string]().
				Title(uiText("pre_compress_mode")).
				Options(
					huh.NewOption(uiText("self_agent_s_own_model"), "self"),
					huh.NewOption(uiText("borrow_delegate_to_last_responder"), "borrow"),
				).
				Value(&sf.precompressMode),
			huh.NewInput().
				Title(uiText("keep_verbatim_count")).
				Value(&sf.keepVerbatimStr).
				Validate(intValidator(1)),
			huh.NewSelect[string]().Title(uiText("thinking_mode")).Options(
				huh.NewOption(uiText("thinking_hide"), "hide"),
				huh.NewOption(uiText("thinking_compact"), "compact"),
				huh.NewOption(uiText("thinking_show"), "show"),
			).Value(&sf.thinkingMode),
			huh.NewSelect[string]().Title(uiText("interrupt_mode")).Options(
				huh.NewOption(uiText("interrupt_steer"), "steer"), huh.NewOption(uiText("interrupt_immediate"), "immediate"),
			).Value(&sf.interruptMode),
			huh.NewSelect[bool]().
				Title(uiText("credential_storage")).
				Options(
					huh.NewOption(uiText("os_keychain_if_available"), true),
					huh.NewOption(uiText("encrypted_file"), false),
				).
				Value(&sf.useOSKeychain),
		).Title(uiText("page_1_5_identity_memory")),

		huh.NewGroup(
			huh.NewSelect[string]().
				Title(uiText("search_provider")).
				Options(
					huh.NewOption(uiText("duckduckgo_built_in"), "duckduckgo"),
					huh.NewOption(uiText("searxng_instance"), "searxng"),
				).
				Value(&sf.searchProvider),
			huh.NewSelect[string]().Title(uiText("image_provider")).Description(uiText("google_images_warning")).Options(
				huh.NewOption(uiText("image_openverse"), "openverse"), huh.NewOption(uiText("image_google"), "google"),
			).Value(&sf.imageSearchProvider),
			huh.NewInput().
				Title(uiText("searxng_url")).
				Value(&sf.searxngURL),
			huh.NewInput().
				Title(uiText("search_pacing_delay_seconds")).
				Value(&sf.searchPacingStr).
				Validate(floatValidator(&fZero, nil)),
			huh.NewInput().
				Title(uiText("max_web_search_results")).
				Value(&sf.maxSearchStr).
				Validate(intValidator(1)),
			huh.NewInput().Title(uiText("research_agents")).Value(&sf.researchAgents).Validate(researchValidator(1, 10)),
			huh.NewInput().Title(uiText("research_context")).Value(&sf.researchContext).Validate(researchValidator(2048, 128000)),
			huh.NewInput().Title(uiText("research_length")).Value(&sf.researchLength).Validate(researchValidator(256, 32000)),
			huh.NewInput().Title(uiText("research_attempts")).Value(&sf.researchAttempts).Validate(researchValidator(10, 100)),
			huh.NewInput().
				Title(uiText("scraper_max_size_bytes")).
				Value(&sf.scraperMaxBytes).
				Validate(intValidator(1024)),
			huh.NewInput().
				Title(uiText("scraper_timeout_seconds")).
				Value(&sf.scraperTimeoutStr).
				Validate(floatValidator(&fPos, nil)),
			huh.NewInput().
				Title(uiText("scraper_max_tokens")).
				Value(&sf.scraperMaxTokStr).
				Validate(intValidator(100)),
		).Title(uiText("page_2_5_web_search")),

		huh.NewGroup(
			huh.NewInput().
				Title(uiText("max_api_retries")).
				Value(&sf.maxRetriesStr).
				Validate(intValidator(1)),
			huh.NewInput().
				Title(uiText("api_retry_delay_seconds")).
				Value(&sf.retryDelayStr).
				Validate(floatValidator(&fPos, nil)),
			huh.NewInput().
				Title(uiText("quota_retry_delay_seconds")).
				Value(&sf.quotaDelayStr).
				Validate(floatValidator(&fPos, nil)),
			huh.NewInput().
				Title(uiText("stream_retry_delay_seconds")).
				Description(uiText("wait_duration_before_retrying_an")).
				Value(&sf.streamRetryStr).
				Validate(floatValidator(&fPos, nil)),
			huh.NewInput().
				Title(uiText("default_mesh_relay_url")).
				EchoMode(huh.EchoModePassword).
				Value(&sf.meshRelayURL),
			huh.NewInput().
				Title(uiText("mesh_poll_interval_seconds")).
				Value(&sf.meshPollStr).
				Validate(floatValidator(&fTen, nil)),
			huh.NewInput().
				Title(uiText("mesh_dispatch_wait_seconds")).
				Value(&sf.meshDispatchStr).
				Validate(intValidator(10)),
		).Title(uiText("page_3_5_api_retries")),

		huh.NewGroup(
			huh.NewInput().Title(uiText("max_acute_delta_turn")).Value(&sf.affMaxAcuteStr).Validate(floatValidator(&fPos, &fOne)),
			huh.NewInput().Title(uiText("max_drive_delta_turn")).Value(&sf.affMaxDriveStr).Validate(floatValidator(&fPos, &fOne)),
			huh.NewInput().Title(uiText("max_active_desires")).Value(&sf.affMaxDesiresStr).Validate(intValidator(1)),
			huh.NewInput().Title(uiText("sentiments_prompt_limit")).Value(&sf.affSentLimitStr).Validate(intValidator(1)),
			huh.NewInput().Title(uiText("salience_core_threshold")).Value(&sf.affSalThreshStr).Validate(floatValidator(&fZero, &fOne)),
			huh.NewInput().Title(uiText("acute_to_effective_weight")).Value(&sf.affAcuteWStr).Validate(floatValidator(&fZero, nil)),
			huh.NewInput().Title(uiText("episodic_semantic_weight")).Value(&sf.affEpSemStr).Validate(floatValidator(&fZero, &fOne)),
			huh.NewInput().Title(uiText("episodic_affect_weight")).Value(&sf.affEpAffStr).Validate(floatValidator(&fZero, &fOne)),
			huh.NewInput().Title(uiText("episodic_salience_weight")).Value(&sf.affEpSalStr).Validate(floatValidator(&fZero, &fOne)),
			huh.NewInput().Title(uiText("tts_speed_max_offset")).Value(&sf.affTTSOffStr).Validate(floatValidator(&fZero, &fOne)),
			huh.NewInput().Title(uiText("intercom_contagion_gain")).Value(&sf.affContagionStr).Validate(floatValidator(&fZero, &fOne)),
			huh.NewInput().Title(uiText("loneliness_sadness_pull_hr")).Value(&sf.affLonelyPullStr).Validate(floatValidator(&fZero, &fOne)),
			huh.NewInput().Title(uiText("low_purpose_sadness_pull_hr")).Value(&sf.affPurpPullStr).Validate(floatValidator(&fZero, &fOne)),
			huh.NewInput().Title(uiText("sentiment_bond_bias_cap")).Value(&sf.affSentBiasStr).Validate(floatValidator(&fZero, &fOne)),
		).Title(uiText("page_4_5_4_timescale")),
		sf.animationGroup(gs.Animation, uiText("page_5_5_animation")),
	)
	return m.openSettingsForm(sf)
}

func (m *Model) openSettingsForm(sf *settingsFormState) tea.Cmd {
	_, innerW, innerH := m.huhModalBoxSize()
	sf.form.WithTheme(newHuhTheme(&m.sty)).
		WithWidth(innerW).
		WithHeight(innerH).
		WithShowHelp(true).
		WithShowErrors(true)

	m.settingsForm = sf
	m.overlay = overlaySettingsForm
	m.compOpen = false
	return sf.form.Init()
}

func (m *Model) finishSettingsForm() tea.Cmd {
	sf := m.settingsForm
	m.settingsForm = nil
	m.overlay = overlayNone
	if sf == nil {
		return nil
	}

	gs := config.LoadGlobalSettings()
	if sf.voiceTriggers != nil {
		return m.saveVoiceTriggers(gs, sf.voiceTriggers)
	}
	if err := sf.applyAnimationValues(&gs.Animation); err != nil {
		return m.showToast(toastError, err.Error())
	}
	if sf.animationOnly {
		return m.saveAnimationSettings(gs, uiText("saved_animation_parameters"))
	}
	if u := strings.TrimSpace(sf.userName); u != "" {
		gs.UserName = u
	}
	if c := strings.TrimSpace(sf.userColor); c != "" {
		gs.UserColor = c
	}
	gs.InputBorder = sf.inputBorder
	gs.InputHighlight = sf.inputHighlight || gs.InputBorder == config.InputBorderNone
	gs.UserMessageHighlightColor = sf.userMessageHighlightColor
	gs.AgentMessageHighlightColor = sf.agentMessageHighlightColor
	if n, err := strconv.Atoi(strings.TrimSpace(sf.chatWidthPctStr)); err == nil && n >= 20 && n <= 100 {
		gs.ChatWidthPercent = n
	}
	gs.ChatAlignment = sf.chatAlignment
	gs.EmbeddingProvider = sf.embeddingProvider
	if sf.embeddingModel != "" {
		gs.EmbeddingModel = sf.embeddingModel
	}
	gs.EmbeddingBaseURL = strings.TrimSpace(sf.embeddingBaseURL)
	gs.ToolResultVisibility = sf.toolResultVisibility
	gs.PrecompressMode = sf.precompressMode
	if n, err := strconv.Atoi(strings.TrimSpace(sf.keepVerbatimStr)); err == nil && n >= 1 {
		gs.KeepVerbatimCount = n
	}
	gs.UseOSKeychain = sf.useOSKeychain

	gs.MaxResearchAgents, _ = strconv.Atoi(strings.TrimSpace(sf.researchAgents))
	gs.ResearchContextTokens, _ = strconv.Atoi(strings.TrimSpace(sf.researchContext))
	gs.ResearchMinLength, _ = strconv.Atoi(strings.TrimSpace(sf.researchLength))
	gs.ResearchReportAttempts, _ = strconv.Atoi(strings.TrimSpace(sf.researchAttempts))
	gs.SearchProvider = sf.searchProvider
	gs.ThinkingMode = sf.thinkingMode
	gs.InterruptMode = sf.interruptMode
	gs.ImageSearchProvider = sf.imageSearchProvider
	if su := strings.TrimSpace(sf.searxngURL); su != "" {
		gs.SearXNGURL = su
	}
	if f, err := strconv.ParseFloat(strings.TrimSpace(sf.searchPacingStr), 64); err == nil && f >= 0 {
		gs.SearchPacingDelay = f
	}
	if n, err := strconv.Atoi(strings.TrimSpace(sf.maxSearchStr)); err == nil && n >= 1 {
		gs.MaxSearchResults = n
	}
	if n, err := strconv.ParseInt(strings.TrimSpace(sf.scraperMaxBytes), 10, 64); err == nil && n >= 1024 {
		gs.ScraperMaxBytes = n
	}
	if f, err := strconv.ParseFloat(strings.TrimSpace(sf.scraperTimeoutStr), 64); err == nil && f > 0 {
		gs.ScraperTimeout = f
	}
	if n, err := strconv.Atoi(strings.TrimSpace(sf.scraperMaxTokStr)); err == nil && n >= 100 {
		gs.ScraperMaxTokens = n
	}
	if n, err := strconv.Atoi(strings.TrimSpace(sf.maxRetriesStr)); err == nil && n >= 1 {
		gs.MaxAPIRetries = n
	}
	if f, err := strconv.ParseFloat(strings.TrimSpace(sf.retryDelayStr), 64); err == nil && f > 0 {
		gs.APIRetryDelay = f
	}
	if f, err := strconv.ParseFloat(strings.TrimSpace(sf.quotaDelayStr), 64); err == nil && f > 0 {
		gs.QuotaRetryDelay = f
	}
	if f, err := strconv.ParseFloat(strings.TrimSpace(sf.streamRetryStr), 64); err == nil && f > 0 {
		gs.StreamRetryDelay = f
	}
	gs.MeshRelayURL = strings.TrimSpace(sf.meshRelayURL)
	if f, err := strconv.ParseFloat(strings.TrimSpace(sf.meshPollStr), 64); err == nil && f >= 10 {
		gs.MeshPollInterval = f
	}
	if n, err := strconv.Atoi(strings.TrimSpace(sf.meshDispatchStr)); err == nil && n >= 10 {
		gs.MeshDispatchWaitSeconds = n
	}

	schema := affect.LoadAffectSchema(false)
	parseF := func(raw string, cur float64) float64 {
		if f, err := strconv.ParseFloat(strings.TrimSpace(raw), 64); err == nil {
			return f
		}
		return cur
	}
	parseI := func(raw string, cur int) int {
		if n, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil && n >= 1 {
			return n
		}
		return cur
	}

	schema.Limits.MaxAcuteDeltaPerTurn = parseF(sf.affMaxAcuteStr, schema.Limits.MaxAcuteDeltaPerTurn)
	schema.Limits.MaxDriveDeltaPerTurn = parseF(sf.affMaxDriveStr, schema.Limits.MaxDriveDeltaPerTurn)
	schema.Limits.MaxActiveDesires = parseI(sf.affMaxDesiresStr, schema.Limits.MaxActiveDesires)
	schema.Limits.SentimentPromptLimit = parseI(sf.affSentLimitStr, schema.Limits.SentimentPromptLimit)
	schema.Limits.SalienceCoreThreshold = parseF(sf.affSalThreshStr, schema.Limits.SalienceCoreThreshold)
	schema.Limits.AcuteEffectiveWeight = parseF(sf.affAcuteWStr, schema.Limits.AcuteEffectiveWeight)
	schema.Limits.EpisodicBlend.Semantic = parseF(sf.affEpSemStr, schema.Limits.EpisodicBlend.Semantic)
	schema.Limits.EpisodicBlend.Affect = parseF(sf.affEpAffStr, schema.Limits.EpisodicBlend.Affect)
	schema.Limits.EpisodicBlend.Salience = parseF(sf.affEpSalStr, schema.Limits.EpisodicBlend.Salience)
	schema.Limits.TTSSpeedMaxOffset = parseF(sf.affTTSOffStr, schema.Limits.TTSSpeedMaxOffset)
	schema.Limits.IntercomContagionGain = parseF(sf.affContagionStr, schema.Limits.IntercomContagionGain)
	schema.Limits.LonelinessSadPull = parseF(sf.affLonelyPullStr, schema.Limits.LonelinessSadPull)
	schema.Limits.LowPurposeSadPull = parseF(sf.affPurpPullStr, schema.Limits.LowPurposeSadPull)
	schema.Limits.SentimentBiasCap = parseF(sf.affSentBiasStr, schema.Limits.SentimentBiasCap)

	if err := config.SaveGlobalSettings(gs); err != nil {
		m.appendLog(uiText("settings"), uiText("save_failed")+err.Error())
		m.syncLayout()
		return m.showToast(toastError, uiText("failed_to_save_settings"))
	}
	m.applyChatAppearance(gs)
	m.applyAnimationSettings(gs.Animation)
	if m.orch.Keystore != nil {
		_ = m.orch.Keystore.SetEmbeddingAPIKey(sf.embeddingAPIKey)
	}
	affectErr := affect.SaveAffectSchema(schema)
	SetChatWidthPercent(gs.ChatWidthPercent)
	SetChatAlignment(gs.ChatAlignment)
	m.orch.Keystore.SetUseOSKeychain(gs.UseOSKeychain)
	if m.orch.Keystore.NeedsUnlock() {
		m.mode = modeUnlock
		m.resetActiveInput()
	}
	m.refreshPromptAndSuggestions()
	m.syncLayout()
	if affectErr != nil {
		m.appendLog(uiText("settings"), uiText("save_failed")+affectErr.Error())
		m.syncLayout()
		return m.showToast(toastError, uiText("failed_to_save_settings"))
	}
	if m.orch.Memory != nil {
		st := m.orch.Memory.DiagnosticStatus()
		if !st.Ready && !(st.ResolvedProvider == "local" && memory.LocalEmbeddingsDisabled()) {
			m.appendLog(uiText("memory"), st.Format())
			return m.showToast(toastWarn, uiText("settings_saved")+st.MissingReason+")")
		}
	}
	return m.showToast(toastSuccess, uiText("saved_global_settings"))
}

func (m *Model) renderSettingsFormOverlay(w, h int) string {
	if m.settingsForm == nil || m.settingsForm.form == nil {
		return ""
	}
	_, innerW, _ := m.huhModalBoxSize()
	box, _ := fullWidthDialog(m.sty.DialogBox, w)
	title := uiText("global_harness_settings")
	if m.settingsForm.animationOnly {
		title = uiText("animation_parameters")
	} else if m.settingsForm.voiceTriggers != nil {
		title = uiText("voice_triggers_title")
	}
	hdr := RenderGradient(title, m.sty.Palette.Primary, m.sty.Palette.Secondary) + " " +
		RenderGradient("╱╱╱", m.sty.Palette.Secondary, m.sty.Palette.Accent)
	rule := m.sty.Divider.Render(strings.Repeat("─", innerW))
	footer := m.sty.DialogHint.Render(uiText("enter_tab_next_shift_tab"))

	body := hdr + "\n" + rule + "\n" + m.settingsForm.form.View() + "\n" + rule + "\n" + footer
	modal := box.Render(body)
	return lipgloss.Place(w, h, lipgloss.Center, lipgloss.Center, modal)
}

func newHuhTheme(sty *Styles) *huh.Theme {
	t := huh.ThemeCharm()
	p := sty.Palette
	t.Group.Title = lipgloss.NewStyle().Foreground(lipgloss.Color(p.Primary)).Bold(true)
	t.Group.Description = lipgloss.NewStyle().Foreground(lipgloss.Color(p.FgMoreSubtle))
	t.Focused.Base = t.Focused.Base.BorderForeground(lipgloss.Color(p.Primary))
	t.Focused.Title = lipgloss.NewStyle().Foreground(lipgloss.Color(p.Accent)).Bold(true)
	t.Focused.Description = lipgloss.NewStyle().Foreground(lipgloss.Color(p.FgMoreSubtle))
	t.Focused.SelectSelector = lipgloss.NewStyle().Foreground(lipgloss.Color(p.Secondary)).SetString("› ")
	t.Focused.SelectedOption = lipgloss.NewStyle().Foreground(lipgloss.Color(p.Success)).Bold(true)
	t.Focused.MultiSelectSelector = lipgloss.NewStyle().Foreground(lipgloss.Color(p.Secondary)).SetString("› ")
	t.Focused.TextInput.Prompt = lipgloss.NewStyle().Foreground(lipgloss.Color(p.Primary)).Bold(true)
	t.Focused.TextInput.Text = lipgloss.NewStyle().Foreground(lipgloss.Color(p.FgBase))
	t.Focused.TextInput.Placeholder = lipgloss.NewStyle().Foreground(lipgloss.Color(p.FgMostSubtle))
	t.Focused.TextInput.Cursor = lipgloss.NewStyle().Foreground(lipgloss.Color(p.Secondary))
	ink := ContrastInk(p.Primary, p.OnPrimary, p.FgBase)
	t.Focused.FocusedButton = lipgloss.NewStyle().Foreground(lipgloss.Color(ink)).Background(lipgloss.Color(p.Primary)).Padding(0, 2).Bold(true)
	t.Focused.BlurredButton = lipgloss.NewStyle().Foreground(lipgloss.Color(p.FgSubtle)).Background(lipgloss.Color(p.BgLessVisible)).Padding(0, 2)
	t.Focused.ErrorMessage = lipgloss.NewStyle().Foreground(lipgloss.Color(p.Destructive)).Bold(true)
	t.Focused.ErrorIndicator = lipgloss.NewStyle().Foreground(lipgloss.Color(p.Destructive)).SetString(" *")
	t.Blurred.Title = lipgloss.NewStyle().Foreground(lipgloss.Color(p.FgSubtle))
	t.Blurred.Description = lipgloss.NewStyle().Foreground(lipgloss.Color(p.FgMostSubtle))
	t.Blurred.TextInput.Text = lipgloss.NewStyle().Foreground(lipgloss.Color(p.FgSubtle))
	return t
}

func (m *Model) huhModalBoxSize() (modalW, innerW, innerH int) {
	w := m.width
	h := m.height
	if w <= 0 {
		w = 80
	}
	if h <= 0 {
		h = 28
	}
	modalW = w
	_, innerW = fullWidthDialog(m.sty.DialogBox, w)
	innerH = maxInt(6, h-10)
	return modalW, innerW, innerH
}
