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

package tools

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	gopty "github.com/aymanbagabas/go-pty"
	"github.com/charmbracelet/x/ansi"
	"github.com/rock-lab/fedlite/internal/debuglog"
	"github.com/rock-lab/fedlite/internal/i18n"
)

// TerminalPromptCallback handles a prompt explicitly deferred to the user by the agent via ask_user=true.
// action must be "send" (write input to PTY), "delegate" (user handed prompt back to agent), or "abort".
type TerminalPromptCallback func(sessionID, command, promptTail string, isSecret bool) (action string, input string)

var (
	passPromptRe     = regexp.MustCompile(`(?i)(?:password|passphrase|pin\s*:|verification code|one-time|otp\b|sudo\]|\[sudo\])`)
	promptKeywordRe  = regexp.MustCompile(`(?i)(?:enter|input|select|choose|confirm|proceed|continue|overwrite|replace|delete|install|username|login|token|secret|key|y/n|yes/no|press enter|press return|hit enter|any key)`)
	choicePromptRe   = regexp.MustCompile(`(?i)(?:\[[yn]/[yn]\]|\([yn]/[yn]\)|\[yes/no\]|\(yes/no\))\s*:?\s*$`)
	replTailPromptRe = regexp.MustCompile(`(?:>>>|\.{3}|[?$#%])\s*$`)

	termMgr = &terminalManager{
		sessions: map[string]*terminalSession{},
	}
)

type terminalManager struct {
	mu       sync.Mutex
	seq      atomic.Int64
	sessions map[string]*terminalSession
}

type terminalSession struct {
	owner           TerminalOwner
	background      bool
	outputVersion   uint64
	promptVersion   uint64
	actionMu        sync.Mutex
	gitBefore       *terminalGitState
	gitReportOnce   sync.Once
	id              string
	command         string
	pty             gopty.Pty
	cmd             *gopty.Cmd
	mu              sync.Mutex
	capture         terminalCapture
	readOffset      int64
	inputOffset     int64
	lastOutputAt    time.Time
	secrets         []string
	exited          bool
	exitErr         error
	closed          bool
	stopped         bool
	lastWasPassword bool
	closeOnce       sync.Once
	notifyCh        chan struct{}
	procDone        chan struct{}
	readerDone      chan struct{}
}

// TerminalOwner is supplied by the harness, never by tool arguments.
type TerminalOwner struct{ Team, Conversation, Agent, Worker string }
type terminalOwnerKey struct{}
type terminalAuthorizeKey struct{}

func WithTerminalAuthorization(ctx context.Context, authorize func() bool) context.Context {
	return context.WithValue(ctx, terminalAuthorizeKey{}, authorize)
}

func terminalAuthorized(ctx context.Context) bool {
	authorize, _ := ctx.Value(terminalAuthorizeKey{}).(func() bool)
	return ctx.Err() == nil && (authorize == nil || authorize())
}

func WithTerminalOwner(ctx context.Context, owner TerminalOwner) context.Context {
	return context.WithValue(ctx, terminalOwnerKey{}, owner)
}

func TerminalOwnerFrom(ctx context.Context) TerminalOwner {
	owner, _ := ctx.Value(terminalOwnerKey{}).(TerminalOwner)
	return owner
}

// HasActiveTerminalSessions excludes completed background jobs whose log
// output is retained. Foreground sessions still count until collected or stopped.
func HasActiveTerminalSessions() bool {
	termMgr.mu.Lock()
	defer termMgr.mu.Unlock()
	for _, s := range termMgr.sessions {
		if !s.background {
			return true
		}
		s.mu.Lock()
		active := !s.exited && !s.closed
		s.mu.Unlock()
		if active {
			return true
		}
	}
	return false
}

// ActiveBackgroundTerminalIDs lists live background commands owned by the team.
func ActiveBackgroundTerminalIDs(team string) []string {
	if team == "" {
		return nil
	}
	termMgr.mu.Lock()
	defer termMgr.mu.Unlock()
	var ids []string
	for id, s := range termMgr.sessions {
		if !s.background || s.owner.Team != team {
			continue
		}
		s.mu.Lock()
		if !s.exited && !s.closed {
			ids = append(ids, id)
		}
		s.mu.Unlock()
	}
	return ids
}

