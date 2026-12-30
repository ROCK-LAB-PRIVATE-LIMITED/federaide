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

package config

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/rock-lab/fedlite/internal/contractor"
)

const (
	AppServiceName      = "Fedlite"
	DefaultAgentBaseURL = "https://generativelanguage.googleapis.com/v1beta"
	DefaultAgentModel   = "gemini-3.5-flash-lite"
)

var nonAlnumUnderscore = regexp.MustCompile(`[^a-zA-Z0-9_]`)

var defaultEmbeddingProvider atomic.Value

func SetDefaultEmbeddingProvider(v string) {
	defaultEmbeddingProvider.Store(strings.ToLower(strings.TrimSpace(v)))
}

func DefaultEmbeddingProvider() string {
	if v, ok := defaultEmbeddingProvider.Load().(string); ok && v != "" {
		return v
	}
	return "auto"
}

type TeamEntry struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

const (
	InputBorderDouble  = "double"
	InputBorderBold    = "bold"
	InputBorderRounded = "rounded"
	InputBorderNone    = "none"

	HighlightColorTheme = "theme"
	HighlightColorOff   = "off"
)

type SpeechEndpoint struct {
	Server      string `json:"server,omitempty"`
	Account     string `json:"account,omitempty"`
	Certificate string `json:"certificate,omitempty"`
}

type AttachmentLimits struct {
	AttachmentMaxLines    int `json:"attachment_max_lines"`
	AttachmentMaxKB       int `json:"attachment_max_kb"`
	AttachmentFolderMaxKB int `json:"attachment_folder_max_kb"`
}

const MaxAttachmentKB = (1<<31 - 1) / 1024

func (a AttachmentLimits) Effective(ish bool) AttachmentLimits {
	if a.AttachmentMaxLines < 0 {
		a.AttachmentMaxLines = 10000
	}
	if a.AttachmentMaxKB < 1 || a.AttachmentMaxKB > MaxAttachmentKB {
		a.AttachmentMaxKB = 2048
	}
	if a.AttachmentFolderMaxKB < 1 || a.AttachmentFolderMaxKB > MaxAttachmentKB {
		a.AttachmentFolderMaxKB = 300
	}
	if ish {
		if a.AttachmentMaxLines == 0 || a.AttachmentMaxLines > 1500 {
			a.AttachmentMaxLines = 1500
		}
		a.AttachmentMaxKB = min(a.AttachmentMaxKB, 512)
		a.AttachmentFolderMaxKB = min(a.AttachmentFolderMaxKB, 120)
	}
	return a
}

