package tui

import (
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/rock-lab/fedlite/internal/affect"
	"github.com/rock-lab/fedlite/internal/config"
)

type globalSettingSpec struct {
	key        string
	completion func(config.GlobalSettings) cmdNode
	format     func(config.GlobalSettings, *config.Keystore) string
	apply      func(*config.GlobalSettings, *config.Keystore, string) (string, bool)
	limit      *affectLimitSetting
	secret     bool
}

type affectLimitSetting struct {
	desc                func() string
	placeholder, format string
	get                 func(*affect.AffectLimits) any
	apply               func(*affect.AffectLimits, string) (string, bool)
}

func floatLimit(key string, desc func() string, field func(*affect.AffectLimits) *float64) globalSettingSpec {
	return globalSettingSpec{key: key, limit: &affectLimitSetting{
		desc: desc, placeholder: "<float>", format: "%.3g",
		get: func(limits *affect.AffectLimits) any { return *field(limits) },
		apply: func(limits *affect.AffectLimits, value string) (string, bool) {
			n, err := strconv.ParseFloat(value, 64)
			if err != nil {
				return uiText("invalid_float") + value, false
			}
			*field(limits) = n
			return value, true
		},
	}}
}

func intLimit(key string, desc func() string, field func(*affect.AffectLimits) *int) globalSettingSpec {
	return globalSettingSpec{key: key, limit: &affectLimitSetting{
		desc: desc, placeholder: "<int>", format: "%d",
		get: func(limits *affect.AffectLimits) any { return *field(limits) },
		apply: func(limits *affect.AffectLimits, value string) (string, bool) {
			n, err := strconv.Atoi(value)
			if err != nil || n < 1 {
				return key + uiText("must_be_1"), false
			}
			*field(limits) = n
			return value, true
		},
	}}
}

type agentSettingSpec struct {
	key        string
	aliases    []string
	completion func(config.AgentConfig, CompletionContext) cmdNode
	format     func(config.AgentConfig, bool, bool) string
	apply      func(agentSettingEdit) agentSettingResult
}

type agentSettingEdit struct {
	model     *Model
	agent     *config.AgentConfig
	key       string
	args      []string
	value     string
	wasActive bool
}

type agentSettingResult struct {
	message string
	cmd     tea.Cmd
	done    bool
}

func credentialStatus(hasKey bool) string {
	if hasKey {
		return uiText("status_set")
	}
	return uiText("status_missing")
}

func settingOptions(values []string, description string) []cmdNode {
	out := make([]cmdNode, 0, len(values))
	for _, value := range values {
		out = append(out, cmdNode{Name: value, Desc: description, AutoGo: true})
	}
	return out
}

func settingBoolText(value bool) string {
	if value {
		return uiText("setting_value_yes")
	}
	return uiText("setting_value_no")
}

func settingBoolOptions(yes, no string) []cmdNode {
	return []cmdNode{
		{Name: "yes", Desc: yes, AutoGo: true},
		{Name: "no", Desc: no, AutoGo: true},
	}
}

func settingValueHint(placeholder, current string) []cmdNode {
	return []cmdNode{{Name: placeholder, Desc: fmt.Sprintf(uiText("current_s"), current), HintOnly: true}}
}

func globalField[T any](key string, field func(*config.GlobalSettings) *T,
	completion func(T) cmdNode, format string, parse func(string) (T, string),
) globalSettingSpec {
	return globalSettingSpec{
		key:        key,
		completion: func(gs config.GlobalSettings) cmdNode { return completion(*field(&gs)) },
		format: func(gs config.GlobalSettings, _ *config.Keystore) string {
			return fmt.Sprintf(format, *field(&gs))
		},
		apply: func(gs *config.GlobalSettings, _ *config.Keystore, raw string) (string, bool) {
			value, message := parse(raw)
			if message != "" {
				return message, false
			}
			*field(gs) = value
			return raw, true
		},
	}
}

func identitySettingValue(raw string) (string, string) { return raw, "" }

func trimmedSettingValue(raw string) (string, string) { return strings.TrimSpace(raw), "" }

func formatSkillRepositories(repositories []string) string {
	if len(repositories) == 0 {
		return "none"
	}
	return strings.Join(repositories, ", ")
}

func integerSetting(key, label string, field func(*config.GlobalSettings) *int, low, high int) globalSettingSpec {
	return globalField(key, field, func(current int) cmdNode {
		return cmdNode{Desc: currentDesc(uiText(label), strconv.Itoa(current)), NeedsArg: true, Children: settingValueHint("<int>", strconv.Itoa(current))}
	}, "%d", func(v string) (int, string) {
		n, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil || n < low || n > high {
			return 0, fmt.Sprintf(uiText("research_setting_range"), low, high)
		}
		return n, ""
	})
}

func attachmentSetting(key string, field func(*config.AttachmentLimits) *int, low, high, ishMax int) globalSettingSpec {
	spec := integerSetting(key, key, func(gs *config.GlobalSettings) *int {
		gs.AttachmentLimits = gs.AttachmentLimits.Effective(IsIPhoneMode())
		return field(&gs.AttachmentLimits)
	}, low, high)
	apply := spec.apply
	spec.apply = func(gs *config.GlobalSettings, ks *config.Keystore, raw string) (string, bool) {
		if IsIPhoneMode() {
			n, err := strconv.Atoi(strings.TrimSpace(raw))
			if err != nil || n < 1 || n > ishMax {
				return fmt.Sprintf(uiText("research_setting_range"), 1, ishMax), false
			}
		}
		return apply(gs, ks, raw)
	}
	return spec
}