func CloseAllTerminalSessions() { closeTerminalSessions(func(*terminalSession) bool { return true }) }
func CloseForegroundTerminalSessions() {
	closeTerminalSessions(func(s *terminalSession) bool { return !s.background })
}
func CloseWorkerTerminals(owner TerminalOwner) {
	closeTerminalSessions(func(s *terminalSession) bool { return !s.background && s.owner == owner })
}

func closeTerminalSessions(match func(*terminalSession) bool) {
	termMgr.mu.Lock()
	var list []*terminalSession
	for _, s := range termMgr.sessions {
		if match(s) {
			list = append(list, s)
		}
	}
	termMgr.mu.Unlock()
	for _, s := range list {
		s.terminate()
	}
}

func (s *terminalSession) unregister() {
	termMgr.mu.Lock()
	defer termMgr.mu.Unlock()
	delete(termMgr.sessions, s.id)
}

func cleanTerminalBytes(raw []byte) string {
	s := strings.ToValidUTF8(ansi.Strip(string(raw)), "")
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t' {
			return -1
		}
		return r
	}, s)
	s = strings.ReplaceAll(s, "\r\n", "\n")
	lines := strings.Split(s, "\n")
	for i, ln := range lines {
		if idx := strings.LastIndex(ln, "\r"); idx != -1 {
			lines[i] = ln[idx+1:]
		}
	}
	return strings.Join(lines, "\n")
}

