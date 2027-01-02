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
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/atotto/clipboard"

	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/huh"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/rock-lab/fedlite/internal/affect"
	"github.com/rock-lab/fedlite/internal/compress"
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/gitauth"
	"github.com/rock-lab/fedlite/internal/llm"
	"github.com/rock-lab/fedlite/internal/memory"
	"github.com/rock-lab/fedlite/internal/mesh"
	"github.com/rock-lab/fedlite/internal/orchestrator"
	"github.com/rock-lab/fedlite/internal/react"
	"github.com/rock-lab/fedlite/internal/session"
	"github.com/rock-lab/fedlite/internal/teamgit"
	"github.com/rock-lab/fedlite/internal/tools"
	"github.com/rock-lab/fedlite/internal/worker"
)

var (
	throttleSleepRe = regexp.MustCompile(`Throttling search to prevent abuse \(sleeping (\d+)s\)`)
)

type promptHistoryItem struct {
	display string
	blocks  []pasteBlock
}

type oauthPromptMsg struct {
	url  string
	code string
}

type oauthDoneMsg struct {
	err error
}

type setupVerifiedMsg struct {
	agentName string
	err       error
}

type animTickMsg time.Time

type clearToastMsg struct {
	seq uint64
}

type cmdOutputMsg struct {
	title string
	text  string
}

type initialPromptMsg struct {
	prompt string
}

type altScreenEnteredMsg struct{}
type altScreenExitedMsg struct{ preserveChat bool }
type clearScrollbackMsg struct{}
type ideScreenClearedMsg struct{}
type primaryScreenClearedMsg struct{}

type nativeChatScrollback struct {
	flushedCount            int
	scrollbackHold          ChatItem
	scrollbackReady         bool
	pendingClearBeforeFlush bool
}

// --- Inline State Machine ---

type inputMode int

const (
	modeChat inputMode = iota
	modeUnlock
	modeConfirm
	modeClarify
	modeDispatch
	modeTermInput
	modeOnboarding
)

type toastKind int

const (
	toastInfo toastKind = iota
	toastSuccess
	toastWarn
	toastError
)

type agentTurnState struct {
	startedAt    time.Time
	firstReply   *AIMsgItem
	toolDuration time.Duration
	toolCount    int
	waitStarted  time.Time
	waitDuration time.Duration
}

var iphoneMode atomic.Bool

func SetIPhoneMode(v bool) {
	iphoneMode.Store(v)
	session.SetISHShell(v)
	react.SetLowMemorySubagents(v)
	animPlainMode.Store(v)
	if v {
		AnimFrameInterval = time.Second / iphoneAnimFPS
	} else {
		AnimFrameInterval = time.Second / animFPS
	}
}

func IsIPhoneMode() bool {
	return iphoneMode.Load()
}

type Model struct {
	background         *screenBackground
	agentActivities    map[string]string
	providerRetries    []*react.ProviderRetry
	uninstall          *uninstallPlan
	brand              brandLine
	appUpdate          *updateJob
	pendingVersion     string
	orch               *orchestrator.Orchestrator
	hooks              *Hooks
	voice              voicePlayback
	voiceDraft         agentVoiceDraft
	voiceDraftScope    *session.SessionManager
	voiceDraftRequests uint64
	voiceDrafts        map[string]*agentVoiceDraft
	voiceDraftTeam     string
	voiceListLoading   bool
	voicePreview       bool
	voicePreviewGen    uint64
	voiceWizard        *voiceWizard
	mic                micCapture
	micHold            micKeyHold
	hotwordMuted       bool
	voiceWaitSpinner   int
	sttSpinner         int
	micCaptureDone     <-chan struct{}
	micTest            bool
	lastVoiceText      string
	sty                Styles

	sizeReady bool
	nativeChatScrollback
	inAltScreen             bool
	altScreenPending        bool
	altScreenExiting        bool
	ideAltScreen            bool
	ideClearPending         bool
	primaryClearPending     bool
	mouseOn                 bool
	ideMouseCapture         bool
	ishDisplay              bool
	chatViewport            *chatViewport
	backgroundChats         []*backgroundChat
	backgroundManagerCursor int
	dispatchPolicy          *dispatchPolicyPanel
	backgroundChatIndex     int
	schedulePanel           *schedulePanel
	contractorPanel         *contractorPanel

	input      textarea.Model
	passInput  textinput.Model
	inputWidth int
	mode       inputMode

	inputBorder    string
	inputHighlight bool

	width     int
	height    int
	wasBusy   bool
	idleTicks int
	quitting  bool
	expanded  bool

	gitCredentials *ideGitForm
	secrets        *secretsPanel

	history      []promptHistoryItem
	histIdx      int
	pastedBlocks []pasteBlock

	items       []ChatItem
	activeAI    map[string]*AIMsgItem
	activeTools map[string][]*ToolCallItem
	agentTurns  map[string]*agentTurnState
	subagents   map[uint64]react.SubagentProgress

	pendingResumeOffset    int
	initialPrompt          string
	pendingInitialPrompt   string
	pendingReqs            []any
	activeReq              any
	clarifyCursor          int
	settingsForm           *settingsFormState
	highlightEditor        *highlightEditor
	mcpPanel               *mcpPanel
	toolPicker             *toolPicker
	ideRunSetup            *ideRunSetup
	idePreferences         *idePreferences
	idePreferencesWriter   *idePreferencesWriter
	idePreferencesRevision uint64
	ide                    *ideScreen
	ideScreens             []*ideScreen
	ideStartup             tea.Cmd

	compOpen      bool
	compItems     []CompletionCandidate
	compCursor    int
	compStart     int
	compNavigated bool
	compLastQuery string

	overlay       overlayKind
	overlayCursor int
	origTheme     ThemePalette
	themeList     []string
	themeNames    []string
	themeFilter   string
	customThemes  map[string]ThemePalette
	themeRefresh  uint64
	teamPicker    teamPicker
	teamConflict  *teamConflictDialog
	agentList     []config.AgentConfig
	agentDefault  string
	sessionList   []SessionEntry
	ilAgentIdx    int
	ilAxisIdx     int
	ilEntityIdx   int
	ilScroll      int

	statusFrame     int
	animRunning     bool
	reindex         *reindexJob
	onb             *onboardingState
	shownPersonas   map[string]map[string]bool
	pendingFocusCmd tea.Cmd
	gitBranch       string
	cachedMood      string
	cachedCtxPct    int
	cachedRel       string
	lastMoodAt      time.Time
	lastCtxAt       time.Time
	lastDeltaDraw   time.Time

	toastErrors  []string
	toastText    string
	toastType    toastKind
	toastSeq     uint64
	toastShownAt time.Time
	toastQueue   []toastNotice
	startupToast tea.Cmd

	animation         config.AnimationSettings
	composerIdleSince time.Time
	rollFrame         uint64
	rollNow           time.Time
	rollVisible       bool
	rollTickPending   bool
	rollOnlyRedraw    bool
	rollingLines      map[string]rollingLine

	embeddingDownload memory.EmbeddingDownload
	downloadStarted   time.Time
}

func (m *Model) usesPrimaryChat() bool { return m.ishDisplay || iphoneMode.Load() }

func NewModel(orch *orchestrator.Orchestrator, hooks *Hooks) Model {
	return newModel(orch, hooks, false)
}

func newModel(orch *orchestrator.Orchestrator, hooks *Hooks, ish bool) Model {
	if orch != nil && !iphoneMode.Load() {
		orch.SetVideoDictation(videoDictation(orch.Keystore))
	}
	initGS := config.LoadGlobalSettings()
	setIDELimits(initGS.IDELimits)
	setUILanguage(initGS.UILanguage)
	SetChatWidthPercent(initGS.ChatWidthPercent)
	SetChatAlignment(initGS.ChatAlignment)
	ts := orch.Paths.LoadTeamSettings()
	customThemes, _ := readCustomThemes()
	sty := buildStyles(themePalette(ts.Theme, customThemes))
	sty.thinkingMode = initGS.ThinkingMode
	sty.setMessageHighlights(initGS.UserMessageHighlightColor, initGS.AgentMessageHighlightColor)

	ta := textarea.New()
	ta.ShowLineNumbers = false
	ta.CharLimit = 0
	ta.Prompt = ""
	ta.FocusedStyle.CursorLine = lipgloss.NewStyle()
	ta.KeyMap.InsertNewline.SetEnabled(false)
	ta.SetWidth(80)
	ta.SetHeight(1)
	ta.Focus()

	pi := textinput.New()
	pi.CharLimit = 0
	pi.Width = 80
	pi.Prompt = ""
	pi.EchoMode = textinput.EchoPassword
	pi.EchoCharacter = '*'
	styleComposerInputs(sty.Palette, &ta, &pi)

	m := Model{
		ishDisplay:   ish,
		animation:    initGS.Animation,
		orch:         orch,
		hooks:        hooks,
		sty:          sty,
		customThemes: customThemes,
		themeNames:   themeNames(customThemes),
		mouseOn:      false,
		input:        ta,
		passInput:    pi,
		inputWidth:   80,
		mode:         modeChat,
		width:        100,
		height:       30,
		histIdx:      -1,
		activeAI:     map[string]*AIMsgItem{},
		activeTools:  map[string][]*ToolCallItem{},
		agentTurns:   map[string]*agentTurnState{},
		gitBranch:    readGitBranch(orch.Paths.WorkspaceDir()),

		inputBorder:    initGS.InputBorder,
		inputHighlight: initGS.InputHighlight,
	}

	if !m.usesPrimaryChat() {
		m.chatViewport = newChatViewport()
		m.mouseOn = true
	}

	if orch.Keystore.NeedsUnlock() {
		m.mode = modeUnlock
		m.input.Blur()
		m.passInput.Focus()
	} else {
		m.items = m.initialChatItems()
		m.maybeStartOnboarding()
	}
	m.refreshPromptAndSuggestions()
	m.syncLayout()
	return m
}

func (m *Model) isPasswordMode() bool {
	if m.mode == modeUnlock {
		return true
	}
	if m.mode == modeOnboarding && m.onb != nil {
		return m.onb.step == onbStepAPIKey && !m.onb.usesOAuth()
	}
	if m.mode == modeTermInput {
		if req, ok := m.activeReq.(termInputReqMsg); ok {
			return req.isSecret
		}
	}
	return false
}

func (m *Model) activeInputValue() string {
	if m.isPasswordMode() {
		return m.passInput.Value()
	}
	return m.input.Value()
}

func (m *Model) setActiveInputValue(s string) {
	if m.isPasswordMode() {
		m.passInput.SetValue(s)
		m.passInput.CursorEnd()
		return
	}
	m.input.SetHeight(5)
	m.input.SetValue(s)
	m.updateComposerHeight()
}

func (m *Model) resetActiveInput() {
	m.passInput.Reset()
	m.input.Reset()
	m.input.SetHeight(1)
}

func (m *Model) syncInputFocus() {
	if m.isPasswordMode() {
		if m.input.Focused() {
			m.input.Blur()
		}
		if !m.passInput.Focused() {
			m.pendingFocusCmd = tea.Batch(m.pendingFocusCmd, m.passInput.Focus())
		}
	} else {
		if m.passInput.Focused() {
			m.passInput.Blur()
		}
		if !m.input.Focused() {
			m.pendingFocusCmd = tea.Batch(m.pendingFocusCmd, m.input.Focus())
		}
	}
}

func (m *Model) updateComposerHeight() {
	if m.isPasswordMode() {
		return
	}
	w := m.inputWidth
	if w < 16 {
		w = 16
	}
	lines := strings.Split(m.input.Value(), "\n")
	curLine := m.input.Line()
	li := m.input.LineInfo()
	visual := 0
	for i, l := range lines {
		if i == curLine && li.Height > 0 {
			visual += li.Height
			continue
		}
		lw := lipgloss.Width(l)
		if lw == 0 {
			visual++
		} else {
			visual += (lw + w - 1) / w
		}
	}
	if visual < 1 {
		visual = 1
	}
	if visual > 5 {
		visual = 5
	}
	m.input.SetHeight(visual)
}

func (m *Model) maybeStartOnboarding() tea.Cmd {
	active := m.orch.ActiveAgent()
	if active.Name == "" {
		return m.startGuidedOnboarding("", true)
	}
	_, _, key := m.orch.LLMClient.ResolveEndpoint(active)
	if key == "" && !(llm.IsChatGPTOAuthAgent(active) && m.orch.OAuth.HasValidToken(context.Background())) {
		if iphoneMode.Load() {
			return m.startGuidedOnboarding(active.Name, false)
		}
		m.appendLog(uiText("setup"), fmt.Sprintf(uiText("welcome_to_fed_lite_active"), active.Name, active.Name, active.Name))
		m.syncLayout()
	}
	return nil
}

func (m *Model) refreshPromptAndSuggestions() {
	m.syncInputFocus()
	switch m.mode {
	case modeUnlock:
		m.passInput.Placeholder = uiText("master_password_or_reset_new")
	case modeConfirm:
		m.input.Placeholder = uiText("y_allow_n_deny_comment")

	case modeClarify:
		m.input.Placeholder = uiText("type_response_or_use_enter")
	case modeDispatch:
		m.input.Placeholder = uiText("y_accept_n_dismiss")
	case modeTermInput:
		if req, ok := m.activeReq.(termInputReqMsg); ok && req.isSecret {
			m.passInput.Placeholder = uiText("terminal_password_hidden_never_sent")
		} else {
			m.input.Placeholder = uiText("terminal_input_enter_send_to")
		}
	case modeOnboarding:
		m.input.Placeholder = ""
		if m.onb != nil {
			switch {
			case m.onb.step == onbStepAPIKey && m.onb.usesOAuth():
				m.input.Placeholder = uiText("enter_or_to_continue")
			case m.onb.step == onbStepAPIKey:
				m.passInput.Placeholder = uiText("api_key_hidden")
			}
		}
	default:
		m.input.Placeholder = uiText("message_file_folder_agent_parallel")
	}
}

func (m *Model) Init() tea.Cmd {
	cmds := []tea.Cmd{textarea.Blink, textinput.Blink, m.startupToast}
	m.startupToast = nil
	if m.ideStartup != nil {
		cmds = append(cmds, m.ideStartup)
		m.ideStartup = nil
	}
	if cmd := m.ensureAnimTick(); cmd != nil {
		cmds = append(cmds, cmd)
	}
	if cmd := m.syncAltScreenCmd(); cmd != nil {
		cmds = append(cmds, cmd)
	}
	if strings.TrimSpace(m.initialPrompt) != "" {
		p := m.initialPrompt
		cmds = append(cmds, func() tea.Msg {
			return initialPromptMsg{prompt: p}
		})
	}
	if m.pendingFocusCmd != nil {
		cmds = append(cmds, m.pendingFocusCmd)
		m.pendingFocusCmd = nil
	}
	return tea.Batch(cmds...)
}

func (m *Model) hasSpinning() bool {
	if m.orch.IsBusy() || m.reindex != nil || m.mic.phase == "hold" || m.mic.phase == "hotword" || m.mic.transcribing || m.voice.waiting || m.voicePreview || m.hasVoiceTask() || (m.voiceWizard != nil && m.voiceWizard.busy) {
		return true
	}
	for _, it := range m.items {
		if it.IsSpinning() {
			return true
		}
	}
	return false
}

func (m *Model) ensureAnimTick() tea.Cmd {
	if m.animRunning || !m.hasSpinning() {
		return nil
	}
	m.animRunning = true
	return tea.Tick(AnimFrameInterval, func(t time.Time) tea.Msg {
		return animTickMsg(t)
	})
}

func (m *Model) appendLog(source, text string) {
	m.items = append(m.items, &SystemLogItem{
		Source:    source,
		Text:      text,
		Timestamp: time.Now(),
	})
}

func (m *Model) appendAIItem(agent string, item *AIMsgItem) {
	if turn := m.agentTurns[agent]; iphoneMode.Load() && turn != nil && turn.firstReply == nil {
		turn.firstReply = item
	}
	m.items = append(m.items, item)
}

func (m *Model) appendToolItem(agent string, item *ToolCallItem) {
	if turn := m.agentTurns[agent]; iphoneMode.Load() && turn != nil && turn.firstReply != nil {
		for index := len(m.items) - 1; index >= 0; index-- {
			if m.items[index] == turn.firstReply {
				m.items = slices.Insert(m.items, index, ChatItem(item))
				return
			}
		}
	}
	m.items = append(m.items, item)
}

func (m *Model) finalizeActiveAI(agent string) {
	if it, ok := m.activeAI[agent]; ok && it != nil {
		if it.speechParagraphs != nil {
			it.speechParagraphs.push(nil, true)
		}
		if it.pendingContent != "" {
			it.Content = it.pendingContent
			it.pendingContent = ""
		}
		it.Streaming = false
		if it.FinishedAt.IsZero() {
			it.FinishedAt = time.Now()
		}
		if turn, hasTurn := m.agentTurns[agent]; hasTurn && turn != nil {
			it.TurnStartedAt = turn.startedAt
			it.WaitDuration = turn.waitDuration
			it.ToolDuration = turn.toolDuration
			it.ToolCount = turn.toolCount
		}
		delete(m.activeAI, agent)
	}
}

func (m *Model) finalizeAllOnIdle() {
	m.subagents = nil
	if m.chatViewport != nil {
		m.chatViewport.dirty = true
	}
	for ag := range m.activeAI {
		m.finalizeActiveAI(ag)
	}
	for k, list := range m.activeTools {
		for _, tc := range list {
			if tc.Status == ToolStatusRunning || tc.Status == ToolStatusAwaitingPermission || tc.Status == ToolStatusQueued {
				tc.Status = ToolStatusSuccess
				if tc.ToolName == "search_web" {
					tc.Status = ToolStatusCanceled
				}
				tc.FinishedAt = time.Now()
			}
		}
		delete(m.activeTools, k)
	}
	m.agentActivities = nil
	m.agentTurns = map[string]*agentTurnState{}
	m.brand.endTurns(nil, "")
}

