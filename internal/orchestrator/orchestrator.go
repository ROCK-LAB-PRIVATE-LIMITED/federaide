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

package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/rock-lab/fedlite/internal/affect"
	"github.com/rock-lab/fedlite/internal/compress"
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/contractor"
	"github.com/rock-lab/fedlite/internal/gitrepo"
	"github.com/rock-lab/fedlite/internal/i18n"
	"github.com/rock-lab/fedlite/internal/llm"
	"github.com/rock-lab/fedlite/internal/mcp"
	"github.com/rock-lab/fedlite/internal/memory"
	"github.com/rock-lab/fedlite/internal/mesh"
	"github.com/rock-lab/fedlite/internal/react"
	"github.com/rock-lab/fedlite/internal/session"
	"github.com/rock-lab/fedlite/internal/store"
	"github.com/rock-lab/fedlite/internal/teamgit"
	"github.com/rock-lab/fedlite/internal/tools"
	"github.com/rock-lab/fedlite/internal/video"
	"github.com/rock-lab/fedlite/internal/worker"
)

type Orchestrator struct {
	Paths     *config.Paths
	Keystore  *config.Keystore
	OAuth     *llm.OAuthTokenStore
	DB        *store.DB
	LLMClient *llm.Client
	Pacer     *llm.Pacer
	MCP       *mcp.Manager
	Memory    *memory.Engine
	Agents    *session.AgentManager
	Sessions  *session.SessionManager
	Runner    *react.Runner
	Hooks     react.Hooks

	// chatLock serializes prompt setup with chat switches. Workers use their
	// captured session and never hold chatLock while doing background work.
	chatLock          sync.Mutex
	turnLock          sync.Mutex
	activeAgent       config.AgentConfig
	mode              react.OperatingMode
	currentBatchID    int64
	batchCancel       context.CancelFunc
	runningAgents     map[string]bool
	turnInputs        map[string]*turnInput
	jobFollowUps      []jobFollowUp
	jobEventEpoch     uint64
	turnQueue         []config.AgentConfig
	pausedQueue       []config.AgentConfig
	isCompressing     bool
	videoDictation    func(team, agent string) video.Transcriber
	backstoryLock     sync.Mutex
	stopPollerCh      chan struct{}
	pollers           sync.WaitGroup
	closeLock         sync.Mutex
	teamGitContext    context.Context
	cancelTeamGit     context.CancelFunc
	teamGitWorkers    sync.WaitGroup
	backgroundContext context.Context
	cancelBackground  context.CancelFunc
	backgroundWorkers sync.WaitGroup
	backgroundQueue   backgroundChatQueue
	pendingSchedules  sync.Map
	meshInboxLock     sync.Mutex
	closed            bool
}

func New(workspaceDir string, hooks react.Hooks) (*Orchestrator, error) {
	paths := config.NewPaths(workspaceDir)
	session.ImportPythonTeams()
	_ = config.PurgeLegacySkillRepositories()
	gs := config.LoadGlobalSettings()
	ks := config.NewKeystore(paths, gs.UseOSKeychain)
	oauth := llm.NewOAuthTokenStore(ks)
	db, err := store.Open(paths.DBPath())
	if err != nil {
		return nil, fmt.Errorf("failed to open sqlite state db: %w", err)
	}
	client := llm.NewClient(ks, oauth)
	pacer := llm.NewPacer()
	mcpMgr := mcp.NewManager(paths, ks)
	var onDownload func(memory.EmbeddingDownload)
	if observer, ok := hooks.(interface {
		OnEmbeddingDownload(memory.EmbeddingDownload)
	}); ok {
		onDownload = observer.OnEmbeddingDownload
	}
	memEngine, err := memory.NewEngine(filepath.Join(paths.TeamDir(), "episodic_memory.db"), ks, onDownload)
	if err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("failed to open episodic memory db: %w", err)
	}
	agentMgr := session.NewAgentManager(paths, ks)
	sessMgr := session.NewSessionManager(paths, db, agentMgr, memEngine)
	runner := react.NewRunner(paths, db, ks, client, pacer, mcpMgr, memEngine, sessMgr, agentMgr, hooks)

	o := &Orchestrator{
		Paths:         paths,
		Keystore:      ks,
		OAuth:         oauth,
		DB:            db,
		LLMClient:     client,
		Pacer:         pacer,
		MCP:           mcpMgr,
		Memory:        memEngine,
		Agents:        agentMgr,
		Sessions:      sessMgr,
		Runner:        runner,
		Hooks:         hooks,
		activeAgent:   defaultAgent(agentMgr),
		mode:          react.ModeSafe,
		runningAgents: map[string]bool{},
		stopPollerCh:  make(chan struct{}),
	}
	o.startTeamGit()
	o.initTeamGit()
	go func() {
		defer worker.Recover(nil)
		_ = mesh.AutoPublishManifest(paths, ks, "", func(alert string) {
			o.log("SECURITY", alert)
		})
	}()
	stop := o.stopPollerCh
	o.pollers.Go(func() { o.meshPollLoop(stop) })
	if _, ok := hooks.(backgroundChatObserver); ok {
		o.pollers.Go(func() { o.scheduleLoop(stop) })
	}
	return o, nil
}

func (o *Orchestrator) InitMCP(ctx context.Context, force bool) error {
	_, err := o.MCP.LoadTools(ctx, force)
	return err
}

func (o *Orchestrator) Close() error {
	o.closeLock.Lock()
	defer o.closeLock.Unlock()
	o.chatLock.Lock()
	if o.closed {
		o.chatLock.Unlock()
		return nil
	}
	o.closed = true
	o.chatLock.Unlock()
	if o.stopPollerCh != nil {
		close(o.stopPollerCh)
		o.stopPollerCh = nil
	}
	// Pollers may need chatLock to finish dispatching a pending job.
	o.pollers.Wait()
	o.chatLock.Lock()
	defer o.chatLock.Unlock()
	o.stopBackgroundChats()
	o.abort(true, true)
	o.stopTeamGit()
	o.MCP.CloseAll()
	_ = o.DB.PurgeCheckpoints()
	tools.CloseAllTerminalSessions()
	if o.Memory != nil {
		_ = o.Memory.Close()
	}
	return o.DB.Close()
}

func (o *Orchestrator) log(agentName, msg string) {
	logTo(o.Hooks, agentName, msg)
}

func logTo(hooks react.Hooks, agentName, msg string) {
	if hooks != nil {
		hooks.OnLog(agentName, msg)
	}
}

func (o *Orchestrator) ActiveAgent() config.AgentConfig {
	o.turnLock.Lock()
	agent := o.activeAgent
	o.turnLock.Unlock()
	if current, ok := o.Agents.GetAgent(agent.Name); ok {
		return current
	}
	return agent
}

func (o *Orchestrator) SelectAgent(name string) bool {
	a, ok := o.Agents.GetAgent(name)
	if !ok {
		return false
	}
	o.turnLock.Lock()
	o.activeAgent = a
	o.turnLock.Unlock()
	return true
}

func defaultAgent(agents *session.AgentManager) config.AgentConfig {
	if agent, ok := agents.GetAgent(agents.GetDefaultAgentName()); ok {
		return agent
	}
	if all := agents.AllAgents(); len(all) > 0 {
		return all[0]
	}
	return config.AgentConfig{}
}

func (o *Orchestrator) selectDefaultAgent() {
	agent := defaultAgent(o.Agents)
	o.turnLock.Lock()
	o.activeAgent = agent
	o.turnLock.Unlock()
}

