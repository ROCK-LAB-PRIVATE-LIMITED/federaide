package contractor

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/rock-lab/fedlite/internal/i18n"
)

func (j *Job) resumableChat() bool {
	return j.owner.Chat != "" && !strings.HasPrefix(j.owner.Chat, "sess_nomem_")
}

func (j *Job) setSessionID(id string) {
	if !j.resumableChat() || id == "" || len(id) > 256 || strings.ContainsAny(id, "\r\n\x00") {
		return
	}
	j.mu.Lock()
	j.sessionID = id
	j.mu.Unlock()
}

func (j *Job) canResumeLocked() bool {
	switch j.state {
	case "completed", "failed", "cancelled", "timed_out", "permission_unavailable", "rate_limited":
		return j.sessionID != "" && !j.resumed && !j.trackingForgotten
	}
	return false
}

// Resume starts a follow-up in a retained harness session. Its owner, folder,
// and profile come from the original job, never from the new prompt.
func (m *Manager) Resume(ctx context.Context, previous *Job, prompt string, notify func(Event)) (*Job, error) {
	previous.mu.Lock()
	if !previous.canResumeLocked() {
		previous.mu.Unlock()
		return nil, errors.New(i18n.T("contractor_resume_unavailable", "This job has no available saved harness session. Use resume without a prompt to check a live job."))
	}
	previous.resumed = true
	sessionID := previous.sessionID
	previous.mu.Unlock()
	if !previous.background {
		notify = nil
	}
	job, err := m.start(ctx, previous.profile, previous.owner, previous.folder, prompt, sessionID, previous.background, notify, false)
	if err != nil {
		previous.mu.Lock()
		previous.resumed = false
		previous.mu.Unlock()
	}
	return job, err
}

func (j *Job) setInterjection(send func(context.Context, string) error) {
	j.mu.Lock()
	j.interject = send
	j.mu.Unlock()
}

func (j *Job) Interject(ctx context.Context, prompt string) error {
	if strings.TrimSpace(prompt) == "" || len(prompt) > 8192 {
		return errors.New(i18n.T("contractor_interject_invalid", "Provide a non-empty interjection of at most 8192 bytes."))
	}
	j.mu.Lock()
	send := j.interject
	available := send != nil && j.state == "running" && j.request == nil
	j.mu.Unlock()
	if !available {
		return errors.New(i18n.T("contractor_interject_unavailable", "This job cannot accept a live interjection right now. Check status for a pending request."))
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := send(ctx, prompt); err != nil {
		return err
	}
	j.mu.Lock()
	if j.state == "running" {
		j.updatedAt = time.Now()
	}
	j.mu.Unlock()
	return nil
}

// ClaimRequest prevents simultaneous tool calls from opening the same user dialog.
func (j *Job) ClaimRequest(id string) (func(), bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.request == nil || j.request.ID != id || j.claimedRequest != "" {
		return nil, false
	}
	j.claimedRequest = id
	return func() {
		j.mu.Lock()
		if j.claimedRequest == id {
			j.claimedRequest = ""
		}
		j.mu.Unlock()
	}, true
}