type GlobalSettings struct {
	AttachmentLimits
	IDELimits               IDELimits            `json:"ide_limits,omitempty"`
	IPhoneThemeBackground   bool                 `json:"iphone_theme_background,omitempty"`
	ToolOutputContextLines  int                  `json:"tool_output_context_lines,omitempty"`
	Contractors             []contractor.Profile `json:"contractors,omitempty"`
	STTEndpoint             *SpeechEndpoint      `json:"stt_endpoint,omitempty"`
	VoxFederaideEnabled     bool                 `json:"voxfederaide_enabled,omitempty"`
	VoxFederaideGuidance    bool                 `json:"voxfederaide_guidance,omitempty"`
	VoxFederaideServer      string               `json:"voxfederaide_server,omitempty"`
	VoxFederaideAccount     string               `json:"voxfederaide_account,omitempty"`
	VoxFederaideCertificate string               `json:"voxfederaide_certificate,omitempty"`
	VoxFederaideSTTModel    string               `json:"voxfederaide_stt_model,omitempty"`
	VoxFederaideSTTEnabled  bool                 `json:"voxfederaide_stt_enabled,omitempty"`
	VoiceSTTProvider        string               `json:"voice_stt_provider,omitempty"`
	VideoFrames             int                  `json:"video_frames,omitempty"`
	ElevenLabsSTTModel      string               `json:"elevenlabs_stt_model,omitempty"`
	VoxFederaideHotword     bool                 `json:"voxfederaide_hotword,omitempty"`
	VoxFederaideMicDevice   string               `json:"voxfederaide_mic_device,omitempty"`
	VoxFederaideSend        bool                 `json:"voxfederaide_send_on_release,omitempty"`
	VoxFederaideTriggers    map[string]string    `json:"voxfederaide_triggers,omitempty"`
	VoxFederaideVAD         map[string]float64   `json:"voxfederaide_vad,omitempty"`
	UILanguage              string               `json:"ui_language,omitempty"`
	Animation               AnimationSettings    `json:"animation"`

	ActiveTeamDir string `json:"active_team_dir"`

	TeamBindings map[string]TeamBinding `json:"team_bindings,omitempty"`

	RegisteredTeams            []TeamEntry `json:"registered_teams"`
	ImportedPythonTeams        []string    `json:"imported_python_teams,omitempty"`
	UserName                   string      `json:"user_name"`
	UserColor                  string      `json:"user_color"`
	UserMessageHighlightColor  string      `json:"user_message_highlight_color"`
	AgentMessageHighlightColor string      `json:"agent_message_highlight_color"`
	InputHighlight             bool        `json:"input_highlight"`
	InputBorder                string      `json:"input_border"`
	ChatWidthPercent           int         `json:"chat_width_percent"`
	ChatAlignment              string      `json:"chat_alignment"`
	SearchPacingDelay          float64     `json:"search_pacing_delay"`
	MaxAPIRetries              int         `json:"max_api_retries"`
	APIRetryDelay              float64     `json:"api_retry_delay"`
	QuotaRetryDelay            float64     `json:"quota_retry_delay"`
	StreamRetryDelay           float64     `json:"stream_retry_delay"`
	KeepVerbatimCount          int         `json:"keep_verbatim_count"`
	ToolResultVisibility       string      `json:"tool_result_visibility"`
	PrecompressMode            string      `json:"precompress_mode"`
	UseOSKeychain              bool        `json:"use_os_keychain"`
	SkillRepositories          []string    `json:"skill_repositories,omitempty"`
	SkillRepositoriesOptedIn   bool        `json:"skill_repositories_opted_in,omitempty"`
	ThinkingMode               string      `json:"thinking_mode"`
	InterruptMode              string      `json:"interrupt_mode"`
	ImageSearchProvider        string      `json:"image_search_provider"`
	SearchProvider             string      `json:"search_provider"`
	SearXNGURL                 string      `json:"searxng_url"`
	MaxResearchAgents          int         `json:"max_research_agents"`
	ResearchContextTokens      int         `json:"research_context_tokens"`
	ResearchMinLength          int         `json:"research_min_length"`
	ResearchReportAttempts     int         `json:"research_report_attempts"`
	MaxSearchResults           int         `json:"max_search_results"`
	ScraperMaxBytes            int64       `json:"scraper_max_bytes"`
	ScraperTimeout             float64     `json:"scraper_timeout"`
	ScraperMaxTokens           int         `json:"scraper_max_tokens"`
	MeshRelayURL               string      `json:"mesh_relay_url,omitempty"`
	MeshPollInterval           float64     `json:"mesh_poll_interval"`
	MeshDispatchWaitSeconds    int         `json:"mesh_dispatch_wait_seconds"`
	EmbeddingModel             string      `json:"embedding_model"`
	EmbeddingProvider          string      `json:"embedding_provider"`
	EmbeddingBaseURL           string      `json:"embedding_base_url"`
}

type TeamSettings struct {
	WorkspaceRemote    string   `json:"workspace_remote,omitempty"`
	WorkspaceAllowlist []string `json:"workspace_allowlist,omitempty"`
	Theme              string   `json:"theme"`
	TeamName           string   `json:"team_name,omitempty"`
	RemoteURL          string   `json:"remote_url,omitempty"`
	MeshRelayURL       string   `json:"mesh_relay_url,omitempty"`
}

type VoiceTTSRoute struct {
	Endpoint    string `json:"endpoint,omitempty"`
	Account     string `json:"account,omitempty"`
	Certificate string `json:"certificate,omitempty"`
	Guidance    *bool  `json:"guidance,omitempty"`
}

// AffectDurations scales elapsed-time dynamics independently of reaction strength.
type AffectDurations struct {
	AcuteDuration           float64 `json:"acute_duration"`
	MoodDuration            float64 `json:"mood_duration"`
	RelationalAcuteDuration float64 `json:"relational_acute_duration"`
	RelationalMoodDuration  float64 `json:"relational_mood_duration"`
	DriveDuration           float64 `json:"drive_duration"`
}

func ValidDurationMultiplier(v float64) bool { return v >= 0.01 && v <= 100 }