func (o *Orchestrator) Mode() react.OperatingMode {
	o.turnLock.Lock()
	defer o.turnLock.Unlock()
	return o.mode
}

func (o *Orchestrator) SetMode(mode react.OperatingMode) {
	o.turnLock.Lock()
	o.mode = mode
	o.turnLock.Unlock()
	o.log("System", fmt.Sprintf("System operating mode set to: %s", mode))
}

func (o *Orchestrator) CycleMode() react.OperatingMode {
	o.turnLock.Lock()
	switch o.mode {
	case react.ModeSafe:
		o.mode = react.ModeSemiAuto
	case react.ModeSemiAuto:
		o.mode = react.ModeFullAuto
	default:
		o.mode = react.ModeSafe
	}
	newMode := o.mode
	o.turnLock.Unlock()
	o.log("System", fmt.Sprintf("System operating mode cycled to: %s", newMode))
	return newMode
}

// AgentTurnStatus snapshots active agents and the ordered queue together.
func (o *Orchestrator) AgentTurnStatus() (running, queued []string, paused, busy bool) {
	o.turnLock.Lock()
	defer o.turnLock.Unlock()
	for name := range o.runningAgents {
		running = append(running, name)
	}
	queue := o.turnQueue
	if len(queue) == 0 && len(o.pausedQueue) > 0 {
		queue, paused = o.pausedQueue, true
	}
	for _, agent := range queue {
		queued = append(queued, agent.Name)
	}
	return running, queued, paused, len(running) > 0 || o.isCompressing
}

func (o *Orchestrator) IsBusy() bool {
	o.turnLock.Lock()
	defer o.turnLock.Unlock()
	return len(o.runningAgents) > 0 || o.isCompressing
}

func (o *Orchestrator) Abort() {
	o.chatLock.Lock()
	defer o.chatLock.Unlock()
	o.abort(false, true)
}

// AbortIfActive also handles terminals left running between turns. Keep this
// separate from IsBusy so background jobs do not block ordinary chat input.
func (o *Orchestrator) AbortIfActive() bool {
	o.chatLock.Lock()
	defer o.chatLock.Unlock()
	o.turnLock.Lock()
	active := len(o.runningAgents) > 0 || o.isCompressing || len(o.jobFollowUps) > 0
	o.turnLock.Unlock()
	if !active && !tools.HasActiveTerminalSessions() {
		return false
	}
	o.abort(false, true)
	return true
}

func (o *Orchestrator) abort(switchingChat, stopBackgroundJobs bool) {
	scope := o.Sessions.Scope()
	o.turnLock.Lock()
	if switchingChat {
		o.Sessions.Invalidate()
		o.pausedQueue = nil
		o.currentBatchID++
	}
	if stopBackgroundJobs {
		o.jobEventEpoch++
		o.jobFollowUps = nil
	}
	if o.batchCancel != nil {
		o.batchCancel()
		o.batchCancel = nil
	}
	for name, input := range o.turnInputs {
		if !hasQueuedAgent(o.pausedQueue, name) {
			delete(o.turnInputs, name)
		} else {
			*input = turnInput{beforeTurn: input.beforeTurn}
		}
	}
	o.turnQueue = nil
	o.runningAgents = map[string]bool{}
	o.isCompressing = false
	o.turnLock.Unlock()

	if switchingChat {
		react.CloseContractors(scope.TeamDir(), scope.CurrentSessionID(), stopBackgroundJobs)
	} else {
		react.StopContractors(scope.TeamDir(), scope.CurrentSessionID(), stopBackgroundJobs)
	}
	if stopBackgroundJobs {
		tools.CloseAllTerminalSessions()
	} else {
		tools.CloseForegroundTerminalSessions()
	}
}

func (o *Orchestrator) ClearAllContexts(noMemory bool) {
	o.chatLock.Lock()
	defer o.chatLock.Unlock()
	o.abort(true, true)
	o.Sessions.ClearAllContexts(noMemory)
	o.SetMode(react.ModeSafe)
	o.log("System", "All session contexts cleared.")
}

func (o *Orchestrator) SubmitPrompt(prompt string) error {
	return o.submitPrompt(prompt, nil, nil, nil)
}

// SubmitPromptWithDisplay reports a media-aware display copy once the prompt
// is prepared, including prompts queued behind an active turn.
func (o *Orchestrator) SubmitPromptWithDisplay(prompt string, onDisplay func(string)) error {
	return o.submitPrompt(prompt, nil, onDisplay, nil)
}

// SubmitFileSelection sends browser-selected files to the active agent.
// Attachment contents aren't interpreted as agent mentions or & references.
func (o *Orchestrator) SubmitFileSelection(summary string, files tools.TextSelection) error {
	return o.submitPrompt(summary, &files, nil, nil)
}

// SubmitChatPrompt lets the composer finalize cancelled UI state before
// starting a replacement turn. The callback runs on the submitting thread.
func (o *Orchestrator) SubmitChatPrompt(prompt string, onDisplay func(string), onInterrupt func()) error {
	return o.submitPrompt(prompt, nil, onDisplay, onInterrupt)
}