var globalSettingSpecs = []globalSettingSpec{
	{key: "language",
		completion: func(_ config.GlobalSettings) cmdNode {
			return cmdNode{Desc: currentDesc(uiText("language_setting"), uiLanguages[uiLanguage.Load()]), NeedsArg: true, Children: uiLanguageOptions()}
		},
		format: func(_ config.GlobalSettings, _ *config.Keystore) string { return uiLanguages[uiLanguage.Load()] },
	},
	{key: "skill_repositories",
		completion: func(gs config.GlobalSettings) cmdNode {
			return cmdNode{Desc: currentDesc(uiText("skill_repositories_description"), formatSkillRepositories(gs.SkillRepositories)), NeedsArg: true,
				Children: settingValueHint("<owner/repo,...>", formatSkillRepositories(gs.SkillRepositories))}
		},
		format: func(gs config.GlobalSettings, _ *config.Keystore) string {
			return formatSkillRepositories(gs.SkillRepositories)
		},
		apply: func(gs *config.GlobalSettings, _ *config.Keystore, v string) (string, bool) {
			repositories := []string{}
			if !strings.EqualFold(strings.TrimSpace(v), "none") {
				for _, item := range strings.Split(v, ",") {
					repo := config.NormalizeSkillRepository(item)
					if repo == "" {
						return fmt.Sprintf(uiText("skill_repository_invalid"), strings.TrimSpace(item)), false
					}
					if !slices.Contains(repositories, repo) {
						repositories = append(repositories, repo)
					}
				}
			}
			gs.SkillRepositories = repositories
			gs.SkillRepositoriesOptedIn = true
			return formatSkillRepositories(repositories), true
		},
	},
	globalField("user_name", func(gs *config.GlobalSettings) *string { return &gs.UserName },
		func(current string) cmdNode {
			return cmdNode{Desc: fmt.Sprintf(uiText("display_name_cur_s"), current), NeedsArg: true, Children: settingValueHint("<name>", current)}
		},
		"%s", identitySettingValue,
	),
	globalField("user_color", func(gs *config.GlobalSettings) *string { return &gs.UserColor },
		func(current string) cmdNode {
			return cmdNode{Desc: fmt.Sprintf(uiText("user_badge_color_cur_s"), current), NeedsArg: true, Children: settingValueHint("<hex_or_color>", current)}
		},
		"%s", identitySettingValue,
	),
	{key: string(userHighlightTarget),
		completion: func(gs config.GlobalSettings) cmdNode {
			return cmdNode{Desc: uiText("user_message_highlight_cur") + gs.UserMessageHighlightColor + ")", AutoGo: true, Children: highlightCompletionNodes(userHighlightTarget)}
		},
		format: func(gs config.GlobalSettings, _ *config.Keystore) string { return gs.UserMessageHighlightColor },
		apply: func(gs *config.GlobalSettings, _ *config.Keystore, v string) (string, bool) {
			target := userHighlightTarget
			color, ok := config.NormalizeHighlightColor(v, target == userHighlightTarget)
			if !ok {
				return target.colorHint(), false
			}
			*target.value(gs) = color
			v = color
			return v, true
		},
	},
	{key: string(agentHighlightTarget),
		completion: func(gs config.GlobalSettings) cmdNode {
			return cmdNode{Desc: uiText("agent_response_highlight_cur") + gs.AgentMessageHighlightColor + ")", AutoGo: true, Children: highlightCompletionNodes(agentHighlightTarget)}
		},
		format: func(gs config.GlobalSettings, _ *config.Keystore) string { return gs.AgentMessageHighlightColor },
		apply: func(gs *config.GlobalSettings, _ *config.Keystore, v string) (string, bool) {
			target := agentHighlightTarget
			color, ok := config.NormalizeHighlightColor(v, target == userHighlightTarget)
			if !ok {
				return target.colorHint(), false
			}
			*target.value(gs) = color
			v = color
			return v, true
		},
	},
	{key: "input_border",
		completion: func(gs config.GlobalSettings) cmdNode {
			return cmdNode{Desc: fmt.Sprintf(uiText("input_box_border_cur_s"), gs.InputBorder), NeedsArg: true, Children: settingOptions([]string{
				config.InputBorderDouble, config.InputBorderBold, config.InputBorderRounded, config.InputBorderNone,
			}, uiText("input_border_style"))}
		},
		format: func(gs config.GlobalSettings, _ *config.Keystore) string { return gs.InputBorder },
		apply: func(gs *config.GlobalSettings, _ *config.Keystore, v string) (string, bool) {
			v = strings.ToLower(strings.TrimSpace(v))
			switch v {
			case config.InputBorderDouble, config.InputBorderBold, config.InputBorderRounded, config.InputBorderNone:
				gs.InputBorder = v
			default:
				return uiText("input_border_must_be_double_bold_rounded"), false
			}
			return v, true
		},
	},
	{key: "input_highlight",
		completion: func(gs config.GlobalSettings) cmdNode {
			options := settingBoolOptions(uiText("command_highlight_yes"), uiText("command_highlight_no"))
			if gs.InputBorder == config.InputBorderNone {
				options = options[:1]
				options[0].Desc = uiText("always_on_with_no_border")
			}
			return cmdNode{Desc: fmt.Sprintf(uiText("theme_background_behind_input_cur"), settingBoolText(gs.InputHighlight)), NeedsArg: true, Children: options}
		},
		format: func(gs config.GlobalSettings, _ *config.Keystore) string { return settingBoolText(gs.InputHighlight) },
		apply: func(gs *config.GlobalSettings, _ *config.Keystore, v string) (string, bool) {
			enabled, ok := parseBoolFlag(v)
			if !ok {
				return uiText("command_choose_yes_or_no"), false
			}
			if gs.InputBorder == config.InputBorderNone && !enabled {
				return uiText("the_input_highlight_stays_on_while_the"), false
			}
			gs.InputHighlight = enabled
			return settingBoolText(enabled), true
		},
	},
	{key: "chat_width_percent",
		completion: func(gs config.GlobalSettings) cmdNode {
			return cmdNode{Desc: fmt.Sprintf(uiText("chat_width_20_100_cur"), gs.ChatWidthPercent), NeedsArg: true, Children: settingOptions([]string{"60", "70", "80", "90", "100"}, uiText("chat_block_width_percentage"))}
		},
		format: func(gs config.GlobalSettings, _ *config.Keystore) string { return strconv.Itoa(gs.ChatWidthPercent) },
		apply: func(gs *config.GlobalSettings, _ *config.Keystore, v string) (string, bool) {
			n, err := strconv.Atoi(v)
			if err != nil || n < 20 || n > 100 {
				return uiText("chat_width_percent_must_be_between_20"), false
			}
			gs.ChatWidthPercent = n
			SetChatWidthPercent(n)
			return v, true
		},
	},
	{key: "chat_alignment",
		completion: func(gs config.GlobalSettings) cmdNode {
			return cmdNode{Desc: fmt.Sprintf(uiText("block_alignment_cur_s"), gs.ChatAlignment), NeedsArg: true, Children: settingOptions([]string{"user_right", "agents_right", "both_left", "both_right"}, uiText("chat_alignment_mode"))}
		},
		format: func(gs config.GlobalSettings, _ *config.Keystore) string { return gs.ChatAlignment },
		apply: func(gs *config.GlobalSettings, _ *config.Keystore, v string) (string, bool) {
			norm := strings.ToLower(strings.TrimSpace(v))
			switch norm {
			case "user_right", "ur":
				norm = "user_right"
			case "agents_right", "user_left", "ar", "ul":
				norm = "agents_right"
			case "both_left", "left", "bl":
				norm = "both_left"
			case "both_right", "right", "br":
				norm = "both_right"
			default:
				return uiText("chat_alignment_must_be_user_right_agents"), false
			}
			gs.ChatAlignment = norm
			SetChatAlignment(norm)
			return norm, true
		},
	},
	{key: "embedding_provider",
		completion: func(gs config.GlobalSettings) cmdNode {
			return cmdNode{Desc: fmt.Sprintf(uiText("embedding_backend_cur_s"), gs.EmbeddingProvider), NeedsArg: true, Children: settingOptions([]string{"disabled", "auto", "local", "gemini", "openai"}, uiText("embedding_provider_2"))}
		},
		format: func(gs config.GlobalSettings, _ *config.Keystore) string { return gs.EmbeddingProvider },
		apply: func(gs *config.GlobalSettings, _ *config.Keystore, v string) (string, bool) {
			l := strings.ToLower(strings.TrimSpace(v))
			if l != "disabled" && l != "auto" && l != "local" && l != "gemini" && l != "openai" {
				return uiText("embedding_provider_must_be_disabled_auto_local"), false
			}
			gs.EmbeddingProvider = l
			return v, true
		},
	},
	{key: "embedding_model",
		completion: func(gs config.GlobalSettings) cmdNode {
			return cmdNode{Desc: fmt.Sprintf(uiText("episodic_embeddings_cur_s"), gs.EmbeddingModel), NeedsArg: true, Children: settingOptions([]string{
				"gemini-embedding-2",
				"gemini-embedding-2-preview",
				"gemini-embedding-001",
				"text-embedding-3-small",
				"text-embedding-3-large",
				"sentence-transformers/all-MiniLM-L6-v2",
				"sentence-transformers/all-MiniLM-L12-v2",
				"setu4993/LaBSE",
				"setu4993/LEALLA-small",
				"setu4993/LEALLA-base",
				"setu4993/LEALLA-large",
			}, uiText("embedding_model"))}
		},
		format: func(gs config.GlobalSettings, _ *config.Keystore) string { return gs.EmbeddingModel },
		apply: func(gs *config.GlobalSettings, _ *config.Keystore, v string) (string, bool) {
			gs.EmbeddingModel = strings.TrimSpace(v)
			return v, true
		},
	},
	{key: "embedding_base_url",
		completion: func(gs config.GlobalSettings) cmdNode {
			return cmdNode{Desc: fmt.Sprintf(uiText("online_embedding_url_cur_s"), gs.EmbeddingBaseURL), NeedsArg: true, Children: settingOptions([]string{
				"https://generativelanguage.googleapis.com/v1beta",
				"https://api.openai.com/v1",
				"https://openrouter.ai/api/v1",
				"http://localhost:11434/v1",
			}, uiText("embedding_base_url"))}
		},
		format: func(gs config.GlobalSettings, _ *config.Keystore) string { return gs.EmbeddingBaseURL },
		apply: func(gs *config.GlobalSettings, _ *config.Keystore, v string) (string, bool) {
			gs.EmbeddingBaseURL = strings.TrimSpace(v)
			return v, true
		},
	},
	{key: "embedding_api_key",
		completion: func(_ config.GlobalSettings) cmdNode {
			return cmdNode{Desc: uiText("api_key_for_online_embedding"), NeedsArg: true, Children: []cmdNode{{Name: "<api_key>", Desc: uiText("gemini_openai_openrouter_api_key"), HintOnly: true}}}
		},
		secret: true,
		format: func(_ config.GlobalSettings, ks *config.Keystore) string {
			return credentialStatus(ks != nil && ks.GetEmbeddingAPIKey() != "")
		},
		apply: func(_ *config.GlobalSettings, ks *config.Keystore, v string) (string, bool) {
			if ks == nil {
				return uiText("keystore_unavailable"), false
			}
			if err := ks.SetEmbeddingAPIKey(v); err != nil {
				return fmt.Sprintf(uiText("keystore_save_failed_v"), err), false
			}
			if strings.TrimSpace(v) == "" {
				return uiText("cleared_embedding_api_key_from_keystore"), true
			}
			return uiText("updated_embedding_api_key_in_keystore"), true
		},
	},
	globalField("tool_result_visibility", func(gs *config.GlobalSettings) *string { return &gs.ToolResultVisibility },
		func(current string) cmdNode {
			return cmdNode{Desc: fmt.Sprintf(uiText("intercom_tool_visibility_cur_s"), current), NeedsArg: true, Children: settingOptions([]string{"private", "public"}, uiText("intercom_tool_output_visibility"))}
		},
		"%s", func(v string) (string, string) {
			if v != "private" && v != "public" {
				return "", uiText("tool_result_visibility_must_be_private_or")
			}
			return v, ""
		},
	),
	globalField("precompress_mode", func(gs *config.GlobalSettings) *string { return &gs.PrecompressMode },
		func(current string) cmdNode {
			return cmdNode{Desc: fmt.Sprintf(uiText("pre_compress_model_cur_s"), current), NeedsArg: true, Children: settingOptions([]string{"self", "borrow"}, uiText("pre_execution_compression_mode"))}
		},
		"%s", func(v string) (string, string) {
			if v != "self" && v != "borrow" {
				return "", uiText("precompress_mode_must_be_self_or_borrow")
			}
			return v, ""
		},
	),
	attachmentSetting("attachment_max_lines", func(a *config.AttachmentLimits) *int { return &a.AttachmentMaxLines }, 0, 2147483647, 1500),
	attachmentSetting("attachment_max_kb", func(a *config.AttachmentLimits) *int { return &a.AttachmentMaxKB }, 1, config.MaxAttachmentKB, 512),
	attachmentSetting("attachment_folder_max_kb", func(a *config.AttachmentLimits) *int { return &a.AttachmentFolderMaxKB }, 1, config.MaxAttachmentKB, 120),
	globalField("tool_output_context_lines", func(gs *config.GlobalSettings) *int { return &gs.ToolOutputContextLines },
		func(current int) cmdNode {
			return cmdNode{Desc: currentDesc(uiText("tool_output_context_lines_desc"), strconv.Itoa(max(1, current))), NeedsArg: true, Children: settingValueHint("<lines>", strconv.Itoa(max(1, current)))}
		},
		"%d", func(v string) (int, string) {
			n, err := strconv.Atoi(v)
			if err != nil || n < 1 {
				return 0, uiText("tool_output_context_lines_invalid")
			}
			return n, ""
		},
	),
	globalField("keep_verbatim_count", func(gs *config.GlobalSettings) *int { return &gs.KeepVerbatimCount },
		func(current int) cmdNode {
			return cmdNode{Desc: fmt.Sprintf(uiText("recent_turns_kept_verbatim_cur"), current), NeedsArg: true, Children: settingValueHint("<int>=1", fmt.Sprintf("%d", current))}
		},
		"%d", func(v string) (int, string) {
			n, err := strconv.Atoi(v)
			if err != nil || n < 1 {
				return 0, uiText("keep_verbatim_count_must_be_1")
			}
			return n, ""
		},
	),
	{key: "use_os_keychain",
		completion: func(gs config.GlobalSettings) cmdNode {
			return cmdNode{Desc: fmt.Sprintf(uiText("use_os_keychain_cur_s"), settingBoolText(gs.UseOSKeychain)), NeedsArg: true,
				Children: settingBoolOptions(uiText("command_keychain_yes"), uiText("command_keychain_no"))}
		},
		format: func(gs config.GlobalSettings, _ *config.Keystore) string { return settingBoolText(gs.UseOSKeychain) },
		apply: func(gs *config.GlobalSettings, _ *config.Keystore, value string) (string, bool) {
			useOS, ok := parseBoolFlag(value)
			if !ok {
				return uiText("command_choose_yes_or_no"), false
			}
			gs.UseOSKeychain = useOS
			return settingBoolText(useOS), true
		},
	},
	{key: "thinking_mode",
		completion: func(gs config.GlobalSettings) cmdNode {
			return cmdNode{Desc: currentDesc(uiText("thinking_mode"), gs.ThinkingMode), NeedsArg: true, Children: []cmdNode{
				{Name: "hide", Desc: uiText("thinking_hide"), AutoGo: true},
				{Name: "compact", Desc: uiText("thinking_compact"), AutoGo: true},
				{Name: "show", Desc: uiText("thinking_show"), AutoGo: true},
			}}
		},
		format: func(gs config.GlobalSettings, _ *config.Keystore) string { return gs.ThinkingMode },
		apply: func(gs *config.GlobalSettings, _ *config.Keystore, v string) (string, bool) {
			value := strings.ToLower(strings.TrimSpace(v))
			switch value {
			case "hide", "compact", "show":
				gs.ThinkingMode = value
				return value, true
			}
			return uiText("thinking_options"), false
		},
	},
	{key: "interrupt_mode",
		completion: func(gs config.GlobalSettings) cmdNode {
			return cmdNode{Desc: currentDesc(uiText("interrupt_mode"), gs.InterruptMode), NeedsArg: true, Children: []cmdNode{{Name: "steer", Desc: uiText("interrupt_steer"), AutoGo: true}, {Name: "immediate", Desc: uiText("interrupt_immediate"), AutoGo: true}}}
		},
		format: func(gs config.GlobalSettings, _ *config.Keystore) string { return gs.InterruptMode },
		apply: func(gs *config.GlobalSettings, _ *config.Keystore, v string) (string, bool) {
			value := strings.ToLower(strings.TrimSpace(v))
			if value != "steer" && value != "immediate" {
				return uiText("interrupt_options"), false
			}
			gs.InterruptMode = value
			return value, true
		},
	},
	{key: "image_search_provider",
		completion: func(gs config.GlobalSettings) cmdNode {
			return cmdNode{Desc: currentDesc(uiText("image_provider"), gs.ImageSearchProvider), NeedsArg: true, Children: []cmdNode{{Name: "openverse", Desc: uiText("image_openverse"), AutoGo: true}, {Name: "google", Desc: uiText("google_images_warning"), AutoGo: true}}}
		},
		format: func(gs config.GlobalSettings, _ *config.Keystore) string { return gs.ImageSearchProvider },
		apply: func(gs *config.GlobalSettings, _ *config.Keystore, v string) (string, bool) {
			value := strings.ToLower(strings.TrimSpace(v))
			if value != "openverse" && value != "google" {
				return uiText("image_provider_options"), false
			}
			gs.ImageSearchProvider = value
			return value, true
		},
	},
	{key: "search_provider",
		completion: func(gs config.GlobalSettings) cmdNode {
			return cmdNode{Desc: fmt.Sprintf(uiText("web_search_backend_cur_s"), gs.SearchProvider), NeedsArg: true, Children: settingOptions([]string{"duckduckgo", "searxng"}, uiText("web_search_provider"))}
		},
		format: func(gs config.GlobalSettings, _ *config.Keystore) string { return gs.SearchProvider },
		apply: func(gs *config.GlobalSettings, _ *config.Keystore, v string) (string, bool) {
			l := strings.ToLower(strings.TrimSpace(v))
			if l != "duckduckgo" && l != "searxng" {
				return uiText("search_provider_must_be_duckduckgo_or_searxng"), false
			}
			gs.SearchProvider = l
			return v, true
		},
	},
	globalField("searxng_url", func(gs *config.GlobalSettings) *string { return &gs.SearXNGURL },
		func(current string) cmdNode {
			return cmdNode{Desc: fmt.Sprintf(uiText("searxng_url_cur_s"), current), NeedsArg: true, Children: settingValueHint("<url>", current)}
		},
		"%s", identitySettingValue,
	),
	globalField("search_pacing_delay", func(gs *config.GlobalSettings) *float64 { return &gs.SearchPacingDelay },
		func(current float64) cmdNode {
			return cmdNode{Desc: fmt.Sprintf(uiText("search_delay_sec_cur_1f"), current), NeedsArg: true, Children: settingValueHint("<seconds>", fmt.Sprintf("%.1f", current))}
		},
		"%.1f", func(v string) (float64, string) {
			f, err := strconv.ParseFloat(v, 64)
			if err != nil {
				return 0, uiText("invalid_float") + v
			}
			return f, ""
		},
	),
	integerSetting("max_research_agents", "research_agents", func(gs *config.GlobalSettings) *int { return &gs.MaxResearchAgents }, 1, 10),
	integerSetting("research_context_tokens", "research_context", func(gs *config.GlobalSettings) *int { return &gs.ResearchContextTokens }, 2048, 128000),
	integerSetting("research_min_length", "research_length", func(gs *config.GlobalSettings) *int { return &gs.ResearchMinLength }, 256, 32000),
	integerSetting("research_report_attempts", "research_attempts", func(gs *config.GlobalSettings) *int { return &gs.ResearchReportAttempts }, 10, 100),
	globalField("max_search_results", func(gs *config.GlobalSettings) *int { return &gs.MaxSearchResults },
		func(current int) cmdNode {
			return cmdNode{Desc: fmt.Sprintf(uiText("max_search_results_cur_d"), current), NeedsArg: true, Children: settingValueHint("<int>", fmt.Sprintf("%d", current))}
		},
		"%d", func(v string) (int, string) {
			n, err := strconv.Atoi(v)
			if err != nil || n < 1 {
				return 0, uiText("max_search_results_must_be_1")
			}
			return n, ""
		},
	),
	globalField("scraper_max_bytes", func(gs *config.GlobalSettings) *int64 { return &gs.ScraperMaxBytes },
		func(current int64) cmdNode {
			return cmdNode{Desc: fmt.Sprintf(uiText("max_scrape_bytes_cur_d"), current), NeedsArg: true, Children: settingValueHint("<bytes>", fmt.Sprintf("%d", current))}
		},
		"%d", func(v string) (int64, string) {
			n, err := strconv.ParseInt(v, 10, 64)
			if err != nil || n < 1024 {
				return 0, uiText("scraper_max_bytes_must_be_1024")
			}
			return n, ""
		},
	),
	globalField("scraper_timeout", func(gs *config.GlobalSettings) *float64 { return &gs.ScraperTimeout },
		func(current float64) cmdNode {
			return cmdNode{Desc: fmt.Sprintf(uiText("scraper_timeout_sec_cur_1f"), current), NeedsArg: true, Children: settingValueHint("<seconds>", fmt.Sprintf("%.1f", current))}
		},
		"%.1f", func(v string) (float64, string) {
			f, err := strconv.ParseFloat(v, 64)
			if err != nil || f <= 0 {
				return 0, uiText("scraper_timeout_must_be_0")
			}
			return f, ""
		},
	),
	globalField("scraper_max_tokens", func(gs *config.GlobalSettings) *int { return &gs.ScraperMaxTokens },
		func(current int) cmdNode {
			return cmdNode{Desc: fmt.Sprintf(uiText("scraper_max_tokens_cur_d"), current), NeedsArg: true, Children: settingValueHint("<tokens>", fmt.Sprintf("%d", current))}
		},
		"%d", func(v string) (int, string) {
			n, err := strconv.Atoi(v)
			if err != nil || n < 100 {
				return 0, uiText("scraper_max_tokens_must_be_100")
			}
			return n, ""
		},
	),
	globalField("max_api_retries", func(gs *config.GlobalSettings) *int { return &gs.MaxAPIRetries },
		func(current int) cmdNode {
			return cmdNode{Desc: fmt.Sprintf(uiText("max_api_retries_cur_d"), current), NeedsArg: true, Children: settingValueHint("<int>", fmt.Sprintf("%d", current))}
		},
		"%d", func(v string) (int, string) {
			n, err := strconv.Atoi(v)
			if err != nil || n < 1 {
				return 0, uiText("max_api_retries_must_be_1")
			}
			return n, ""
		},
	),
	globalField("api_retry_delay", func(gs *config.GlobalSettings) *float64 { return &gs.APIRetryDelay },
		func(current float64) cmdNode {
			return cmdNode{Desc: fmt.Sprintf(uiText("api_retry_delay_sec_cur"), current), NeedsArg: true, Children: settingValueHint("<seconds>", fmt.Sprintf("%.1f", current))}
		},
		"%.1f", func(v string) (float64, string) {
			f, err := strconv.ParseFloat(v, 64)
			if err != nil {
				return 0, uiText("invalid_float") + v
			}
			return f, ""
		},
	),
	globalField("quota_retry_delay", func(gs *config.GlobalSettings) *float64 { return &gs.QuotaRetryDelay },
		func(current float64) cmdNode {
			return cmdNode{Desc: fmt.Sprintf(uiText("quota_retry_delay_sec_cur"), current), NeedsArg: true, Children: settingValueHint("<seconds>", fmt.Sprintf("%.1f", current))}
		},
		"%.1f", func(v string) (float64, string) {
			f, err := strconv.ParseFloat(v, 64)
			if err != nil {
				return 0, uiText("invalid_float") + v
			}
			return f, ""
		},
	),
	globalField("stream_retry_delay", func(gs *config.GlobalSettings) *float64 { return &gs.StreamRetryDelay },
		func(current float64) cmdNode {
			return cmdNode{Desc: fmt.Sprintf(uiText("stream_retry_delay_sec_cur"), current), NeedsArg: true, Children: settingValueHint("<seconds>", fmt.Sprintf("%.1f", current))}
		},
		"%.1f", func(v string) (float64, string) {
			f, err := strconv.ParseFloat(v, 64)
			if err != nil || f <= 0 {
				return 0, uiText("stream_retry_delay_must_be_0")
			}
			return f, ""
		},
	),
	{key: "mesh_relay_url",
		completion: func(gs config.GlobalSettings) cmdNode {
			status := credentialStatus(gs.MeshRelayURL != "")
			return cmdNode{Desc: fmt.Sprintf(uiText("default_mesh_relay_url_cur"), status), NeedsArg: true, Children: settingValueHint("<url>", status)}
		},
		format: func(gs config.GlobalSettings, _ *config.Keystore) string {
			return credentialStatus(gs.MeshRelayURL != "")
		},
		apply: func(gs *config.GlobalSettings, _ *config.Keystore, v string) (string, bool) {
			gs.MeshRelayURL = strings.TrimSpace(v)
			return credentialStatus(gs.MeshRelayURL != ""), true
		},
	},
	globalField("mesh_poll_interval", func(gs *config.GlobalSettings) *float64 { return &gs.MeshPollInterval },
		func(current float64) cmdNode {
			return cmdNode{Desc: fmt.Sprintf(uiText("mesh_poll_interval_sec_cur"), current), NeedsArg: true, Children: settingValueHint("<seconds>=10", fmt.Sprintf("%.1f", current))}
		},
		"%.1f", func(v string) (float64, string) {
			f, err := strconv.ParseFloat(v, 64)
			if err != nil || f < 10 {
				return 0, uiText("mesh_poll_interval_must_be_10")
			}
			return f, ""
		},
	),
	globalField("mesh_dispatch_wait_seconds", func(gs *config.GlobalSettings) *int { return &gs.MeshDispatchWaitSeconds },
		func(current int) cmdNode {
			return cmdNode{Desc: fmt.Sprintf(uiText("dispatch_wait_sec_cur_d"), current), NeedsArg: true, Children: settingValueHint("<seconds>=10", fmt.Sprintf("%d", current))}
		},
		"%d", func(v string) (int, string) {
			n, err := strconv.Atoi(v)
			if err != nil || n < 10 {
				return 0, uiText("mesh_dispatch_wait_seconds_must_be_10")
			}
			return n, ""
		},
	),
	floatLimit("affect_max_acute_delta_per_turn", func() string { return uiText("max_acute_delta_cur_3g") }, func(limits *affect.AffectLimits) *float64 { return &limits.MaxAcuteDeltaPerTurn }),
	floatLimit("affect_max_drive_delta_per_turn", func() string { return uiText("max_drive_delta_cur_3g") }, func(limits *affect.AffectLimits) *float64 { return &limits.MaxDriveDeltaPerTurn }),
	intLimit("affect_max_active_desires", func() string { return uiText("max_active_desires_cur_d") }, func(limits *affect.AffectLimits) *int { return &limits.MaxActiveDesires }),
	intLimit("affect_sentiment_prompt_limit", func() string { return uiText("sentiment_prompt_limit_cur_d") }, func(limits *affect.AffectLimits) *int { return &limits.SentimentPromptLimit }),
	floatLimit("affect_salience_core_threshold", func() string { return uiText("salience_threshold_cur_3g") }, func(limits *affect.AffectLimits) *float64 { return &limits.SalienceCoreThreshold }),
	floatLimit("affect_acute_effective_weight", func() string { return uiText("acute_effective_weight_cur_3g") }, func(limits *affect.AffectLimits) *float64 { return &limits.AcuteEffectiveWeight }),
	floatLimit("affect_episodic_semantic_weight", func() string { return uiText("episodic_semantic_w_cur_3g") }, func(limits *affect.AffectLimits) *float64 { return &limits.EpisodicBlend.Semantic }),
	floatLimit("affect_episodic_affect_weight", func() string { return uiText("episodic_affect_w_cur_3g") }, func(limits *affect.AffectLimits) *float64 { return &limits.EpisodicBlend.Affect }),
	floatLimit("affect_episodic_salience_weight", func() string { return uiText("episodic_salience_w_cur_3g") }, func(limits *affect.AffectLimits) *float64 { return &limits.EpisodicBlend.Salience }),
	floatLimit("affect_tts_speed_max_offset", func() string { return uiText("tts_speed_max_offset_cur") }, func(limits *affect.AffectLimits) *float64 { return &limits.TTSSpeedMaxOffset }),
	floatLimit("affect_intercom_contagion_gain", func() string { return uiText("intercom_contagion_cur_3g") }, func(limits *affect.AffectLimits) *float64 { return &limits.IntercomContagionGain }),
	floatLimit("affect_loneliness_sad_pull", func() string { return uiText("loneliness_sad_pull_cur_3g") }, func(limits *affect.AffectLimits) *float64 { return &limits.LonelinessSadPull }),
	floatLimit("affect_low_purpose_sad_pull", func() string { return uiText("low_purpose_sad_pull_cur") }, func(limits *affect.AffectLimits) *float64 { return &limits.LowPurposeSadPull }),
	floatLimit("affect_sentiment_bias_cap", func() string { return uiText("sentiment_bias_cap_cur_3g") }, func(limits *affect.AffectLimits) *float64 { return &limits.SentimentBiasCap }),
}