func (m *Model) finalizeAllOnAbort() {
	m.subagents = nil
	if m.chatViewport != nil {
		m.chatViewport.dirty = true
	}
	for ag := range m.activeAI {
		m.finalizeActiveAI(ag)
	}
	for k, list := range m.activeTools {
		for _, tc := range list {
			if tc.Status == ToolStatusRunning || tc.Status == ToolStatusAwaitingPermission || tc.Status == ToolStatusQueued {
				tc.Status = ToolStatusCanceled
				tc.FinishedAt = time.Now()
			}
		}
		delete(m.activeTools, k)
	}
	m.agentActivities = nil
	m.agentTurns = map[string]*agentTurnState{}
	m.brand.endTurns(nil, "")
}

func (m *Model) activeToolForAgent(agent, toolName string) *ToolCallItem {
	if toolName != "" {
		if list := m.activeTools[agent+"::"+toolName]; len(list) > 0 {
			return list[0]
		}
	}
	prefix := agent + "::"
	for k, list := range m.activeTools {
		if strings.HasPrefix(k, prefix) && len(list) > 0 {
			return list[0]
		}
	}
	return nil
}

func (m *Model) hasActiveTool(agent string) bool {
	prefix := agent + "::"
	for k, list := range m.activeTools {
		if strings.HasPrefix(k, prefix) && len(list) > 0 {
			return true
		}
	}
	return false
}

func (m *Model) popTool(agent, toolName string) *ToolCallItem {
	key := agent + "::" + toolName
	list := m.activeTools[key]
	if len(list) == 0 {
		return nil
	}
	tc := list[0]
	rest := list[1:]
	if len(rest) == 0 {
		delete(m.activeTools, key)
	} else {
		m.activeTools[key] = rest
		rest[0].Status = ToolStatusRunning
		rest[0].StartedAt = time.Now()
	}
	return tc
}

func (m *Model) syncLayout() {
	if m.width <= 0 || m.height <= 0 {
		return
	}
	inputW := m.width - 10
	if m.inputBorder == config.InputBorderNone {
		inputW += 2
	}
	inputW = max(8, inputW)
	m.inputWidth = inputW
	m.input.SetHeight(5)
	m.input.SetWidth(inputW)
	m.passInput.Width = inputW
	m.updateComposerHeight()
}

func isChatItemFinalized(it ChatItem) bool {
	switch x := it.(type) {
	case *UserMsgItem:
		return !x.IsSpinning()
	case *AIMsgItem:
		return !x.Streaming
	case *ToolCallItem:
		return !x.checkingIDE && (x.Status == ToolStatusSuccess || x.Status == ToolStatusError || x.Status == ToolStatusCanceled)
	default:
		return true
	}
}

func (m *Model) syncAltScreenCmd() tea.Cmd {
	if m.chatViewport != nil {
		return nil
	}
	if m.primaryClearPending {
		return nil
	}
	needsAltScreen := m.overlay != overlayNone && !m.iphonePrimaryView().visible()
	if needsAltScreen && !m.inAltScreen {
		m.inAltScreen = true
		m.altScreenPending = true
		m.altScreenExiting = false
		m.ideAltScreen = m.overlay == overlayIDE
		return tea.Sequence(tea.ClearScreen, tea.EnterAltScreen, func() tea.Msg { return altScreenEnteredMsg{} })
	}
	if !needsAltScreen && m.inAltScreen {
		m.inAltScreen = false
		m.altScreenPending = false
		m.altScreenExiting = true
		if m.ideAltScreen {
			m.ideAltScreen = false
			return tea.Sequence(tea.ExitAltScreen, func() tea.Msg { return altScreenExitedMsg{preserveChat: true} })
		}
		return tea.Sequence(tea.ExitAltScreen, tea.ClearScreen, func() tea.Msg { return altScreenExitedMsg{} })
	}
	return nil
}

func (m *Model) nativeChat() ([]ChatItem, bool, *nativeChatScrollback) {
	if chat := m.iphonePrimaryView().chat; chat != nil {
		return chat.items, chat.expanded, &chat.nativeChatScrollback
	}
	return m.items, m.expanded, &m.nativeChatScrollback
}

func clearNativeScrollback() tea.Msg {
	_, _ = os.Stdout.WriteString("\x1b[3J")
	return clearScrollbackMsg{}
}

func (m *Model) flushFinalizedCmd() tea.Cmd {
	items, expanded, state := m.nativeChat()
	if m.chatViewport != nil || !m.sizeReady || m.overlay != overlayNone || m.inAltScreen || m.altScreenPending || m.altScreenExiting || m.primaryClearPending {
		state.scrollbackHold = nil
		return nil
	}
	var cmds []tea.Cmd
	replaying := state.pendingClearBeforeFlush
	if replaying {
		state.scrollbackHold = nil
		state.pendingClearBeforeFlush = false
		cmds = append(cmds, clearNativeScrollback, tea.ClearScreen)
	}
	if state.flushedCount < len(items) {
		var chunks []string
		for state.flushedCount < len(items) {
			anchor := items[state.flushedCount]
			it, end := chatDisplayItem(items, state.flushedCount)
			if !isChatItemFinalized(it) || m.searchGroupPending(items, it, end) {
				break
			}
			rendered := it.Render(m.sty, m.width, expanded)
			if strings.TrimSpace(rendered) != "" {
				if item, ok := it.(chatOverflowItem); ok {
					rows := item.overflowRows()
					if !replaying && len(rows) > 0 {
						// Once printed, native scrollback is static. Give visible
						// clipped rows a pass in the live view before archiving.
						if state.scrollbackHold != anchor {
							state.scrollbackHold = anchor
							state.scrollbackReady = false
						}
						if !state.scrollbackReady {
							break
						}
					}
					rendered = wrapChatRows(rendered, rows)
				}
				chunks = append(chunks, strings.Join(fitLines(rendered, max(1, m.width)), "\n"))
			}
			if state.scrollbackHold == anchor {
				state.scrollbackHold = nil
			}
			state.flushedCount = end
		}
		if len(chunks) > 0 {
			cmds = append(cmds, tea.Println(m.background.paint(strings.Join(chunks, "\n\n")+"\n", m.width)))
		}
	}
	if len(cmds) == 0 {
		return nil
	}
	if len(cmds) == 1 {
		return cmds[0]
	}
	return tea.Sequence(cmds...)
}

func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	// Proposals need a reply even if their originating chat became stale while
	// the request was queued. Route them before ordinary scoped chat events.
	if scoped, ok := msg.(sessionHookMsg); ok {
		if proposal, ok := scoped.msg.(scheduleProposalMsg); ok {
			if scoped.background || !scoped.session.IsCurrent() {
				proposal.reply <- false
				return m, nil
			}
			msg = proposal
		}
	}
	switch event := msg.(type) {
	case scheduleProposalMsg:
		if event.ctx.Err() != nil || m.orch.Mode() == react.ModeFullAuto || m.overlay != overlayNone || m.mode != modeChat {
			event.reply <- false
			return m, nil
		}
		return m, m.openScheduleProposal(event)
	case openBackgroundChatMsg:
		m.openBackgroundChat(event)
		return m, nil
	case startBackgroundChatMsg:
		if chat := m.backgroundChatFor(event.session); chat != nil && chat.queued {
			chat.queued = false
			chat.initInputs()
		}
		return m, nil
	case closeBackgroundChatMsg:
		if chat := m.backgroundChatFor(event.session); chat != nil {
			chat.finish()
			m.brand.endTurns(chat, "")
			if m.iphonePrimaryView().chat == chat {
				return m, m.flushBackgroundUpdate(chat)
			}
		}
		return m, nil
	}
	if m.orch != nil && m.voiceDraftTeam != "" && m.voiceDraftTeam != m.orch.Paths.TeamDir() {
		m.clearAllVoiceDrafts()
		m.voicePreview = false
		m.voicePreviewGen++
	}
	m.cancelStaleVoice()
	if m.mic.scope != nil && m.mic.agent != "" && m.mic.agent != m.orch.ActiveAgent().Name {
		m.stopMic()
		m.mic.paused = false
	}
	if m.mic.scope != nil && !m.mic.scope.IsCurrent() {
		m.stopMic()
		m.micTest = false
		m.lastVoiceText = ""
		m.voiceDraft = agentVoiceDraft{}
		m.voicePreview = false
	}
	if event, ok := msg.(sessionHookMsg); ok {
		if !event.session.IsCurrent() {
			return m, nil
		}
		if event.background {
			if chat := m.backgroundChatFor(event.session); chat != nil && !chat.done {
				chat.receive(m.sty, event.msg)
				voiceCmd := m.backgroundVoice(event.session, event.msg)
				switch entry := event.msg.(type) {
				case turnStartMsg:
					m.brand.startTurn(chat, entry.agent, m.bannerAgentColor(entry.agent))
				case turnEndMsg:
					m.brand.endTurns(chat, entry.agent)
				}
				voiceCmd = tea.Batch(voiceCmd, m.ensureRollTick(false))
				if m.iphonePrimaryView().chat == chat {
					return m, tea.Batch(voiceCmd, m.flushBackgroundUpdate(chat))
				}
				return m, voiceCmd
			}
			return m, nil
		}
		msg = event.msg
	}
	_, m.rollOnlyRedraw = msg.(rollTickMsg)
	if m.rollOnlyRedraw {
		m.rollTickPending = false
		if m.quitting {
			return m, nil
		}
		var flushCmd tea.Cmd
		_, _, native := m.nativeChat()
		if native.scrollbackHold != nil {
			flushCmd = m.flushFinalizedCmd()
		}
		return m, tea.Batch(flushCmd, m.ensureRollTick(native.scrollbackHold != nil))
	}
	colorPicker := m.mode == modeOnboarding && m.onb != nil && m.onb.step == onbStepColor
	inIDE := m.overlay == overlayIDE && m.ide != nil
	canOpenIDE := m.mode == modeChat && m.overlay == overlayNone && m.ideRunSetup == nil && m.activeBackgroundChat() == nil
	msg = normalizeTerminalKey(msg, m.overlay == overlayIDE || m.overlay == overlayHighlight || colorPicker)
	if msg == nil {
		return m, nil
	}
	if key, ok := msg.(microphonePressKey); ok && (m.mode != modeChat || m.overlay != overlayNone || m.activeBackgroundChat() != nil) {
		msg = tea.KeyMsg{Type: key.key}
	}
	if key, ok := msg.(tea.KeyMsg); ok && key.Type == tea.KeyCtrlB && !key.Alt && !key.Paste && (inIDE || canOpenIDE) {
		msg = openIDEShortcutMsg{}
	}
	if key, ok := msg.(tea.KeyMsg); ok && key.Type == tea.KeyCtrlQ && !key.Alt && !key.Paste {
		if m.onb != nil {
			m.onb.cancelAuth()
		}
		if m.reindex != nil {
			m.reindex.cancel()
		}
		if m.voiceWizard != nil {
			m.voiceWizard.cancelAll()
		}
		m.clearAllVoiceDrafts()
		if m.gitCredentials != nil {
			clear(m.gitCredentials.token)
			clear(m.gitCredentials.psk)
		}
		if m.ide != nil && m.ide.git != nil && m.ide.git.form != nil {
			clear(m.ide.git.form.token)
		}
		m.quitting = true
		return m, tea.Quit
	}
	previousCount, previousExpanded, previousTheme := len(m.items), m.expanded, m.sty.ThemeName
	previousActivityRows := m.activityRows()
	previousIDEView := m.iphoneIDEView()
	previousPrimaryView := m.iphonePrimaryView()
	_, cmd := m.updateInner(msg)
	if m.mode != modeUnlock && m.orch != nil && m.orch.Agents != nil {
		if names := m.orch.Agents.TakeToolPolicyNotice(); names != "" {
			m.appendLog(uiText("keystore"), fmt.Sprintf(uiText("tool_policy_unavailable"), oneLine(names)))
			m.syncLayout()
		}
	}
	m.showTeamConflict()
	if m.mic.scope != nil && m.mic.agent != "" && m.mic.agent != m.orch.ActiveAgent().Name {
		m.stopMic()
		m.mic.paused = false
		m.syncLayout()
	}
	if m.mic.scope != nil && (!m.mic.scope.IsCurrent() || m.mode != modeChat || m.overlay != overlayNone) {
		m.stopMic()
	}
	m.cancelStaleVoice()
	if m.chatViewport != nil {
		m.updateChatViewport(msg, previousCount, previousExpanded, previousTheme)
	}
	if m.quitting {
		return m, cmd
	}
	altCmd := m.syncAltScreenCmd()
	primaryCmd := m.iphonePrimaryClearCmd(previousPrimaryView)
	flushCmd := m.flushFinalizedCmd()
	animCmd := m.ensureAnimTick()
	probe := false
	switch msg.(type) {
	case tea.KeyMsg, tea.MouseMsg, tea.WindowSizeMsg, openIDEShortcutMsg,
		altScreenEnteredMsg, altScreenExitedMsg, ideScreenClearedMsg, primaryScreenClearedMsg, logMsg, toolPreviewMsg, clearToastMsg, agentActivityMsg, providerRetryMsg, embeddingDownloadMsg,
		ideOpenedMsg, ideBrowserExpandMsg, ideClipboardMsg, ideExternalMsg, ideSearchMsg, mcpPanelDoneMsg, mcpSetupDraftMsg, mcpSetupAppliedMsg,
		confirmReqMsg, clarifyReqMsg, toolResultMsg, toolErrorMsg, reindexDoneMsg, aiEndMsg, turnEndMsg, react.SubagentProgress:
		probe = true
	}
	_, _, native := m.nativeChat()
	rollCmd := m.ensureRollTick(probe || native.scrollbackHold != nil)

	var seq []tea.Cmd
	if altCmd != nil {
		seq = append(seq, altCmd)
	}
	if next := m.iphoneIDEView(); previousIDEView != nil && next != nil && next != previousIDEView && !m.altScreenPending && !m.ideClearPending {
		m.ideClearPending = true
		seq = append(seq, tea.Sequence(tea.ClearScreen, func() tea.Msg { return ideScreenClearedMsg{} }))
	}
	if primaryCmd != nil {
		seq = append(seq, primaryCmd)
	}
	if flushCmd != nil {
		seq = append(seq, flushCmd)
	}
	if mouseCmd := m.syncIDEMouseCmd(); mouseCmd != nil {
		seq = append(seq, mouseCmd)
	}
	if m.overlay == overlayIDE && m.ide != nil && m.ide.inExecution() && previousActivityRows != m.activityRows() {
		seq = append(seq, resizeIDETerminal(m.ide.terminal, m.width, m.ideBodyRows(m.ideViewHeight())))
	}
	var postCmd tea.Cmd
	if len(seq) == 1 {
		postCmd = seq[0]
	} else if len(seq) > 1 {
		postCmd = tea.Sequence(seq...)
	}
	focusCmd := m.pendingFocusCmd
	m.pendingFocusCmd = nil
	toastCmd := m.startupToast
	m.startupToast = nil
	var micCmd tea.Cmd
	switch msg.(type) {
	case tea.KeyMsg, tea.WindowSizeMsg, micEvent, micReleaseTick, voicePlaybackDone, voiceOutputMsg:
		micCmd = m.maybeWakeword()
	}
	return m, tea.Batch(cmd, postCmd, animCmd, focusCmd, rollCmd, toastCmd, micCmd)
}

