package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/rock-lab/fedlite/internal/debuglog"
	"github.com/rock-lab/fedlite/internal/memory"
)

type reindexJob struct {
	cancel    context.CancelFunc
	canceling bool
	tool      *ToolCallItem

	mu       sync.Mutex
	progress memory.ReindexProgress
	retryAt  time.Time
}

type reindexDoneMsg struct {
	job    *reindexJob
	result memory.ReindexResult
	err    error
}

func (j *reindexJob) update(p memory.ReindexProgress) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.progress = p
	j.retryAt = time.Time{}
	if p.WaitSecs > 0 {
		j.retryAt = time.Now().Add(time.Duration(p.WaitSecs) * time.Second)
	}
}

func (m *Model) startReindex(fresh bool) tea.Cmd {
	if m.reindex != nil {
		return m.showToast(toastWarn, uiText("re_indexing_is_already_running"))
	}
	engine := m.orch.Memory
	status := engine.DiagnosticStatus()
	if !status.Ready {
		m.appendLog(uiText("memory"), status.Format())
		return m.showToast(toastError, status.MissingReason)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Hour)
	tool := NewToolCallItem(m.sty, "Memory", m.sty.Palette.Info, "reindex_memory",
		map[string]any{"model": status.Model, "provider": status.ResolvedProvider, "fresh": fresh}, false)
	// Only the memory worker can complete this card. Agent idle cleanup owns
	// the cards in activeTools and can run while the index is still building.
	job := &reindexJob{cancel: cancel, tool: tool}
	m.reindex = job
	m.items = append(m.items, tool)
	m.syncLayout()

	dir := m.orch.Paths.SessionsDir()
	return func() tea.Msg {
		defer cancel()
		result, err := engine.ReindexAllSessionsProgress(ctx, dir, status.Model, fresh, job.update)
		return reindexDoneMsg{job: job, result: result, err: err}
	}
}

func (m *Model) finishReindex(msg reindexDoneMsg) tea.Cmd {
	if m.reindex != msg.job {
		return nil
	}
	m.reindex = nil
	tool := msg.job.tool
	tool.FinishedAt = time.Now()
	res := msg.result
	done := res.Embedded + res.Skipped
	level := toastSuccess
	notice := fmt.Sprintf(uiText("indexed_d_new_d_resumed"), res.Embedded, res.Skipped)
	switch {
	case msg.err == nil:
		tool.Status = ToolStatusSuccess
		tool.Summary = fmt.Sprintf(uiText("complete_d_d_indexed_d_new_d"), done, res.Total, res.Embedded, res.Skipped)
	case errors.Is(msg.err, context.Canceled):
		tool.Status = ToolStatusCanceled
		level = toastWarn
		notice = fmt.Sprintf(uiText("re_index_canceled_at_d_d_run"), done, res.Total)
	default:
		debuglog.Log("reindex failed done=%d total=%d err=%s", done, res.Total, debuglog.CompactErr(msg.err))
		tool.Status = ToolStatusError
		tool.Summary = fmt.Sprintf(uiText("stopped_at_d_d_error_v"), done, res.Total, msg.err)
		level = toastError
		notice = uiText("reindex_stopped_hint")
	}
	m.syncLayout()
	return m.showToast(level, notice)
}

func (m *Model) renderReindexProgress(width int) string {
	job := m.reindex
	job.mu.Lock()
	p, retryAt := job.progress, job.retryAt
	job.mu.Unlock()

	text := uiText("scanning_sessions")
	if p.Total > 0 {
		label := uiText("re_index")
		if p.Preparing {
			label = uiText("preparing_model")
		}
		text = fmt.Sprintf("%s %d/%d", label, p.Done, p.Total)
	}
	if job.canceling {
		text = uiText("canceling_re_index")
	}
	spinner := brailleFrames[int(job.tool.Anim.step.Load())%len(brailleFrames)]
	line := m.sty.ToolPending.Render(spinner) + " " + m.sty.HeaderMeta.Render(text)
	if !job.canceling {
		if delay := time.Until(retryAt); delay > 0 {
			line += m.sty.DialogHint.Render(fmt.Sprintf(uiText("reindex_retry_in_ds"), int((delay+time.Second-1)/time.Second)))
		} else if p.Total > 0 && !p.Preparing {
			if barWidth := min(14, width-ansi.StringWidth(line)-2); barWidth >= 4 {
				filled := int(int64(barWidth) * int64(min(p.Done, p.Total)) / int64(p.Total))
				line += "  " + m.sty.ToolSuccess.Render(strings.Repeat("━", filled)) +
					m.sty.DialogHint.Render(strings.Repeat("░", barWidth-filled))
			}
		}
		hint := "  " + uiText("abort_keys")
		if ansi.StringWidth(line)+len(hint) <= width {
			line += m.sty.DialogHint.Render(hint)
		}
	}
	return TruncateANSI(line, width, "…")
}