func (o *Orchestrator) submitPrompt(prompt string, files *tools.TextSelection, onDisplay func(string), onInterrupt func()) error {
	trimmed := strings.TrimSpace(prompt)
	if trimmed == "" {
		return nil
	}
	o.chatLock.Lock()
	defer o.chatLock.Unlock()
	sm := o.Sessions.Scope()
	hooks := react.ScopeHooks(o.Hooks, sm)

	if o.ActiveAgent().Name == "" {
		return errors.New("no agent configured; run /onboarding to add one")
	}

	immediate := config.LoadGlobalSettings().InterruptMode == "immediate"
	allAgents := o.Agents.AllAgents()
	lower := strings.ToLower(trimmed)
	isGroup := strings.HasPrefix(lower, "@team") || strings.HasPrefix(lower, "@room")
	resuming := lower == "@resume"
	const interruptPrefix = "the User interrupted to say this: "
	if isGroup && onDisplay != nil {
		report := onDisplay
		onDisplay = func(text string) { report(trimmed[:5] + " " + text) }
	}
	var destinations, seqMentions, parMentions []string
	switch {
	case resuming:
	case isGroup:
		if strings.TrimSpace(trimmed[5:]) == "" {
			return fmt.Errorf("usage: %s <message>", lower[:5])
		}
		if strings.HasPrefix(lower, "@team") {
			for _, agent := range allAgents {
				destinations = append(destinations, agent.Name)
			}
		} else {
			destinations = sm.ActiveAgentNames()
		}
	default:
		seqMentions = o.Agents.GetMentions(prompt)
		parMentions = o.Agents.GetParallelMentions(prompt)
		destinations = slices.Concat(seqMentions, parMentions)
	}

	o.turnLock.Lock()
	if strings.EqualFold(trimmed, "@resume") && len(o.pausedQueue) == 0 {
		o.turnLock.Unlock()
		return errors.New(i18n.T("no_paused_queue_to_resume", "no paused queue to resume"))
	}
	if o.isCompressing {
		o.turnLock.Unlock()
		return errors.New("compression is currently in progress; try again once complete")
	}
	hard := immediate && !resuming && files == nil && len(o.runningAgents) > 0
	if files == nil && !resuming && !hard {
		if len(destinations) == 0 && !isGroup {
			destinations = []string{o.activeAgent.Name}
		}
		queueText := prompt
		if isGroup {
			queueText = strings.TrimSpace(trimmed[5:])
		}
		if o.queuePromptLocked(destinations, turnPrompt{text: queueText, onDisplay: onDisplay}) {
			o.turnLock.Unlock()
			return nil
		}
	}
	isInterrupt := len(o.runningAgents) > 0
	o.turnLock.Unlock()

	if files != nil && isInterrupt {
		return errors.New("wait for the active turn to finish before forwarding files")
	}
	if hard {
		// Match Ctrl+A followed by a normal submission, including stopping
		// terminal jobs and clearing stale handoffs and job callbacks.
		o.abort(false, true)
		if onInterrupt != nil {
			onInterrupt()
		}
		isInterrupt = false
	} else if isInterrupt {
		o.abort(false, false)
		if onDisplay != nil {
			report := onDisplay
			onDisplay = func(text string) { report(strings.TrimPrefix(text, interruptPrefix)) }
		}
	}

	o.turnLock.Lock()
	o.currentBatchID++
	batchID := o.currentBatchID
	ctx, cancel := context.WithCancel(context.Background())
	o.batchCancel = cancel
	hostAgent := o.activeAgent
	if !resuming {
		o.pausedQueue = nil
		clear(o.turnInputs)
	}
	o.turnLock.Unlock()

	var actingAgents []config.AgentConfig
	cleanPrompt := prompt

	switch {
	case lower == "@resume":
		o.turnLock.Lock()
		o.turnQueue = append([]config.AgentConfig(nil), o.pausedQueue[1:]...)
		first := o.pausedQueue[0]
		o.pausedQueue = nil
		o.turnLock.Unlock()

		sm.JoinConversation(hostAgent.Name, first, allAgents)
		actingAgents = []config.AgentConfig{first}
		cleanPrompt = "[Queue Resumed by User]"

	case strings.HasPrefix(lower, "@team") || strings.HasPrefix(lower, "@room"):
		isTeam := strings.HasPrefix(lower, "@team")
		cleanPrompt = strings.TrimSpace(trimmed[5:])
		if isInterrupt {
			cleanPrompt = interruptPrefix + cleanPrompt
		}
		if isTeam {
			for _, a := range allAgents {
				sm.InitAgentSession(a, allAgents)
				sm.JoinConversation(hostAgent.Name, a, allAgents)
			}
			actingAgents = allAgents
		} else {
			for _, name := range sm.ActiveAgentNames() {
				if a, ok := o.Agents.GetAgent(name); ok {
					sm.JoinConversation(hostAgent.Name, a, allAgents)
					actingAgents = append(actingAgents, a)
				}
			}
		}
		o.turnLock.Lock()
		o.turnQueue = nil
		o.turnLock.Unlock()

	default:
		if isInterrupt {
			cleanPrompt = interruptPrefix + cleanPrompt
		}

		actingSet := map[string]bool{}
		if len(seqMentions) > 0 {
			var seqTargets []config.AgentConfig
			for _, name := range seqMentions {
				if a, ok := o.Agents.GetAgent(name); ok {
					seqTargets = append(seqTargets, a)
				}
			}
			if len(seqTargets) > 0 {
				if len(parMentions) > 0 {
					o.turnLock.Lock()
					o.turnQueue = seqTargets
					o.turnLock.Unlock()
				} else {
					first := seqTargets[0]
					o.turnLock.Lock()
					o.turnQueue = append([]config.AgentConfig(nil), seqTargets[1:]...)
					o.turnLock.Unlock()
					actingAgents = append(actingAgents, first)
					actingSet[first.Name] = true
					sm.JoinConversation(hostAgent.Name, first, allAgents)
				}
			} else if len(parMentions) == 0 {
				actingAgents = append(actingAgents, hostAgent)
				actingSet[hostAgent.Name] = true
				sm.InitAgentSession(hostAgent, allAgents)
				o.turnLock.Lock()
				o.turnQueue = nil
				o.turnLock.Unlock()
			}
		} else if len(parMentions) == 0 {
			actingAgents = append(actingAgents, hostAgent)
			actingSet[hostAgent.Name] = true
			sm.InitAgentSession(hostAgent, allAgents)
			o.turnLock.Lock()
			o.turnQueue = nil
			o.turnLock.Unlock()
		}

		for _, name := range parMentions {
			if a, ok := o.Agents.GetAgent(name); ok && !actingSet[a.Name] {
				actingSet[a.Name] = true
				actingAgents = append(actingAgents, a)
				sm.JoinConversation(hostAgent.Name, a, allAgents)
			}
		}
	}

	if len(actingAgents) == 0 {
		cancel()
		return errors.New(i18n.T("error_no_chat_recipients", "No agents are available to receive this message. Select an agent or invite one into the chat."))
	}

	if files != nil || tools.HasPromptReferences(cleanPrompt) || o.Keystore.ManagedSecretsConfigured() {
		var toLaunch []config.AgentConfig
		var skipped []string
		o.turnLock.Lock()
		for _, a := range actingAgents {
			if o.runningAgents[a.Name] {
				skipped = append(skipped, a.Name)
			} else {
				o.runningAgents[a.Name] = true
				toLaunch = append(toLaunch, a)
			}
		}
		o.turnLock.Unlock()
		go func(rawPrompt string) {
			defer worker.Recover(func() {
				o.turnLock.Lock()
				current := batchID == o.currentBatchID && ctx.Err() == nil
				if current {
					for _, a := range toLaunch {
						delete(o.runningAgents, a.Name)
					}
					o.turnQueue = nil
					cancel()
				}
				o.turnLock.Unlock()
				if current {
					logTurnFailure(hooks, hostAgent.Name, i18n.T("error_turn_worker_stopped", "The turn stopped unexpectedly."))
				}
			})
			logFiles := func(msg string) { logTo(hooks, "Files", msg) }
			mediaContext := o.videoContext(ctx, actingAgents[0].Name)
			expanded := o.expandTurnInput(mediaContext, hooks, turnPrompt{text: rawPrompt, onDisplay: onDisplay})
			if files != nil {
				expanded += files.RenderMedia(mediaContext, logFiles) + llm.ForwardedFileTextStart + files.Text + "\n<!-- /FEDLITE_PASTE -->"
			}
			expanded = o.RedactChatText(expanded)
			o.turnLock.Lock()
			aborted := ctx.Err() != nil || batchID != o.currentBatchID
			if aborted {
				if batchID == o.currentBatchID {
					for _, a := range toLaunch {
						delete(o.runningAgents, a.Name)
					}
				}
				o.turnLock.Unlock()
				return
			}
			o.turnLock.Unlock()
			userName := config.LoadGlobalSettings().UserName
			if userName == "" {
				userName = "User"
			}
			processedPrompt := session.StampUserPrompt(expanded, time.Now())
			sm.BroadcastMessage(userName, processedPrompt, false, nil, nil, nil)
			o.launchReservedAgents(ctx, sm, hooks, toLaunch, actingAgents, skipped, processedPrompt, batchID)
		}(cleanPrompt)
		return nil
	}

	userName := config.LoadGlobalSettings().UserName
	if userName == "" {
		userName = "User"
	}
	processedPrompt := session.StampUserPrompt(cleanPrompt, time.Now())
	sm.BroadcastMessage(userName, processedPrompt, false, nil, nil, nil)

	o.dispatchAgents(ctx, sm, hooks, actingAgents, processedPrompt, batchID)
	return nil
}

func (o *Orchestrator) dispatchAgents(ctx context.Context, sm *session.SessionManager, hooks react.Hooks, agents []config.AgentConfig, prompt string, batchID int64) {
	if len(agents) == 0 {
		return
	}
	var toLaunch []config.AgentConfig
	var skipped []string

	o.turnLock.Lock()
	for _, a := range agents {
		if o.runningAgents[a.Name] {
			skipped = append(skipped, a.Name)
		} else {
			o.runningAgents[a.Name] = true
			toLaunch = append(toLaunch, a)
		}
	}
	o.turnLock.Unlock()
	o.launchReservedAgents(ctx, sm, hooks, toLaunch, agents, skipped, prompt, batchID)
}