// Older agents and zero-value configurations use the original timing.
func (d AffectDurations) Effective() AffectDurations {
	for _, v := range []*float64{&d.AcuteDuration, &d.MoodDuration, &d.RelationalAcuteDuration, &d.RelationalMoodDuration, &d.DriveDuration} {
		if !ValidDurationMultiplier(*v) {
			*v = 1
		}
	}
	return d
}

type AgentConfig struct {
	VoxFederaide              string   `json:"voxfederaide,omitempty"`
	VoxFederaideTTS           *bool    `json:"voxfederaide_tts,omitempty"`
	VoiceProvider             string   `json:"voice_provider,omitempty"`
	VoiceSTTProvider          string   `json:"voice_stt_provider,omitempty"`
	VoiceTTSEndpoint          string   `json:"voice_tts_endpoint,omitempty"`
	VoiceTTSAccount           string   `json:"voice_tts_account,omitempty"`
	VoiceTTSCertificate       string   `json:"voice_tts_certificate,omitempty"`
	VoiceTTSGuidance          *bool    `json:"voice_tts_guidance,omitempty"`
	VoiceTTSSentences         bool     `json:"voice_tts_sentences,omitempty"`
	ElevenLabsVoice           string   `json:"elevenlabs_voice,omitempty"`
	ElevenLabsSpeechModel     string   `json:"elevenlabs_speech_model,omitempty"`
	Name                      string   `json:"name"`
	OnboardingPersona         string   `json:"onboarding_persona,omitempty"`
	Model                     string   `json:"model"`
	Backstory                 string   `json:"backstory"`
	BaseURL                   string   `json:"base_url"`
	IsCapableVision           bool     `json:"is_capable_vision"`
	Color                     string   `json:"color"`
	BackupModel               string   `json:"backup_model"`
	BackupBaseURL             string   `json:"backup_base_url"`
	UseBackup                 bool     `json:"use_backup"`
	EnabledTools              []string `json:"enabled_tools"`
	DisabledTools             []string `json:"disabled_tools"`
	AllowedMCPTools           []string `json:"allowed_mcp_tools,omitempty"`
	Pronouns                  string   `json:"pronouns"`
	DisableAllTools           bool     `json:"disable_all_tools"`
	EnableStreaming           *bool    `json:"enable_streaming,omitempty"`
	TimeoutSeconds            int      `json:"timeout_seconds,omitempty"`
	ReasoningEffort           string   `json:"reasoning_effort"`
	Temperature               float64  `json:"temperature"`
	MaxTokens                 int      `json:"max_tokens"`
	SubagentMaxTokens         int      `json:"subagent_max_tokens"`
	TokenEquivalentCharNumber float64  `json:"token_equivalent_char_number"`
	LocalSkills               bool     `json:"local_skills,omitempty"`
	EnableEmotions            bool     `json:"enable_emotions"`
	EmotionalSensitivity      float64  `json:"emotional_sensitivity"`
	MoodResilience            float64  `json:"mood_resilience"`
	AffectDurations
	AffectHistory           string `json:"affect_history"`
	AffectPosition          string `json:"affect_position"`
	EmotionalExpressiveness string `json:"emotional_expressiveness"`

	VoiceTTSRoutes map[string]VoiceTTSRoute `json:"voice_tts_routes,omitempty"`
}

// LegacyVoiceProvider identifies settings written before the voice gateway rename.
const LegacyVoiceProvider = "fed" + "voice"

func (g *GlobalSettings) UnmarshalJSON(data []byte) error {
	type settings GlobalSettings
	if err := unmarshalRenamedVoiceFields(data, (*settings)(g)); err != nil {
		return err
	}
	if g.VoiceSTTProvider == LegacyVoiceProvider {
		g.VoiceSTTProvider = "voxfederaide"
	}
	return nil
}

func (a *AgentConfig) UnmarshalJSON(data []byte) error {
	type agent AgentConfig
	if err := unmarshalRenamedVoiceFields(data, (*agent)(a)); err != nil {
		return err
	}
	if a.VoiceProvider == LegacyVoiceProvider {
		a.VoiceProvider = "voxfederaide"
	}
	if a.VoiceSTTProvider == LegacyVoiceProvider {
		a.VoiceSTTProvider = "voxfederaide"
	}
	if route, ok := a.VoiceTTSRoutes[LegacyVoiceProvider]; ok {
		if _, exists := a.VoiceTTSRoutes["voxfederaide"]; !exists {
			a.VoiceTTSRoutes["voxfederaide"] = route
		}
		delete(a.VoiceTTSRoutes, LegacyVoiceProvider)
	}
	return nil
}