func (m *Model) updateInner(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmds []tea.Cmd

	switch msg := msg.(type) {
	case schedulesLoadedMsg:
		return m, m.finishSchedulesLoad(msg)
	case scheduleSavedMsg:
		return m, m.finishScheduleSave(msg)
	case dispatchPolicyResult:
		return m, m.finishDispatchPolicy(msg)
	case scheduleOptionsMsg:
		m.finishScheduleOptions(msg)
		return m, nil
	case scheduleGrantMsg:
		m.finishScheduleGrant(msg)
		return m, nil
	case react.SubagentProgress:
		if msg.Phase == react.SubagentDone {
			delete(m.subagents, msg.ID)
		} else {
			if m.subagents == nil {
				m.subagents = make(map[uint64]react.SubagentProgress)
			}
			m.subagents[msg.ID] = msg
		}
		return m, nil

	case updateResult:
		return m, m.finishUpdate(msg)

	case ideRunSetupMsg:
		if m.ideRunSetup == msg.setup {
			m.finishIDERunSetup(msg)
		}
		return m, nil

	case idePreferencesSavedMsg:
		if msg.err != nil && msg.revision == m.idePreferencesRevision {
			if m.ide != nil {
				m.ide.message = uiText("ide_preference_save_failed") + msg.err.Error()
				return m, nil
			}
			return m, m.showToast(toastError, uiText("ide_preference_save_failed")+msg.err.Error())
		}
		return m, nil

	case teamEditDefaults:
		return m, m.teamPicker.populateEdit(msg)
	case teamSetupResult:
		if !m.teamPicker.pending {
			return m, nil
		}
		m.teamPicker.pending = false
		if m.teamPicker.editing {
			if msg.err != nil {
				m.teamPicker.problem = msg.err.Error()
				for _, f := range m.teamPicker.remotes {
					f.token = make([]byte, 0, 4096)
				}
				m.teamPicker.step = setupTeamURL
				return m, m.teamPicker.focus()
			}
			if m.teamPicker.original.moveFrom == "" && config.ExpandPath(m.teamPicker.source.Path) != m.teamPicker.original.dir && m.teamPicker.original.dir == m.orch.Paths.TeamDir() {
				m.resetChatAfterTeamSwitch()
			}
			previous, dir := m.teamPicker.previous, m.teamPicker.original.dir
			m.openTeamPicker()
			m.teamPicker.previous = previous
			for i, t := range m.teamPicker.teams {
				if config.ExpandPath(t.Path) == dir {
					m.overlayCursor = i
					m.teamPicker.saved = fmt.Sprintf(uiText("team_edit_saved"), oneLine(t.Name))
					break
				}
			}
			return m, nil
		}
		if msg.err != nil {
			m.teamPicker.problem = msg.err.Error()
			for _, f := range m.teamPicker.remotes {
				f.token = make([]byte, 0, 4096)
			}
			m.teamPicker.step = setupIdentity
			if _, blocked := msg.err.(gitauth.AccessError); blocked {
				m.teamPicker.step = setupTeamURL
			}
			if m.teamPicker.restore {
				m.teamPicker.restore = false
				m.teamPicker.step = setupFolder
			}
			return m, m.teamPicker.focus()
		}
		m.overlay = overlayNone
		m.resetChatAfterTeamSwitch()
		agent := m.orch.ActiveAgent().Name
		if m.teamPicker.restore && agent != "" {
			return m, nil
		}
		return m, m.startGuidedOnboarding(agent, agent == "")
	case accessResult:
		return m, m.finishAccess(msg)
	case gitCredentialDefaults:
		if m.gitCredentials == msg.form {
			if msg.form.action == "relay" {
				msg.form.savedRelayURL = msg.url
				// Never replace typed credentials with a late lookup from another repository.
				current := msg.form.fields[0].Value()
				if msg.form.cursor != 0 || msg.form.relayURL != "" || (current != "" && current != msg.url) {
					return m, nil
				}
			}
			for i, value := range []string{msg.url, msg.user} {
				if field := &msg.form.fields[i]; field.Value() == "" {
					field.SetValue(value)
					field.CursorEnd()
				}
			}
		}
		return m, nil
	case ideGitResult:
		return m, m.finishIDEGit(msg)
	case ideOpenedMsg:
		s := msg.screen
		if !slices.Contains(m.ideScreens, s) {
			return m, nil
		}
		s.pending, s.message = false, ""
		if m.idePreferences == nil && msg.prefs != nil {
			m.idePreferences = msg.prefs
			m.idePreferencesWriter = &idePreferencesWriter{}
		}
		switch {
		case msg.err != nil:
			s.message = msg.err.Error()
		case msg.dir != nil:
			if s.browser == nil {
				s.browser = &ideBrowser{marks: make(map[string]bool)}
			}
			if s.pathAction != "" {
				msg.dir.foldersOnly(true)
				s.pathBase = msg.dir.path
			}
			s.browser.setDirectory(msg.dir)
		default:
			if existing := m.ideFileScreen(msg.disk.path); existing != nil && existing != s && s.gitOwner == nil {
				current := m.ide == s
				if s.browser == nil && s.disk.path == "" {
					m.removeIDEScreen(s)
					if current {
						m.ide = existing
					}
				}
				if current && m.overlay == overlayIDE {
					return m, m.activateIDE(existing)
				}
				return m, nil
			}
			s.creating = false
			s.path.Blur()
			s.disk, s.opened, s.buffer, s.table = msg.disk, msg.disk, msg.buffer, msg.table
			if s.buffer != nil {
				s.buffer.hardWrap = m.idePreferences.HardWrap
				if s.gitOwner != nil {
					for row, line := range s.buffer.lines {
						if len(line.text) >= 7 && string(line.text[:7]) == "<<<<<<<" {
							s.buffer.row = row
							break
						}
					}
				}
			}
			s.returnBrowser, s.browser = s.browser, nil
		}
		return m, nil

	case voiceReplyMsg:
		if !iphoneMode.Load() && !m.micTest && !m.voicePreview && m.mic.phase != "hold" && m.mic.phase != "transcribing" {
			if agent, ok := m.orch.Agents.GetAgent(msg.agent.Name); ok && !agent.VoiceTTSSentences && agentVoiceEnabled(agent, config.LoadGlobalSettings()) {
				return m, m.enqueueVoice(agent.VoxFederaide, agent.Name, msg.text, &agent, msg.affect)
			}
		}
		return m, nil

	case voicePlaybackDone:
		return m, m.finishVoicePlayback(msg)
	case voicePlaybackProgress:
		if m.voice.cancel != nil && msg.generation == m.voice.generation && m.voice.waiting != msg.waiting {
			m.setVoiceWaiting(msg.waiting)
		}
		return m, nil

	case voiceOutputMsg:
		m.voiceListLoading = false
		return m, m.finishVoiceOutput(msg)
	case voiceWizardResultMsg:
		return m, m.finishVoiceWizard(msg)
	case agentVoiceDraftMsg:
		return m, m.finishAgentVoiceDraft(msg)
	case agentVoiceAcceptMsg:
		return m, m.finishAgentVoiceAccept(msg)
	case idePathActionDone:
		s := msg.screen
		s.pending = false
		if msg.err != nil {
			s.message = msg.err.Error()
			return m, nil
		}
		if m.usesPrimaryChat() && m.ide == s && m.overlay == overlayIDE {
			m.closeIDE()
			return m, m.showToast(toastSuccess, uiText("ide_action_saved"))
		}
		s.finishFolderPicker()
		if m.ide == s && m.overlay == overlayIDE {
			return m, m.loadIDEFile(s.pathBase)
		}
		s.message = uiText("ide_action_saved")
		return m, nil
	case micReleaseTick:
		return m, m.releaseMic(msg)
	case microphoneReleaseKey:
		return m, m.releaseMicKey(tea.KeyType(msg))
	case microphonePressKey:
		return m, m.holdMic(msg.key, true, msg.repeat)
	case micEvent:
		return m, m.finishMicEvent(msg)

	case promptDisplayMsg:
		if index := slices.Index(m.items, ChatItem(msg.item)); index >= 0 {
			msg.item.Text = cleanReplayUserAttachments(msg.text)
			msg.item.Restyle(m.sty)
			if index < m.flushedCount {
				m.flushedCount = 0
				m.pendingClearBeforeFlush = true
			}
			if m.chatViewport != nil {
				m.chatViewport.dirty = true
			}
			m.syncLayout()
		}
		return m, nil

	case ideClipboardMsg:
		if m.mcpPanel != nil && m.mcpPanel.editor == msg.screen {
			m.finishIDEClipboard(msg)
			return m, nil
		}
		if slices.Contains(m.ideScreens, msg.screen) {
			if msg.tableCopy {
				msg.screen.tableCopyActive = false
				if msg.err != nil {
					msg.screen.message = msg.err.Error()
				} else {
					msg.screen.message = uiText("copied_selection")
				}
				return m, msg.screen.nextTableCopy()
			}
			m.finishIDEClipboard(msg)
		}
		return m, nil

	case ideSearchMsg:
		if slices.Contains(m.ideScreens, msg.screen) && msg.screen.search != nil {
			m.finishIDESearch(msg)
		}
		return m, nil

	case ideBrowserExpandMsg:
		if slices.Contains(m.ideScreens, msg.screen) {
			m.finishIDEFolderExpansion(msg)
		}
		return m, nil

	case ideBrowserActionMsg:
		s := msg.screen
		if !slices.Contains(m.ideScreens, s) {
			return m, nil
		}
		s.pending = false
		if msg.err != nil {
			s.message = msg.err.Error()
		} else if msg.forward {
			if m.ide == s && m.overlay == overlayIDE {
				m.closeIDE()
			}
			item := m.appendUserPrompt(msg.message)
			m.flashBanner(item.Color)
			m.wasBusy = true
			m.idleTicks = 0
			return m, m.dismissErrorToast()
		} else {
			s.message = msg.message
		}
		return m, nil

	case ideSavedMsg:
		s := msg.screen
		if !slices.Contains(m.ideScreens, s) {
			return m, nil
		}
		s.pending = false
		var refresh tea.Cmd
		if msg.saved {
			s.disk = msg.disk
			s.setIDEDiff(msg.change)
			if s.buffer != nil {
				s.buffer.dirty, s.buffer.newFile = false, false
				s.buffer.saved = s.buffer.revision
			}
			s.tableDraft = nil
			s.diskConflict = false
		}
		if s.refreshAfterSave {
			s.refreshAfterSave = false
			refresh = m.checkIDEChanges(nil)
		}
		refresh = tea.Batch(refresh, m.queuedIDEDiffKey(s))
		if msg.err != nil {
			s.message = msg.err.Error()
		} else if msg.terminal != nil {
			s.terminal, s.outputOffset, s.message, s.editorVisible = msg.terminal, 0, "", false
			if m.overlay == overlayIDE && m.ide == s {
				return m, tea.Batch(refresh, m.watchIDETerminal(msg.terminal), resizeIDETerminal(msg.terminal, m.width, m.ideBodyRows(m.ideViewHeight())))
			}
		} else {
			s.message = uiText("saved") + filepath.Base(s.disk.path)
		}
		return m, refresh

	case ideExternalMsg:
		return m, m.finishIDEChanges(msg)

	case ideTableRestoreMsg:
		s := msg.screen
		if slices.Contains(m.ideScreens, s) {
			s.pending, s.diffUpdating = false, false
			if msg.err != nil {
				s.message = msg.err.Error()
			} else {
				current := s.disk
				if s.tableDraft != nil {
					current = *s.tableDraft
				}
				from, to := &s.tableUndo, &s.tableRedo
				if msg.redo {
					from, to = to, from
				}
				*from = slices.Delete(*from, len(*from)-1, len(*from))
				*to = pushIDETableVersion(*to, current)
				s.table, s.tableDraft = msg.table, nil
				if !sameIDEDiskContent(msg.target, s.disk) {
					s.tableDraft = &msg.target
					s.message = uiText("restored_in_viewer_ctrl_s")
				}
				s.setIDEDiff(msg.change)
			}
			if s.refreshAfterSave {
				s.refreshAfterSave = false
				return m, tea.Batch(m.checkIDEChanges(nil), m.queuedIDEDiffKey(s))
			}
			return m, m.queuedIDEDiffKey(s)
		}
		return m, nil

	case ideUndoDiffMsg:
		s := msg.screen
		if slices.Contains(m.ideScreens, s) {
			s.pending, s.diffUpdating = false, false
			s.setIDEDiff(msg.change)
			if s.refreshAfterSave {
				s.refreshAfterSave = false
				return m, tea.Batch(m.checkIDEChanges(nil), m.queuedIDEDiffKey(s))
			}
			return m, m.queuedIDEDiffKey(s)
		}
		return m, nil

	case ideDiffKeyMsg:
		s := msg.screen
		if s == m.ide && m.overlay == overlayIDE && !s.pending && len(s.diffKeys) != 0 {
			key := s.diffKeys[0]
			s.diffKeys = s.diffKeys[1:]
			cmd := m.handleIDEKey(key)
			return m, tea.Batch(cmd, m.queuedIDEDiffKey(s))
		}
		return m, nil

	case ideTickMsg:
		msg.terminal.tickScheduled = false
		if m.overlay == overlayIDE && m.ide != nil && m.ide.inExecution() && m.ide.terminal == msg.terminal {
			if finished, _ := msg.terminal.status(); !finished {
				return m, m.watchIDETerminal(msg.terminal)
			}
			m.ide.message = ""
			return m, m.checkIDEChanges(nil)
		}
		return m, nil

	case themeRefreshMsg:
		return m, m.finishThemeRefresh(msg)

	case noMemoryShortcutMsg:
		if m.mode == modeChat && m.overlay == overlayNone {
			return m, m.startFreshChat(true)
		}
		return m, nil

	case openIDEShortcutMsg:
		return m, m.toggleIDE()

	case altScreenEnteredMsg:
		m.altScreenPending = false
		m.resizeActiveHuhForms()
		m.syncLayout()
		return m, nil

	case clearScrollbackMsg:
		return m, nil

	case ideScreenClearedMsg:
		m.ideClearPending = false
		return m, nil

	case primaryScreenClearedMsg:
		m.primaryClearPending = false
		if m.overlay == overlayNone {
			_, _, state := m.nativeChat()
			*state = nativeChatScrollback{}
		}
		return m, nil

	case altScreenExitedMsg:
		m.altScreenExiting = false
		if chat := m.iphonePrimaryView().chat; chat != nil {
			chat.nativeChatScrollback = nativeChatScrollback{pendingClearBeforeFlush: true}
			return m, nil
		}
		if msg.preserveChat {
			// IDE entry cleared the primary screen. Redraw the current chat items,
			// including live tool cards and notices that are outside saved history.
			m.flushedCount = 0
			m.pendingClearBeforeFlush = true
			m.syncLayout()
			return m, nil
		}
		for _, it := range m.items {
			it.Restyle(m.sty)
		}
		if m.chatViewport == nil && !m.orch.IsBusy() && len(m.items) > 0 {
			if m.hasChatHistory() {
				m.replayChat()
			} else {
				m.flushedCount = 0
				m.pendingClearBeforeFlush = true
			}
		} else if len(m.items) > 0 {
			m.flushedCount = 0
			m.pendingClearBeforeFlush = true
		}
		m.syncLayout()
		return m, nil

	case toolPickerSavedMsg:
		return m, m.finishToolPickerSave(msg)

	case mcpPanelLoadedMsg:
		m.finishMCPLoad(msg)
		return m, nil

	case mcpSetupDraftMsg:
		m.finishMCPSetupDraft(msg)
		return m, nil

	case mcpSetupAppliedMsg:
		m.finishMCPSetupApply(msg)
		return m, nil

	case mcpPanelDoneMsg:
		m.finishMCPSave(msg)
		return m, nil

	case tea.WindowSizeMsg:
		resized := m.sizeReady && (m.width != msg.Width || m.height != msg.Height)
		m.resizeMCPPanel(msg.Width, msg.Height)
		m.width = msg.Width
		m.height = msg.Height
		m.sizeReady = true
		if m.chatViewport == nil || !resized {
			m.gitBranch = readGitBranch(m.orch.Paths.WorkspaceDir())
		}
		m.resizeActiveHuhForms()
		m.syncLayout()
		if m.ide != nil {
			m.ide.path.Width = max(1, m.width-8)
			if m.ide.terminal != nil {
				cmds = append(cmds, resizeIDETerminal(m.ide.terminal, m.width, m.ideBodyRows(m.ideViewHeight())))
			}
		}
		if resized && m.background.paintsPrimary() && !m.inAltScreen {
			// iSH may reflow archived lines when its keyboard appears or disappears.
			if m.overlay == overlayNone {
				_, _, state := m.nativeChat()
				*state = nativeChatScrollback{pendingClearBeforeFlush: true}
			} else {
				cmds = append(cmds, tea.ClearScreen)
			}
		}
		if m.chatViewport != nil && resized {
			cmds = append(cmds, tea.ClearScreen)
		}
		return m, tea.Batch(cmds...)

	case agentActivityMsg:
		if msg.phase == "" {
			delete(m.agentActivities, msg.agent)
		} else {
			if m.agentActivities == nil {
				m.agentActivities = make(map[string]string)
			}
			m.agentActivities[msg.agent] = msg.phase
		}
		return m, m.ensureRollTick(false)
	case providerRetryMsg:
		if msg.waiting {
			m.providerRetries = append(m.providerRetries, msg.retry)
			r := msg.retry
			m.appendLog(r.Agent, fmt.Sprintf(uiText("provider_retry_log"), r.Reason, max(0, time.Until(r.Deadline)).Round(time.Second), r.Attempt, r.Total))
		} else {
			m.providerRetries = slices.DeleteFunc(m.providerRetries, func(r *react.ProviderRetry) bool { return r == msg.retry })
		}
		return m, nil

	case clearToastMsg:
		return m, m.advanceToast(msg.seq)

	case embeddingDownloadMsg:
		if msg.Done {
			m.embeddingDownload = memory.EmbeddingDownload{}
			if msg.Err != nil {
				if errors.Is(msg.Err, context.Canceled) {
					return m, m.showToast(toastInfo, uiText("embedding_download_canceled")+msg.Model)
				}
				return m, m.showToast(toastError, uiText("embedding_download_failed")+msg.Model+" · "+msg.Err.Error())
			}
			return m, m.showToast(toastSuccess, uiText("embedding_model_downloaded")+msg.Model)
		}
		if m.embeddingDownload.Model != msg.Model {
			m.downloadStarted = time.Now()
		}
		m.embeddingDownload = memory.EmbeddingDownload(msg)
		return m, nil

	case animTickMsg:
		m.animRunning = false
		busy := m.orch.IsBusy()
		if busy {
			m.idleTicks = 0
		} else if m.wasBusy {
			if m.hooks.Pending() == 0 {
				m.idleTicks++
				if m.idleTicks >= 3 {
					m.finalizeAllOnIdle()
					m.wasBusy = false
					m.idleTicks = 0
					m.syncLayout()
				}
			} else {
				m.idleTicks = 0
			}
		}

		if busy {
			m.statusFrame = (m.statusFrame + 1) % len(brailleFrames)
		}
		if m.mic.transcribing {
			m.sttSpinner = (m.sttSpinner + 1) % len(brailleFrames)
		}
		if m.voice.waiting || m.hasVoiceTask() {
			m.voiceWaitSpinner = (m.voiceWaitSpinner + 1) % len(brailleFrames)
			if m.voice.waiting && m.voice.response != nil {
				m.setVoiceWaiting(true)
			}
		}
		if m.voiceWizard != nil && m.voiceWizard.busy {
			m.voiceWizard.spinner = (m.voiceWizard.spinner + 1) % len(brailleFrames)
		}
		for _, it := range m.items {
			if it.IsSpinning() {
				if m.chatViewport != nil {
					m.chatViewport.dirty = true
				}
				it.Advance()
			}
		}
		if cmd := m.ensureAnimTick(); cmd != nil {
			cmds = append(cmds, cmd)
		}
		return m, tea.Batch(cmds...)

	case logMsg:
		executionPrefix, _, _ := strings.Cut(uiText("log_exec_error"), "%")
		providerPrefix, _, _ := strings.Cut(uiText("log_provider_switch"), "%")
		emptyReplyPrefix, _, _ := strings.Cut(uiText("log_empty_resp_guardrail"), "%")
		attachmentPrefix, _, _ := strings.Cut(uiText("log_attachment_warning"), "%")
		affectMalformedPrefix, _, _ := strings.Cut(uiText("log_affect_malformed"), "%")
		oauthRequired := msg.text == fmt.Sprintf(uiText("log_oauth_required_for"), msg.agent)
		executionError := strings.HasPrefix(msg.text, "Execution Error (") ||
			(executionPrefix != "" && strings.HasPrefix(msg.text, executionPrefix))
		if executionError || strings.HasPrefix(msg.text, "Provider ") ||
			(providerPrefix != "" && strings.HasPrefix(msg.text, providerPrefix)) ||
			(emptyReplyPrefix != "" && strings.HasPrefix(msg.text, emptyReplyPrefix)) ||
			(attachmentPrefix != "" && strings.HasPrefix(msg.text, attachmentPrefix)) ||
			(affectMalformedPrefix != "" && strings.HasPrefix(msg.text, affectMalformedPrefix)) || oauthRequired {
			m.appendLog(msg.agent, msg.text)
			m.syncLayout()
			level := toastWarn
			if executionError {
				level = toastError
			}
			return m, m.showToast(level, msg.text)
		}
		if m.handleToolLogHook(msg) {
			m.syncLayout()
			return m, nil
		}
		if strings.EqualFold(msg.agent, "SECURITY") {
			return m, m.showToast(toastError, msg.text)
		}
		if msg.agent == "Files" {
			m.appendLog(msg.agent, msg.text)
			m.syncLayout()
			return m, nil
		}
		if tc := m.activeToolForAgent(msg.agent, ""); tc != nil && tc.addTerminalLog(msg.text) {
			m.syncLayout()
			return m, nil
		}
		if strings.HasPrefix(msg.text, "Stream interrupted") {
			return m, m.showToast(toastWarn, msg.text)
		}
		lowerTxt := strings.ToLower(msg.text)
		if strings.Contains(lowerTxt, "error") || strings.Contains(lowerTxt, "failed") || strings.Contains(msg.text, "CONFLICT") {
			m.appendLog(msg.agent, msg.text)
			m.syncLayout()
			if m.activeToolForAgent(msg.agent, "") != nil {
				return m, nil
			}
			return m, m.showToast(toastError, msg.text)
		}
		return m, nil

	case reindexDoneMsg:
		return m, m.finishReindex(msg)

	case teamgit.Conflict:
		if msg.Dir == m.orch.Paths.TeamDir() && (m.teamConflict == nil || m.teamConflict.conflict != msg) {
			m.teamConflict = &teamConflictDialog{conflict: msg}
		}
		return m, nil
	case cmdOutputMsg:
		m.appendLog(msg.title, msg.text)
		m.syncLayout()
		return m, nil

	case initialPromptMsg:
		m.initialPrompt = ""
		if strings.TrimSpace(msg.prompt) != "" {
			return m, m.submitInitialPrompt(msg.prompt)
		}
		return m, nil

	case thoughtMsg:
		if strings.TrimSpace(msg.text) == "" {
			return m, nil
		}
		it, exists := m.activeAI[msg.agent]
		if !exists {
			agColor, modelName := m.agentMeta(msg.agent)
			it = NewAIMsgItem(m.sty, msg.agent, agColor, modelName)
			m.activeAI[msg.agent] = it
			m.appendAIItem(msg.agent, it)
		}
		it.Thinking += msg.text
		m.syncLayout()
		if cmd := m.ensureAnimTick(); cmd != nil {
			cmds = append(cmds, cmd)
		}
		return m, tea.Batch(cmds...)

	case turnStartMsg:
		m.brand.startTurn(nil, msg.agent, m.bannerAgentColor(msg.agent))
		m.agentTurns[msg.agent] = &agentTurnState{startedAt: msg.at}
		return m, nil

	case turnEndMsg:
		m.brand.endTurns(nil, msg.agent)
		m.finalizeActiveAI(msg.agent)
		delete(m.agentTurns, msg.agent)
		m.syncLayout()
		return m, nil

	case aiStartMsg:
		if existing, ok := m.activeAI[msg.agent]; ok && existing != nil && existing.Content == "" {
			existing.AgentColor = msg.color
		} else {
			_, modelName := m.agentMeta(msg.agent)
			it := NewAIMsgItem(m.sty, msg.agent, msg.color, modelName)
			m.activeAI[msg.agent] = it
			m.appendAIItem(msg.agent, it)
		}
		m.syncLayout()
		if cmd := m.ensureAnimTick(); cmd != nil {
			cmds = append(cmds, cmd)
		}
		return m, tea.Batch(cmds...)

	case aiDeltaMsg:
		it, exists := m.activeAI[msg.agent]
		if !exists {
			agColor, modelName := m.agentMeta(msg.agent)
			it = NewAIMsgItem(m.sty, msg.agent, agColor, modelName)
			m.activeAI[msg.agent] = it
			m.appendAIItem(msg.agent, it)
		}
		it.pendingContent = msg.fullText
		if !iphoneMode.Load() || time.Since(m.lastDeltaDraw) >= 150*time.Millisecond {
			m.lastDeltaDraw = time.Now()
			it.Content = msg.fullText
		}
		return m, m.queueStreamParagraphs(it, false)

	case aiEndMsg:
		cmd := m.queueStreamParagraphs(m.activeAI[msg.agent], true)
		m.finalizeActiveAI(msg.agent)
		m.syncLayout()
		return m, cmd

	case toolCallMsg:
		m.finalizeActiveAI(msg.agent)
		queued := m.hasActiveTool(msg.agent)
		tc := NewToolCallItem(m.sty, msg.agent, msg.color, msg.toolName, msg.args, queued)
		key := msg.agent + "::" + msg.toolName
		m.activeTools[key] = append(m.activeTools[key], tc)
		m.appendToolItem(msg.agent, tc)
		m.syncLayout()
		if cmd := m.ensureAnimTick(); cmd != nil {
			cmds = append(cmds, cmd)
		}
		return m, tea.Batch(cmds...)

	case toolPreviewMsg:
		if tc := m.activeToolForAgent(msg.agent, msg.tool); tc != nil && msg.tool != "search_web" {
			tc.preview, tc.cachedFinalOut = msg.text, ""
		}
		return m, nil

	case terminalFileChangesMsg:
		if list := m.activeTools[msg.agent+"::"+msg.tool]; len(list) > 0 {
			list[0].fileChanges = msg.changes
			list[0].cachedFinalOut = ""
		}
		return m, nil

	case toolResultMsg:
		tc := m.popTool(msg.agent, msg.toolName)
		status := toolResultStatus(msg.toolName, msg.summary)
		if tc != nil {
			tc.Summary = msg.summary
			tc.WaitUntil = time.Time{}
			tc.WaitLabel = ""
			tc.Status = status
			tc.FinishedAt = time.Now()
			if !strings.Contains(msg.summary, "was rejected by the user") {
				if turn, ok := m.agentTurns[msg.agent]; ok && turn != nil {
					turn.toolDuration += tc.FinishedAt.Sub(tc.StartedAt)
					turn.toolCount++
				}
			}
		} else {
			tc = NewToolCallItem(m.sty, msg.agent, msg.color, msg.toolName, nil, false)
			tc.Summary = msg.summary
			tc.Status = status
			tc.FinishedAt = time.Now()
			m.appendToolItem(msg.agent, tc)
		}
		m.promoteNextQueuedTool(msg.agent)
		m.syncLayout()
		switch msg.toolName {
		case "run_terminal_command", "resume_terminal_command", "resume_background_terminal", "background_terminal_job":
			return m, m.checkIDEChanges(tc)
		case "edit_file", "save_file", "dispatch_subagent":
			return m, m.checkIDEChanges(nil)
		}
		return m, nil

	case toolErrorMsg:
		if tc := m.popTool(msg.agent, msg.toolName); tc != nil {
			tc.Summary = msg.errMsg
			tc.WaitUntil = time.Time{}
			tc.WaitLabel = ""
			tc.Status = ToolStatusError
			tc.FinishedAt = time.Now()
			if !strings.Contains(msg.errMsg, "was rejected by the user") && !strings.Contains(msg.errMsg, "aborted by user") {
				if turn, ok := m.agentTurns[msg.agent]; ok && turn != nil {
					turn.toolDuration += tc.FinishedAt.Sub(tc.StartedAt)
					turn.toolCount++
				}
			}
		} else {
			tc := NewToolCallItem(m.sty, msg.agent, msg.color, msg.toolName, nil, false)
			tc.Summary = msg.errMsg
			tc.Status = ToolStatusError
			tc.FinishedAt = time.Now()
			m.appendToolItem(msg.agent, tc)
		}
		m.promoteNextQueuedTool(msg.agent)
		m.syncLayout()
		return m, nil

	case confirmReqMsg:
		if m.resolveModeConfirmation(msg) {
			return m, nil
		}
		msg, detail := showContractorApprovalDetails(msg)
		if detail != "" {
			m.appendLog(msg.agent, detail)
		}
		if tc := m.activeToolForAgent(msg.agent, msg.toolName); tc != nil {
			tc.Status = ToolStatusAwaitingPermission
		}
		if turn, ok := m.agentTurns[msg.agent]; ok && turn != nil && turn.waitStarted.IsZero() {
			turn.waitStarted = time.Now()
		}
		m.pendingReqs = append(m.pendingReqs, msg)
		if m.activeReq == nil {
			m.popNextInteractiveReq()
		}
		m.syncLayout()
		return m, nil

	case clarifyReqMsg:
		if turn, ok := m.agentTurns[msg.agent]; ok && turn != nil && turn.waitStarted.IsZero() {
			turn.waitStarted = time.Now()
		}
		m.pendingReqs = append(m.pendingReqs, msg)
		if m.activeReq == nil {
			m.popNextInteractiveReq()
		}
		m.syncLayout()
		return m, nil

	case dispatchReqMsg:
		m.pendingReqs = append(m.pendingReqs, msg)
		if m.activeReq == nil {
			m.popNextInteractiveReq()
		}
		m.syncLayout()
		return m, nil

	case termInputReqMsg:
		if tc := m.activeToolForAgent(msg.agent, ""); tc != nil {
			tc.Status = ToolStatusAwaitingPermission
			tc.WaitUntil = time.Time{}
			if msg.isSecret {
				tc.WaitLabel = uiText("awaiting_hidden_terminal_password")
			} else {
				tc.WaitLabel = uiText("awaiting_terminal_input")
			}
		}
		if turn, ok := m.agentTurns[msg.agent]; ok && turn != nil && turn.waitStarted.IsZero() {
			turn.waitStarted = time.Now()
		}
		m.pendingReqs = append(m.pendingReqs, msg)
		if m.activeReq == nil {
			m.popNextInteractiveReq()
		}
		m.syncLayout()
		return m, nil

	case onboardingAuthPromptMsg:
		if m.onb != nil && m.onb.auth == msg.auth {
			m.onb.auth.url, m.onb.auth.code = msg.url, msg.code
			_ = openBrowserURL(msg.url)
		}
		return m, nil

	case onboardingSavedMsg:
		return m, m.completeGuidedOnboarding(msg)

	case onboardingAuthDoneMsg:
		if m.onb == nil || m.onb.auth != msg.auth {
			return m, nil
		}
		m.onb.cancelAuth()
		if msg.err != nil {
			return m, m.showToast(toastError, uiText("oauth_failed")+msg.err.Error())
		}
		m.onb.authorized = true
		return m, m.advanceOnboarding("")

	case oauthPromptMsg:
		_ = openBrowserURL(msg.url)
		txt := fmt.Sprintf(uiText("open_in_browser_s"), msg.url)
		if msg.code != "" {
			txt = fmt.Sprintf(uiText("open_s_and_enter_code_s"), msg.url, msg.code)
		}
		m.appendLog(uiText("oauth"), txt)
		m.syncLayout()
		return m, m.showToast(toastInfo, txt)

	case oauthDoneMsg:
		if msg.err != nil {
			cmds = append(cmds, m.showToast(toastError, uiText("oauth_failed")+msg.err.Error()))
		} else {
			cmds = append(cmds, m.showToast(toastSuccess, uiText("oauth_authorized")))
		}
		m.syncLayout()
		return m, tea.Batch(cmds...)

	case setupVerifiedMsg:
		if msg.err != nil {
			cmds = append(cmds, m.showToast(toastWarn, uiText("saved")+msg.agentName+uiText("verify_failed_tag")))
		} else {
			cmds = append(cmds, m.showToast(toastSuccess, msg.agentName+uiText("verified")))
		}
		m.syncLayout()
		return m, tea.Batch(cmds...)

	case contractorTestResult:
		return m, m.finishContractorTest(msg)
	case secretsResult:
		m.finishSecrets(msg)
		return m, nil

	default:
		if s := m.ideRunSetup; m.overlay == overlayRunSetup && s != nil && !s.pending {
			var cmd tea.Cmd
			s.input, cmd = s.input.Update(msg)
			return m, cmd
		}
		if m.overlay == overlayTeams && m.teamPicker.adding {
			var cmd tea.Cmd
			if m.teamPicker.step == setupIdentity {
				m.teamPicker.identity, cmd = m.teamPicker.identity.Update(msg)
				return m, cmd
			}
			field := m.teamPicker.input()
			if field == nil {
				return m, nil
			}
			*field, cmd = field.Update(msg)
			return m, cmd
		}
		if m.overlay == overlayVoiceWizard && m.voiceWizard != nil {
			return m, m.updateVoiceWizardInput(msg)
		}
		if p := m.contractorPanel; m.overlay == overlayContractors && p != nil && p.input.Focused() && p.cancel == nil {
			var cmd tea.Cmd
			p.input, cmd = p.input.Update(msg)
			return m, cmd
		}
		if p := m.schedulePanel; m.overlay == overlaySchedules && p != nil && p.prompt != nil {
			var cmd tea.Cmd
			*p.prompt, cmd = p.prompt.Update(msg)
			return m, cmd
		}
		if m.overlay == overlaySecrets && m.secrets != nil {
			return m, m.updateSecretsInput(msg)
		}
		if m.overlay == overlaySettingsForm {
			return m.updateActiveHuhForm(msg)
		}
		if m.overlay == overlayGitCredentials && m.gitCredentials != nil {
			form := m.gitCredentials
			if form.cursor < 2 {
				var cmd tea.Cmd
				form.fields[form.cursor], cmd = form.fields[form.cursor].Update(msg)
				return m, cmd
			}
			return m, nil
		}
		if m.overlay == overlayIDE && m.ide.git != nil {
			if form := m.ide.git.form; form != nil && (form.token == nil || form.cursor != 2) {
				var cmd tea.Cmd
				form.fields[form.cursor], cmd = form.fields[form.cursor].Update(msg)
				return m, cmd
			}
			return m, nil
		}
		if m.overlay == overlayIDE && m.ide.jump != nil {
			var cmd tea.Cmd
			*m.ide.jump, cmd = m.ide.jump.Update(msg)
			return m, cmd
		}
		if m.overlay == overlayIDE && m.ide.search != nil {
			var cmd tea.Cmd
			search := m.ide.search
			active := search.activeInput()
			*active, cmd = active.Update(msg)
			if search.input.Value() != search.query {
				search.match = nil
			}
			return m, cmd
		}

	case tea.MouseMsg:
		if m.overlay == overlayMCP {
			return m, m.handleMCPMouse(msg)
		}
		if m.overlay == overlayIDE {
			if g := m.ide.git; g != nil {
				if msg.Action == tea.MouseActionPress && msg.Button == tea.MouseButtonLeft {
					m.selectGitTabAt(g, msg.X, msg.Y)
					return m, nil
				}
				if tea.MouseEvent(msg).IsWheel() {
					key := tea.KeyUp
					if msg.Button == tea.MouseButtonWheelDown {
						key = tea.KeyDown
					}
					return m, m.handleIDEGitKey(tea.KeyMsg{Type: key})
				}
				return m, nil
			}
			if m.ideTabRows(m.ideViewHeight()) != 0 && msg.Y == 1 && !tea.MouseEvent(msg).IsWheel() {
				if msg.Action == tea.MouseActionPress && msg.Button == tea.MouseButtonLeft {
					if tab := m.ideTabAtColumn(msg.X); tab != nil {
						m.ide.dragging = false
						return m, m.activateIDE(tab)
					}
				}
				if msg.Action == tea.MouseActionRelease {
					m.ide.dragging = false
				}
				return m, nil
			}
			m.handleIDEMouse(tea.MouseEvent(msg))
			return m, nil
		}
		if m.overlay == overlaySettingsForm {
			return m.updateActiveHuhForm(msg)
		}
		if m.chatViewport != nil && m.overlay == overlayNone && m.mouseOn {
			vp := m.chatViewport
			if tea.MouseEvent(msg).IsWheel() {
				var cmd tea.Cmd
				vp.model, cmd = vp.model.Update(msg)
				vp.followTail = vp.model.AtBottom()
				return m, cmd
			}
			if msg.Action == tea.MouseActionPress && msg.Button == tea.MouseButtonLeft {
				if target := detectClickedURL(vp.visible, msg.X, msg.Y-vp.screenTop); target != "" {
					return m, func() tea.Msg {
						openBrowserURL(target)
						return nil
					}
				}
			}
		}
		return m, nil

	case tea.KeyMsg:
		if m.overlay == overlayVoiceWizard {
			return m, m.voiceWizardKey(msg)
		}
		if m.overlay == overlayContractors {
			return m, m.contractorKey(msg)
		}
		if m.overlay == overlayDispatchPolicy {
			return m, m.dispatchPolicyKey(msg)
		}
		if m.overlay == overlayBackground {
			return m, m.backgroundManagerKey(msg)
		}
		if m.overlay == overlaySchedules {
			return m, m.scheduleKey(msg)
		}
		if cmd, handled := m.backgroundKey(msg); handled {
			return m, cmd
		}
		if m.overlay == overlaySecrets {
			return m, m.handleSecretsKey(msg)
		}
		if m.overlay == overlayTeamConflict {
			return m, m.teamConflictKey(msg)
		}
		if m.overlay == overlayTeams && m.teamPicker.adding {
			return m, m.teamPickerKey(msg)
		}
		if cmd, handled := m.desktopFunctionKey(msg); handled {
			return m, cmd
		}
		if m.mode == modeOnboarding && m.onb != nil && m.onb.saving {
			return m, nil
		}
		if m.ideRunSetup != nil {
			return m, m.handleIDERunSetupKey(msg)
		}
		if m.overlay == overlayGitCredentials {
			return m, m.handleTeamGitCredentialKey(msg)
		}
		if m.overlay == overlayIDE {
			return m, m.handleIDEKey(msg)
		}
		if m.overlay == overlayMCP {
			return m, m.handleMCPPanelKey(msg)
		}
		if m.overlay == overlayTools {
			return m, m.handleToolPickerKey(msg)
		}
		if m.overlay == overlaySettingsForm {
			if msg.Type == tea.KeyEnter && m.editFocusedHighlight() {
				return m, nil
			}
			if msg.String() == "ctrl+c" {
				return m, nil
			}
			if msg.String() == "esc" {
				m.overlay = overlayNone
				m.settingsForm = nil
				m.pendingInitialPrompt = ""
				m.syncLayout()
				return m, nil
			}
			return m.updateActiveHuhForm(msg)
		}
		if m.overlay != overlayNone {
			return m.handleOverlayKey(msg)
		}
		if m.chatViewport != nil && m.mode == modeChat && m.scrollChatViewport(msg) {
			return m, nil
		}

		if m.mode == modeChat {
			if msg.Paste {
				pasted := normalizePastedText(string(msg.Runes))
				if pasted == "" {
					if mime, imgBytes, ok := readClipboardImage(); ok {
						m.insertPastedImage(mime, imgBytes)
					}
					return m, nil
				}
				if !m.tryInsertDataImageURI(pasted) {
					m.insertPastedBlock(pasted)
				}
				return m, nil
			}
			if msg.String() == "ctrl+v" {
				if mime, imgBytes, ok := readClipboardImage(); ok {
					m.insertPastedImage(mime, imgBytes)
					return m, nil
				}
				if clipText, err := clipboard.ReadAll(); err == nil {
					pasted := normalizePastedText(clipText)
					if pasted != "" {
						if !m.tryInsertDataImageURI(pasted) {
							m.insertPastedBlock(pasted)
						}
						return m, nil
					}
				}
			}
		}

		switch msg.String() {
		case "ctrl+s":
			if m.mode == modeChat && m.orch.SendSteeringNow() {
				m.finishInterruptedTurn()
				m.syncLayout()
				return m, m.showToast(toastInfo, uiText("steering_sending"))
			}
		case "ctrl+a":
			if m.mode == modeChat && m.voice.cancel != nil {
				m.stopVoice()
			}
			if m.mode == modeOnboarding && m.onb != nil && m.onb.auth != nil {
				return m, m.cancelGuidedOnboarding()
			}
			if m.orch.AbortIfActive() {
				m.finishInterruptedTurn()
				m.refreshPromptAndSuggestions()
				m.syncLayout()
				return m, m.showToast(toastWarn, uiText("aborted_active_tasks"))
			}
			if m.reindex != nil {
				m.reindex.canceling = true
				m.reindex.cancel()
				return m, nil
			}
			if m.mode == modeChat {
				m.resetActiveInput()
				m.pastedBlocks = nil
				m.histIdx = -1
				m.updateCompletions()
				m.syncLayout()
				return m, nil
			}

		case "ctrl+k":
			if m.mode == modeChat {
				return m, m.startFreshChat(false)
			}
		case "ctrl+l":
			if m.mode == modeChat {
				m.openLoadChat()
				return m, nil
			}

		case "ctrl+o":
			if m.mode == modeChat {
				m.openToolPicker()
				return m, nil
			}

		case "ctrl+t":
			if m.mode == modeChat || m.mode == modeConfirm {
				return m, m.cycleToolMode()
			}

		case "ctrl+g":
			if m.mode == modeChat {
				all := m.orch.Agents.AllAgents()
				if len(all) > 1 {
					curr := m.orch.ActiveAgent().Name
					idx := 0
					for i, a := range all {
						if a.Name == curr {
							idx = (i + 1) % len(all)
							break
						}
					}
					m.orch.SelectAgent(all[idx].Name)
					m.refreshPromptAndSuggestions()
					m.syncLayout()
					return m, m.showToast(toastInfo, uiText("agent_055")+all[idx].Name)
				}
			}

		case "ctrl+e":
			if req, ok := m.activeReq.(confirmReqMsg); ok && !req.detailsShown {
				detail := contractorApprovalDetails(req)
				if req.toolName == "propose_mcp" {
					detail, _ = req.args["draft"].(string)
				}
				if detail != "" {
					req.detailsShown = true
					m.activeReq = req
					m.appendLog(req.agent, detail)
					m.syncLayout()
					return m, nil
				}
			}
			return m, m.toggleExpanded()

		case "ctrl+c", "ctrl+y":
			if msg.Type == tea.KeyCtrlC && m.mode != modeChat {
				return m, nil
			}
			return m, m.copyLastAIResponse()

		case "shift+enter", "alt+enter", "ctrl+j":
			if m.mode == modeChat && !m.isPasswordMode() {
				m.input.SetHeight(5)
				m.input.InsertString("\n")
				m.updateCompletions()
				m.syncLayout()
				return m, nil
			}
		}

		if m.mode == modeTermInput && (msg.String() == "tab" || msg.String() == "esc") {
			if req, ok := m.activeReq.(termInputReqMsg); ok {
				if turn, ok := m.agentTurns[req.agent]; ok && turn != nil && !turn.waitStarted.IsZero() {
					turn.waitDuration += time.Since(turn.waitStarted)
					turn.waitStarted = time.Time{}
				}
				if tc := m.activeToolForAgent(req.agent, ""); tc != nil {
					tc.Status = ToolStatusRunning
					tc.WaitLabel = ""
					tc.StartedAt = time.Now()
				}
				m.resetActiveInput()
				if msg.String() == "esc" {
					req.replyCh <- termInputReply{action: "abort"}
					m.popNextInteractiveReq()
					m.syncLayout()
					return m, m.showToast(toastWarn, uiText("canceled_terminal_command"))
				}
				req.replyCh <- termInputReply{action: "delegate"}
				m.popNextInteractiveReq()
				m.syncLayout()
				return m, m.showToast(toastInfo, uiText("deferred_prompt_to")+req.agent)
			}
		}

		if m.mode == modeOnboarding && m.onb != nil {
			if model, cmd, handled := m.handleOnboardingKey(msg); handled {
				return model, cmd
			}
		}

		if m.mode == modeClarify {
			if req, ok := m.activeReq.(clarifyReqMsg); ok && len(req.options) > 0 && m.activeInputValue() == "" {
				if msg.String() == "up" {
					if m.clarifyCursor > 0 {
						m.clarifyCursor--
					} else {
						m.clarifyCursor = len(req.options) - 1
					}
					m.syncLayout()
					return m, nil
				}
				if msg.String() == "down" {
					m.clarifyCursor = (m.clarifyCursor + 1) % len(req.options)
					m.syncLayout()
					return m, nil
				}
			}
		}

		if m.mode == modeChat && m.compOpen && len(m.compItems) > 0 {
			switch msg.String() {
			case "up", "down":
				step := 1
				if msg.String() == "up" {
					step = -1
				}
				count := len(m.compItems)
				m.compCursor = (m.compCursor + step + count) % count
				delete(m.rollingLines, "slash-description")
				m.compNavigated = true
				m.syncLayout()
				return m, nil
			case "tab":
				if !m.compItems[m.compCursor].HintOnly {
					m.acceptCompletion(false)
					m.updateCompletions()
					m.syncLayout()
				}
				return m, nil
			case "esc":
				m.compOpen = false
				m.compNavigated = false
				m.syncLayout()
				return m, nil
			case "enter":
				if iphoneMode.Load() && !m.compNavigated {
					break
				}
				chosen := m.compItems[m.compCursor]
				rawVal := m.activeInputValue()
				suffix := ""
				if m.compStart <= len(rawVal) {
					suffix = rawVal[m.compStart:]
				}
				if !chosen.HintOnly {
					sameTok := strings.TrimSpace(suffix) == strings.TrimSpace(chosen.Insert)
					hasTypedPrefix := strings.TrimSpace(suffix) != ""
					if !chosen.AutoGo && ((hasTypedPrefix && !sameTok) || (suffix == "" && m.compNavigated)) {
						m.acceptCompletion(false)
						m.updateCompletions()
						m.syncLayout()
						return m, nil
					}
					if chosen.AutoGo && ((hasTypedPrefix && !sameTok) || (suffix == "" && m.compNavigated)) {
						m.acceptCompletion(true)
						val := m.activeInputValue()
						m.resetActiveInput()
						m.compOpen = false
						m.compNavigated = false
						cmd, quit := m.handleSubmit(val)
						if cmd != nil {
							cmds = append(cmds, cmd)
						}
						if quit {
							m.quitting = true
							cmds = append(cmds, tea.Quit)
						}
						m.syncLayout()
						return m, tea.Batch(cmds...)
					}
				}
			}
		}

		switch msg.String() {
		case "up":
			if m.mode == modeChat && len(m.history) > 0 {
				li := m.input.LineInfo()
				atTop := m.input.Line() == 0 && li.RowOffset == 0
				isSingleVisualLine := m.input.LineCount() == 1 && li.Height <= 1
				recalling := m.chatViewport != nil && m.histIdx >= 0
				if recalling || atTop && (m.histIdx != -1 || m.input.Value() == "" || isSingleVisualLine) {
					if m.histIdx == -1 {
						m.histIdx = len(m.history) - 1
					} else if m.histIdx > 0 {
						m.histIdx--
					}
					hItem := m.history[m.histIdx]
					m.pastedBlocks = append([]pasteBlock(nil), hItem.blocks...)
					m.setActiveInputValue(hItem.display)
					m.updateCompletions()
					m.syncLayout()
					return m, nil
				}
			}

		case "down":
			if m.mode == modeChat && m.histIdx != -1 {
				li := m.input.LineInfo()
				atBottom := m.input.Line() >= m.input.LineCount()-1 && li.RowOffset >= li.Height-1
				if m.chatViewport != nil || atBottom {
					if m.histIdx < len(m.history)-1 {
						m.histIdx++
						hItem := m.history[m.histIdx]
						m.pastedBlocks = append([]pasteBlock(nil), hItem.blocks...)
						m.setActiveInputValue(hItem.display)
					} else {
						m.histIdx = -1
						m.pastedBlocks = nil
						m.setActiveInputValue("")
					}
					m.updateCompletions()
					m.syncLayout()
					return m, nil
				}
			}

		case "backspace":
			if m.mode == modeChat && !m.isPasswordMode() && len(m.pastedBlocks) > 0 {
				val := m.input.Value()
				curByte := m.cursorByteOffset()
				before := val[:curByte]
				if loc := pasteTokenEndRe.FindStringIndex(before); loc != nil {
					runeLen := utf8.RuneCountInString(before[loc[0]:loc[1]])
					for i := 0; i < runeLen; i++ {
						m.input, _ = m.input.Update(tea.KeyMsg{Type: tea.KeyBackspace})
					}
					m.pastedBlocks = reconcilePastedBlocks(m.input.Value(), m.pastedBlocks)
					m.updateCompletions()
					m.syncLayout()
					return m, nil
				}
			}

		case "enter":
			val := m.activeInputValue()
			pasted := m.pastedBlocks
			m.pastedBlocks = nil
			m.resetActiveInput()
			m.compOpen = false
			m.histIdx = -1
			var cmd tea.Cmd
			var quit bool
			if m.mode == modeChat {
				cmd, quit = m.handleChatSubmit(val, pasted)
			} else {
				cmd, quit = m.handleSubmit(val)
			}
			if cmd != nil {
				cmds = append(cmds, cmd)
			}
			if quit {
				m.quitting = true
				cmds = append(cmds, tea.Quit)
			}
			m.syncLayout()
			if aCmd := m.ensureAnimTick(); aCmd != nil {
				cmds = append(cmds, aCmd)
			}
			return m, tea.Batch(cmds...)
		}
	}

	var inCmd tea.Cmd
	if m.isPasswordMode() {
		m.passInput, inCmd = m.passInput.Update(msg)
	} else {
		m.input.SetHeight(5)
		m.input, inCmd = m.input.Update(msg)
	}
	if inCmd != nil {
		cmds = append(cmds, inCmd)
	}
	if m.mode == modeChat {
		m.pastedBlocks = reconcilePastedBlocks(m.input.Value(), m.pastedBlocks)
		m.updateCompletions()
	}
	m.syncLayout()
	return m, tea.Batch(cmds...)
}