func (o *Orchestrator) launchReservedAgents(ctx context.Context, sm *session.SessionManager, hooks react.Hooks, toLaunch, agents []config.AgentConfig, skipped []string, prompt string, batchID int64) {
	for _, name := range skipped {
		logTo(hooks, name, i18n.Tf("log_agent_already_working", "Agent %s is already working on a task.", name))
	}
	for _, a := range toLaunch {
		agent := a
		go o.runAgentTask(ctx, sm, hooks, agent, prompt, batchID, turnPrompt{})
	}
	if !sm.IsNoMemory() {
		engaged := map[string]bool{}
		for _, a := range agents {
			engaged[a.Name] = true
		}
		o.turnLock.Lock()
		if batchID != o.currentBatchID || ctx.Err() != nil {
			o.turnLock.Unlock()
			return
		}
		for _, q := range o.turnQueue {
			engaged[q.Name] = true
		}
		for rName := range o.runningAgents {
			engaged[rName] = true
		}
		o.turnLock.Unlock()
		allAgents := o.Agents.AllAgents()
		sessID := sm.CurrentSessionID()
		for _, sName := range sm.ActiveAgentNames() {
			if !engaged[sName] {
				if cfg, ok := o.Agents.GetAgent(sName); ok && affect.IsAgentEmotionsEnabled(cfg, false) {
					affect.ApplyTelemetryEvent(o.Paths, cfg, "sidelined_turn", 1.0, true, false, sessID, nil, "", allAgents)
				}
			}
		}
	}
}

func logTurnFailure(hooks react.Hooks, agent string, reason any) {
	logTo(hooks, agent, i18n.Tf("log_exec_error", "Execution Error (%s): %v", agent, reason))
}

func (o *Orchestrator) runAgentTask(ctx context.Context, sm *session.SessionManager, hooks react.Hooks, agent config.AgentConfig, prompt string, batchID int64, followUp turnPrompt) {
	defer func() { go o.dispatchJobFollowUps() }()
	defer worker.Recover(func() {
		if ctx.Err() == nil {
			logTurnFailure(hooks, agent.Name, i18n.T("error_turn_worker_stopped", "The turn stopped unexpectedly."))
		}
	})
	o.turnLock.Lock()
	if batchID != o.currentBatchID || ctx.Err() != nil {
		o.turnLock.Unlock()
		return
	}
	mode := o.mode
	jobEpoch := o.jobEventEpoch
	input := o.inputForLocked(agent.Name)
	input.started = true
	additions := input.beforeTurn
	input.beforeTurn = nil
	o.turnLock.Unlock()

	var newParCandidates []config.AgentConfig
	var newSeqCandidates []config.AgentConfig
	pauseForAskUser := false

	defer func() {
		var parToDispatch []config.AgentConfig
		var skippedPar []string
		var seqToDispatch *config.AgentConfig
		didPauseAskUser := false
		var nextPrompt turnPrompt

		o.turnLock.Lock()
		isAborted := ctx.Err() != nil
		isCurrent := batchID == o.currentBatchID
		if isCurrent {
			delete(o.runningAgents, agent.Name)
			if isAborted {
				o.turnQueue = nil
			} else {
				input.started = false
				input.handlingTool = false
				if len(input.followUps) > 0 {
					nextPrompt = input.followUps[0]
					input.followUps[0] = turnPrompt{}
					input.followUps = input.followUps[1:]
					o.runningAgents[agent.Name] = true
				} else {
					delete(o.turnInputs, agent.Name)
				}
				inQueue := map[string]bool{}
				for _, q := range o.turnQueue {
					inQueue[q.Name] = true
				}
				for _, cand := range newSeqCandidates {
					if !inQueue[cand.Name] {
						inQueue[cand.Name] = true
						o.turnQueue = append(o.turnQueue, cand)
					}
				}
				if pauseForAskUser && len(o.turnQueue) > 0 {
					o.pausedQueue = append([]config.AgentConfig(nil), o.turnQueue...)
					o.turnQueue = nil
					didPauseAskUser = true
				}
				for _, cand := range newParCandidates {
					if o.runningAgents[cand.Name] {
						skippedPar = append(skippedPar, cand.Name)
					} else {
						o.runningAgents[cand.Name] = true
						parToDispatch = append(parToDispatch, cand)
					}
				}
				if len(o.runningAgents) == 0 && len(o.turnQueue) > 0 {
					next := o.turnQueue[0]
					o.turnQueue = o.turnQueue[1:]
					o.runningAgents[next.Name] = true
					seqToDispatch = &next
				}
			}
		}
		o.turnLock.Unlock()

		if !isCurrent || isAborted {
			return
		}
		if nextPrompt.text != "" {
			go o.runAgentTask(ctx, sm, hooks, agent, prompt, batchID, nextPrompt)
		}
		if didPauseAskUser {
			logTo(hooks, i18n.T("system", "System"), i18n.T("log_queue_paused_askuser", "Queue paused by agent (@askuser). Waiting for user input. Type @resume to continue."))
		}
		for _, sName := range skippedPar {
			logTo(hooks, sName, i18n.Tf("log_agent_already_working", "Agent %s is already working on a task.", sName))
		}
		allAgents := o.Agents.AllAgents()
		for _, mAgent := range parToDispatch {
			logTo(hooks, mAgent.Name, i18n.Tf("log_parallel_handoff", ">> Parallel hand-off to %s...", mAgent.Name))
			sm.JoinConversation(agent.Name, mAgent, allAgents)
			a := mAgent
			go o.runAgentTask(ctx, sm, hooks, a, prompt, batchID, turnPrompt{})
		}
		if seqToDispatch != nil {
			logTo(hooks, seqToDispatch.Name, i18n.Tf("log_sequential_handoff", ">> Sequential hand-off to %s...", seqToDispatch.Name))
			sm.JoinConversation(agent.Name, *seqToDispatch, allAgents)
			go o.runAgentTask(ctx, sm, hooks, *seqToDispatch, prompt, batchID, turnPrompt{})
		}
	}()

	if current, ok := o.Agents.GetAgent(agent.Name); ok {
		agent = current
	}
	if llm.IsChatGPTOAuthAgent(agent) && !o.OAuth.HasValidToken(ctx) {
		logTo(hooks, agent.Name, i18n.Tf("log_oauth_required_for", "ChatGPT OAuth authentication required for %s. Run /oauth first. Task cancelled.", agent.Name))
		return
	}

	o.translateTeamBackstories(ctx, agent, hooks)
	if ctx.Err() != nil || !sm.IsCurrent() {
		return
	}

	allAgents := o.Agents.AllAgents()
	cache := o.Agents.LoadTranslatedBackstories()
	sm.UpdateSystemPrompt(agent.Name, session.BuildFullSystemPrompt(o.Paths, agent, allAgents, cache, sm.IsNoMemory()))

	incoming := prompt
	if followUp.text != "" {
		incoming = o.expandTurnInput(o.videoContext(ctx, agent.Name), hooks, followUp)
		if ctx.Err() == nil {
			sm.AppendTargetedUserMessage(agent.Name, incoming)
		}
	}
	if len(additions) > 0 {
		var extra strings.Builder
		for _, addition := range additions {
			if extra.Len() > 0 {
				extra.WriteByte('\n')
			}
			extra.WriteString(i18n.Tf("queued_prompt_addition", "The user also mentioned: %s", o.expandTurnInput(o.videoContext(ctx, agent.Name), hooks, addition)))
		}
		if ctx.Err() == nil {
			sm.AppendTargetedUserMessage(agent.Name, extra.String())
		}
		incoming += "\n" + extra.String()
	}
	if ctx.Err() != nil {
		return
	}
	compress.CheckAndRunPrecompress(ctx, o.Paths, o.DB, sm, o.Agents, o.LLMClient, o.Pacer, agent, incoming, func(m string) {
		logTo(hooks, agent.Name, m)
	})

	runtime := react.TerminalRuntime{Mode: o.Mode, Notify: func(event tools.BackgroundJobEvent) { o.enqueueJobFollowUp(sm, agent.Name, jobEpoch, event) },
		ContractorNotify: func(tool string, event contractor.Event) {
			if event.State != "started" && o.enqueueToolFollowUp(sm, agent.Name, jobEpoch, contractorFollowUp(tool, event)) {
				go o.dispatchJobFollowUps()
			}
		}}
	res, err := o.Runner.ForSession(sm).WithTerminalRuntime(runtime).RunWithToolInput(o.videoContext(ctx, agent.Name), agent, mode, "", incoming, o.toolInput(ctx, batchID, agent.Name, hooks))
	if err != nil {
		o.turnLock.Lock()
		isStaleNow := batchID != o.currentBatchID
		o.turnLock.Unlock()
		if isStaleNow {
			return
		}
		if ctx.Err() != nil || res.Aborted {
			logTo(hooks, agent.Name, i18n.T("log_aborted_by_user", "Operation Aborted by User. Partial tool results saved."))
			return
		}
		logTurnFailure(hooks, agent.Name, err)
		return
	}
	if ctx.Err() != nil || !sm.IsCurrent() {
		return
	}

	if strings.TrimSpace(res.FullAIResponse) != "" || len(res.ToolOutputs) > 0 || len(res.ToolCalls) > 0 {
		aiResp := strings.TrimSpace(res.FullAIResponse)
		sm.BroadcastMessage(agent.Name, aiResp, true, res.ToolOutputs, res.ToolCalls, res.AffectSnapshot)
		if !sm.IsCurrent() {
			return
		}
		emitVoiceReply(hooks, agent, aiResp, res.AffectSnapshot)
		go o.triggerBackgroundNaming(ctx, sm, hooks, agent, prompt, aiResp)

		o.turnLock.Lock()
		hasFollowUp := len(input.followUps) > 0
		if !hasFollowUp && batchID == o.currentBatchID && ctx.Err() == nil {
			teamDir := o.Paths.TeamDir()
			o.runTeamGitLocked(func(gitCtx context.Context) {
				teamgit.AutoCommitState(gitCtx, o.Paths, o.Keystore, o.DB, teamDir, agent.Name+": Completed response turn", func(alert string) {
					logTo(hooks, "SECURITY", alert)
				})
			})
			if gitrepo.ManagedWorkspaceContains(o.Paths, o.Paths.WorkspaceDir()) {
				o.runTeamGitLocked(func(gitCtx context.Context) {
					if err := gitrepo.WorkspaceOperation(gitCtx, o.Paths, o.Keystore, teamDir, "checkpoint", agent.Name+": Completed response turn", nil); err != nil && gitCtx.Err() == nil {
						logTo(hooks, i18n.T("workspace_git_title", "Workspace repository"), o.RedactChatText(err.Error()))
					}
				})
			}
		}
		o.turnLock.Unlock()
		if !hasFollowUp {
			compress.CheckAndRunAutocompress(ctx, o.Paths, o.DB, sm, o.LLMClient, o.Pacer, agent, func(m string) {
				logTo(hooks, agent.Name, m)
			})
		}

		newSeqMentions := o.Agents.GetMentions(aiResp)
		newParMentions := o.Agents.GetParallelMentions(aiResp)

		parSeen := map[string]bool{}
		for _, mName := range newParMentions {
			if mAgent, ok := o.Agents.GetAgent(mName); ok && mAgent.Name != agent.Name && !parSeen[mAgent.Name] {
				parSeen[mAgent.Name] = true
				newParCandidates = append(newParCandidates, mAgent)
			}
		}

		seqSeen := map[string]bool{}
		for _, mName := range newSeqMentions {
			if mAgent, ok := o.Agents.GetAgent(mName); ok && !seqSeen[mAgent.Name] {
				// Self-mention allowed only when parallel workers were also dispatched.
				if mAgent.Name != agent.Name || len(newParMentions) > 0 {
					seqSeen[mAgent.Name] = true
					newSeqCandidates = append(newSeqCandidates, mAgent)
				}
			}
		}

		pauseForAskUser = strings.Contains(strings.ToLower(res.FullAIResponse), "@askuser")
	}
}