func providerOptions(base string, names bool) ([]cmdNode, string) {
	var options []cmdNode
	current := ""
	for _, preset := range providerPresets {
		name, desc := preset.baseURL, uiText("provider_base_url")
		if names {
			name, desc = preset.id, uiText("provider_preset")
			if name == "custom" {
				name = "ollama"
			}
			if strings.TrimSuffix(base, "/") == strings.TrimSuffix(preset.baseURL, "/") {
				current = name
			}
		}
		options = append(options, cmdNode{Name: name, Desc: desc, AutoGo: true})
	}
	markCurrent(options, current)
	return options, current
}

func affectChoice(key, invalid string, field func(*config.AgentConfig) *string, choices []string) agentSettingSpec {
	current := func(a config.AgentConfig) string {
		value := *field(&a)
		if value == "" {
			return choices[0]
		}
		return value
	}
	return agentSettingSpec{key: key,
		completion: func(a config.AgentConfig, _ CompletionContext) cmdNode {
			return cmdNode{Desc: currentDesc(uiText(key), current(a)), NeedsArg: true, Children: settingOptions(choices, uiText(key))}
		},
		format: func(a config.AgentConfig, _, _ bool) string { return current(a) },
		apply: func(edit agentSettingEdit) agentSettingResult {
			v := strings.ToLower(edit.value)
			if v != choices[0] && v != choices[1] {
				return agentSettingResult{cmd: edit.model.showToast(toastError, uiText(invalid)), done: true}
			}
			*field(edit.agent) = v
			return agentSettingResult{message: fmt.Sprintf(uiText("agent_setting_updated"), edit.agent.Name, key, v)}
		},
	}
}