func (m *Model) promoteNextQueuedTool(agent string) {
	prefix := agent + "::"
	for k, list := range m.activeTools {
		if strings.HasPrefix(k, prefix) {
			for _, tc := range list {
				if tc.Status == ToolStatusRunning || tc.Status == ToolStatusAwaitingPermission {
					return
				}
			}
		}
	}
	for _, it := range m.items {
		if tc, ok := it.(*ToolCallItem); ok && tc.AgentName == agent && tc.Status == ToolStatusQueued {
			tc.Status = ToolStatusRunning
			tc.StartedAt = time.Now()
			return
		}
	}
}

func (m *Model) handleToolLogHook(msg logMsg) bool {
	if msg.agent == "System" {
		if msg.text == "All session contexts cleared." ||
			strings.HasPrefix(msg.text, "System operating mode set to:") ||
			strings.HasPrefix(msg.text, "System operating mode cycled to:") {
			return true
		}
	}
	if matches := throttleSleepRe.FindStringSubmatch(msg.text); len(matches) == 2 {
		if secs, err := strconv.Atoi(matches[1]); err == nil {
			if tc := m.activeToolForAgent(msg.agent, "search_web"); tc != nil {
				tc.Status = ToolStatusRunning
				tc.WaitUntil = time.Now().Add(time.Duration(secs) * time.Second)
				tc.WaitLabel = ""
				return true
			}
		}
	}
	if strings.HasPrefix(msg.text, "Searching for: ") {
		if tc := m.activeToolForAgent(msg.agent, "search_web"); tc != nil {
			tc.Status = ToolStatusRunning
			tc.WaitUntil = time.Time{}
			tc.WaitLabel = uiText("searching_2")
			tc.StartedAt = time.Now()
			return true
		}
	}
	return false
}