func (o *Orchestrator) CompressActiveAgent(ctx context.Context) error {
	o.chatLock.Lock()
	o.turnLock.Lock()
	if o.isCompressing {
		o.turnLock.Unlock()
		o.chatLock.Unlock()
		return errors.New("compression is already in progress")
	}
	if len(o.runningAgents) > 0 {
		o.turnLock.Unlock()
		o.chatLock.Unlock()
		return errors.New("compression refused: an agent task is currently running")
	}
	sm := o.Sessions.Scope()
	hooks := react.ScopeHooks(o.Hooks, sm)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer o.dispatchJobFollowUps()
	o.batchCancel = cancel
	o.currentBatchID++
	batchID := o.currentBatchID
	o.isCompressing = true
	agent := o.activeAgent
	o.turnLock.Unlock()
	o.chatLock.Unlock()
	if current, ok := o.Agents.GetAgent(agent.Name); ok {
		agent = current
	}

	defer func() {
		o.turnLock.Lock()
		if batchID == o.currentBatchID {
			o.isCompressing = false
			o.batchCancel = nil
		}
		o.turnLock.Unlock()
	}()

	compress.CompressHistory(ctx, o.Paths, o.DB, sm, o.LLMClient, o.Pacer, agent, false, "", nil, func(m string) {
		logTo(hooks, agent.Name, m)
	})
	return nil
}

func (o *Orchestrator) TranslateBackstory(ctx context.Context, cfg config.AgentConfig) (string, error) {
	model, baseURL, apiKey := o.LLMClient.ResolveEndpoint(cfg)
	if apiKey == "" {
		return "", fmt.Errorf("API Key is missing for agent '%s'", cfg.Name)
	}
	pronounInst := " Use gender-neutral pronouns (they/them) when referring to this agent."
	if cfg.Pronouns != "" && cfg.Pronouns != "neither" {
		pronounInst = fmt.Sprintf(" Use '%s' pronouns when referring to this agent.", cfg.Pronouns)
	}
	prompt := fmt.Sprintf("Convert the following AI agent backstory from 1st/2nd person to 3rd person. Start with '%s is...'.%s Only return the converted backstory, nothing else.\n\nOriginal: %s",
		cfg.Name, pronounInst, cfg.Backstory)

	res, err := o.LLMClient.Invoke(ctx, llm.ChatRequest{
		Model:           model,
		BaseURL:         baseURL,
		APIKey:          apiKey,
		Messages:        []llm.Message{{Role: llm.RoleUser, Content: prompt}},
		Temperature:     0,
		ReasoningEffort: cfg.ReasoningEffort,
	})
	if err != nil {
		return "", err
	}
	translated := strings.TrimSpace(res.Content)
	if translated == "" {
		return "", errors.New("model returned an empty response during backstory verification")
	}
	return translated, nil
}