func unmarshalRenamedVoiceFields(data []byte, target any) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	renamed := false
	for key, value := range fields {
		if key != LegacyVoiceProvider && !strings.HasPrefix(key, LegacyVoiceProvider+"_") {
			continue
		}
		newKey := "voxfederaide" + strings.TrimPrefix(key, LegacyVoiceProvider)
		if _, exists := fields[newKey]; !exists {
			fields[newKey] = value
		}
		delete(fields, key)
		renamed = true
	}
	if renamed {
		data, _ = json.Marshal(fields)
	}
	return json.Unmarshal(data, target)
}

const (
	DefaultSubagentMaxTokens = 32000
	MinSubagentMaxTokens     = 1000
)

func (a AgentConfig) SubagentContextLimit() int {
	if a.SubagentMaxTokens < MinSubagentMaxTokens {
		return DefaultSubagentMaxTokens
	}
	return a.SubagentMaxTokens
}

func (a AgentConfig) ActiveModel() string {
	if a.UseBackup && strings.TrimSpace(a.BackupModel) != "" {
		return strings.TrimSpace(a.BackupModel)
	}
	return strings.TrimSpace(a.Model)
}

const DefaultTimeoutSeconds = 300

func (a AgentConfig) RequestTimeoutSeconds() int {
	if a.TimeoutSeconds <= 0 || int64(a.TimeoutSeconds) > 1<<31-1 {
		return DefaultTimeoutSeconds
	}
	return a.TimeoutSeconds
}

func (a AgentConfig) StreamingEnabled() bool {
	if a.EnableStreaming != nil {
		return *a.EnableStreaming
	}
	return !strings.HasPrefix(strings.ToLower(a.ActiveModel()), "gemini")
}

func DefaultAgentConfig(name string) AgentConfig {
	return AgentConfig{
		Name:                      name,
		Model:                     DefaultAgentModel,
		Backstory:                 "You are " + name + ", a general purpose junior developer.",
		BaseURL:                   DefaultAgentBaseURL,
		IsCapableVision:           true,
		Color:                     "#00FFFF",
		BackupBaseURL:             "https://openrouter.ai/api/v1",
		EnabledTools:              []string{},
		DisabledTools:             []string{"visual_computer_operation", "send_file_to_telegram"},
		Pronouns:                  "she/her",
		TimeoutSeconds:            DefaultTimeoutSeconds,
		ReasoningEffort:           "none",
		Temperature:               1.0,
		MaxTokens:                 256000,
		SubagentMaxTokens:         DefaultSubagentMaxTokens,
		TokenEquivalentCharNumber: 3.9,
		EnableEmotions:            true,
		EmotionalSensitivity:      1.0,
		MoodResilience:            1.0,
		AffectDurations:           AffectDurations{}.Effective(),
		AffectHistory:             "ephemeral", AffectPosition: "prefix",
		EmotionalExpressiveness: "balanced",
	}
}

func DefaultGlobalSettings() GlobalSettings {
	defTeam := DefaultTeamDir()
	return GlobalSettings{
		AttachmentLimits:           AttachmentLimits{10000, 2048, 300},
		Animation:                  defaultAnimationSettings(),
		ActiveTeamDir:              defTeam,
		RegisteredTeams:            []TeamEntry{{Name: "Default", Path: defTeam}},
		UserName:                   "User",
		UserColor:                  "#dda0dd",
		UserMessageHighlightColor:  HighlightColorOff,
		AgentMessageHighlightColor: HighlightColorOff,
		InputBorder:                InputBorderRounded,
		ChatWidthPercent:           80,
		ChatAlignment:              "user_right",
		SearchPacingDelay:          70.0,
		MaxAPIRetries:              20,
		APIRetryDelay:              15.0,
		QuotaRetryDelay:            120.0,
		StreamRetryDelay:           75.0,
		KeepVerbatimCount:          1,
		ToolOutputContextLines:     20,
		ToolResultVisibility:       "private",
		PrecompressMode:            "self",
		UseOSKeychain:              true,
		ThinkingMode:               "compact",
		InterruptMode:              "steer",
		ImageSearchProvider:        "openverse",
		SearchProvider:             "duckduckgo",
		SearXNGURL:                 "http://localhost:8080",
		MaxResearchAgents:          4,
		ResearchContextTokens:      10000,
		ResearchMinLength:          5000,
		ResearchReportAttempts:     10,
		MaxSearchResults:           10,
		ScraperMaxBytes:            1000000,
		ScraperTimeout:             120.0,
		ScraperMaxTokens:           30000,
		MeshPollInterval:           60.0,
		MeshDispatchWaitSeconds:    300,
		EmbeddingModel:             "sentence-transformers/all-MiniLM-L6-v2",
		EmbeddingProvider:          DefaultEmbeddingProvider(),
	}
}