func durationSetting(key string, field func(*config.AffectDurations) *float64) agentSettingSpec {
	current := func(a config.AgentConfig) string {
		d := a.AffectDurations.Effective()
		return strconv.FormatFloat(*field(&d), 'f', -1, 64) + "×"
	}
	const bounds = "0.01–100×"
	return agentSettingSpec{key: key,
		completion: func(a config.AgentConfig, _ CompletionContext) cmdNode {
			return cmdNode{Desc: currentDesc(bounds, current(a)), NeedsArg: true, Children: settingValueHint(bounds, current(a))}
		},
		format: func(a config.AgentConfig, _, _ bool) string { return current(a) },
		apply: func(edit agentSettingEdit) agentSettingResult {
			v, err := strconv.ParseFloat(edit.value, 64)
			if err != nil || !config.ValidDurationMultiplier(v) {
				return agentSettingResult{cmd: edit.model.showToast(toastError, key+" "+bounds), done: true}
			}
			*field(&edit.agent.AffectDurations) = v
			return agentSettingResult{message: fmt.Sprintf(uiText("agent_setting_updated"), edit.agent.Name, key, current(*edit.agent))}
		},
	}
}

var agentSettingSpecs = []agentSettingSpec{
	{key: "name",
		completion: func(ag config.AgentConfig, _ CompletionContext) cmdNode {
			return cmdNode{Desc: fmt.Sprintf(uiText("agent_name_cur_s"), ag.Name), NeedsArg: true, Children: settingValueHint("<new_name>", ag.Name)}
		},
		format: func(ag config.AgentConfig, _ bool, _ bool) string { return ag.Name },
		apply:  applyAgentName,
	},
	{key: "model",
		completion: func(ag config.AgentConfig, _ CompletionContext) cmdNode {
			return cmdNode{Desc: fmt.Sprintf(uiText("model_identifier_cur_s"), ag.Model), NeedsArg: true, Children: settingValueHint("<model_id>", ag.Model)}
		},
		format: func(ag config.AgentConfig, _ bool, _ bool) string { return ag.Model },
		apply: func(edit agentSettingEdit) agentSettingResult {
			target := edit.agent
			val := edit.value
			target.Model = val
			return agentSettingResult{message: fmt.Sprintf("%s model = %s", target.Name, val)}
		},
	},
	{key: "base_url",
		completion: func(ag config.AgentConfig, _ CompletionContext) cmdNode {
			options, _ := providerOptions(ag.BaseURL, false)
			return cmdNode{Desc: fmt.Sprintf(uiText("api_base_url_cur_s"), ag.BaseURL), NeedsArg: true, Children: options}
		},
		format: func(ag config.AgentConfig, _ bool, _ bool) string { return ag.BaseURL },
		apply: func(edit agentSettingEdit) agentSettingResult {
			target := edit.agent
			val := edit.value
			target.BaseURL = val
			return agentSettingResult{message: fmt.Sprintf("%s base_url = %s", target.Name, val)}
		},
	},
	{key: "provider",
		completion: func(ag config.AgentConfig, _ CompletionContext) cmdNode {
			options, current := providerOptions(ag.BaseURL, true)
			return cmdNode{Desc: currentDesc(uiText("quick_preset_for_base_url"), current), NeedsArg: true, Children: options}
		},
		apply: func(edit agentSettingEdit) agentSettingResult {
			m := edit.model
			target := edit.agent
			val := edit.value
			switch strings.ToLower(val) {
			case "openrouter":
				target.BaseURL = "https://openrouter.ai/api/v1"
			case "openai":
				target.BaseURL = "https://api.openai.com/v1"
			case "anthropic":
				target.BaseURL = "https://api.anthropic.com/v1"
			case "gemini":
				target.BaseURL = "https://generativelanguage.googleapis.com/v1beta"
			case "gemini_openai":
				target.BaseURL = "https://generativelanguage.googleapis.com/v1beta/openai/"
			case "oauth", "chatgpt":
				target.BaseURL = "https://chatgpt.com/backend-api/codex"
			case "ollama", "local":
				target.BaseURL = "http://localhost:11434/v1"
			default:
				return agentSettingResult{cmd: m.showToast(toastError, uiText("unknown_provider_preset")+val), done: true}
			}
			return agentSettingResult{message: fmt.Sprintf("%s base_url = %s", target.Name, target.BaseURL)}
		},
	},
	{key: "api_key",
		completion: func(_ config.AgentConfig, _ CompletionContext) cmdNode {
			return cmdNode{Desc: uiText("set_api_key_in_keystore"), NeedsArg: true, Children: []cmdNode{{Name: "<api_key>", Desc: uiText("stored_securely_in_keystore"), HintOnly: true}}}
		},
		format: func(_ config.AgentConfig, hasKey bool, _ bool) string { return credentialStatus(hasKey) },
		apply: func(edit agentSettingEdit) agentSettingResult {
			m := edit.model
			target := edit.agent
			val := edit.value
			if err := m.orch.Keystore.SetAgentAPIKey(target.Name, false, val); err != nil {
				return agentSettingResult{cmd: m.showToast(toastError, uiText("keystore_save_failed")+err.Error()), done: true}
			}
			return agentSettingResult{cmd: m.showToast(toastSuccess, fmt.Sprintf(uiText("updated_s_api_key_in"), target.Name)), done: true}
		},
	},
	{key: "backstory",
		completion: func(ag config.AgentConfig, _ CompletionContext) cmdNode {
			return cmdNode{Desc: currentDesc(uiText("persona_system_backstory"), credentialStatus(ag.Backstory != "")), NeedsArg: true, Children: []cmdNode{{Name: "<backstory_text...>", Desc: uiText("multi_word_backstory_allowed"), HintOnly: true, Variadic: true}}}
		},
		apply: func(edit agentSettingEdit) agentSettingResult {
			target := edit.agent
			val := edit.value
			target.Backstory = val
			return agentSettingResult{message: fmt.Sprintf(uiText("updated_s_backstory"), target.Name)}
		},
	},
	{key: "pronouns",
		completion: func(ag config.AgentConfig, _ CompletionContext) cmdNode {
			return cmdNode{Desc: fmt.Sprintf(uiText("pronouns_cur_s"), ag.Pronouns), NeedsArg: true, Children: settingOptions([]string{"she/her", "he/him", "neither"}, uiText("persona_pronouns"))}
		},
		format: func(ag config.AgentConfig, _ bool, _ bool) string { return ag.Pronouns },
		apply: func(edit agentSettingEdit) agentSettingResult {
			m := edit.model
			target := edit.agent
			val := edit.value
			p := strings.ToLower(val)
			if p != "she/her" && p != "he/him" && p != "neither" {
				return agentSettingResult{cmd: m.showToast(toastError, uiText("pronouns_must_be_she_her")), done: true}
			}
			target.Pronouns = p
			return agentSettingResult{message: fmt.Sprintf("%s pronouns = %s", target.Name, p)}
		},
	},
	{key: "color",
		completion: func(ag config.AgentConfig, _ CompletionContext) cmdNode {
			return cmdNode{Desc: fmt.Sprintf(uiText("accent_color_cur_s"), ag.Color), NeedsArg: true, Children: settingOptions([]string{"#00FFFF", "#FF00FF", "#FF69B4", "#BD93F9", "#87CEFA", "#50FA7B", "#F1FA8C", "#FFD700", "#FFB86C", "#FF5555", "#F8F8F2"}, uiText("color_hex_or_name"))}
		},
		format: func(ag config.AgentConfig, _ bool, _ bool) string { return ag.Color },
		apply: func(edit agentSettingEdit) agentSettingResult {
			target := edit.agent
			val := edit.value
			target.Color = normalizeAgentColor(val, target.Color)
			return agentSettingResult{message: fmt.Sprintf("%s color = %s", target.Name, target.Color)}
		},
	},
	{key: "is_capable_vision",
		aliases: []string{"vision"},
		completion: func(ag config.AgentConfig, _ CompletionContext) cmdNode {
			return cmdNode{Desc: fmt.Sprintf(uiText("vision_support_cur_s"), settingBoolText(ag.IsCapableVision)), NeedsArg: true,
				Children: settingBoolOptions(uiText("command_vision_yes"), uiText("command_vision_no"))}
		},
		format: func(ag config.AgentConfig, _ bool, _ bool) string { return settingBoolText(ag.IsCapableVision) },
		apply: func(edit agentSettingEdit) agentSettingResult {
			m := edit.model
			target := edit.agent
			val := edit.value
			b, ok := parseBoolFlag(val)
			if !ok {
				return agentSettingResult{cmd: m.showToast(toastError, uiText("command_choose_yes_or_no")), done: true}
			}
			target.IsCapableVision = b
			return agentSettingResult{message: fmt.Sprintf(uiText("agent_setting_updated"), target.Name, edit.key, settingBoolText(b))}
		},
	},
	{key: "enable_streaming",
		aliases: []string{"streaming"},
		completion: func(ag config.AgentConfig, _ CompletionContext) cmdNode {
			return cmdNode{Desc: fmt.Sprintf(uiText("stream_responses_cur_s"), settingBoolText(ag.StreamingEnabled())), NeedsArg: true,
				Children: settingBoolOptions(uiText("command_streaming_yes"), uiText("command_streaming_no"))}
		},
		format: func(ag config.AgentConfig, _ bool, _ bool) string { return settingBoolText(ag.StreamingEnabled()) },
		apply: func(edit agentSettingEdit) agentSettingResult {
			m := edit.model
			target := edit.agent
			val := edit.value
			b, ok := parseBoolFlag(val)
			if !ok {
				return agentSettingResult{cmd: m.showToast(toastError, uiText("command_choose_yes_or_no")), done: true}
			}
			target.EnableStreaming = &b
			return agentSettingResult{message: fmt.Sprintf(uiText("agent_setting_updated"), target.Name, edit.key, settingBoolText(b))}
		},
	},
	{key: "timeout",
		completion: func(ag config.AgentConfig, _ CompletionContext) cmdNode {
			return cmdNode{Desc: fmt.Sprintf(uiText("agent_timeout_seconds"), ag.RequestTimeoutSeconds()), NeedsArg: true}
		},
		format: func(ag config.AgentConfig, _ bool, _ bool) string { return strconv.Itoa(ag.RequestTimeoutSeconds()) },
		apply: func(edit agentSettingEdit) agentSettingResult {
			n, err := strconv.ParseInt(edit.value, 10, 32)
			if err != nil || n <= 0 {
				return agentSettingResult{cmd: edit.model.showToast(toastError, uiText("agent_timeout_invalid")), done: true}
			}
			edit.agent.TimeoutSeconds = int(n)
			return agentSettingResult{message: fmt.Sprintf("%s timeout = %ds", edit.agent.Name, n)}
		},
	},
	{key: "reasoning_effort",
		completion: func(ag config.AgentConfig, _ CompletionContext) cmdNode {
			return cmdNode{Desc: fmt.Sprintf(uiText("reasoning_effort_cur_s"), ag.ReasoningEffort), NeedsArg: true, Children: settingOptions([]string{"none", "low", "medium", "high"}, uiText("reasoning_effort_level"))}
		},
		format: func(ag config.AgentConfig, _ bool, _ bool) string { return ag.ReasoningEffort },
		apply: func(edit agentSettingEdit) agentSettingResult {
			m := edit.model
			target := edit.agent
			val := edit.value
			e := val
			switch strings.ToLower(val) {
			case "none", "low", "medium", "high":
				e = strings.ToLower(val)
			}
			if len(strings.Fields(e)) != 1 {
				return agentSettingResult{cmd: m.showToast(toastError, uiText("agent_effort_invalid")), done: true}
			}
			target.ReasoningEffort = e
			return agentSettingResult{message: fmt.Sprintf("%s reasoning_effort = %s", target.Name, e)}
		},
	},
	{key: "temperature",
		completion: func(ag config.AgentConfig, _ CompletionContext) cmdNode {
			return cmdNode{Desc: fmt.Sprintf(uiText("temperature_cur_2f"), ag.Temperature), NeedsArg: true, Children: settingOptions([]string{"0.0", "0.3", "0.7", "1.0"}, uiText("sampling_temperature"))}
		},
		format: func(ag config.AgentConfig, _ bool, _ bool) string { return fmt.Sprintf("%.2f", ag.Temperature) },
		apply: func(edit agentSettingEdit) agentSettingResult {
			m := edit.model
			target := edit.agent
			val := edit.value
			f, err := strconv.ParseFloat(val, 64)
			if err != nil {
				return agentSettingResult{cmd: m.showToast(toastError, uiText("invalid_float")+val), done: true}
			}
			target.Temperature = f
			return agentSettingResult{message: fmt.Sprintf("%s temperature = %.2f", target.Name, f)}
		},
	},
	{key: "max_tokens",
		completion: func(ag config.AgentConfig, _ CompletionContext) cmdNode {
			return cmdNode{Desc: fmt.Sprintf(uiText("max_context_tokens_cur_d"), ag.MaxTokens), NeedsArg: true, Children: settingOptions([]string{"32000", "64000", "128000", "256000", "1000000"}, uiText("context_limit"))}
		},
		format: func(ag config.AgentConfig, _ bool, _ bool) string { return fmt.Sprintf("%d", ag.MaxTokens) },
		apply: func(edit agentSettingEdit) agentSettingResult {
			m := edit.model
			target := edit.agent
			val := edit.value
			n, err := strconv.Atoi(val)
			if err != nil || n < 1000 {
				return agentSettingResult{cmd: m.showToast(toastError, uiText("max_tokens_must_be_1000")), done: true}
			}
			target.MaxTokens = n
			return agentSettingResult{message: fmt.Sprintf("%s max_tokens = %d", target.Name, n)}
		},
	},
	{key: "subagent_max_tokens",
		completion: func(ag config.AgentConfig, _ CompletionContext) cmdNode {
			return cmdNode{Desc: fmt.Sprintf(uiText("subagent_context_current"), ag.SubagentContextLimit()), NeedsArg: true, Children: settingOptions([]string{"8000", "16000", "32000", "64000", "128000"}, uiText("context_limit"))}
		},
		format: func(ag config.AgentConfig, _ bool, _ bool) string { return strconv.Itoa(ag.SubagentContextLimit()) },
		apply: func(edit agentSettingEdit) agentSettingResult {
			n, err := strconv.Atoi(edit.value)
			if err != nil || n < config.MinSubagentMaxTokens {
				return agentSettingResult{cmd: edit.model.showToast(toastError, fmt.Sprintf(uiText("subagent_context_invalid"), config.MinSubagentMaxTokens)), done: true}
			}
			edit.agent.SubagentMaxTokens = n
			return agentSettingResult{message: fmt.Sprintf(uiText("subagent_context_saved"), edit.agent.Name, n)}
		},
	},
	{key: "token_equivalent_char_number",
		aliases: []string{"chars_per_token"},
		completion: func(ag config.AgentConfig, _ CompletionContext) cmdNode {
			return cmdNode{Desc: fmt.Sprintf(uiText("chars_token_est_cur_2f"), ag.TokenEquivalentCharNumber), NeedsArg: true, Children: settingValueHint("<float>", fmt.Sprintf("%.2f", ag.TokenEquivalentCharNumber))}
		},
		format: func(ag config.AgentConfig, _ bool, _ bool) string {
			return fmt.Sprintf("%.2f", ag.TokenEquivalentCharNumber)
		},
		apply: func(edit agentSettingEdit) agentSettingResult {
			m := edit.model
			target := edit.agent
			val := edit.value
			f, err := strconv.ParseFloat(val, 64)
			if err != nil || f <= 0 {
				return agentSettingResult{cmd: m.showToast(toastError, uiText("must_be_0")), done: true}
			}
			target.TokenEquivalentCharNumber = f
			return agentSettingResult{message: fmt.Sprintf("%s token_equivalent_char_number = %.2f", target.Name, f)}
		},
	},
	{key: "local_skills",
		completion: func(ag config.AgentConfig, _ CompletionContext) cmdNode {
			return cmdNode{Desc: fmt.Sprintf(uiText("local_skills_cur"), settingBoolText(ag.LocalSkills)), NeedsArg: true,
				Children: settingBoolOptions(uiText("command_local_skills_yes"), uiText("command_local_skills_no"))}
		},
		format: func(ag config.AgentConfig, _ bool, _ bool) string { return settingBoolText(ag.LocalSkills) },
		apply: func(edit agentSettingEdit) agentSettingResult {
			m := edit.model
			target := edit.agent
			val := edit.value
			b, ok := parseBoolFlag(val)
			if !ok {
				return agentSettingResult{cmd: m.showToast(toastError, uiText("command_choose_yes_or_no")), done: true}
			}
			target.LocalSkills = b
			return agentSettingResult{message: fmt.Sprintf(uiText("agent_setting_updated"), target.Name, edit.key, settingBoolText(b))}
		},
	},
	{key: "enable_emotions",
		completion: func(ag config.AgentConfig, _ CompletionContext) cmdNode {
			return cmdNode{Desc: fmt.Sprintf(uiText("inner_life_enabled_cur_s"), settingBoolText(ag.EnableEmotions)), NeedsArg: true,
				Children: settingBoolOptions(uiText("command_emotions_yes"), uiText("command_emotions_no"))}
		},
		format: func(ag config.AgentConfig, _ bool, _ bool) string { return settingBoolText(ag.EnableEmotions) },
		apply: func(edit agentSettingEdit) agentSettingResult {
			m := edit.model
			target := edit.agent
			val := edit.value
			b, ok := parseBoolFlag(val)
			if !ok {
				return agentSettingResult{cmd: m.showToast(toastError, uiText("command_choose_yes_or_no")), done: true}
			}
			target.EnableEmotions = b
			return agentSettingResult{message: fmt.Sprintf(uiText("agent_setting_updated"), target.Name, edit.key, settingBoolText(b))}
		},
	},
	affectChoice("affect_history", "affect_history_options", func(a *config.AgentConfig) *string { return &a.AffectHistory }, []string{"ephemeral", "persistent"}),
	affectChoice("affect_position", "affect_position_options", func(a *config.AgentConfig) *string { return &a.AffectPosition }, []string{"prefix", "suffix"}),
	{key: "emotional_expressiveness",
		completion: func(ag config.AgentConfig, _ CompletionContext) cmdNode {
			return cmdNode{Desc: fmt.Sprintf(uiText("expressiveness_cur_s"), ag.EmotionalExpressiveness), NeedsArg: true, Children: settingOptions([]string{"subtle", "balanced", "expressive"}, uiText("emotional_tone"))}
		},
		format: func(ag config.AgentConfig, _ bool, _ bool) string { return ag.EmotionalExpressiveness },
		apply: func(edit agentSettingEdit) agentSettingResult {
			m := edit.model
			target := edit.agent
			val := edit.value
			e := strings.ToLower(val)
			if e != "subtle" && e != "balanced" && e != "expressive" {
				return agentSettingResult{cmd: m.showToast(toastError, uiText("must_be_subtle_balanced_or")), done: true}
			}
			target.EmotionalExpressiveness = e
			return agentSettingResult{message: fmt.Sprintf("%s emotional_expressiveness = %s", target.Name, e)}
		},
	},
	{key: "emotional_sensitivity",
		completion: func(ag config.AgentConfig, _ CompletionContext) cmdNode {
			return cmdNode{Desc: fmt.Sprintf(uiText("sensitivity_cur_2f"), ag.EmotionalSensitivity), NeedsArg: true, Children: settingValueHint("<0.2..3.0>", fmt.Sprintf("%.2f", ag.EmotionalSensitivity))}
		},
		format: func(ag config.AgentConfig, _ bool, _ bool) string {
			return fmt.Sprintf("%.2f", ag.EmotionalSensitivity)
		},
		apply: func(edit agentSettingEdit) agentSettingResult {
			m := edit.model
			target := edit.agent
			val := edit.value
			f, err := strconv.ParseFloat(val, 64)
			if err != nil || f <= 0 {
				return agentSettingResult{cmd: m.showToast(toastError, uiText("must_be_0")), done: true}
			}
			target.EmotionalSensitivity = f
			return agentSettingResult{message: fmt.Sprintf("%s emotional_sensitivity = %.2f", target.Name, f)}
		},
	},
	durationSetting("acute_duration", func(d *config.AffectDurations) *float64 { return &d.AcuteDuration }),
	durationSetting("mood_duration", func(d *config.AffectDurations) *float64 { return &d.MoodDuration }),
	durationSetting("relational_acute_duration", func(d *config.AffectDurations) *float64 { return &d.RelationalAcuteDuration }),
	durationSetting("relational_mood_duration", func(d *config.AffectDurations) *float64 { return &d.RelationalMoodDuration }),
	durationSetting("drive_duration", func(d *config.AffectDurations) *float64 { return &d.DriveDuration }),
	{key: "mood_resilience",
		completion: func(ag config.AgentConfig, _ CompletionContext) cmdNode {
			return cmdNode{Desc: fmt.Sprintf(uiText("mood_resilience_cur_2f"), ag.MoodResilience), NeedsArg: true, Children: settingValueHint("<0.25..4.0>", fmt.Sprintf("%.2f", ag.MoodResilience))}
		},
		format: func(ag config.AgentConfig, _ bool, _ bool) string { return fmt.Sprintf("%.2f", ag.MoodResilience) },
		apply: func(edit agentSettingEdit) agentSettingResult {
			m := edit.model
			target := edit.agent
			val := edit.value
			f, err := strconv.ParseFloat(val, 64)
			if err != nil || f <= 0 {
				return agentSettingResult{cmd: m.showToast(toastError, uiText("must_be_0")), done: true}
			}
			target.MoodResilience = f
			return agentSettingResult{message: fmt.Sprintf("%s mood_resilience = %.2f", target.Name, f)}
		},
	},
	{key: "disable_all_tools",
		completion: func(ag config.AgentConfig, _ CompletionContext) cmdNode {
			return cmdNode{Desc: fmt.Sprintf(uiText("disable_external_tools_cur_s"), settingBoolText(ag.DisableAllTools)), NeedsArg: true,
				Children: settingBoolOptions(uiText("command_disable_tools_yes"), uiText("command_disable_tools_no"))}
		},
		format: func(ag config.AgentConfig, _ bool, _ bool) string { return settingBoolText(ag.DisableAllTools) },
		apply: func(edit agentSettingEdit) agentSettingResult {
			m := edit.model
			target := edit.agent
			val := edit.value
			b, ok := parseBoolFlag(val)
			if !ok {
				return agentSettingResult{cmd: m.showToast(toastError, uiText("command_choose_yes_or_no")), done: true}
			}
			target.DisableAllTools = b
			return agentSettingResult{message: fmt.Sprintf(uiText("agent_setting_updated"), target.Name, edit.key, settingBoolText(b))}
		},
	},
	{key: "enabled_tools",
		completion: func(ag config.AgentConfig, ctx CompletionContext) cmdNode {
			return cmdNode{Desc: fmt.Sprintf(uiText("safe_mode_tools_d"), len(ag.EnabledTools)), NeedsArg: true, Children: agentToolListChildren(ctx, ag.EnabledTools)}
		},
		format: func(ag config.AgentConfig, _ bool, _ bool) string {
			return fmt.Sprintf("[%s]", strings.Join(ag.EnabledTools, ", "))
		},
		apply: applyAgentToolList,
	},
	{key: "disabled_tools",
		completion: func(ag config.AgentConfig, ctx CompletionContext) cmdNode {
			return cmdNode{Desc: fmt.Sprintf(uiText("force_disabled_tools_d"), len(ag.DisabledTools)), NeedsArg: true, Children: agentToolListChildren(ctx, ag.DisabledTools)}
		},
		format: func(ag config.AgentConfig, _ bool, _ bool) string {
			return fmt.Sprintf("[%s]", strings.Join(ag.DisabledTools, ", "))
		},
		apply: applyAgentToolList,
	},
	{key: "use_backup",
		completion: func(ag config.AgentConfig, _ CompletionContext) cmdNode {
			return cmdNode{Desc: fmt.Sprintf(uiText("use_backup_model_cur_s"), settingBoolText(ag.UseBackup)), NeedsArg: true,
				Children: settingBoolOptions(uiText("command_backup_yes"), uiText("command_backup_no"))}
		},
		format: func(ag config.AgentConfig, _ bool, _ bool) string { return settingBoolText(ag.UseBackup) },
		apply: func(edit agentSettingEdit) agentSettingResult {
			m := edit.model
			target := edit.agent
			val := edit.value
			b, ok := parseBoolFlag(val)
			if !ok {
				return agentSettingResult{cmd: m.showToast(toastError, uiText("command_choose_yes_or_no")), done: true}
			}
			target.UseBackup = b
			return agentSettingResult{message: fmt.Sprintf(uiText("agent_setting_updated"), target.Name, edit.key, settingBoolText(b))}
		},
	},
	{key: "backup_model",
		completion: func(ag config.AgentConfig, _ CompletionContext) cmdNode {
			return cmdNode{Desc: fmt.Sprintf(uiText("backup_model_cur_s"), ag.BackupModel), NeedsArg: true, Children: settingValueHint("<model_id>", ag.BackupModel)}
		},
		format: func(ag config.AgentConfig, _ bool, _ bool) string { return ag.BackupModel },
		apply: func(edit agentSettingEdit) agentSettingResult {
			target := edit.agent
			val := edit.value
			target.BackupModel = val
			return agentSettingResult{message: fmt.Sprintf("%s backup_model = %s", target.Name, val)}
		},
	},
	{key: "backup_base_url",
		completion: func(ag config.AgentConfig, _ CompletionContext) cmdNode {
			return cmdNode{Desc: fmt.Sprintf(uiText("backup_base_url_cur_s"), ag.BackupBaseURL), NeedsArg: true, Children: settingValueHint("<url>", ag.BackupBaseURL)}
		},
		format: func(ag config.AgentConfig, _ bool, _ bool) string { return ag.BackupBaseURL },
		apply: func(edit agentSettingEdit) agentSettingResult {
			target := edit.agent
			val := edit.value
			target.BackupBaseURL = val
			return agentSettingResult{message: fmt.Sprintf("%s backup_base_url = %s", target.Name, val)}
		},
	},
	{key: "backup_api_key",
		completion: func(_ config.AgentConfig, _ CompletionContext) cmdNode {
			return cmdNode{Desc: uiText("set_backup_api_key_in"), NeedsArg: true, Children: []cmdNode{{Name: "<api_key>", Desc: uiText("stored_securely_in_keystore"), HintOnly: true}}}
		},
		format: func(_ config.AgentConfig, _ bool, hasBackupKey bool) string { return credentialStatus(hasBackupKey) },
		apply: func(edit agentSettingEdit) agentSettingResult {
			m := edit.model
			target := edit.agent
			val := edit.value
			if err := m.orch.Keystore.SetAgentAPIKey(target.Name, true, val); err != nil {
				return agentSettingResult{cmd: m.showToast(toastError, uiText("keystore_save_failed")+err.Error()), done: true}
			}
			return agentSettingResult{cmd: m.showToast(toastSuccess, fmt.Sprintf(uiText("updated_s_backup_api_key"), target.Name)), done: true}
		},
	},
}