func (o *Orchestrator) translateTeamBackstories(ctx context.Context, host config.AgentConfig, hooks react.Hooks) {
	o.backstoryLock.Lock()
	defer o.backstoryLock.Unlock()

	allAgents := o.Agents.AllAgents()
	cache := o.Agents.LoadTranslatedBackstories()
	model, baseURL, apiKey := o.LLMClient.ResolveEndpoint(host)
	if apiKey == "" {
		return
	}

	updated := false
	for _, a := range allAgents {
		if ctx.Err() != nil {
			return
		}
		if a.Name == host.Name {
			continue
		}
		if entry, ok := cache[a.Name]; ok && entry.Original == a.Backstory && entry.Translated != "" {
			continue
		}
		logTo(hooks, i18n.T("system", "System"), i18n.Tf("log_translating_backstory", "Translating backstory for %s to 3rd person...", a.Name))
		pronounInst := " Use gender-neutral pronouns (they/them) when referring to this agent."
		if a.Pronouns != "" && a.Pronouns != "neither" {
			pronounInst = fmt.Sprintf(" Use '%s' pronouns when referring to this agent.", a.Pronouns)
		}
		prompt := fmt.Sprintf("Convert the following AI agent backstory from 1st/2nd person to 3rd person. Start with '%s is...'.%s Only return the converted backstory, nothing else.\n\nOriginal: %s",
			a.Name, pronounInst, a.Backstory)

		res, err := llm.ResilientInvoke(ctx, o.LLMClient, o.Pacer, llm.ChatRequest{
			Model:       model,
			BaseURL:     baseURL,
			APIKey:      apiKey,
			Messages:    []llm.Message{{Role: llm.RoleUser, Content: prompt}},
			Temperature: 0,
		}, func(m string) { logTo(hooks, "System", m) })
		if err != nil {
			logTo(hooks, i18n.T("system", "System"), i18n.Tf("log_translation_failed", "Translation failed for %s: %v", a.Name, err))
			continue
		}
		if translated := strings.TrimSpace(res.Content); translated != "" {
			cache[a.Name] = session.BackstoryCacheEntry{
				Original:   a.Backstory,
				Translated: translated,
			}
			updated = true
		}
	}
	if updated && ctx.Err() == nil {
		_ = o.Agents.SaveTranslatedBackstories(cache)
	}
}

func (o *Orchestrator) ForceUpdateAllBackstories(ctx context.Context) {
	o.log(i18n.T("system", "System"), i18n.T("log_force_updating_backstories", "Force updating backstories for all agents..."))
	o.backstoryLock.Lock()
	defer o.backstoryLock.Unlock()

	host := o.ActiveAgent()
	model, baseURL, apiKey := o.LLMClient.ResolveEndpoint(host)
	if apiKey == "" {
		o.log(i18n.T("system", "System"), i18n.T("log_no_api_key_backstories", "No API key available to translate backstories."))
		return
	}
	cache := o.Agents.LoadTranslatedBackstories()
	updated := false
	for _, a := range o.Agents.AllAgents() {
		o.log(i18n.T("system", "System"), i18n.Tf("log_translating_backstory", "Translating backstory for %s to 3rd person...", a.Name))
		pronounInst := " Use gender-neutral pronouns (they/them) when referring to this agent."
		if a.Pronouns != "" && a.Pronouns != "neither" {
			pronounInst = fmt.Sprintf(" Use '%s' pronouns when referring to this agent.", a.Pronouns)
		}
		prompt := fmt.Sprintf("Convert the following AI agent backstory from 1st/2nd person to 3rd person. Start with '%s is...'.%s Only return the converted backstory, nothing else.\n\nOriginal: %s",
			a.Name, pronounInst, a.Backstory)
		res, err := llm.ResilientInvoke(ctx, o.LLMClient, o.Pacer, llm.ChatRequest{
			Model:       model,
			BaseURL:     baseURL,
			APIKey:      apiKey,
			Messages:    []llm.Message{{Role: llm.RoleUser, Content: prompt}},
			Temperature: 0,
		}, func(m string) { o.log("System", m) })
		if err != nil {
			o.log(i18n.T("system", "System"), i18n.Tf("log_translation_failed", "Translation failed for %s: %v", a.Name, err))
			continue
		}
		if translated := strings.TrimSpace(res.Content); translated != "" {
			cache[a.Name] = session.BackstoryCacheEntry{
				Original:   a.Backstory,
				Translated: translated,
			}
			updated = true
		}
	}
	if updated {
		_ = o.Agents.SaveTranslatedBackstories(cache)
	}
	o.log(i18n.T("system", "System"), i18n.T("log_all_backstories_updated", "All agent backstories have been translated and updated."))
}

func (o *Orchestrator) triggerBackgroundNaming(ctx context.Context, sm *session.SessionManager, hooks react.Hooks, agent config.AgentConfig, userPrompt, agentResponse string) {
	defer worker.Recover(nil)
	if !sm.IsCurrent() || ctx.Err() != nil {
		return
	}
	sessID := sm.CurrentSessionID()
	nameMap := sm.GetSessionNameMap()
	if _, exists := nameMap[sessID]; exists {
		return
	}
	model, baseURL, apiKey := o.LLMClient.ResolveEndpoint(agent)
	if apiKey == "" {
		return
	}
	uSnippet := userPrompt
	if len(uSnippet) > 200 {
		uSnippet = uSnippet[:200]
	}
	aSnippet := agentResponse
	if len(aSnippet) > 200 {
		aSnippet = aSnippet[:200]
	}
	namingPrompt := fmt.Sprintf(
		"Based on the following first user query and agent response of a session, generate a short, descriptive name (3-5 words max, no quotes, no file extensions, plain text) for this session.\n\nUser: %s\nAgent: %s",
		uSnippet, aSnippet,
	)

	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	res, err := o.LLMClient.Invoke(ctx, llm.ChatRequest{
		Model:           model,
		BaseURL:         baseURL,
		APIKey:          apiKey,
		Messages:        []llm.Message{{Role: llm.RoleUser, Content: namingPrompt}},
		Temperature:     0,
		ReasoningEffort: agent.ReasoningEffort,
	})
	if err != nil {
		return
	}
	name := strings.Trim(strings.TrimSpace(res.Content), `"'`)
	if name != "" {
		err := sm.WhileCurrent(func() error {
			nameMap := sm.GetSessionNameMap()
			nameMap[sessID] = name
			return sm.SaveSessionNameMap(nameMap)
		})
		if err != nil {
			return
		}
		logTo(hooks, i18n.T("system", "System"), i18n.Tf("log_session_named", "Session Named: %s", name))
	}
}

func (o *Orchestrator) sessionGitCommitTimes() map[string]int64 {
	times := map[string]int64{}
	teamDir := o.Paths.TeamDir()
	if _, err := os.Stat(filepath.Join(teamDir, ".git")); err != nil {
		return times
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "log", "--format=COMMIT:%ct", "--name-only", "--", "sessions", "nomem_sessions")
	cmd.Dir = teamDir
	out, err := cmd.Output()
	if err != nil {
		return times
	}
	var curTS int64
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "COMMIT:") {
			if ts, pErr := strconv.ParseInt(strings.TrimPrefix(line, "COMMIT:"), 10, 64); pErr == nil {
				curTS = ts
			} else {
				curTS = 0
			}
		} else if line != "" && curTS > 0 {
			absP := filepath.Clean(filepath.Join(teamDir, filepath.FromSlash(line)))
			if _, exists := times[absP]; !exists {
				times[absP] = curTS
			}
		}
	}
	return times
}