func tailLines(s string, maxLines int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) > maxLines {
		lines = lines[len(lines)-maxLines:]
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

func lastNonEmptyLine(s string) string {
	lines := strings.Split(s, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		t := strings.TrimSpace(lines[i])
		if t != "" {
			return t
		}
	}
	return ""
}

func isPasswordPromptText(cleaned string) bool {
	last := lastNonEmptyLine(cleaned)
	if last == "" {
		return false
	}
	return passPromptRe.MatchString(last) && (strings.HasSuffix(last, ":") || strings.HasSuffix(last, "?") || strings.Contains(strings.ToLower(last), "password") || strings.Contains(strings.ToLower(last), "passphrase"))
}

func classifyPromptWait(cleaned string, silentFallback time.Duration) (kind string, isSecret bool, neededIdle time.Duration) {
	last := lastNonEmptyLine(cleaned)
	if last == "" {
		return "long-running / silent", false, silentFallback
	}
	if isPasswordPromptText(cleaned) {
		return "password/secret prompt (use ask_user=true, is_secret=true)", true, 350 * time.Millisecond
	}
	if choicePromptRe.MatchString(last) || strings.HasSuffix(last, "?") {
		return "interactive prompt", false, 550 * time.Millisecond
	}
	if promptKeywordRe.MatchString(last) && (strings.HasSuffix(last, ":") || strings.HasSuffix(last, "]") || strings.HasSuffix(last, ">") || strings.Contains(strings.ToLower(last), "enter")) {
		return "interactive prompt", false, 600 * time.Millisecond
	}
	if strings.HasSuffix(last, ":") || replTailPromptRe.MatchString(last) {
		return "interactive prompt", false, 900 * time.Millisecond
	}
	if !strings.HasSuffix(cleaned, "\n") || promptKeywordRe.MatchString(last) {
		return "interactive prompt", false, 1100 * time.Millisecond
	}
	return "long-running / silent", false, silentFallback
}

func startTerminalSession(ctx context.Context, workspaceDir, teamDir, command string, before *terminalGitState, background bool) (*terminalSession, error) {
	owner := TerminalOwnerFrom(ctx)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !terminalAuthorized(ctx) {
		return nil, fmt.Errorf("%s", i18n.T("terminal_permission_changed", "Error: Terminal permission changed or the action was cancelled."))
	}
	termMgr.mu.Lock()
	defer termMgr.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	p, err := gopty.New()
	if err != nil {
		return nil, err
	}
	_ = p.Resize(120, 36)
	cmd, err := startTerminalShell(p, command, workspaceDir, buildTerminalEnv(teamDir))
	if err != nil {
		_ = p.Close()
		return nil, err
	}
	if unix, ok := p.(gopty.UnixPty); ok {
		_ = unix.Slave().Close()
	}
	id := fmt.Sprintf("term_%d", termMgr.seq.Add(1))
	sess := &terminalSession{
		id: id, owner: owner, background: background, gitBefore: before, command: command,
		pty: p, cmd: cmd, lastOutputAt: time.Now(),
		notifyCh: make(chan struct{}, 1), procDone: make(chan struct{}), readerDone: make(chan struct{}),
	}
	termMgr.sessions[id] = sess
	if !background {
		sess.actionMu.Lock()
	}
	go sess.readLoop()
	go sess.waitLoop()
	return sess, nil
}

func (s *terminalSession) signalOutput() {
	select {
	case s.notifyCh <- struct{}{}:
	default:
	}
}

func (s *terminalSession) readLoop() {
	defer close(s.readerDone)
	defer debuglog.RecoverWorker("pty.readLoop:" + s.id)
	defer func() {
		s.mu.Lock()
		s.capture.ingest(nil, true)
		s.mu.Unlock()
	}()
	buf := make([]byte, 4096)
	for {
		n, err := s.pty.Read(buf)
		if n > 0 {
			s.mu.Lock()
			s.capture.ingest(buf[:n], false)
			s.outputVersion++
			s.lastOutputAt = time.Now()
			s.mu.Unlock()
			s.signalOutput()
		}
		if err != nil {
			return
		}
	}
}

func (s *terminalSession) closePtyOnce() {
	s.closeOnce.Do(func() {
		_ = s.pty.Close()
	})
}

func (s *terminalSession) waitLoop() {
	defer close(s.procDone)
	defer s.closePtyOnce()
	defer debuglog.RecoverWorker("pty.waitLoop:" + s.id)
	err := s.cmd.Wait()
	s.mu.Lock()
	s.exited = true
	s.exitErr = err
	s.mu.Unlock()

	select {
	case <-s.readerDone:
	case <-time.After(250 * time.Millisecond):
		go s.closePtyOnce()
		select {
		case <-s.readerDone:
		case <-time.After(150 * time.Millisecond):
		}
	}
	s.signalOutput()
}

func (s *terminalSession) scrubSecrets(text string) string {
	s.mu.Lock()
	secrets := append([]string(nil), s.secrets...)
	s.mu.Unlock()
	out := text
	for _, sec := range secrets {
		if sec != "" {
			out = strings.ReplaceAll(out, sec, "[REDACTED]")
		}
	}
	return out
}

func (s *terminalSession) unreadCleaned() (cleaned string, snapshotLen int64, lastOut time.Time, exited bool, exitErr error) {
	s.mu.Lock()
	excerpt := s.capture.excerptFrom(s.readOffset)
	snapshotLen = s.capture.length
	lastOut = s.lastOutputAt
	exited = s.exited
	exitErr = s.exitErr
	s.mu.Unlock()

	cleaned = s.scrubSecrets(excerpt.text())
	return cleaned, snapshotLen, lastOut, exited, exitErr
}

func (s *terminalSession) markRead(offset int64) {
	s.mu.Lock()
	if offset > s.readOffset {
		s.readOffset = offset
	}
	s.mu.Unlock()
}

var errTerminalSecretPrompt = errors.New("terminal input requires masked entry")

func (s *terminalSession) requiresSecretLocked() bool {
	if s.lastWasPassword {
		return true
	}
	raw, _ := s.capture.recent(s.inputOffset, 4096)
	return isPasswordPromptText(cleanTerminalBytes(raw))
}

func (s *terminalSession) writeInput(data []byte, secret string, unmasked bool) error {
	s.mu.Lock()
	if s.closed || s.exited {
		s.mu.Unlock()
		return io.ErrClosedPipe
	}
	if unmasked && s.requiresSecretLocked() {
		s.mu.Unlock()
		return errTerminalSecretPrompt
	}
	if secret != "" {
		s.secrets = append(s.secrets, secret)
	}
	s.lastWasPassword = secret != "" && len(data) > 0 && data[len(data)-1] != '\n' && data[len(data)-1] != '\r'
	s.inputOffset = s.capture.length
	s.lastOutputAt = time.Now()
	s.mu.Unlock()
	_, err := s.pty.Write(data)
	return err
}

func (s *terminalSession) terminate() {
	s.stopProcess()
	s.unregister()
}

func (s *terminalSession) stopProcess() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		<-s.procDone
		return
	}
	s.closed = true
	s.stopped = !s.exited
	stop := s.stopped
	s.mu.Unlock()
	if stop {
		stopPTYProcess(s.pty, s.cmd)
	}
	go s.closePtyOnce()
	<-s.procDone
}

