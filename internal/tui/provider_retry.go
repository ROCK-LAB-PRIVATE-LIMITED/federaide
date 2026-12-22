package tui

import (
	"fmt"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/rock-lab/fedlite/internal/react"
)

type providerRetryMsg struct {
	retry   *react.ProviderRetry
	waiting bool
}

func (h *Hooks) OnProviderRetry(retry *react.ProviderRetry, waiting bool) {
	h.send(providerRetryMsg{retry: retry, waiting: waiting})
}

func (m *Model) nextProviderRetry(agent string) *react.ProviderRetry {
	var next *react.ProviderRetry
	for _, retry := range m.providerRetries {
		if agent != "" && retry.Agent != agent {
			continue
		}
		if next == nil || retry.Deadline.Before(next.Deadline) {
			next = retry
		}
	}
	return next
}

func (m *Model) retryUsesActivityRow() bool {
	return len(m.providerRetries) > 0 && (m.overlay != overlayNone || m.mode != modeChat)
}

func (m *Model) countdownBadge(deadline time.Time) string {
	m.rollVisible = true
	left := max(0, deadline.Sub(m.rollNow))
	seconds := left / time.Second
	if left%time.Second != 0 {
		seconds++
	}
	return m.sty.ToastWarn.Render(fmt.Sprintf("%d:%02d", seconds/60, seconds%60))
}

func (m *Model) renderProviderRetry(width int) string {
	next := m.nextProviderRetry("")
	prefix := m.countdownBadge(next.Deadline) + " "
	text := fmt.Sprintf(uiText("provider_retry_countdown"), next.Agent, next.Reason, next.Attempt, next.Total)
	return ansi.Truncate(prefix, width, "") + m.rollLine("provider-retry", text, width-ansi.StringWidth(prefix), false)
}
