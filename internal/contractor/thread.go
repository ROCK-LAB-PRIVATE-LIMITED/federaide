package contractor

import (
	"context"
	"errors"
	"path/filepath"

	"github.com/rock-lab/fedlite/internal/i18n"
)

// Thread identifies a vendor session and the configuration that created it.
type Thread struct {
	Tool        string `json:"tool"`
	SessionID   string `json:"session_id"`
	Folder      string `json:"folder"`
	Fingerprint string `json:"fingerprint"`
}

func (t Thread) Matches(profile Profile) bool {
	if profile.Format != "codex-app-server" && profile.Format != "claude-cli" {
		return false
	}
	folder, err := ResolveFolder("", t.Folder)
	return err == nil && folder == t.Folder && filepath.IsAbs(t.Folder) &&
		t.Tool == profile.ToolName() && t.Fingerprint == profile.Fingerprint(folder) &&
		t.SessionID != "" && len(t.SessionID) <= 256 && SafeText(t.SessionID) == t.SessionID
}

func (j *Job) SavedThread() (Thread, bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.trackingForgotten || j.sessionID == "" || (j.profile.Format != "codex-app-server" && j.profile.Format != "claude-cli") {
		return Thread{}, false
	}
	return Thread{Tool: j.profile.ToolName(), SessionID: j.sessionID, Folder: j.folder,
		Fingerprint: j.profile.Fingerprint(j.folder)}, true
}

// ForgetThreadTracking suppresses re-registration from retained jobs without
// stopping any running process.
func (m *Manager) ForgetThreadTracking(owner Owner, thread Thread) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, job := range m.jobs {
		if job.owner.Team != owner.Team || job.owner.Agent != owner.Agent ||
			job.folder != thread.Folder || job.profile.ToolName() != thread.Tool ||
			job.profile.Fingerprint(job.folder) != thread.Fingerprint {
			continue
		}
		job.mu.Lock()
		if job.sessionID == thread.SessionID || job.resumeID == thread.SessionID {
			job.trackingForgotten = true
		}
		job.mu.Unlock()
	}
}

func (m *Manager) ResumeThread(ctx context.Context, profile Profile, owner Owner, thread Thread, prompt string) (*Job, error) {
	if !thread.Matches(profile) {
		return nil, errors.New(i18n.T("contractor_thread_unavailable", "The saved contractor thread, profile, or original folder is unavailable."))
	}
	return m.start(ctx, profile, owner, thread.Folder, prompt, thread.SessionID, false, nil, false)
}