func (m *Model) completionContext() CompletionContext {
	var mcpTools []string
	for _, mt := range m.orch.MCP.AllTools() {
		mcpTools = append(mcpTools, mt.Name)
	}
	sort.Strings(mcpTools)
	gs := config.LoadGlobalSettings()
	gs.ChatWidthPercent, gs.ChatAlignment = GetChatWidthPercent(), GetChatAlignment()
	var activeTeam string
	dir := m.orch.Paths.TeamDir()
	for _, team := range gs.RegisteredTeams {
		if config.ExpandPath(team.Path) == dir {
			activeTeam = team.Name
			break
		}
	}
	return CompletionContext{
		Theme: m.sty.ThemeName, Mode: friendlyMode(m.orch.Mode()), Mouse: m.mouseOn, Expanded: m.expanded,
		Team:         activeTeam,
		Agents:       m.orch.Agents.AllAgents(),
		ActiveAgent:  m.orch.ActiveAgent(),
		WorkspaceDir: m.orch.Paths.WorkspaceDir(),
		Themes:       m.themeNames,
		MCPTools:     mcpTools,
		Global:       gs,
		GetSessions: func() []SessionEntry {
			return LoadSessionEntries(m.orch.Paths)
		},
		GetMCPServs: m.orch.MCP.ServerNames,
		GetTeams: func() []string {
			var out []string
			for _, t := range config.LoadGlobalSettings().RegisteredTeams {
				if strings.TrimSpace(t.Name) != "" {
					out = append(out, t.Name)
				}
			}
			return out
		},
		GetPeerTeams: func() []string {
			return mesh.PeerTeamNames(m.orch.Paths, "")
		},
	}
}

func (m *Model) updateCompletions() {
	if m.ideRunSetup != nil {
		m.compOpen = false
		return
	}
	val := m.activeInputValue()
	if m.chatViewport != nil && m.histIdx >= 0 {
		if val == m.history[m.histIdx].display {
			m.compOpen = false
			m.compNavigated = false
			return
		}
		m.histIdx = -1
	}
	if strings.Contains(val, "\n") || (m.mode == modeChat && credentialPrefix.MatchString(val)) {
		m.compOpen = false
		m.compItems = nil
		m.compNavigated = false
		return
	}
	start, items := ComputeCompletions(val, m.completionContext())
	if len(items) == 0 {
		m.compOpen = false
		m.compItems = nil
		m.compCursor = 0
		m.compNavigated = false
		m.compLastQuery = val
		return
	}
	if val != m.compLastQuery {
		m.compCursor = 0
		m.compNavigated = false
		m.compLastQuery = val
		delete(m.rollingLines, "slash-description")
	}
	m.compOpen = true
	m.compStart = start
	m.compItems = items
	if m.compCursor >= len(items) {
		m.compCursor = 0
	}
}