func sessionFileTime(fp string, gitTimes map[string]int64) int64 {
	clean := filepath.Clean(fp)
	if ts, ok := gitTimes[clean]; ok && ts > 0 {
		return ts * 1_000_000
	}
	base := strings.TrimSuffix(filepath.Base(fp), ".json")
	for _, p := range strings.Split(base, "_") {
		if len(p) >= 9 {
			if ts, err := strconv.ParseInt(p, 10, 64); err == nil {
				if len(p) < 15 {
					return ts * 1_000_000
				}
				return ts
			}
		}
	}
	if info, err := os.Stat(fp); err == nil {
		return info.ModTime().UnixMicro()
	}
	return 0
}

// ResumeLast loads the Nth most recent past session (1 = most recent).
func (o *Orchestrator) ResumeLast(offset int) error {
	if offset <= 0 {
		return nil
	}
	currSessID := o.Sessions.CurrentSessionID()
	sessionsMap := map[string][]string{}
	for _, dir := range []string{o.Paths.SessionsDir(), o.Paths.NoMemSessionsDir()} {
		matches, _ := filepath.Glob(filepath.Join(dir, "*.json"))
		for _, f := range matches {
			base := strings.TrimSuffix(filepath.Base(f), ".json")
			parts := strings.Split(base, "_")
			var sessID string
			if len(parts) >= 3 && parts[1] == "nomem" {
				sessID = strings.Join(parts[:3], "_")
			} else if len(parts) >= 2 {
				sessID = strings.Join(parts[:2], "_")
			} else {
				continue
			}
			if sessID == "" || sessID == currSessID {
				continue
			}
			sessionsMap[sessID] = append(sessionsMap[sessID], f)
		}
	}
	if len(sessionsMap) == 0 {
		return errors.New("no past chat sessions found to resume")
	}

	gitTimes := o.sessionGitCommitTimes()
	type sessOrder struct {
		id      string
		maxTime int64
	}
	sorted := make([]sessOrder, 0, len(sessionsMap))
	for sid, files := range sessionsMap {
		var best int64
		for _, f := range files {
			if ft := sessionFileTime(f, gitTimes); ft > best {
				best = ft
			}
		}
		sorted = append(sorted, sessOrder{id: sid, maxTime: best})
	}
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].maxTime != sorted[j].maxTime {
			return sorted[i].maxTime > sorted[j].maxTime
		}
		return sorted[i].id > sorted[j].id
	})

	idx := offset - 1
	if idx < 0 || idx >= len(sorted) {
		return fmt.Errorf("cannot resume session -r %d: only %d past session(s) found", offset, len(sorted))
	}

	targetFiles := append([]string(nil), sessionsMap[sorted[idx].id]...)
	sort.Strings(targetFiles)
	targetFile := targetFiles[0]
	activeName := strings.ToLower(strings.TrimSpace(o.ActiveAgent().Name))
	activeSafe := config.SafeAgentName(activeName)
	for _, f := range targetFiles {
		b := strings.ToLower(filepath.Base(f))
		if (activeName != "" && strings.Contains(b, activeName)) || (activeSafe != "" && strings.Contains(b, activeSafe)) {
			targetFile = f
			break
		}
	}
	return o.LoadChatFile(targetFile)
}

// LoadChatFile restores a saved session JSON file and all peer agent files sharing its session ID.
func (o *Orchestrator) LoadChatFile(fp string) error {
	rawInfo, err := os.Stat(fp)
	if err != nil || rawInfo.IsDir() {
		return fmt.Errorf("session file not found: %s", fp)
	}
	base := strings.TrimSuffix(filepath.Base(fp), ".json")
	parts := strings.Split(base, "_")
	if len(parts) < 2 {
		return fmt.Errorf("invalid session filename: %s", fp)
	}
	var sessID, ownerRaw string
	if len(parts) >= 4 && parts[1] == "nomem" {
		sessID = strings.Join(parts[:3], "_")
		ownerRaw = strings.Join(parts[3:], "_")
	} else {
		sessID = strings.Join(parts[:2], "_")
		if len(parts) >= 3 {
			ownerRaw = strings.Join(parts[2:], "_")
		} else {
			ownerRaw = parts[len(parts)-1]
		}
	}

	ownerName := strings.ReplaceAll(ownerRaw, "_", " ")
	if a, ok := o.Agents.GetAgent(ownerRaw); ok {
		ownerName = a.Name
	} else if a, ok := o.Agents.GetAgent(ownerName); ok {
		ownerName = a.Name
	}

	o.chatLock.Lock()
	defer o.chatLock.Unlock()
	o.abort(true, true)
	loaded := map[string][]session.HistoryMessage{}
	var matching []string
	for _, dir := range []string{o.Paths.SessionsDir(), o.Paths.NoMemSessionsDir()} {
		matches, _ := filepath.Glob(filepath.Join(dir, sessID+"_*.json"))
		matching = append(matching, matches...)
	}
	if len(matching) == 0 {
		matching = []string{fp}
	}

	for _, sf := range matching {
		sfBase := strings.TrimSuffix(filepath.Base(sf), ".json")
		sfParts := strings.Split(sfBase, "_")
		sfOwnerRaw := sfParts[len(sfParts)-1]
		if len(sfParts) >= 4 && sfParts[1] == "nomem" {
			sfOwnerRaw = strings.Join(sfParts[3:], "_")
		} else if len(sfParts) >= 3 {
			sfOwnerRaw = strings.Join(sfParts[2:], "_")
		}
		sfName := strings.ReplaceAll(sfOwnerRaw, "_", " ")
		if a, ok := o.Agents.GetAgent(sfOwnerRaw); ok {
			sfName = a.Name
		} else if a, ok := o.Agents.GetAgent(sfName); ok {
			sfName = a.Name
		}

		if raw, err := os.ReadFile(sf); err == nil {
			var hist []session.HistoryMessage
			if json.Unmarshal(raw, &hist) == nil {
				loaded[sfName] = hist
			}
		}
	}

	if err := o.DB.DeleteSessionCheckpoints(sessID); err != nil {
		return err
	}
	o.Sessions.SetCurrentSession(sessID, loaded)
	if _, ok := loaded[ownerName]; !ok {
		for k := range loaded {
			ownerName = k
			break
		}
	}
	o.SelectAgent(ownerName)
	o.log(i18n.T("system", "System"), i18n.Tf("log_restored_session", "Restored Session: %s (agent: %s)", sessID, ownerName))
	return nil
}

func (o *Orchestrator) alertFn() func(string) {
	return func(alert string) { o.log("SECURITY", alert) }
}

func (o *Orchestrator) meshPollLoop(stop <-chan struct{}) {
	defer worker.Recover(nil)

	for {
		interval := config.LoadGlobalSettings().MeshPollInterval
		if interval < 10.0 {
			interval = 60.0
		}
		t := time.NewTimer(time.Duration(interval * float64(time.Second)))
		select {
		case <-stop:
			t.Stop()
			return
		case <-t.C:
		}
		o.CheckMeshInbox()
	}
}

