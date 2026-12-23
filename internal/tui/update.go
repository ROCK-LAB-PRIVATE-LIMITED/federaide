package tui

import (
	"context"
	"fmt"
	"net/http"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/rock-lab/fedlite"
	"github.com/rock-lab/fedlite/internal/selfupdate"
)

type updateJob struct {
	progress selfupdate.Progress
	started  time.Time
}
type updateResult struct {
	shortcutErr error
	tag         string
	err         error
}

func (m *Model) startUpdate() tea.Cmd {
	if m.pendingVersion != "" {
		return m.showToast(toastInfo, uiText("fed_lite")+m.pendingVersion+uiText("will_start_on_the_next"))
	}
	if m.appUpdate != nil {
		return m.showToast(toastInfo, uiText("update_already_in_progress"))
	}
	job := &updateJob{started: time.Now()}
	m.appUpdate = job
	iphone := IsIPhoneMode()
	return func() tea.Msg {
		dest, err := selfupdate.Executable()
		if err != nil {
			return updateResult{err: err}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
		defer cancel()
		tag, err := selfupdate.InstallLatest(ctx, http.DefaultClient, dest, iphone, &job.progress)
		result := updateResult{tag: tag, err: err}
		if err == nil {
			result.shortcutErr = ensureIDELauncher(dest)
		}
		return result
	}
}

func (m *Model) finishUpdate(result updateResult) tea.Cmd {
	m.appUpdate = nil
	if result.err != nil {
		return m.showToast(toastError, uiText("update_failed")+result.err.Error())
	}
	message := uiText("fed_lite") + fedlite.Version() + uiText("is_up_to_date")
	if result.tag != "" {
		m.pendingVersion = result.tag
		message = uiText("fed_lite") + result.tag + uiText("is_installed_and_will_start")
	}
	if result.shortcutErr != nil {
		message += " " + fmt.Sprintf(uiText("ide_shortcut_failed"), result.shortcutErr)
	}
	m.appendLog(uiText("update"), message)
	return m.showToast(toastSuccess, message)
}