func HomeDir() string {
	h, err := os.UserHomeDir()
	if err != nil || h == "" {
		return "."
	}
	return h
}

// DataDir resolves storage without creating it. Existing installations keep
// their exact paths: team credentials and local policies can be path-scoped.
// Python owns ~/.federaide/global_settings.json, so never use its root directly.
func DataDir() string {
	home := HomeDir()
	return storagePath(filepath.Join(home, ".fedlite"), filepath.Join(home, ".federaide", "core"))
}

func storagePath(legacy, current string) string {
	if _, err := os.Lstat(legacy); !os.IsNotExist(err) {
		return legacy
	}
	// Recreating a removed original must not strand a dangling compatibility link.
	if info, err := os.Lstat(current); err == nil && info.Mode()&os.ModeSymlink != 0 {
		if dest, err := os.Readlink(current); err == nil && !filepath.IsAbs(dest) && filepath.Join(filepath.Dir(current), dest) == legacy {
			return legacy
		}
	}
	return current
}

// Add a second name only. Never move a live database, follow a conflicting
// destination, or require symlink privileges to use an existing installation.
func linkStorage(existing, alias string) {
	if _, err := os.Lstat(alias); !os.IsNotExist(err) {
		return
	}
	if info, err := os.Stat(existing); err != nil || !info.IsDir() {
		return
	}
	if err := os.MkdirAll(filepath.Dir(alias), 0700); err != nil {
		return
	}
	relative, err := filepath.Rel(filepath.Dir(alias), existing)
	if err == nil {
		_ = os.Symlink(relative, alias)
	}
}

func SysDir() string {
	dir := DataDir()
	_ = os.MkdirAll(dir, 0700)
	return dir
}

func DefaultTeamDir() string {
	return filepath.Join(DataDir(), "teams", "default")
}

func DefaultWorkspaceDir(home string) string {
	if runtime.GOOS == "darwin" {
		home = filepath.Join(home, "Documents")
	}
	return storagePath(filepath.Join(home, "FedLiteWorkspace"), filepath.Join(home, "FederaideWorkspace"))
}

func ExpandPath(p string) string {
	if p == "~" {
		return HomeDir()
	}
	if strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		p = filepath.Join(HomeDir(), p[2:])
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return p
	}
	return abs
}

func workspaceName(teamDir string) string {
	var name strings.Builder
	for _, word := range strings.Split(TeamTagForDir(teamDir), "_") {
		if word != "" {
			name.WriteString(strings.ToUpper(word[:1]) + word[1:])
		}
	}
	return "Federaide" + name.String() + "Workspace"
}

// TeamConflict checks both the display name and the portable workspace name.
// An edit may replace its own registration at source.
func TeamConflict(teams []TeamEntry, name, dir, source string) bool {
	target := workspaceName(ExpandPath(dir))
	for _, team := range teams {
		path := ExpandPath(team.Path)
		if path == source {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(team.Name), strings.TrimSpace(name)) ||
			strings.EqualFold(workspaceName(path), target) {
			return true
		}
	}
	return false
}

// WorkspaceForTeam keeps existing workspaces accessible until the team is opened.
func WorkspaceForTeam(teamDir string) string {
	return teamWorkspace(ExpandPath(teamDir), false)
}