func applyAgentName(edit agentSettingEdit) agentSettingResult {
	m, target, val := edit.model, edit.agent, edit.value
	origName, wasActive := target.Name, edit.wasActive
	if val == "" {
		return agentSettingResult{cmd: m.showToast(toastError, uiText("name_cannot_be_empty")), done: true}
	}
	if !strings.EqualFold(val, origName) {
		if _, exists := m.orch.Agents.GetAgent(val); exists {
			return agentSettingResult{cmd: m.showToast(toastError, uiText("agent_already_exists")+val), done: true}
		}
		if err := m.orch.Agents.RenameAgent(origName, val); err != nil {
			return agentSettingResult{cmd: m.showToast(toastError, uiText("save_failed")+err.Error()), done: true}
		}
		target.Name = val
		if wasActive {
			m.orch.SelectAgent(val)
		}
		m.refreshPromptAndSuggestions()
		return agentSettingResult{cmd: m.showToast(toastSuccess, fmt.Sprintf(uiText("renamed_s_s"), origName, val)), done: true}
	}
	return agentSettingResult{message: fmt.Sprintf(uiText("s_name_unchanged_s"), target.Name, val)}
}

func applyAgentToolList(edit agentSettingEdit) agentSettingResult {
	m, target, key := edit.model, edit.agent, edit.key
	rest := edit.args
	isDisabledList := (key == "disabled_tools")
	sub := strings.ToLower(strings.TrimSpace(rest[1]))
	curList := target.EnabledTools
	if isDisabledList {
		curList = target.DisabledTools
	}
	switch sub {
	case "list":
		m.appendLog(uiText("tools"), fmt.Sprintf("%s %s = [%s]", target.Name, key, strings.Join(curList, ", ")))
		return agentSettingResult{done: true}
	case "clear":
		curList = []string{}
	case "add":
		if len(rest) < 3 {
			return agentSettingResult{cmd: m.showToast(toastWarn, fmt.Sprintf(uiText("usage_edit_agent_s_s_605"), target.Name, key)), done: true}
		}
		for _, t := range rest[2:] {
			if !containsStr(curList, t) {
				curList = append(curList, t)
			}
		}
	case "remove":
		if len(rest) < 3 {
			return agentSettingResult{cmd: m.showToast(toastWarn, fmt.Sprintf(uiText("usage_edit_agent_s_s_606"), target.Name, key)), done: true}
		}
		for _, t := range rest[2:] {
			curList = removeStr(curList, t)
		}
	case "set":
		var next []string
		for _, part := range strings.Split(strings.Join(rest[2:], ","), ",") {
			if t := strings.TrimSpace(part); t != "" && !containsStr(next, t) {
				next = append(next, t)
			}
		}
		curList = next
	default:
		return agentSettingResult{cmd: m.showToast(toastWarn, fmt.Sprintf(uiText("usage_edit_agent_s_s_603"), target.Name, key)), done: true}
	}
	sort.Strings(curList)
	if isDisabledList {
		target.DisabledTools = curList
	} else {
		target.EnabledTools = curList
	}
	return agentSettingResult{message: fmt.Sprintf("%s %s = [%s]", target.Name, key, strings.Join(curList, ", "))}
}