func (s *terminalSession) finish() {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	go s.closePtyOnce()
	s.unregister()
}

const DefaultTerminalTimeoutSeconds = 600

// runUntilPausedOrExit runs until the process exits or stalls/prompts, ALWAYS returning control to the agent (no user popup).
func (s *terminalSession) runUntilPausedOrExit(ctx context.Context, logFn func(string), silentFallback time.Duration) string {
	if silentFallback <= 0 {
		silentFallback = DefaultTerminalTimeoutSeconds * time.Second
	}
	startWait := time.Now()
	lastLoggedOffset := s.readOffset
	lastWaitEmit := time.Time{}
	emitWaitCountdown := func(d time.Duration) {
		if logFn == nil {
			return
		}
		if !lastWaitEmit.IsZero() && time.Since(lastWaitEmit) < 900*time.Millisecond {
			return
		}
		secs := int(d.Seconds() + 0.5)
		if secs < 1 {
			secs = 1
		}
		lastWaitEmit = time.Now()
		logFn(fmt.Sprintf("[TERM_WAIT] %d", secs))
	}
	emitWaitCountdown(silentFallback)
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()

	var lastLogEmit time.Time
	flushLogs := func(force bool) {
		if logFn == nil || (!force && time.Since(lastLogEmit) < 100*time.Millisecond) {
			return
		}
		s.mu.Lock()
		delta, offset := s.capture.recent(lastLoggedOffset, terminalLiveBytes)
		s.mu.Unlock()

		if offset > lastLoggedOffset {
			// Begin at the next complete line after a clipped live prefix.
			if first := bytes.IndexByte(delta, '\n'); first >= 0 {
				delta = delta[first+1:]
				offset += int64(first + 1)
			}
			lastLoggedOffset = offset
		}
		if len(delta) == 0 {
			return
		}
		lastNL := bytes.LastIndexByte(delta, '\n')
		if lastNL == -1 {
			return
		}
		chunk := s.scrubSecrets(cleanTerminalBytes(delta[:lastNL+1]))
		lastLoggedOffset = offset + int64(lastNL+1)
		clean := b64JunkRe.ReplaceAllString(tailLines(chunk, 10), "<base64_chunk_omitted>")
		if clean != "" {
			lastLogEmit = time.Now()
			logFn(clean)
		}
	}

	for {
		select {
		case <-ctx.Done():
			if !s.background {
				s.terminate()
			}
			return i18n.T("terminal_operation_cancelled", "Terminal operation cancelled.")

		case <-s.procDone:
			flushLogs(true)
			out, snapLen, _, _, exitErr := s.unreadCleaned()
			s.markRead(snapLen)
			if logFn != nil {
				if tail := tailLines(out[max(0, len(out)-terminalLiveBytes):], 2); tail != "" && !strings.HasSuffix(out, "\n") {
					logFn(strings.ToValidUTF8(tail, ""))
				}
			}
			return s.completedOutput(out, exitErr)

		case <-s.notifyCh:
			flushLogs(false)
			emitWaitCountdown(silentFallback)

		case <-ticker.C:
			flushLogs(false)
			s.mu.Lock()
			raw, _ := s.capture.recent(s.readOffset, 4096)
			lastOut, exited := s.lastOutputAt, s.exited
			binary := s.capture.binary
			limited := binary || s.capture.tailStart() > max(s.readOffset, int64(len(s.capture.head)))
			s.mu.Unlock()
			if exited {
				continue
			}
			refTime := lastOut
			if startWait.After(refTime) {
				refTime = startWait
			}
			idle := time.Since(refTime)

			kind, isSecret, neededIdle := classifyPromptWait(cleanTerminalBytes(raw), silentFallback)
			if idle < neededIdle {
				waitBudget := silentFallback
				if binary {
					waitBudget = min(waitBudget, 2*time.Second)
				}
				if !limited || time.Since(startWait) < waitBudget {
					continue
				}
				kind, isSecret = i18n.T("terminal_output_still_running", "Command is still running after its output reached the capture limit."), false
			}

			out, snapLen, _, _, _ := s.unreadCleaned()
			s.mu.Lock()
			s.lastWasPassword = s.lastWasPassword || isSecret
			isSecret = s.requiresSecretLocked()
			if s.background && snapLen == s.capture.length {
				s.promptVersion = s.outputVersion
			}
			s.mu.Unlock()
			s.markRead(snapLen)
			tool := "resume_terminal_command"
			idKey := "session_id"
			if s.background {
				tool, idKey = "resume_background_terminal", "job_id"
			}
			secNote := ""
			if isSecret {
				secNote = i18n.Tf("terminal_paused_secret", "\nSECURITY: This looks like a password/secret prompt. Use %s(%s=%q, ask_user=true, is_secret=true) for masked entry.", tool, idKey, s.id)
			}
			return i18n.Tf("terminal_paused_result",
				"[TERMINAL PAUSED — WAITING FOR INPUT OR CONTINUATION]\nSession ID: %s\nCommand: %s\nDetected State: %s\nIntermediate Output:\n%s%s\n\nCall %s with %s=%q and one action: input, wait_only, ask_user, send_eof, or terminate.",
				s.id, s.command, kind, strings.TrimRight(out, "\n"), secNote, tool, idKey, s.id)
		}
	}
}