func teamWorkspace(teamDir string, opening bool) string {
	root := strings.TrimSpace(os.Getenv("FEDLITE_WORKSPACES_DIR"))
	if root == "" {
		root = HomeDir()
	}
	name := workspaceName(teamDir)
	root = ExpandPath(root)
	target := filepath.Join(root, name)
	legacyName := "FedLite" + strings.TrimPrefix(name, "Federaide")
	legacy := filepath.Join(root, legacyName)
	if storagePath(legacy, target) == legacy {
		if opening {
			linkStorage(legacy, target)
		}
		return legacy
	}

	// Only look up the old hash to migrate an existing folder. Never create one.
	base := filepath.Base(teamDir)
	if filepath.Dir(teamDir) == filepath.Join(SysDir(), "teams") && base == TeamTagForDir(teamDir) && !strings.Contains(base, "_") {
		return target
	}
	sum := sha256.Sum256([]byte(teamDir))
	old := filepath.Join(root, strings.TrimSuffix(legacyName, "Workspace")) + fmt.Sprintf("-%xWorkspace", sum[:5])
	info, err := os.Lstat(old)
	if err != nil || !info.IsDir() {
		return target
	}
	if opening && !TeamConflict(LoadGlobalSettings().RegisteredTeams, "", teamDir, teamDir) {
		if _, err := os.Lstat(target); os.IsNotExist(err) && os.Rename(old, target) == nil {
			return target
		}
	}
	return old
}

type Paths struct {
	mu            sync.RWMutex
	activeTeamDir string
	workspaceDir  string
}

func NewPaths(workspaceDir string) *Paths {
	dir := SysDir()
	if dir == filepath.Join(HomeDir(), ".fedlite") {
		linkStorage(dir, filepath.Join(HomeDir(), ".federaide", "core"))
	}
	gs := LoadGlobalSettings()
	cacheTeamBindings(gs)
	teamDir := gs.ActiveTeamDir
	if teamDir == "" {
		teamDir = DefaultTeamDir()
	}
	teamDir = ExpandPath(teamDir)
	_ = os.MkdirAll(teamDir, 0o755)
	if strings.TrimSpace(workspaceDir) == "" {
		workspaceDir = teamWorkspace(teamDir, true)
		_ = os.MkdirAll(workspaceDir, 0o755)
	} else {
		workspaceDir = ExpandPath(workspaceDir)
		if info, err := os.Stat(workspaceDir); err == nil && !info.IsDir() {
			workspaceDir = filepath.Dir(workspaceDir)
		}
	}
	return &Paths{
		activeTeamDir: teamDir,
		workspaceDir:  workspaceDir,
	}
}

func (p *Paths) TeamDir() string {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.activeTeamDir
}

// Snapshot pins the team and workspace for an independent conversation.
func (p *Paths) Snapshot() *Paths {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return &Paths{activeTeamDir: p.activeTeamDir, workspaceDir: p.workspaceDir}
}

func (p *Paths) SetTeamDir(dir string) {
	abs := ExpandPath(dir)
	_ = os.MkdirAll(abs, 0o755)
	p.mu.Lock()
	if p.activeTeamDir != abs {
		p.workspaceDir = teamWorkspace(abs, true)
		_ = os.MkdirAll(p.workspaceDir, 0o755)
	}
	p.activeTeamDir = abs
	p.mu.Unlock()
}

func (p *Paths) WorkspaceDir() string {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.workspaceDir
}

func (p *Paths) SetWorkspaceDir(dir string) {
	abs := ExpandPath(dir)
	p.mu.Lock()
	p.workspaceDir = abs
	p.mu.Unlock()
}

func (p *Paths) AgentsDir() string {
	d := filepath.Join(p.TeamDir(), "agents")
	_ = os.MkdirAll(d, 0o755)
	return d
}

func (p *Paths) SessionsDir() string {
	d := filepath.Join(p.TeamDir(), "sessions")
	_ = os.MkdirAll(d, 0o755)
	return d
}

func (p *Paths) NoMemSessionsDir() string {
	d := filepath.Join(p.TeamDir(), "nomem_sessions")
	_ = os.MkdirAll(d, 0o755)
	return d
}

func (p *Paths) DBPath() string {
	return TeamDBPath(p.TeamDir())
}

func TeamDBPath(teamDir string) string {
	return storagePath(filepath.Join(teamDir, ".fedlite_state.db"), filepath.Join(teamDir, ".federaide_state.db"))
}

func (p *Paths) TeamTag() string {
	return TeamTagForDir(p.TeamDir())
}

func RelayDirForTeam(teamDir string) string {
	return filepath.Join(SysDir(), "mesh_relays", TeamTagForDir(teamDir))
}

