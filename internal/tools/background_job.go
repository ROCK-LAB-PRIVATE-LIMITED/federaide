package tools

import (
	"context"
	"strings"
	"time"

	"github.com/rock-lab/fedlite/internal/i18n"
)

type BackgroundJobEvent struct {
	ID         string
	NeedsInput bool
	Failed     bool
}

func StartBackgroundJob(ctx context.Context, workspace, team, command string, notify func(BackgroundJobEvent)) (string, error) {
	s, err := startTerminalSession(ctx, workspace, team, command, terminalGitBefore(ctx, workspace), true)
	if err != nil {
		return "", err
	}
	go s.watchBackgroundJob(notify)
	return s.id, nil
}

func (s *terminalSession) backgroundOutput() (string, uint64, time.Time, bool, bool) {
	s.mu.Lock()
	excerpt := s.capture.excerptFrom(0)
	version, last, exited, stopped := s.outputVersion, s.lastOutputAt, s.exited, s.stopped
	s.mu.Unlock()
	return s.scrubSecrets(excerpt.text()), version, last, exited, stopped
}

// Silence alone is not a request for input. PTY applications have no generic
// prompt protocol, so notify only on recognizable prompts after output settles.
func backgroundPrompt(text string) bool {
	last := lastNonEmptyLine(text)
	return isPasswordPromptText(text) || choicePromptRe.MatchString(last) ||
		(promptKeywordRe.MatchString(last) && (strings.HasSuffix(last, "?") || strings.HasSuffix(last, ":") || strings.HasSuffix(last, ">")))
}

func (s *terminalSession) watchBackgroundJob(notify func(BackgroundJobEvent)) {
	if notify == nil {
		return
	}
	ticker := time.NewTicker(600 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-s.procDone:
			s.mu.Lock()
			failed, cleanup := s.exitErr != nil, s.closed
			s.mu.Unlock()
			if !cleanup {
				notify(BackgroundJobEvent{ID: s.id, Failed: failed})
			}
			return
		case <-ticker.C:
			if s.checkBackgroundPrompt() {
				notify(BackgroundJobEvent{ID: s.id, NeedsInput: true})
			}
		}
	}
}

func (s *terminalSession) checkBackgroundPrompt() bool {
	if !s.actionMu.TryLock() {
		return false
	}
	defer s.actionMu.Unlock()
	s.mu.Lock()
	newOutput := s.outputVersion != s.promptVersion && !s.closed && !s.exited && time.Since(s.lastOutputAt) >= 500*time.Millisecond
	s.mu.Unlock()
	if !newOutput {
		return false
	}
	s.mu.Lock()
	raw, _ := s.capture.recent(s.inputOffset, 4096)
	version, last, exited, stopped := s.outputVersion, s.lastOutputAt, s.exited, s.stopped
	s.mu.Unlock()
	out := cleanTerminalBytes(raw)
	s.mu.Lock()
	defer s.mu.Unlock()
	if exited || stopped || s.closed || version != s.outputVersion || time.Since(last) < 500*time.Millisecond {
		return false
	}
	s.promptVersion = version
	if isPasswordPromptText(out) && s.requiresSecretLocked() {
		s.lastWasPassword = true
	}
	return backgroundPrompt(out) && s.inputOffset < s.capture.length
}

func ownedBackgroundTerminal(ctx context.Context, id string) *terminalSession {
	termMgr.mu.Lock()
	s := termMgr.sessions[strings.TrimSpace(id)]
	termMgr.mu.Unlock()
	if s == nil || !s.background || !s.backgroundOwnerMatches(TerminalOwnerFrom(ctx)) {
		return nil
	}
	return s
}

func ResumeBackgroundTerminal(ctx context.Context, id string, opts TerminalResumeOptions, logFn func(string), onPrompt TerminalPromptCallback, report ...func(string)) string {
	s := ownedBackgroundTerminal(ctx, id)
	if s == nil {
		return i18n.T("background_job_not_found", "Error: Background job not found.")
	}
	return s.resume(ctx, opts, true, logFn, onPrompt, report...)
}

func ControlBackgroundJob(ctx context.Context, id, action, input string, onPrompt TerminalPromptCallback) string {
	return ControlBackgroundJobWithOptions(ctx, id, action, TerminalResumeOptions{Input: input, AppendNewline: true}, onPrompt)
}

func ControlBackgroundJobWithOptions(ctx context.Context, id, action string, opts TerminalResumeOptions, onPrompt TerminalPromptCallback, report ...func(string)) string {
	s := ownedBackgroundTerminal(ctx, id)
	if s == nil {
		return i18n.T("background_job_not_found", "Error: Background job not found.")
	}
	if !terminalAuthorized(ctx) {
		return i18n.T("terminal_permission_changed", "Error: Terminal permission changed or the action was cancelled.")
	}
	if action == "status" || action == "logs" {
		s.mu.Lock()
		exited, stopped, exitErr := s.exited, s.stopped, s.exitErr
		s.mu.Unlock()
		status := i18n.T("background_job_running", "running")
		if stopped {
			status = i18n.T("background_job_stopped", "stopped")
		} else if exited {
			status = i18n.T("background_job_exited", "exited successfully")
			if exitErr != nil {
				status = i18n.Tf("background_job_failed", "exited: %v", exitErr)
			}
		}
		if exited || stopped {
			select {
			case <-s.procDone:
				s.reportGitChanges(ctx, report)
			case <-ctx.Done():
				return i18n.T("terminal_operation_cancelled", "Terminal operation cancelled.")
			}
		}
		if action == "logs" {
			out, _, _, _, _ := s.backgroundOutput()
			return i18n.Tf("background_job_log_tail", "Background job %s (%s), recent output:\n%s", s.id, status, out)
		}
		return i18n.Tf("background_job_status", "Background job %s: %s", s.id, status)
	}
	opts.AskUser, opts.Terminate = action == "ask_user", action == "stop"
	return s.resume(ctx, opts, false, nil, onPrompt, report...)
}

// A finished worker cannot receive follow-up turns. Its dispatching agent
// receives the event and has access to its jobs, but not its foreground PTY.
func (s *terminalSession) backgroundOwnerMatches(caller TerminalOwner) bool {
	if caller == s.owner {
		return true
	}
	owner := s.owner
	owner.Worker = ""
	return caller == owner
}