func findAgentSetting(key string) *agentSettingSpec {
	key = strings.ToLower(strings.TrimSpace(key))
	for i := range agentSettingSpecs {
		spec := &agentSettingSpecs[i]
		if key == spec.key || containsStr(spec.aliases, key) {
			return spec
		}
	}
	return nil
}

func applyGlobalSettingKV(k, v string, ks *config.Keystore) (string, bool) {
	key := strings.ToLower(k)
	for _, spec := range globalSettingSpecs {
		if spec.key != key {
			continue
		}
		if spec.limit != nil {
			schema := affect.LoadAffectSchema(false)
			value, ok := spec.limit.apply(&schema.Limits, v)
			if !ok {
				return value, false
			}
			if err := affect.SaveAffectSchema(schema); err != nil {
				return fmt.Sprintf(uiText("save_failed_v"), err), false
			}
			return fmt.Sprintf(uiText("updated_s_s_2"), k, value), true
		}
		if spec.apply == nil {
			break
		}
		gs := config.LoadGlobalSettings()
		value, ok := spec.apply(&gs, ks, v)
		if !ok || spec.secret {
			return value, ok
		}
		if err := config.SaveGlobalSettings(gs); err != nil {
			return fmt.Sprintf(uiText("save_failed_v"), err), false
		}
		return fmt.Sprintf(uiText("updated_s_s_2"), k, value), true
	}
	return uiText("unknown_setting_key") + k, false
}