func TeamTagForDir(teamDir string) string {
	base := filepath.Base(TeamStorageDir(teamDir))
	tag := strings.ToLower(nonAlnumUnderscore.ReplaceAllString(base, "_"))
	tag = strings.TrimLeft(tag, "_")
	if tag == "" {
		return "default"
	}
	return tag
}

func (p *Paths) TeamName() string {
	ts := p.LoadTeamSettings()
	if strings.TrimSpace(ts.TeamName) != "" {
		return strings.TrimSpace(ts.TeamName)
	}
	gs := LoadGlobalSettings()
	tDir := p.TeamDir()
	for _, t := range gs.RegisteredTeams {
		if ExpandPath(t.Path) == tDir && strings.TrimSpace(t.Name) != "" {
			return strings.TrimSpace(t.Name)
		}
	}
	base := strings.TrimLeft(filepath.Base(tDir), ".")
	if base == "" {
		return "Default"
	}
	return base
}

// SafeAgentName converts an agent name to its on-disk directory or file name.
func SafeAgentName(name string) string {
	return strings.ReplaceAll(name, " ", "_")
}

func (p *Paths) LoadTeamSettings() TeamSettings {
	return p.LoadTeamSettingsAt("")
}

func (p *Paths) LoadTeamSettingsAt(teamDir string) TeamSettings {
	if teamDir == "" {
		teamDir = p.TeamDir()
	}
	ts := TeamSettings{Theme: "tokyo-night"}
	fp := filepath.Join(teamDir, "team_settings.json")
	data, err := os.ReadFile(fp)
	if err == nil {
		_ = json.Unmarshal(data, &ts)
	}
	return ts
}

func (p *Paths) SaveTeamSettings(ts TeamSettings) error {
	return p.SaveTeamSettingsAt("", ts)
}