func RunTerminalCommand(ctx context.Context, workspaceDir, teamDir, command string, logFn func(string)) string {
	return RunTerminalCommandWithTimeout(ctx, workspaceDir, teamDir, command, DefaultTerminalTimeoutSeconds*time.Second, logFn)
}

func RunTerminalCommandWithTimeout(ctx context.Context, workspaceDir, teamDir, command string, timeout time.Duration, logFn func(string), report ...func(string)) string {
	if timeout <= 0 {
		timeout = DefaultTerminalTimeoutSeconds * time.Second
	}
	// The tool call carries the command. Keep scripts out of the output log.
	var before *terminalGitState
	if len(report) > 0 && report[0] != nil {
		before = terminalGitBefore(ctx, workspaceDir)
	}
	sess, err := startTerminalSession(ctx, workspaceDir, teamDir, command, before, false)
	if err != nil {
		return fmt.Sprintf("Error: %v", err)
	}
	defer sess.actionMu.Unlock()
	defer sess.reportGitChanges(ctx, report)
	return sess.runUntilPausedOrExit(ctx, logFn, timeout)
}

type TerminalResumeOptions struct {
	Input, Prompt                                                  string
	AppendNewline, SendEOF, WaitOnly, AskUser, IsSecret, Terminate bool
	Timeout                                                        time.Duration
}

func ResumeTerminalCommand(
	ctx context.Context,
	sessionID string,
	input string,
	appendNewline, sendEOF, waitOnly, askUser bool,
	userPrompt string,
	isSecret, terminate bool,
	timeout time.Duration,
	logFn func(string),
	onPrompt TerminalPromptCallback,
	report ...func(string),
) string {
	return ResumeForegroundTerminal(ctx, sessionID, TerminalResumeOptions{
		Input: input, AppendNewline: appendNewline || askUser, SendEOF: sendEOF,
		WaitOnly: waitOnly, AskUser: askUser, Prompt: userPrompt, IsSecret: isSecret,
		Terminate: terminate, Timeout: timeout,
	}, logFn, onPrompt, report...)
}

func ResumeForegroundTerminal(ctx context.Context, id string, opts TerminalResumeOptions, logFn func(string), onPrompt TerminalPromptCallback, report ...func(string)) string {
	sid := strings.TrimSpace(id)
	termMgr.mu.Lock()
	s := termMgr.sessions[sid]
	termMgr.mu.Unlock()
	if s == nil || s.background || s.owner != TerminalOwnerFrom(ctx) {
		return fmt.Sprintf("Error: Terminal session '%s' not found or already exited.", sid)
	}
	return s.resume(ctx, opts, true, logFn, onPrompt, report...)
}

func (s *terminalSession) completedOutput(out string, exitErr error) string {
	s.mu.Lock()
	stopped := s.stopped
	s.mu.Unlock()
	if !s.background {
		s.finish()
	}
	if stopped {
		result := i18n.Tf("terminal_stopped", "Terminal session %s stopped.", s.id)
		if strings.TrimSpace(out) != "" {
			result += i18n.Tf("terminal_remaining_output", "\nRemaining output:\n%s", strings.TrimRight(out, "\n"))
		}
		return result
	}
	result := "OUTPUT:\n" + strings.TrimRight(out, "\n")
	if exitErr != nil {
		result += fmt.Sprintf("\nEXIT_ERROR: %v", exitErr)
	}
	return result
}