func (m *Model) acceptCompletion(exact bool) {
	if !m.compOpen || len(m.compItems) == 0 {
		return
	}
	chosen := m.compItems[m.compCursor]
	raw := m.activeInputValue()
	prefix := ""
	if m.compStart > 0 && m.compStart <= len(raw) {
		prefix = raw[:m.compStart]
	}
	ins := chosen.Insert
	if exact {
		ins = strings.TrimSpace(ins)
	}
	m.setActiveInputValue(prefix + ins)
	m.compOpen = false
}

func (m *Model) handleOverlayKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch m.overlay {
	case overlayHighlight:
		return m, m.handleHighlightKey(msg)

	case overlayTheme:
		switch msg.Type {
		case tea.KeyEsc:
			m.applyThemePalette(m.origTheme)
			m.overlay = overlayNone
			m.syncLayout()
			return m, nil
		case tea.KeyUp:
			if m.overlayCursor == 0 {
				m.previewTheme(len(m.themeList) - 1)
			} else {
				m.previewTheme(m.overlayCursor - 1)
			}
		case tea.KeyDown:
			if len(m.themeList) > 0 {
				m.previewTheme((m.overlayCursor + 1) % len(m.themeList))
			}
		case tea.KeyPgUp:
			m.previewTheme(m.overlayCursor - max(1, m.height-10))
		case tea.KeyPgDown:
			m.previewTheme(m.overlayCursor + max(1, m.height-10))
		case tea.KeyHome:
			m.previewTheme(0)
		case tea.KeyEnd:
			m.previewTheme(len(m.themeList) - 1)
		case tea.KeyBackspace:
			if m.themeFilter != "" {
				_, n := utf8.DecodeLastRuneInString(m.themeFilter)
				m.editThemeFilter(m.themeFilter[:len(m.themeFilter)-n])
			}
		case tea.KeyCtrlU:
			m.editThemeFilter("")
		case tea.KeyRunes, tea.KeySpace:
			if !msg.Alt {
				text := string(msg.Runes)
				if msg.Type == tea.KeySpace && text == "" {
					text = " "
				}
				m.appendThemeFilter(text)
			}
		case tea.KeyEnter:
			if len(m.themeList) > 0 {
				chosen := m.themeList[m.overlayCursor]
				m.overlay = overlayNone
				return m, m.saveTheme(chosen)
			}
		}
		return m, nil

	case overlayTeams:
		return m, m.teamPickerKey(msg)
	case overlayAgents:
		switch msg.String() {
		case "esc":
			m.overlay = overlayNone
			return m, nil
		case "up", "k":
			if len(m.agentList) > 0 {
				if m.overlayCursor > 0 {
					m.overlayCursor--
				} else {
					m.overlayCursor = len(m.agentList) - 1
				}
			}
			return m, nil
		case "down", "j":
			if len(m.agentList) > 0 {
				m.overlayCursor = (m.overlayCursor + 1) % len(m.agentList)
			}
			return m, nil
		case "enter":
			if m.overlayCursor >= 0 && m.overlayCursor < len(m.agentList) {
				chosen := m.agentList[m.overlayCursor]
				m.orch.SelectAgent(chosen.Name)
				m.overlay = overlayNone
				m.refreshPromptAndSuggestions()
				m.syncLayout()
				return m, m.showToast(toastSuccess, uiText("active_agent")+chosen.Name)
			}
			m.overlay = overlayNone
			return m, nil
		case "d":
			if m.overlayCursor >= 0 && m.overlayCursor < len(m.agentList) {
				chosen := m.agentList[m.overlayCursor]
				if err := m.orch.Agents.SetDefaultAgentName(chosen.Name); err != nil {
					return m, m.showToast(toastError, uiText("could_not_save_the_default")+err.Error())
				}
				m.agentDefault = chosen.Name
				return m, m.showToast(toastSuccess, uiText("default_agent")+chosen.Name)
			}
			return m, nil
		case "e":
			if m.overlayCursor >= 0 && m.overlayCursor < len(m.agentList) {
				chosen := m.agentList[m.overlayCursor]
				m.overlay = overlayNone
				cmd := m.editAgentConfiguration(chosen.Name)
				m.syncLayout()
				return m, cmd
			}
		case "n":
			m.overlay = overlayNone
			return m, m.startGuidedOnboarding("", true)
		}

	case overlayInnerLife:
		return m.handleInnerLifeKey(msg)

	case overlaySessions:
		switch msg.String() {
		case "esc":
			m.overlay = overlayNone
			return m, nil
		case "up", "k":
			if len(m.sessionList) > 0 {
				if m.overlayCursor > 0 {
					m.overlayCursor--
				} else {
					m.overlayCursor = len(m.sessionList) - 1
				}
			}
			return m, nil
		case "down", "j":
			if len(m.sessionList) > 0 {
				m.overlayCursor = (m.overlayCursor + 1) % len(m.sessionList)
			}
			return m, nil
		case "enter":
			if m.overlayCursor >= 0 && m.overlayCursor < len(m.sessionList) {
				chosen := m.sessionList[m.overlayCursor]
				m.overlay = overlayNone
				if err := m.orch.LoadChatFile(chosen.FilePath); err != nil {
					return m, m.showToast(toastError, uiText("load_failed")+err.Error())
				}
				m.replayRestoredChat()
				return m, m.showToast(toastSuccess, uiText("loaded")+chosen.Title)
			}
			m.overlay = overlayNone
			return m, nil
		}
	}
	return m, nil
}

func (m *Model) applyTheme(name string) {
	m.applyThemePalette(themePalette(name, m.customThemes))
}

func (m *Model) applyThemePalette(palette ThemePalette) {
	m.brand = brandLine{}
	userHighlight, agentHighlight := m.sty.userMessageHighlight, m.sty.agentMessageHighlight
	if m.background.paintsPrimary() && !m.inAltScreen && m.sty.Palette.BgBase != palette.BgBase {
		_, _, state := m.nativeChat()
		if state.flushedCount > 0 {
			*state = nativeChatScrollback{pendingClearBeforeFlush: true}
		}
	}
	thinkingMode := m.sty.thinkingMode
	m.sty = buildStyles(palette)
	m.sty.thinkingMode = thinkingMode
	m.background.set(palette.BgBase)
	m.sty.setMessageHighlights(userHighlight, agentHighlight)
	styleComposerInputs(m.sty.Palette, &m.input, &m.passInput)
	if m.input.Focused() {
		m.pendingFocusCmd = tea.Batch(m.pendingFocusCmd, m.input.Focus())
	}

	for _, it := range m.items {
		it.Restyle(m.sty)
	}
}

func (m *Model) applyChatAppearance(gs config.GlobalSettings) {
	m.inputBorder, m.inputHighlight = gs.InputBorder, gs.InputHighlight
	if m.sty.setMessageHighlights(gs.UserMessageHighlightColor, gs.AgentMessageHighlightColor) || m.sty.thinkingMode != gs.ThinkingMode {
		m.sty.thinkingMode = gs.ThinkingMode
		if m.chatViewport != nil {
			m.chatViewport.dirty = true
		} else if m.flushedCount > 0 {
			m.flushedCount = 0
			m.pendingClearBeforeFlush = true
		}
	}
}

func styleComposerInputs(p ThemePalette, input *textarea.Model, password *textinput.Model) {
	text := lipgloss.NewStyle().Foreground(lipgloss.Color(p.FgBase))
	placeholder := text.Foreground(lipgloss.Color(p.FgMostSubtle))
	input.FocusedStyle.Base = text
	input.FocusedStyle.Text = text
	input.FocusedStyle.Placeholder = placeholder
	input.Cursor.Style = text
	password.TextStyle = text
	password.PlaceholderStyle = placeholder
	password.Cursor.Style = text
}

func (m *Model) cycleToolMode() tea.Cmd {
	newMode := m.orch.CycleMode()
	m.pendingReqs = slices.DeleteFunc(m.pendingReqs, func(req any) bool {
		confirm, ok := req.(confirmReqMsg)
		return ok && m.resolveModeConfirmation(confirm)
	})
	if confirm, ok := m.activeReq.(confirmReqMsg); ok && m.resolveModeConfirmation(confirm) {
		m.input.Reset()
		m.popNextInteractiveReq()
	}
	m.refreshPromptAndSuggestions()
	m.syncLayout()
	return m.showToast(toastInfo, uiText("mode")+friendlyMode(newMode))
}

func (m *Model) resolveModeConfirmation(req confirmReqMsg) bool {
	if req.policy == nil {
		return false
	}
	allowed, required := req.policy()
	if allowed && required {
		return false
	}
	if turn := m.agentTurns[req.agent]; turn != nil && !turn.waitStarted.IsZero() {
		turn.waitDuration += time.Since(turn.waitStarted)
		turn.waitStarted = time.Time{}
	}
	if tool := m.activeToolForAgent(req.agent, req.toolName); tool != nil {
		if allowed {
			tool.Status = ToolStatusRunning
			tool.StartedAt = time.Now()
		} else {
			tool.Status = ToolStatusCanceled
			tool.FinishedAt = time.Now()
		}
	}
	req.replyCh <- confirmReply{modeResolved: true}
	return true
}

func (m *Model) popNextInteractiveReq() {
	if len(m.pendingReqs) == 0 {
		m.activeReq = nil
		m.mode = modeChat
		m.refreshPromptAndSuggestions()
		return
	}
	m.activeReq = m.pendingReqs[0]
	m.pendingReqs = m.pendingReqs[1:]
	switch m.activeReq.(type) {
	case confirmReqMsg:
		m.mode = modeConfirm
	case clarifyReqMsg:
		m.mode = modeClarify
		m.clarifyCursor = 0
	case dispatchReqMsg:
		m.mode = modeDispatch
	case termInputReqMsg:
		m.mode = modeTermInput
	}
	m.resetActiveInput()
	m.refreshPromptAndSuggestions()
}

func (m *Model) openLoadChat() {
	m.sessionList = LoadSessionEntries(m.orch.Paths)
	m.overlayCursor = 0
	m.overlay = overlaySessions
}

func (m *Model) startFreshChat(noMemory bool) tea.Cmd {
	m.orch.ClearAllContexts(noMemory)
	m.resetChatView()
	if noMemory {
		return m.showToast(toastInfo, uiText("started_new_no_memory_session"))
	}
	return m.showToast(toastSuccess, uiText("started_new_session"))
}

func (m *Model) resetChatAfterTeamSwitch() {
	m.applyTheme(m.orch.Paths.LoadTeamSettings().Theme)
	m.history = nil
	m.resetChatView()
}

func (m *Model) initialChatItems() []ChatItem {
	if m.chatViewport == nil {
		return []ChatItem{&BannerItem{}}
	}
	return nil
}

func (m *Model) replayRestoredChat() {
	m.subagents = nil
	if m.activeReq != nil || len(m.pendingReqs) > 0 {
		m.drainPendingReqsOnAbort()
	}
	m.providerRetries = nil
	m.scrollbackHold = nil
	m.wasBusy = false
	m.idleTicks = 0
	m.lastMoodAt = time.Time{}
	m.lastCtxAt = time.Time{}
	m.refreshPromptAndSuggestions()
	m.replayChat()
}

func (m *Model) resetChatView() {
	m.subagents = nil
	m.drainPendingReqsOnAbort()
	m.providerRetries = nil
	m.scrollbackHold = nil
	m.activeAI = map[string]*AIMsgItem{}
	m.activeTools = map[string][]*ToolCallItem{}
	m.agentActivities = nil
	m.agentTurns = map[string]*agentTurnState{}
	m.brand.endTurns(nil, "")
	m.items = m.initialChatItems()
	m.flushedCount = 0
	m.pendingClearBeforeFlush = true
	m.lastMoodAt = time.Time{}
	m.lastCtxAt = time.Time{}
	m.wasBusy = false
	m.idleTicks = 0
	m.pastedBlocks = nil
	m.histIdx = -1
	m.resetActiveInput()
	m.compOpen = false
	m.refreshPromptAndSuggestions()
	m.syncLayout()
}

func (m *Model) finishInterruptedTurn() {
	if m.mode == modeChat && m.voice.cancel != nil {
		m.stopVoice()
	}
	m.drainPendingReqsOnAbort()
	m.finalizeAllOnAbort()
}

func (m *Model) drainPendingReqsOnAbort() {
	sendCancel := func(r any) {
		switch req := r.(type) {
		case confirmReqMsg:
			select {
			case req.replyCh <- confirmReply{approved: false}:
			default:
			}
		case clarifyReqMsg:
			select {
			case req.replyCh <- "":
			default:
			}
		case dispatchReqMsg:
			select {
			case req.replyCh <- false:
			default:
			}
		case termInputReqMsg:
			select {
			case req.replyCh <- termInputReply{action: "abort"}:
			default:
			}
		}
	}
	if m.activeReq != nil {
		sendCancel(m.activeReq)
	}
	for _, r := range m.pendingReqs {
		sendCancel(r)
	}
	m.activeReq = nil
	m.pendingReqs = nil
	m.mode = modeChat
}

func (m *Model) handleSubmit(raw string) (tea.Cmd, bool) {
	trimmed := strings.TrimSpace(raw)

	switch m.mode {
	case modeUnlock:
		if strings.HasPrefix(trimmed, "reset:") {
			newPwd := strings.TrimSpace(strings.TrimPrefix(trimmed, "reset:"))
			if err := m.orch.Keystore.ResetFallbackKeystore(newPwd); err != nil {
				m.appendLog(uiText("keystore"), uiText("reset_failed_433")+err.Error())
				return m.showToast(toastError, uiText("reset_failed_432")), false
			}
			m.orch.Agents.LoadAgents()
			m.mode = modeChat
			m.items = m.initialChatItems()
			m.flushedCount = 0
			m.pendingClearBeforeFlush = true
			oCmd := m.maybeStartOnboarding()
			if m.pendingResumeOffset > 0 {
				off := m.pendingResumeOffset
				m.pendingResumeOffset = 0
				m.ApplyResumeFlag(off)
			}
			m.refreshPromptAndSuggestions()
			return tea.Batch(m.showToast(toastSuccess, uiText("keystore_reset_unlocked")), oCmd, m.loadMCPAfterUnlock()), false
		}
		if err := m.orch.Keystore.Unlock(trimmed); err != nil {
			m.appendLog(uiText("keystore"), uiText("unlock_failed")+err.Error())
			return m.showToast(toastError, uiText("invalid_password")), false
		}
		m.orch.Agents.LoadAgents()
		m.mode = modeChat
		m.items = m.initialChatItems()
		m.flushedCount = 0
		m.pendingClearBeforeFlush = true
		oCmd := m.maybeStartOnboarding()
		if m.pendingResumeOffset > 0 {
			off := m.pendingResumeOffset
			m.pendingResumeOffset = 0
			m.ApplyResumeFlag(off)
		}
		m.refreshPromptAndSuggestions()
		return tea.Batch(m.showToast(toastSuccess, uiText("keystore_unlocked")), oCmd, m.loadMCPAfterUnlock()), false

	case modeConfirm:
		req := m.activeReq.(confirmReqMsg)
		if turn, ok := m.agentTurns[req.agent]; ok && turn != nil && !turn.waitStarted.IsZero() {
			turn.waitDuration += time.Since(turn.waitStarted)
			turn.waitStarted = time.Time{}
		}
		lower := strings.ToLower(trimmed)
		var rep confirmReply
		switch {
		case lower == "y" || lower == "yes":
			rep = confirmReply{approved: true}
			if tc := m.activeToolForAgent(req.agent, req.toolName); tc != nil {
				tc.Status = ToolStatusRunning
				tc.StartedAt = time.Now()
			}
		case lower == "n" || lower == "no" || lower == "":
			rep = confirmReply{approved: false}
			if tc := m.activeToolForAgent(req.agent, req.toolName); tc != nil {
				tc.StartedAt = time.Now()
			}
		default:
			rep = confirmReply{approved: false, comment: trimmed}
			if tc := m.activeToolForAgent(req.agent, req.toolName); tc != nil {
				tc.StartedAt = time.Now()
			}
		}
		req.replyCh <- rep
		m.popNextInteractiveReq()
		return nil, false

	case modeTermInput:
		req := m.activeReq.(termInputReqMsg)
		if turn, ok := m.agentTurns[req.agent]; ok && turn != nil && !turn.waitStarted.IsZero() {
			turn.waitDuration += time.Since(turn.waitStarted)
			turn.waitStarted = time.Time{}
		}
		if tc := m.activeToolForAgent(req.agent, ""); tc != nil {
			tc.Status = ToolStatusRunning
			tc.WaitLabel = ""
			tc.StartedAt = time.Now()
		}
		req.replyCh <- termInputReply{action: "send", input: raw}
		m.popNextInteractiveReq()
		return nil, false

	case modeDispatch:
		req := m.activeReq.(dispatchReqMsg)
		lower := strings.ToLower(trimmed)
		acc := (lower == "" || lower == "y" || lower == "yes")
		req.replyCh <- acc
		m.popNextInteractiveReq()
		return nil, false

	case modeOnboarding:
		return m.advanceOnboarding(raw), false

	case modeClarify:
		req := m.activeReq.(clarifyReqMsg)
		if turn, ok := m.agentTurns[req.agent]; ok && turn != nil && !turn.waitStarted.IsZero() {
			turn.waitDuration += time.Since(turn.waitStarted)
			turn.waitStarted = time.Time{}
		}
		ans := trimmed
		if ans == "" && len(req.options) > 0 && m.clarifyCursor >= 0 && m.clarifyCursor < len(req.options) {
			ans = req.options[m.clarifyCursor]
		} else {
			for i, opt := range req.options {
				if trimmed == strconv.Itoa(i+1) {
					ans = opt
					break
				}
			}
		}
		req.replyCh <- ans
		m.flashUserBanner()
		m.popNextInteractiveReq()
		return nil, false

	}

	return m.handleChatSubmit(raw, nil)
}