func (p *Paths) SaveTeamSettingsAt(teamDir string, ts TeamSettings) error {
	if teamDir == "" {
		teamDir = p.TeamDir()
	}
	fp := filepath.Join(teamDir, "team_settings.json")
	if err := os.MkdirAll(filepath.Dir(fp), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(ts, "", "    ")
	if err != nil {
		return err
	}
	return AtomicWriteFile(fp, b, 0o644)
}

func GlobalSettingsFile() string {
	return filepath.Join(SysDir(), "global_settings.json")
}

var githubSkillRepository = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*/[a-z0-9_.-]+$`)

// NormalizeSkillRepository accepts a public GitHub repository name or root URL.
func NormalizeSkillRepository(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	value = strings.TrimPrefix(value, "https://github.com/")
	value = strings.TrimSuffix(strings.TrimSuffix(value, "/"), ".git")
	_, name, _ := strings.Cut(value, "/")
	if !githubSkillRepository.MatchString(value) || name == "." || name == ".." {
		return ""
	}
	return value
}

func LoadGlobalSettings() GlobalSettings {
	gs := DefaultGlobalSettings()
	data, err := os.ReadFile(GlobalSettingsFile())
	if err == nil {
		_ = json.Unmarshal(data, &gs)
	}
	// Ignore legacy sources even if the settings file cannot be rewritten.
	if !gs.SkillRepositoriesOptedIn {
		gs.SkillRepositories = nil
	}
	gs.Animation.normalize()
	gs.normalizeAppearance()
	switch strings.ToLower(strings.TrimSpace(gs.ChatAlignment)) {
	case "user_right", "agents_right", "both_left", "both_right":
		gs.ChatAlignment = strings.ToLower(strings.TrimSpace(gs.ChatAlignment))
	default:
		gs.ChatAlignment = "user_right"
	}
	if gs.ChatWidthPercent <= 0 {
		gs.ChatWidthPercent = 80
	} else if gs.ChatWidthPercent < 20 {
		gs.ChatWidthPercent = 20
	} else if gs.ChatWidthPercent > 100 {
		gs.ChatWidthPercent = 100
	}
	if gs.ToolOutputContextLines < 1 {
		gs.ToolOutputContextLines = 20
	}
	if gs.KeepVerbatimCount < 1 {
		gs.KeepVerbatimCount = 1
	}
	if gs.MaxAPIRetries < 1 {
		gs.MaxAPIRetries = 20
	}
	if gs.StreamRetryDelay <= 0 {
		gs.StreamRetryDelay = 75.0
	}
	if gs.ToolResultVisibility == "" {
		gs.ToolResultVisibility = "private"
	}
	if gs.PrecompressMode == "" {
		gs.PrecompressMode = "self"
	}
	if gs.ThinkingMode != "show" && gs.ThinkingMode != "hide" {
		gs.ThinkingMode = "compact"
	}
	if gs.InterruptMode != "immediate" {
		gs.InterruptMode = "steer"
	}
	if gs.ImageSearchProvider != "google" {
		gs.ImageSearchProvider = "openverse"
	}
	if gs.SearchProvider == "" {
		gs.SearchProvider = "duckduckgo"
	}
	if gs.SearXNGURL == "" {
		gs.SearXNGURL = "http://localhost:8080"
	}
	if gs.MaxSearchResults <= 0 {
		gs.MaxSearchResults = 10
	}
	if gs.ScraperMaxBytes <= 0 {
		gs.ScraperMaxBytes = 1000000
	}
	if gs.ScraperTimeout <= 0 {
		gs.ScraperTimeout = 120.0
	}
	if gs.ScraperMaxTokens <= 0 {
		gs.ScraperMaxTokens = 30000
	}
	if gs.MeshPollInterval < 10.0 {
		gs.MeshPollInterval = 60.0
	}
	if gs.MeshDispatchWaitSeconds < 10 {
		gs.MeshDispatchWaitSeconds = 300
	}
	if gs.EmbeddingModel == "" {
		gs.EmbeddingModel = "sentence-transformers/all-MiniLM-L6-v2"
	}
	switch strings.ToLower(strings.TrimSpace(gs.EmbeddingProvider)) {
	case "disabled", "auto", "local", "gemini", "openai":
		gs.EmbeddingProvider = strings.ToLower(strings.TrimSpace(gs.EmbeddingProvider))
	default:
		gs.EmbeddingProvider = DefaultEmbeddingProvider()
	}
	if DefaultEmbeddingProvider() == "disabled" && gs.EmbeddingProvider == "auto" && strings.TrimSpace(gs.EmbeddingBaseURL) == "" {
		ml := strings.ToLower(strings.TrimSpace(gs.EmbeddingModel))
		if ml == "" || strings.HasPrefix(ml, "sentence-transformers/") || strings.HasPrefix(ml, "setu4993/") {
			gs.EmbeddingProvider = "disabled"
		}
	}
	return gs
}

// NormalizeHighlightColor accepts off, a three- or six-digit RGB hex color, and theme when allowed.
func NormalizeHighlightColor(value string, allowTheme bool) (string, bool) {
	value = strings.ToLower(strings.TrimSpace(value))
	if value == "" || value == HighlightColorOff {
		return HighlightColorOff, true
	}
	if value == HighlightColorTheme && allowTheme {
		return HighlightColorTheme, true
	}
	hex := strings.TrimPrefix(value, "#")
	if len(hex) != 3 && len(hex) != 6 {
		return "", false
	}
	if _, err := strconv.ParseUint(hex, 16, 24); err != nil {
		return "", false
	}
	if len(hex) == 3 {
		hex = string([]byte{hex[0], hex[0], hex[1], hex[1], hex[2], hex[2]})
	}
	return "#" + hex, true
}

func (gs *GlobalSettings) normalizeAppearance() {
	if color, ok := NormalizeHighlightColor(gs.UserMessageHighlightColor, true); ok {
		gs.UserMessageHighlightColor = color
	} else {
		gs.UserMessageHighlightColor = HighlightColorOff
	}
	if color, ok := NormalizeHighlightColor(gs.AgentMessageHighlightColor, false); ok {
		gs.AgentMessageHighlightColor = color
	} else {
		gs.AgentMessageHighlightColor = HighlightColorOff
	}
	switch gs.InputBorder {
	case InputBorderNone:
		gs.InputHighlight = true
	case InputBorderDouble, InputBorderBold, InputBorderRounded:
	default:
		gs.InputBorder = InputBorderRounded
	}
}

func SaveGlobalSettings(gs GlobalSettings) error {
	gs.normalizeAppearance()
	if err := os.MkdirAll(filepath.Dir(GlobalSettingsFile()), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(gs, "", "    ")
	if err != nil {
		return err
	}
	if err := AtomicWriteFile(GlobalSettingsFile(), b, 0o644); err != nil {
		return err
	}
	cacheTeamBindings(gs)
	return nil
}

func AtomicWriteFile(target string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, filepath.Base(target)+".*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	_ = os.Chmod(tmpName, perm)
	if err := os.Rename(tmpName, target); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}