func (o *Orchestrator) CheckMeshInbox() {
	o.meshInboxLock.Lock()
	defer o.meshInboxLock.Unlock()
	_, supportsBackground := o.Hooks.(backgroundChatObserver)
	if !supportsBackground && o.IsBusy() {
		return
	}
	inbox := o.Paths.Snapshot()
	disp, err := mesh.PollInbox(inbox, o.Keystore, "", o.alertFn())
	if err != nil {
		o.log(i18n.T("mesh", "Mesh"), i18n.Tf("log_relay_verify_failed", "Relay verification failed: %v", err))
		return
	}
	if disp == nil {
		return
	}
	waitSec := config.LoadGlobalSettings().MeshDispatchWaitSeconds
	if waitSec < 10 {
		waitSec = 300
	}
	prompt := fmt.Sprintf("[Dispatch from Team %s]: %s\n\nNote: To send a response back to Team %s, use send_team_dispatch(target_team='%s', instruction='...').\nNote: You are responding on behalf of your team.",
		disp.SenderTeam, disp.Instruction, disp.SenderTeam, disp.SenderTeam)
	if len(disp.Attachments) > 0 {
		prompt += "\n\nAttached Files (Pre-staged locally):\n" + strings.Join(disp.Attachments, "\n")
	}
	approve := func(ctx context.Context, hooks react.Hooks) bool {
		ctx, cancel := context.WithTimeout(ctx, time.Duration(waitSec)*time.Second)
		defer cancel()
		accepted := hooks == nil || hooks.ConfirmTeamDispatch(ctx, disp.SenderTeam, disp.Instruction, disp.Attachments)
		if !accepted || (supportsBackground && ctx.Err() != nil) {
			logTo(hooks, i18n.T("mesh", "Mesh"), i18n.Tf("log_dismissed_dispatch", "Dismissed dispatch from Team '%s'. Staged files preserved in .inbox_artifacts/%s", disp.SenderTeam, disp.MsgID))
			return false
		}
		return true
	}
	title := i18n.Tf("background_chat_dispatch", "Dispatch from %s", disp.SenderTeam)
	o.startBackgroundChat(inbox.TeamDir(), title, prompt, backgroundChatKey{senderTeam: disp.SenderTeam}, nil, disp.SenderFingerprint, approve, nil)
}

func (o *Orchestrator) SwitchTeam(teamDir, displayName string) error {
	return o.switchTeam(teamDir, displayName, false)
}

func (o *Orchestrator) CreateTeam(teamDir, displayName string) error {
	return o.switchTeam(teamDir, displayName, true)
}

func (o *Orchestrator) switchTeam(teamDir, displayName string, create bool) error {
	o.chatLock.Lock()
	defer o.chatLock.Unlock()
	absDir := config.ExpandPath(teamDir)
	gs := config.LoadGlobalSettings()
	dName := strings.TrimSpace(displayName)
	if dName == "" {
		dName = strings.TrimLeft(filepath.Base(absDir), ".")
		if dName == "" {
			dName = "Default"
		}
	}
	source := ""
	unchanged := false
	if !create {
		source = absDir
		for _, team := range gs.RegisteredTeams {
			if config.ExpandPath(team.Path) == absDir {
				unchanged = displayName == "" || team.Name == dName
				break
			}
		}
	}
	if !unchanged && config.TeamConflict(gs.RegisteredTeams, dName, absDir, source) {
		return errors.New(i18n.T("team_name_conflict", "A team already uses this name or workspace. Choose a different name or folder."))
	}
	o.stopBackgroundChats()
	o.abort(true, true)
	o.stopTeamGit()
	o.startTeamGit()
	if err := o.DB.Reconnect(config.TeamDBPath(absDir), func() error {
		if o.Memory == nil {
			return nil
		}
		return o.Memory.Reconnect(filepath.Join(absDir, "episodic_memory.db"))
	}); err != nil {
		return err
	}
	o.Paths.SetTeamDir(absDir)
	o.initTeamGit()

	gs = config.LoadGlobalSettings()
	gs.ActiveTeamDir = absDir
	found := false
	for i := range gs.RegisteredTeams {
		if config.ExpandPath(gs.RegisteredTeams[i].Path) == absDir {
			if displayName != "" {
				gs.RegisteredTeams[i].Name = dName
			}
			found = true
			break
		}
	}
	if !found {
		gs.RegisteredTeams = append(gs.RegisteredTeams, config.TeamEntry{Name: dName, Path: absDir})
	}
	_ = config.SaveGlobalSettings(gs)
	if displayName != "" {
		ts := o.Paths.LoadTeamSettings()
		ts.TeamName = dName
		_ = o.Paths.SaveTeamSettings(ts)
	}

	o.Agents.LoadAgents()
	o.Sessions.ClearAllContexts(false)
	go o.Sessions.SyncAllSessions()

	o.selectDefaultAgent()

	go func() {
		defer worker.Recover(nil)
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		_ = o.InitMCP(ctx, true)
		_ = mesh.AutoPublishManifest(o.Paths, o.Keystore, absDir, o.alertFn())
	}()

	o.log(i18n.T("system", "System"), i18n.Tf("log_switched_team", "Switched active team to '%s' (%s)", o.Paths.TeamName(), absDir))
	return nil
}

func (o *Orchestrator) RollbackTeam(stepsOrTarget string) (string, error) {
	o.chatLock.Lock()
	defer o.chatLock.Unlock()
	o.abort(true, true)
	o.stopTeamGit()
	o.startTeamGit()
	target, err := teamgit.Rollback(o.Paths, o.Keystore, o.DB, stepsOrTarget, o.alertFn())
	if err != nil {
		return "", err
	}
	o.Agents.LoadAgents()
	o.Sessions.ClearAllContexts(false)
	go o.Sessions.SyncAllSessions()
	o.selectDefaultAgent()
	o.log(i18n.T("system", "System"), i18n.Tf("log_rolled_back_team", "Rolled back team repository to %s.", target))
	return target, nil
}

func (o *Orchestrator) ConsolidateMemories() error {
	agent := o.ActiveAgent()
	if _, _, key := o.LLMClient.ResolveEndpoint(agent); key == "" {
		return errors.New("cannot consolidate memories: API key is missing for active agent")
	}
	if o.IsBusy() {
		return errors.New("consolidation refused: an agent task is currently running")
	}
	activeNames := o.Sessions.ActiveAgentNames()
	if len(activeNames) > 1 {
		return fmt.Errorf("consolidation refused: multiple agents (%s) are active in this session; start a fresh session (Ctrl+K) first", strings.Join(activeNames, ", "))
	}

	prompt := `Please review your core memorylets (only the MEMORY section).
1) Consolidate and combine related memorylets in the MEMORY section into single summarized entries.
2) Prune/delete any out-of-date or obsolete or expired memorylets using the update_core_memory tool with section='MEMORY'.
3) For example factual data that is now no longer valid should be pruned completely.
4) Ensure no important facts are lost while removing redundancy and outdated information.
5) Ensure that unrelated ideas are separate memorylets. If you find any memorylets clumping unrelated facts together, split them into separate memorylets IMMEDIATELY.
6) In case of conflicting or contradictory memories, keep the later version (greater ID) and prune/delete the older version.
STRICT CONSTRAINTS:
- DO NOT mention or invoke other agents (no @mentions).
` + func() string {
		if agent.EnableEmotions {
			return "- Also review your enduring sentiments (likes, dislikes, bonds, cherished moments) and active desires using update_inner_life: preserve high-salience cherished moments and genuine bonds while letting obsolete minor irritations heal or resolve.\n- DO NOT edit JSON files directly. Use update_core_memory and update_inner_life ONLY."
		}
		return "- DO NOT edit JSON files directly. Use update_core_memory ONLY."
	}() + `
- When finished, provide a concise summary of changes made.`

	o.log(i18n.T("system", "System"), i18n.Tf("log_starting_consolidation", "Starting memory consolidation for %s...", agent.Name))
	allAgents := o.Agents.AllAgents()
	o.Sessions.InitAgentSession(agent, allAgents)
	return o.SubmitPrompt("[Memory Consolidation Task]\n" + prompt)
}