func (m *Model) handleChatSubmit(displayRaw string, pasted []pasteBlock) (tea.Cmd, bool) {
	displayTrimmed := strings.TrimSpace(displayRaw)
	if displayTrimmed == "" {
		return nil, false
	}
	expanded := expandPastedBlocks(displayRaw, pasted, false)
	actualPrompt := strings.TrimSpace(expanded)
	// A whole pasted command may be wrapped as chat content. Inspect the
	// unwrapped text without turning pasted chat into an executable command.
	if len(pasted) > 0 && strings.Contains(expanded, "<!-- FEDLITE_PASTE ") && (strings.HasPrefix(displayTrimmed, "[") || strings.HasPrefix(displayTrimmed, "/")) {
		plain := strings.TrimSpace(expandPastedBlocks(displayRaw, pasted, true))
		if strings.HasPrefix(plain, "/") && (isCredentialSetting(plain) || inlinePSK(plain) || isGitCredentialCommand(plain) || isVoiceCredentialCommand(strings.Fields(plain))) {
			return m.showToast(toastError, uiText("credential_paste_command")), false
		}
	}
	if fields := strings.Fields(actualPrompt); isVoiceCredentialCommand(fields) {
		if len(fields) > 2 && strings.EqualFold(fields[1], "elevenlabs-key") {
			return m.showToast(toastError, uiText("elevenlabs_clipboard_invalid")), false
		}
		if len(fields) > 3 {
			return m.showToast(toastError, uiText("voice_key_needed")), false
		}
		return m.handleVoiceCommand(fields[1:]), false
	}
	if isCredentialSetting(actualPrompt) {
		if strings.ContainsAny(expanded, "\r\n") {
			return m.showToast(toastError, uiText("use_a_single_line_for")), false
		}
		return m.handleSlashCommand(actualPrompt)
	}
	if inlinePSK(actualPrompt) {
		return m.showToast(toastError, uiText("psk_use_form")), false
	}
	if isGitCredentialCommand(actualPrompt) {
		if strings.Contains(actualPrompt, "\n") {
			return m.showToast(toastError, uiText("git_pat_use_form")), false
		}
		return m.handleSlashCommand(actualPrompt)
	}
	m.history = append(m.history, promptHistoryItem{
		display: displayRaw,
		blocks:  append([]pasteBlock(nil), pasted...),
	})

	if strings.HasPrefix(actualPrompt, "/") && !strings.Contains(actualPrompt, "\n") {
		return m.handleSlashCommand(actualPrompt)
	}

	item := m.appendUserPrompt(m.orch.RedactChatText(displayTrimmed))
	var onDisplay func(string)
	if m.hooks != nil && tools.HasPromptReferences(actualPrompt) {
		hooks, session := m.hooks, m.orch.Sessions.Scope()
		var once sync.Once
		onDisplay = func(text string) {
			once.Do(func() {
				hooks.send(sessionHookMsg{session: session, msg: promptDisplayMsg{item: item, text: text}})
			})
		}
	}
	receipt, err := m.orch.SubmitTrackedChatPrompt(actualPrompt, onDisplay, m.finishInterruptedTurn)
	item.Timestamp = time.Time{}
	item.receipt = receipt
	if err != nil {
		item.cancelled = true
		m.appendLog(uiText("system"), uiText("error_214")+err.Error())
		return m.showToast(toastError, err.Error()), false
	}
	item.Advance()
	m.flashBanner(item.Color)
	m.wasBusy = true
	m.idleTicks = 0
	return m.dismissErrorToast(), false
}

type promptDisplayMsg struct {
	item *UserMsgItem
	text string
}

func (m *Model) bannerAgentColor(agent string) string {
	if m.orch != nil && m.orch.Agents != nil {
		if color, _ := m.agentMeta(agent); color != "" && color != "39" {
			return color
		}
	}
	return m.sty.Palette.Accent
}

func (m *Model) flashBanner(color string) {
	m.brand.flash(color, time.Now(), m.animation)
}

func (m *Model) flashUserBanner() {
	color := config.LoadGlobalSettings().UserColor
	if color == "" {
		color = m.sty.Palette.Primary
	}
	m.flashBanner(color)
}

func (m *Model) appendUserPrompt(text string) *UserMsgItem {
	gs := config.LoadGlobalSettings()
	userName := gs.UserName
	if userName == "" {
		userName = "User"
	}
	userColor := gs.UserColor
	if userColor == "" {
		userColor = m.sty.Palette.Primary
	}
	item := &UserMsgItem{Author: userName, Color: userColor, Text: text, Timestamp: time.Now()}
	m.items = append(m.items, item)
	return item
}

func (m *Model) toggleExpanded() tea.Cmd {
	m.expanded = !m.expanded
	for _, it := range m.items {
		it.Restyle(m.sty)
	}
	if m.chatViewport == nil && !m.orch.IsBusy() && len(m.items) > 0 {
		m.flushedCount = 0
		m.pendingClearBeforeFlush = true
	}
	m.syncLayout()
	if m.expanded {
		return m.showToast(toastInfo, uiText("expanded_tool_outputs"))
	}
	return m.showToast(toastInfo, uiText("collapsed_tool_outputs"))
}

func (m *Model) copyLastAIResponse() tea.Cmd {
	var text string
	for i := len(m.items) - 1; i >= 0; i-- {
		if ai, ok := m.items[i].(*AIMsgItem); ok {
			c := ai.Content
			if strings.TrimSpace(c) == "" {
				c = ai.pendingContent
			}
			if strings.TrimSpace(c) != "" {
				text = c
				break
			}
		}
	}
	if text == "" {
		return m.showToast(toastWarn, uiText("no_ai_response_to_copy"))
	}
	b64 := base64.StdEncoding.EncodeToString([]byte(text))
	_, _ = fmt.Fprintf(os.Stdout, "\x1b]52;c;%s\a", b64)

	go func(s string) {
		defer worker.Recover(nil)
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		cmd := clipboardTextCommand(ctx)
		if cmd != nil {
			cmd.Stdin = strings.NewReader(s)
			_ = cmd.Run()
		}
	}(text)

	return m.showToast(toastSuccess, uiText("copied_last_response"))
}

// --- Rendering ---

func (m *Model) renderHeader() string {
	w := max(1, m.width)
	ag := m.orch.ActiveAgent()
	teamPart := m.sty.HeaderTitle.Render(m.orch.Paths.TeamName())
	agColor := safeColor(ag.Color)
	if agColor == "39" {
		agColor = m.sty.Palette.Accent
	}
	agPart := lipgloss.NewStyle().Foreground(lipgloss.Color(agColor)).Bold(true).Render(ag.Name)
	modelChip := m.sty.HeaderSubtle.Render(ag.ActiveModel())
	moodChip := ""
	relChip := ""
	isNoMem := m.orch.Sessions.IsNoMemory()
	if affect.IsAgentEmotionsEnabled(ag, isNoMem) {
		if !m.rollOnlyRedraw && time.Since(m.lastMoodAt) > 5*time.Second {
			sid := m.orch.Sessions.CurrentSessionID()
			m.cachedMood = affect.GetMoodLabel(m.orch.Paths, ag, isNoMem, sid)
			relSt := affect.GetReleaseStatus(m.orch.Paths, ag, "", nil, isNoMem, sid, m.orch.Agents.AllAgents())
			if relSt.Available {
				m.cachedRel = "release_ready"
			} else if relSt.RecentActivation {
				m.cachedRel = "release_afterglow"
			} else {
				m.cachedRel = ""
			}
			m.lastMoodAt = time.Now()
		}
		if m.cachedMood != "" {
			moodChip = m.sty.HeaderSubtle.Italic(true).Render("[" + localizedMood(m.cachedMood) + "]")
		}
		if m.cachedRel != "" {
			relChip = lipgloss.NewStyle().Foreground(lipgloss.Color(m.sty.Palette.Secondary)).Render(uiText(m.cachedRel))
		}
	}
	modelPart := modelChip
	if moodChip != "" {
		modelPart += " " + moodChip
	}
	if relChip != "" {
		modelPart += " " + relChip
	}

	if !m.rollOnlyRedraw && time.Since(m.lastCtxAt) > 2*time.Second {
		maxTok := ag.MaxTokens
		if maxTok <= 0 {
			maxTok = 256000
		}
		estTok := compress.EstimateHistoryTokens(m.orch.Sessions.GetHistory(ag.Name), ag)
		pct := int((estTok / float64(maxTok)) * 100)
		if pct > 100 {
			pct = 100
		}
		m.cachedCtxPct = pct
		m.lastCtxAt = time.Now()
	}
	ctxStr := m.sty.HeaderSubtle.Render(fmt.Sprintf("%d%%", m.cachedCtxPct))

	ws := shortenHomePath(m.orch.Paths.WorkspaceDir())
	if m.gitBranch != "" {
		ws += " (" + m.gitBranch + ")"
	}
	wsPart := m.sty.HeaderSubtle.Render(ws)

	sep := m.sty.HeaderSep.Render(" • ")
	left := teamPart + sep + agPart + " " + modelPart
	right := ctxStr + sep + wsPart

	lw := lipgloss.Width(left)
	rw := lipgloss.Width(right)
	var headerBody string
	safeW := max(1, w-1)
	if lw+rw+2 <= safeW {
		headerBody = left + strings.Repeat(" ", safeW-lw-rw) + right
	} else {
		type hdrPiece struct {
			text string
			sep  string
		}
		pieces := []hdrPiece{
			{text: teamPart},
			{text: agPart, sep: sep},
			{text: modelChip, sep: " "},
		}
		if moodChip != "" {
			pieces = append(pieces, hdrPiece{text: moodChip, sep: " "})
		}
		if relChip != "" {
			pieces = append(pieces, hdrPiece{text: relChip, sep: " "})
		}
		pieces = append(pieces,
			hdrPiece{text: ctxStr, sep: sep},
			hdrPiece{text: wsPart, sep: sep},
		)
		var lines []string
		cur := ""
		for i, p := range pieces {
			if cur == "" {
				cur = m.rollLine("header."+strconv.Itoa(i), p.text, w, false)
				continue
			}
			cand := cur + p.sep + p.text
			if lipgloss.Width(cand) <= w {
				cur = cand
			} else {
				lines = append(lines, cur)
				cur = m.rollLine("header."+strconv.Itoa(i), p.text, w, false)
			}
		}
		if cur != "" {
			lines = append(lines, cur)
		}
		headerBody = strings.Join(lines, "\n")
	}

	rule := m.sty.Divider.Render(strings.Repeat("─", max(1, w-1)))
	if m.chatViewport != nil {
		return m.brand.render(m.sty, w, m.rollNow, m.animation) + "\n" + headerBody + "\n" + rule
	}
	return rule + "\n" + headerBody + "\n" + m.brand.render(m.sty, w, m.rollNow, m.animation)
}

const composerWaveInterval = 200 * time.Millisecond
const composerWaveFrames = 6

func (m *Model) idleComposer() bool {
	return m.mode == modeChat && m.overlay == overlayNone &&
		m.input.Value() == "" && !m.orch.IsBusy()
}

func (m *Model) composerWave(now time.Time) (int, time.Duration) {
	if m.composerIdleSince.IsZero() {
		return -1, 0
	}
	pauseMillis := m.animation.ComposerPauseMS
	if pauseMillis < 1 {
		pauseMillis = config.DefaultComposerPauseMillis
	}
	pause := time.Duration(pauseMillis) * time.Millisecond
	sweeps := composerWaveFrames * composerWaveInterval
	cycle := sweeps + pause
	elapsed := max(0, now.Sub(m.composerIdleSince)) % cycle
	if elapsed >= sweeps {
		return -1, cycle - elapsed
	}
	return int(elapsed/composerWaveInterval) % 3, composerWaveInterval - elapsed%composerWaveInterval
}

func (m *Model) renderComposerPrompt(agentColor string) string {
	prompt := m.sty.ComposerPrompt
	if m.mode != modeChat {
		return prompt.Foreground(lipgloss.Color(m.sty.Palette.Warning)).Render("  ? ")
	}
	agent := prompt.Foreground(lipgloss.Color(agentColor))
	active, _ := m.composerWave(m.rollNow)
	if active < 0 || !m.idleComposer() {
		return agent.Render(">>> ")
	}
	const chevrons = ">>>"
	accent := prompt.Foreground(lipgloss.Color(m.sty.Palette.Primary))
	return agent.Render(chevrons[:active]) + accent.Render(">") + agent.Render(chevrons[active+1:]) + " "
}

// Match only inline credential arguments, leaving the command and target visible.
var credentialPrefix = regexp.MustCompile(`(?i)^\s*/(?:edit\s+(?:backup_)?api_key|edit\s+\S+\s+(?:backup_)?api_key|settings\s+(?:embedding_api_key|mesh_relay_url)|team\s+(?:git|relay)|voice\s+key)\s+`)

func (m *Model) composerView() string {
	value := m.input.Value()
	if inlinePSK(value) {
		return uiText("psk_use_form")
	}
	if m.mode != modeChat {
		return m.input.View()
	}
	match := credentialPrefix.FindStringIndex(value)
	if match == nil || match[1] == len(value) {
		return m.input.View()
	}
	// Render a separate buffer so editing, pasting and submission retain the original.
	masked := value[:match[1]] + strings.Map(func(r rune) rune {
		if r == '\n' {
			return r
		}
		return '•'
	}, value[match[1]:])
	view := textarea.New()
	view.ShowLineNumbers, view.Prompt, view.CharLimit = false, "", 0
	view.FocusedStyle, view.BlurredStyle = m.input.FocusedStyle, m.input.BlurredStyle
	view.SetWidth(m.input.Width())
	view.SetHeight(m.input.Height())
	if m.input.Focused() {
		view.Focus()
	}
	view.Cursor = m.input.Cursor
	view.SetValue(masked)
	for view.Line() > m.input.Line() {
		view.CursorUp()
	}
	info := m.input.LineInfo()
	view.SetCursor(info.StartColumn + info.ColumnOffset)
	view, _ = view.Update(nil)
	return view.View()
}

func (m *Model) renderBottomArea() string {
	w := m.width
	if w <= 0 {
		w = 80
	}
	var parts []string

	if m.backgroundNavigationAllowed() {
		if indicator := m.backgroundIndicator(w); indicator != "" {
			parts = append(parts, indicator)
		}
	}
	var status []string
	if m.mode == modeChat {
		status = m.renderAgentStatus(max(1, m.width))
		if m.voice.waiting && m.voice.response == nil {
			parts = append(parts, m.ttsWaitHeading(m.voice.agent, m.voice.color, w))
		}
		if heading := m.voiceTaskHeading(w); heading != "" {
			parts = append(parts, heading)
		}
	}

	if m.reindex != nil && m.mode == modeChat {
		parts = append(parts, m.renderReindexProgress(max(1, m.width)))
	}

	switch m.mode {
	case modeUnlock:
		parts = append(parts, renderUnlockCard(m.sty, w))

	case modeConfirm:
		if req, ok := m.activeReq.(confirmReqMsg); ok {
			parts = append(parts, renderConfirmCard(m.sty, req, w), m.sty.DialogHint.Render(uiText("tool_approval_mode_shortcut")))
		}

	case modeClarify:
		if req, ok := m.activeReq.(clarifyReqMsg); ok {
			parts = append(parts, m.renderClarifyCard(req, m.clarifyCursor, m.activeInputValue(), w))
		}
	case modeDispatch:
		if req, ok := m.activeReq.(dispatchReqMsg); ok {
			parts = append(parts, renderDispatchCard(m.sty, req, w))
		}
	case modeTermInput:
		if req, ok := m.activeReq.(termInputReqMsg); ok {
			parts = append(parts, renderTerminalInputCard(m.sty, req, w))
		}
	case modeOnboarding:
		if m.onb != nil {
			parts = append(parts, m.renderOnboardingCard(m.onb, m.activeInputValue(), w, m.height))
			if m.onb.step == onbStepColor {
				if m.chatViewport == nil {
					parts = append(parts, m.brand.render(m.sty, m.width, m.rollNow, m.animation))
				}
				return m.bottomWithActivity(parts, w, status)
			}
		}
	}

	popupAt := len(parts)
	ag := m.orch.ActiveAgent()
	agColor := safeColor(ag.Color)
	if agColor == "39" {
		agColor = m.sty.Palette.Primary
	}
	var inputView string
	var rows int
	if m.isPasswordMode() {
		inputView = m.passInput.View()
		rows = 1
	} else {
		inputView = m.composerView()
		rows = m.input.Height()
		if rows < 1 {
			rows = 1
		}
	}

	gutterStyle := m.sty.ComposerPrompt.Bold(false).Foreground(lipgloss.Color(m.sty.Palette.FgMostSubtle))
	promptFirst := m.renderComposerPrompt(agColor)
	promptCont := gutterStyle.Render("::: ")
	var promptCol []string
	promptCol = append(promptCol, promptFirst)
	for r := 1; r < rows; r++ {
		promptCol = append(promptCol, promptCont)
	}
	composerBody := lipgloss.JoinHorizontal(lipgloss.Top, strings.Join(promptCol, "\n"), inputView)

	composerStyle := m.sty.ComposerBox
	borderless := m.inputBorder == config.InputBorderNone
	if m.inputHighlight || borderless {
		composerStyle = m.sty.ComposerFill
	}
	if !borderless {
		composerStyle = composerStyle.Border(composerBorder(m.inputBorder)).BorderForeground(lipgloss.Color(agColor))
	}
	parts = append(parts, composerStyle.Width(maxInt(10, w-composerStyle.GetHorizontalBorderSize())).Render(composerBody))

	var modeBadge string
	switch m.orch.Mode() {
	case react.ModeSafe:
		modeBadge = m.sty.ModePlanBadge.Render(uiText("badge_safe"))
	case react.ModeSemiAuto:
		modeBadge = m.sty.ModeSemiBadge.Render(uiText("badge_semi"))
	case react.ModeFullAuto:
		modeBadge = m.sty.ModeYoloBadge.Render(uiText("badge_yolo"))
	}

	helpPairs := []struct{ k, d string }{
		{"ctrl+t", uiText("shortcut_mode")},
		{"ctrl+g", uiText("shortcut_agent")},
		{"ctrl+o", uiText("shortcut_tools")},
		{"ctrl+b", uiText("shortcut_ide")},
		{"ctrl+e", uiText("shortcut_expand")},
		{"ctrl+x", uiText("background_manager_title")},
		{"ctrl+c", uiText("shortcut_copy")},
		{"ctrl+k", uiText("shortcut_new")},
		{"ctrl+l", uiText("shortcut_load")},
		{"/theme", uiText("shortcut_themes")},
		{"/help", uiText("shortcut_help")},
	}
	var hStr []string
	for _, p := range helpPairs {
		hStr = append(hStr, m.sty.StatusHelpKey.Render(p.k)+" "+m.sty.StatusHelpDesc.Render(p.d))
	}
	prefix := modeBadge + m.voiceStatus() + "  "
	shortcuts := strings.Join(hStr, m.sty.StatusHelpSep.Render(" · "))
	if count, tool, scheduled := m.orch.SteeringStatus(); count > 0 && m.mode == modeChat {
		key := "steering_response"
		if tool {
			key = "steering_tool"
		}
		line := uiText(key)
		if scheduled != "" {
			line = fmt.Sprintf(uiText("steering_scheduled"), oneLine(safeChatText(scheduled)))
		}
		parts = append(parts, m.sty.StatusHelpKey.Render(ansi.Truncate(line, min(w, m.width), "…")))
	} else {
		parts = append(parts, prefix+m.rollShortcuts(shortcuts, min(w, m.width)-ansi.StringWidth(prefix)))
	}
	if m.chatViewport == nil {
		parts = append(parts, m.renderHeader())
	}

	if m.mode == modeChat && m.compOpen && len(m.compItems) > 0 {
		popup := m.renderChatCompletions(min(w, m.width), parts, len(status))
		if popup != "" {
			parts = slices.Insert(parts, popupAt, popup)
		}
	}

	return m.bottomWithActivity(parts, w, status)
}