func (s *terminalSession) finishResume() string {
	<-s.procDone
	out, offset, _, _, err := s.unreadCleaned()
	s.markRead(offset)
	return s.completedOutput(out, err)
}

// Both terminal types use the same interactive actions. The background
// shortcuts return immediately after sending input.
func (s *terminalSession) resume(ctx context.Context, opts TerminalResumeOptions, wait bool, logFn func(string), onPrompt TerminalPromptCallback, report ...func(string)) string {
	if !opts.AskUser && (opts.IsSecret || opts.Prompt != "") {
		return i18n.T("terminal_resume_prompt_args", "Error: Set ask_user=true to supply prompt or is_secret.")
	}
	if !s.actionMu.TryLock() {
		if s.background {
			return i18n.T("background_job_busy", "Error: Another operation is already using this background job.")
		}
		return i18n.T("terminal_resume_busy", "Error: Another operation is already using this terminal.")
	}
	defer s.actionMu.Unlock()
	if !terminalAuthorized(ctx) {
		return i18n.T("terminal_permission_changed", "Error: Terminal permission changed or the action was cancelled.")
	}

	s.mu.Lock()
	closed, exited := s.closed, s.exited
	s.mu.Unlock()
	if closed && !s.background {
		return fmt.Sprintf("Error: Terminal session '%s' not found or already exited.", s.id)
	}
	defer s.reportGitChanges(ctx, report)

	if closed || exited {
		return s.finishResume()
	}
	if opts.Terminate {
		s.stopProcess()
		return s.finishResume()
	}

	var err error
	switch {
	case opts.AskUser:
		if onPrompt == nil {
			return i18n.T("background_job_no_ui", "Error: No interactive UI is available.")
		}
		s.mu.Lock()
		secret := opts.IsSecret || s.requiresSecretLocked() || isPasswordPromptText(opts.Prompt)
		raw, _ := s.capture.recent(0, 4096)
		s.mu.Unlock()
		prompt := strings.TrimSpace(opts.Prompt)
		if prompt == "" {
			prompt = tailLines(s.scrubSecrets(cleanTerminalBytes(raw)), 8)
		}
		if prompt == "" {
			prompt = i18n.T("terminal_waiting_for_input", "(Command is waiting for user input)")
		}
		action, answer := onPrompt(s.id, s.command, prompt, secret)
		if ctx.Err() != nil {
			if !s.background {
				s.terminate()
			}
			return i18n.T("terminal_operation_cancelled", "Terminal operation cancelled.")
		}
		if !terminalAuthorized(ctx) {
			return i18n.T("terminal_permission_changed", "Error: Terminal permission changed or the action was cancelled.")
		}
		switch action {
		case "abort":
			s.stopProcess()
			return s.finishResume()
		case "send":
			redact := ""
			if secret {
				redact = answer
			}
			err = s.writeInput(terminalInputPayload(answer, opts.AppendNewline), redact, !secret)
		default:
			return i18n.T("terminal_input_deferred", "Prompt handed back to the agent. No input was sent.")
		}
	case opts.SendEOF:
		err = s.writeInput([]byte{4}, "", false)
	case !opts.WaitOnly:
		err = s.writeInput(terminalInputPayload(opts.Input, opts.AppendNewline), "", true)
	}
	if errors.Is(err, errTerminalSecretPrompt) {
		return i18n.T("terminal_secret_requires_user", "Error: This prompt requires masked entry. Use ask_user=true with is_secret=true.")
	}
	if err != nil {
		s.mu.Lock()
		done := s.exited || s.closed
		s.mu.Unlock()
		if done {
			return s.finishResume()
		}
		return i18n.Tf("terminal_input_write_failed", "Error writing to terminal %s: %v", s.id, err)
	}
	if !wait {
		return i18n.Tf("background_job_input_sent", "Input sent to background job %s.", s.id)
	}
	return s.runUntilPausedOrExit(ctx, logFn, opts.Timeout)
}

func terminalInputPayload(input string, appendNewline bool) []byte {
	if appendNewline && input != "\x03" && !strings.HasSuffix(input, "\n") && !strings.HasSuffix(input, "\r") {
		input += terminalInputNewline()
	}
	return []byte(input)
}

func terminalInputNewline() string {
	if runtime.GOOS == "windows" {
		return "\r"
	}
	return "\n"
}