func (m *Model) ttsWaitHeading(agent, color string, width int) string {
	color = safeColor(color)
	if color == "39" {
		color = m.sty.Palette.Success
	}
	cw, right := capChatWidth(width), isAgentRightAligned()
	frame := lipgloss.NewStyle().Foreground(lipgloss.Color(color)).Render(brailleFrames[m.voiceWaitSpinner])
	heading, bar := responseHeading(m.sty, agent, color, frame, right, cw)
	return alignDivision(heading, bar, right, cw, width)
}

func (m *Model) renderChatCompletions(width int, bottom []string, statusRows int) string {
	if !strings.HasPrefix(strings.TrimLeft(m.activeInputValue(), " \t"), "/") {
		return renderCompletionsPopup(m.sty, m.compItems, m.compCursor, width, func(text string, width int) string {
			return m.rollLine("completion", text, width, false)
		})
	}
	height := m.height - m.activityRows() - statusRows
	for _, part := range bottom {
		height -= 1 + strings.Count(part, "\n")
	}
	if m.chatViewport == nil {
		height--
	} else if height >= 4 {
		height -= 2 // Leave room for the chat while keeping a complete command pair.
	}
	return renderSlashCompletionsPopup(m.sty, m.compItems, m.compCursor, width, height, func(text string, width int) string {
		return m.rollLine("slash-description", text, width, false)
	})
}

func (m *Model) renderActiveOverlay(w, h int) string {
	switch m.overlay {
	case overlayVoiceWizard:
		return lipgloss.Place(w, h, lipgloss.Center, lipgloss.Center, m.renderVoiceWizard(w, h))
	case overlayContractors:
		return m.renderContractors(w, h)
	case overlayDispatchPolicy:
		return m.renderDispatchPolicy(w, h)
	case overlayBackground:
		return m.renderBackgroundManager(w, h)
	case overlaySchedules:
		return m.renderSchedulePanel(w, h)
	case overlaySecrets:
		return m.renderSecrets(w, h)
	case overlayMCP:
		return m.sty.Panel.Width(w).Height(h).Render(m.renderMCPPanel(w))
	case overlayTools:
		return m.sty.Panel.Width(w).Height(h).Render(m.renderToolPicker(w, h))
	case overlayGitCredentials:
		if m.gitCredentials.psk != nil {
			return lipgloss.Place(w, h, lipgloss.Center, lipgloss.Center, m.renderRelaySetup(w, h))
		}
		lines, footer := m.renderGitForm(m.gitCredentials, w)
		if m.gitCredentials.problem != "" {
			lines = append(lines, m.sty.DialogHint.Width(max(1, w-4)).Render(m.gitCredentials.problem))
		}
		if m.gitCredentials.action == "workspace" {
			lines = append([]string{m.sty.HeaderTitle.Render(uiText("workspace_git_title"))}, lines...)
		}
		return m.sty.Panel.Width(w).Height(h).Render(strings.Join(append(lines, footer), "\n"))
	case overlayIDE:
		return m.renderIDE(w, h)
	case overlayTheme:
		filter := m.themeFilter
		if filter == "" {
			filter = uiText("theme_filter_prompt")
		}
		modal := m.renderOverlayModal(
			uiText("themes"),
			fmt.Sprintf(uiText("filter_s_d_of_d"), filter, len(m.themeList), len(m.themeNames)),
			m.themeList,
			m.overlayCursor,
			uiText("theme_modal_keys"),
			w, h,
		)
		return lipgloss.Place(w, h, lipgloss.Center, lipgloss.Center, modal)

	case overlayRunSetup:
		return lipgloss.Place(w, h, lipgloss.Center, lipgloss.Center, m.renderRunWizard(w, h))
	case overlayTeamConflict:
		return lipgloss.Place(w, h, lipgloss.Center, lipgloss.Center, m.renderTeamConflict(w, h))
	case overlayTeams:
		return lipgloss.Place(w, h, lipgloss.Center, lipgloss.Center, m.renderTeamPicker(w, h))
	case overlayAgents:
		var rows []string
		curr := m.orch.ActiveAgent().Name
		for _, a := range m.agentList {
			mark := " "
			if a.Name == m.agentDefault {
				mark = "*"
			}
			swatch := lipgloss.NewStyle().Foreground(lipgloss.Color(safeColor(a.Color))).Render("■")
			name := a.Name
			if a.Name == m.agentDefault {
				name += uiText("agent_default_tag")
			}
			if a.Name == curr {
				name += uiText("agent_active_tag")
			}
			rows = append(rows, fmt.Sprintf("%s %s %-14s  %s", mark, swatch, name, a.ActiveModel()))
		}
		modal := m.renderOverlayModal(
			uiText("agents"),
			uiText("select_active_agent_edit_config"),
			rows,
			m.overlayCursor,
			uiText("agent_modal_keys"),
			w, h,
		)
		return lipgloss.Place(w, h, lipgloss.Center, lipgloss.Center, modal)

	case overlayInnerLife:
		return m.renderInnerLifeOverlay(w, h)

	case overlaySettingsForm:
		return m.renderSettingsFormOverlay(w, h)

	case overlayHighlight:
		return m.renderHighlightEditor(w, h)

	case overlaySessions:
		var rows []string
		for i, s := range m.sessionList {
			title := oneLine(s.Title)
			if i != m.overlayCursor {
				title = TruncateANSI(title, 28, "…")
			}
			rows = append(rows, fmt.Sprintf("%-28s  %-10s  %s", title, s.Agent, s.ModTime))
		}
		modal := m.renderOverlayModal(
			uiText("sessions"),
			uiText("restore_a_saved_conversation_from"),
			rows,
			m.overlayCursor,
			uiText("session_modal_keys"),
			w, h,
		)
		return lipgloss.Place(w, h, lipgloss.Center, lipgloss.Center, modal)
	}
	return ""
}

func (m *Model) View() string {
	if m.background.paintsPrimary() {
		m.background.primary.resize(m.width, m.height, m.background.fill)
	}
	return m.background.paint(m.screenView(), m.width)
}

func (m *Model) screenView() string {
	if m.quitting || !m.sizeReady {
		return ""
	}
	if m.primaryClearPending || (m.altScreenExiting && m.iphonePrimaryView().visible()) {
		return ""
	}
	m.rollFrame++
	for slot, track := range m.rollingLines {
		if track.frame+1 < m.rollFrame && strings.HasPrefix(slot, "chat-row-") {
			delete(m.rollingLines, slot)
		}
	}
	m.rollNow = time.Now()
	m.rollVisible = false
	if chat := m.activeBackgroundChat(); chat != nil && m.backgroundNavigationAllowed() && m.overlay == overlayNone {
		return m.renderBackgroundChat(chat)
	}
	if m.chatViewport != nil {
		return m.renderChatViewport()
	}
	if m.overlay != overlayNone {
		if m.usesPrimaryChat() && m.overlay == overlayIDE && (m.altScreenPending || m.ideClearPending) {
			return ""
		}
		if m.altScreenPending {
			return m.renderBottomArea()
		}
		w := m.width
		h := m.height
		if w <= 0 {
			w = 80
		}
		if h <= 0 {
			h = 24
		}
		return m.renderOverlayWithActivity(w, h)
	}

	bot := m.renderBottomArea()
	w := m.width
	if w < 16 {
		w = 16
	}
	return m.renderInlineChat(m.items, m.expanded, &m.nativeChatScrollback, strings.Split(bot, "\n"), w)
}

func (m *Model) renderInlineChat(items []ChatItem, expanded bool, state *nativeChatScrollback, botLines []string, w int) string {
	if state.scrollbackHold != nil {
		// A card outside the visible rows can be printed on the next tick.
		state.scrollbackReady = true
		m.rollVisible = true
	}
	for i, l := range botLines {
		if lipgloss.Width(l) > w {
			botLines[i] = TruncateANSI(l, w, "…")
		}
	}
	availH := m.height - 1 - len(botLines)
	if availH <= 0 {
		if m.height > 1 && len(botLines) > m.height-1 {
			botLines = botLines[len(botLines)-(m.height-1):]
		}
		return strings.Join(botLines, "\n")
	}

	var liveLines []string
	holdFirst, holdEnd := -1, -1
	overflow := make(map[int]chatOverflowRow)
	for i := state.flushedCount; i < len(items); {
		anchor := items[i]
		it, end := chatDisplayItem(items, i)
		i = end
		rendered := it.Render(m.sty, w, expanded)
		if strings.TrimSpace(rendered) == "" {
			continue
		}
		if len(liveLines) > 0 {
			liveLines = append(liveLines, "")
		}
		if item, ok := it.(chatOverflowItem); ok {
			for _, row := range item.overflowRows() {
				overflow[len(liveLines)+row.offset] = row
			}
		}
		itemLines := fitLines(rendered, w)
		if anchor == state.scrollbackHold {
			holdFirst, holdEnd = len(liveLines), len(liveLines)+len(itemLines)
		}
		liveLines = append(liveLines, itemLines...)
	}
	if len(liveLines) == 0 {
		return strings.Join(botLines, "\n")
	}

	maxLive := max(1, availH-1)
	first := max(0, len(liveLines)-maxLive)
	var visible []string
	if first > 0 && maxLive >= 2 {
		first++
		notice := m.sty.ThinkingLabel.Render(fmt.Sprintf(uiText("d_earlier_lines_streaming_full"), first))
		visible = append(visible, TruncateANSI(notice, w, "…"))
	}
	for i := first; i < len(liveLines); i++ {
		line := liveLines[i]
		if row, ok := overflow[i]; ok {
			hold := i >= holdFirst && i < holdEnd
			line = m.rollChatRow(row, hold)
			if hold {
				tail := m.rollingLines[row.id].tailShown
				if tail.IsZero() || m.rollNow.Sub(tail) < m.rollRedrawInterval() {
					state.scrollbackReady = false
				}
			}
		}
		visible = append(visible, line)
	}
	if availH > 1 {
		visible = append(visible, "")
	}
	return strings.Join(append(visible, botLines...), "\n")
}

func (m *Model) ApplyPromptFlag(prompt string) {
	trimmed := strings.TrimSpace(prompt)
	if trimmed == "" {
		return
	}
	m.initialPrompt = trimmed
}

func (m *Model) submitInitialPrompt(raw string) tea.Cmd {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	if m.orch.Keystore.NeedsUnlock() || m.mode == modeOnboarding {
		m.pendingInitialPrompt = trimmed
		return nil
	}
	cmd, quit := m.handleSubmit(trimmed)
	if quit {
		m.quitting = true
		return tea.Batch(cmd, tea.Quit)
	}
	m.syncLayout()
	if aCmd := m.ensureAnimTick(); aCmd != nil {
		return tea.Batch(cmd, aCmd)
	}
	return cmd
}

func (m *Model) ApplyResumeFlag(offset int) {
	if offset <= 0 {
		return
	}
	if m.orch.Keystore.NeedsUnlock() {
		m.pendingResumeOffset = offset
		return
	}
	if err := m.orch.ResumeLast(offset); err != nil {
		m.appendLog(uiText("system"), err.Error())
		m.syncLayout()
		return
	}
	if m.mode == modeOnboarding && m.onb != nil {
		ag := m.orch.ActiveAgent()
		_, _, key := m.orch.LLMClient.ResolveEndpoint(ag)
		if key != "" || (llm.IsChatGPTOAuthAgent(ag) && m.orch.OAuth.HasValidToken(context.Background())) {
			m.mode = modeChat
			m.onb = nil
		}
	}
	m.replayRestoredChat()
	m.startupToast = m.showToast(toastSuccess, fmt.Sprintf(uiText("resumed_session_r_d"), offset))
	m.syncLayout()
}

// --- Helpers ---

func (m *Model) agentMeta(name string) (color, model string) {
	if ag, ok := m.orch.Agents.GetAgent(name); ok {
		return ag.Color, ag.ActiveModel()
	}
	return "", ""
}

func readGitBranch(ws string) string {
	headPath := filepath.Join(ws, ".git", "HEAD")
	raw, err := os.ReadFile(headPath)
	if err != nil {
		return ""
	}
	line := strings.TrimSpace(string(raw))
	if strings.HasPrefix(line, "ref: refs/heads/") {
		return strings.TrimPrefix(line, "ref: refs/heads/")
	}
	if len(line) >= 7 {
		return line[:7]
	}
	return ""
}

func shortenHomePath(p string) string {
	h := config.HomeDir()
	if h != "" && strings.HasPrefix(p, h) {
		return "~" + strings.TrimPrefix(p, h)
	}
	return p
}

func friendlyMode(mode react.OperatingMode) string {
	switch mode {
	case react.ModeSafe:
		return uiText("badge_safe")
	case react.ModeSemiAuto:
		return uiText("mode_semi_auto")
	case react.ModeFullAuto:
		return uiText("mode_full_auto")
	default:
		return string(mode)
	}
}

func normalizeAgentColor(val, fallback string) string {
	s := strings.TrimSpace(val)
	if s == "" {
		if strings.TrimSpace(fallback) != "" {
			return fallback
		}
		return "#00FFFF"
	}
	for _, preset := range agentColorPresets {
		if strings.EqualFold(s, preset.Name) {
			return preset.Hex
		}
	}
	return s
}

func safeColor(c string) string {
	if strings.TrimSpace(c) == "" {
		return "39"
	}
	return c
}

func containsStr(slice []string, s string) bool {
	for _, x := range slice {
		if x == s {
			return true
		}
	}
	return false
}

func removeStr(slice []string, s string) []string {
	out := make([]string, 0, len(slice))
	for _, x := range slice {
		if x != s {
			out = append(out, x)
		}
	}
	return out
}

func (m *Model) resizeActiveHuhForms() {
	_, innerW, innerH := m.huhModalBoxSize()
	if m.settingsForm != nil && m.settingsForm.form != nil {
		m.settingsForm.form.WithWidth(innerW).WithHeight(innerH)
	}
}

func (m *Model) updateActiveHuhForm(msg tea.Msg) (tea.Model, tea.Cmd) {
	if m.settingsForm == nil || m.settingsForm.form == nil {
		m.overlay = overlayNone
		return m, nil
	}
	fModel, cmd := m.settingsForm.form.Update(msg)
	if f, ok := fModel.(*huh.Form); ok {
		m.settingsForm.form = f
	}
	if m.settingsForm.form.State == huh.StateAborted {
		m.settingsForm = nil
		m.overlay = overlayNone
		m.syncLayout()
		return m, nil
	}
	if m.settingsForm.form.State == huh.StateCompleted {
		finishCmd := m.finishSettingsForm()
		m.syncLayout()
		return m, tea.Batch(cmd, finishCmd)
	}
	return m, cmd
}

func isVoiceCredentialCommand(fields []string) bool {
	return len(fields) >= 2 && strings.EqualFold(fields[0], "/voice") && (strings.EqualFold(fields[1], "key") || strings.EqualFold(fields[1], "elevenlabs-key"))
}

func isCredentialSetting(prompt string) bool {
	if !strings.HasPrefix(prompt, "/") {
		return false
	}
	fields := strings.Fields(prompt)
	if len(fields) < 2 {
		return false
	}
	switch strings.ToLower(fields[0]) {
	case "/settings":
		return strings.EqualFold(fields[1], "embedding_api_key") || strings.EqualFold(fields[1], "mesh_relay_url")
	// Also exclude rejected legacy credential commands from prompt history.
	case "/edit", "/edit_agent", "/edit_agents":
		for _, field := range fields[1:] {
			if strings.EqualFold(field, "api_key") || strings.EqualFold(field, "backup_api_key") {
				return true
			}
		}
	}
	return false
}
