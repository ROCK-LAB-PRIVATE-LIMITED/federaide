package tui

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/react"
)

const (
	toastMinTime   = 3 * time.Second
	toastTailPause = time.Second
)

type rollTickMsg struct{}

type rollingLine struct {
	text      string
	width     int
	steps     int
	started   time.Time
	tailShown time.Time
	frame     uint64
}

// rollLine keeps a single-line label in its allotted columns. ANSI styles and
// wide graphemes are sliced together with their text.
func (m *Model) rollLine(slot, text string, width int, once bool) string {
	if width <= 0 {
		return ""
	}
	track, ok := m.rollingLines[slot]
	// Changing the active turn should not rewind the queue.
	if slot == "agent-queue" && ok && track.text != text && ansi.Strip(track.text) == ansi.Strip(text) {
		track.text = text
	}
	if !ok || track.text != text || track.width != width || track.frame+1 < m.rollFrame {
		steps := ansi.StringWidth(text) - width
		if steps <= 0 {
			delete(m.rollingLines, slot)
			return text
		}
		track = rollingLine{text: text, width: width, steps: steps, started: m.rollNow}
	}
	if m.rollingLines == nil {
		m.rollingLines = make(map[string]rollingLine)
	}
	track.frame = m.rollFrame
	elapsed := m.rollNow.Sub(track.started)
	start := time.Duration(m.animation.StartDelayMS) * time.Millisecond
	step := m.rollInterval()
	if !once {
		// Keep the final columns visible for one redraw even with no repeat pause.
		repeat := max(time.Duration(m.animation.RepeatDelayMS)*time.Millisecond, m.rollRedrawInterval())
		elapsed %= rollPassDuration(track.steps, start, step, repeat) + repeat
	}
	left := int(min(time.Duration(track.steps), max(0, elapsed-start)/step))
	if once && left == track.steps && track.tailShown.IsZero() {
		track.tailShown = m.rollNow
	}
	m.rollVisible = m.rollVisible || !once || track.tailShown.IsZero()
	m.rollingLines[slot] = track
	view := ansi.Cut(text, left, left+width)
	// A double-width glyph can straddle a cut. Preserve the layout in that frame.
	return view + strings.Repeat(" ", max(0, width-ansi.StringWidth(view)))
}

// rollShortcuts treats the label and separator as a continuous strip.
func (m *Model) rollShortcuts(text string, width int) string {
	if width <= 0 {
		return ""
	}
	if ansi.StringWidth(text) <= width {
		return text
	}
	const slot = "shortcuts"
	track, ok := m.rollingLines[slot]
	if !ok || track.text != text {
		track = rollingLine{text: text, started: m.rollNow}
		if m.rollingLines == nil {
			m.rollingLines = make(map[string]rollingLine)
		}
		m.rollingLines[slot] = track
	}
	strip := text + m.sty.StatusHelpSep.Render(" · ")
	columns := ansi.StringWidth(strip)
	left := int(max(0, m.rollNow.Sub(track.started)) / m.rollInterval() % time.Duration(columns))
	if m.animation.ShortcutDirection == config.ShortcutScrollLeftToRight && left != 0 {
		left = columns - left
	}
	view := ansi.Cut(strip+text, left, left+width)
	m.rollVisible = true
	return view + strings.Repeat(" ", max(0, width-ansi.StringWidth(view)))
}

func (m *Model) rollInterval() time.Duration {
	step := m.animation.StepMS
	if iphoneMode.Load() {
		step = m.animation.IPhoneStepMS
	}
	return time.Duration(max(1, step)) * time.Millisecond
}

func (m *Model) rollRedrawInterval() time.Duration {
	interval := min(m.rollInterval(), 500*time.Millisecond)
	if iphoneMode.Load() {
		return max(interval, AnimFrameInterval)
	}
	return max(interval, time.Second/60)
}

func rollPassDuration(steps int, start, step, repeat time.Duration) time.Duration {
	const longest = time.Duration(1<<63 - 1)
	// A large column delay and a long label can exceed the duration range.
	if time.Duration(steps) > (longest-start-repeat)/step {
		return longest - repeat
	}
	return start + time.Duration(steps)*step
}

func downloadFrameInterval() time.Duration {
	if iphoneMode.Load() {
		return time.Second / iphoneAnimFPS
	}
	return 120 * time.Millisecond
}

func (m *Model) ensureRollTick(probe bool) tea.Cmd {
	now := time.Now()
	if m.sizeReady && m.idleComposer() {
		if m.composerIdleSince.IsZero() {
			m.composerIdleSince = now
		}
	} else {
		m.composerIdleSince = time.Time{}
	}
	// The regular spinner tick already redraws all visible lines during a turn.
	if m.rollTickPending || m.animRunning || !m.sizeReady {
		return nil
	}
	_, waveDelay := m.composerWave(now)
	flair := m.overlay == overlayNone && m.brand.flairActive(now)
	if !probe && !m.rollVisible && waveDelay == 0 && !flair {
		return nil
	}
	interval := m.rollRedrawInterval()
	if m.embeddingDownload.Model != "" || m.appUpdate != nil {
		interval = downloadFrameInterval()
	} else if waveDelay > 0 && !probe && !m.rollVisible && len(m.providerRetries) == 0 {
		interval = min(waveDelay, composerWaveInterval)
	}
	if flair {
		interval = min(interval, AnimFrameInterval)
	}
	if len(m.providerRetries) != 0 {
		interval = min(interval, time.Second)
	}
	if waveDelay > 0 {
		interval = min(interval, waveDelay)
	}
	m.rollTickPending = true
	return tea.Tick(interval, func(time.Time) tea.Msg { return rollTickMsg{} })
}

type toastNotice struct {
	kind toastKind
	text string
}

func (m *Model) showToast(kind toastKind, text string) tea.Cmd {
	text = oneLine(safeChatText(text))
	if text == "" {
		return nil
	}
	if kind == toastError && m.toastType == toastError && m.toastText != "" {
		for _, previous := range m.toastErrors {
			if previous == text {
				return nil
			}
		}
		m.toastErrors = append(m.toastErrors, text)
		return m.ensureRollTick(true)
	}
	notice := toastNotice{kind, text}
	if kind == toastError || m.toastText == "" {
		if m.toastType == kind && m.toastText == text {
			return nil
		}
		return m.beginToast(notice)
	}
	if len(m.toastQueue) > 0 {
		if m.toastQueue[len(m.toastQueue)-1] == notice {
			return nil
		}
	} else if m.toastType == kind && m.toastText == text {
		return nil
	}
	m.toastQueue = append(m.toastQueue, notice)
	return nil
}

func (m *Model) beginToast(notice toastNotice) tea.Cmd {
	m.toastSeq++
	m.toastText, m.toastType = notice.text, notice.kind
	m.toastShownAt = time.Time{}
	delete(m.rollingLines, "toast")
	if notice.kind == toastError {
		m.toastErrors = append(m.toastErrors[:0], notice.text)
		return m.ensureRollTick(true)
	}
	return toastTimer(m.toastSeq, toastMinTime)
}

func toastTimer(seq uint64, delay time.Duration) tea.Cmd {
	return tea.Tick(delay, func(time.Time) tea.Msg { return clearToastMsg{seq: seq} })
}

func (m *Model) advanceToast(seq uint64) tea.Cmd {
	if seq != m.toastSeq || m.toastText == "" || m.toastType == toastError {
		return nil
	}
	if m.toastShownAt.IsZero() {
		return toastTimer(seq, AnimFrameInterval)
	}
	deadline := m.toastShownAt.Add(toastMinTime)
	if track, ok := m.rollingLines["toast"]; ok {
		if track.tailShown.IsZero() {
			return toastTimer(seq, time.Second)
		}
		if end := track.tailShown.Add(toastTailPause); end.After(deadline) {
			deadline = end
		}
	}
	if delay := time.Until(deadline); delay > 0 {
		return toastTimer(seq, delay)
	}
	return m.dismissToast()
}

func (m *Model) dismissErrorToast() tea.Cmd {
	if m.toastText == "" || m.toastType != toastError {
		return nil
	}
	return m.dismissToast()
}

func (m *Model) dismissToast() tea.Cmd {
	m.toastText = ""
	for i := range m.toastErrors {
		delete(m.rollingLines, "error."+strconv.Itoa(i))
	}
	m.toastErrors = nil
	delete(m.rollingLines, "toast")
	if len(m.toastQueue) == 0 {
		return nil
	}
	next := m.toastQueue[0]
	m.toastQueue[0] = toastNotice{}
	m.toastQueue = m.toastQueue[1:]
	return m.beginToast(next)
}

func (m *Model) renderToastLine(width int) string {
	if m.toastText == "" {
		return ""
	}
	if m.toastShownAt.IsZero() {
		m.toastShownAt = m.rollNow
	}
	var badge string
	switch m.toastType {
	case toastSuccess:
		badge = m.sty.ToastSuccess.Render(uiText("okay"))
	case toastWarn:
		badge = m.sty.ToastWarn.Render(uiText("warn"))
	default:
		badge = m.sty.ToastInfo.Render(uiText("info"))
	}
	return m.renderBanner("toast", badge, m.toastText, width, true)
}

func (m *Model) renderBanner(slot, badge, text string, width int, once bool) string {
	prefix := badge + " "
	if prefixWidth := ansi.StringWidth(prefix); prefixWidth < width {
		width -= prefixWidth
	} else {
		prefix = ""
	}
	return prefix + m.sty.HeaderMeta.Render(m.rollLine(slot, text, width, once))
}

var lineWhitespace = strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ", "\t", " ")

func oneLine(text string) string {
	return strings.TrimSpace(lineWhitespace.Replace(text))
}

func (m *Model) activityRows() int {
	rows := len(m.toastErrors)
	ordinary := false
	research := 0
	for _, ev := range m.subagents {
		if ev.EvidenceTarget > 0 {
			research++
		} else {
			ordinary = true
		}
	}
	if research > 0 {
		rows += 1 + research
		if m.expanded {
			rows += research
		}
	}
	if ordinary {
		rows++
	}
	if m.toastText != "" && m.toastType != toastError {
		rows++
	}
	if m.retryUsesActivityRow() {
		rows++
	}
	if m.embeddingDownload.Model != "" {
		rows++
	}
	if m.appUpdate != nil {
		rows++
	}
	return rows
}

func (m *Model) appendActivity(lines []string, width, rows int) []string {
	if rows > 0 && len(m.toastErrors) > 0 {
		badge := m.sty.ToastError.Render(uiText("error_174"))
		// On short terminals show the newest errors available above the composer.
		first := max(0, len(m.toastErrors)-rows)
		for i, text := range m.toastErrors[first:] {
			lines = append(lines, m.renderBanner("error."+strconv.Itoa(first+i), badge, text, width, false))
			rows--
		}
	} else if rows > 0 && m.toastText != "" {
		lines = append(lines, m.renderToastLine(width))
		rows--
	}
	if rows > 0 && m.retryUsesActivityRow() {
		lines = append(lines, m.renderProviderRetry(width))
		rows--
	}
	if rows > 0 && m.embeddingDownload.Model != "" {
		lines = append(lines, m.renderEmbeddingDownload(width))
		rows--
	}
	if rows > 0 && m.appUpdate != nil {
		j := m.appUpdate
		lines = append(lines, m.renderDownload(width, "app-update", uiText("updating_fed_lite"), j.started, j.progress.Bytes.Load(), j.progress.Total.Load()))
		rows--
	}
	if rows > 0 && len(m.subagents) > 0 {
		lines = append(lines, m.workerPanel(m.subagents, m.expanded, width, rows, "subagents")...)
	}
	return lines
}

func (m *Model) renderSubagentProgress(width int) string {
	return m.renderBanner("subagents", m.sty.DialogTitle.Render(uiText("subagent_activity_title")), formatSubagentProgress(m.subagents), width, false)
}

func formatSubagentProgress(progress map[uint64]react.SubagentProgress) string {
	ids := make([]uint64, 0, len(progress))
	for id := range progress {
		if progress[id].EvidenceTarget == 0 {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	workers := make([]string, 0, len(ids))
	for _, id := range ids {
		event := progress[id]
		phase := subagentPhaseLabel(event)
		worker := oneLine(safeChatText(event.Agent)) + "/" + event.WorkerID
		workers = append(workers, fmt.Sprintf(uiText("subagent_activity_worker"), worker, event.RemainingPct, phase))
	}
	return strings.Join(workers, " · ")
}

func agentActivityLabel(phase string) string {
	switch phase {
	case "compression":
		return uiText("activity_compression")
	case "oauth_refresh":
		return uiText("activity_oauth_refresh")
	case "backstories":
		return uiText("activity_backstories")
	default:
		return uiText("working")
	}
}

func (m *Model) renderAgentStatus(width int) []string {
	running, queued, paused, busy := m.orch.QueueTimeline()
	slices.Sort(running)
	var lines []string
	agentStyle := func(name string) lipgloss.Style {
		color, _ := m.agentMeta(name)
		return lipgloss.NewStyle().Foreground(lipgloss.Color(safeColor(color))).Bold(true)
	}
	if len(running) == 0 && busy {
		spinner := m.sty.DialogTitle.Render(brailleFrames[m.statusFrame])
		lines = append(lines, m.rollLine("active-status", spinner+" "+uiText("working")+"  "+uiText("abort_keys"), width, false))
	}
	for i, name := range running {
		style := agentStyle(name)
		spinner := style.Render(brailleFrames[(m.statusFrame+i)%len(brailleFrames)])
		nameLabel := style.Render(oneLine(safeChatText(name)))
		prefix := spinner + " " + nameLabel + " "
		var label string
		if retry := m.nextProviderRetry(name); retry != nil {
			prefix = m.countdownBadge(retry.Deadline) + " " + prefix
			label += " · " + fmt.Sprintf(uiText("agent_retry_details"), retry.Reason, retry.Attempt, retry.Total)
		} else if phase := m.agentActivities[name]; phase != "" {
			label += " · " + m.sty.HeaderMeta.Render(agentActivityLabel(phase))
		} else if tool := m.activeToolForAgent(name, ""); tool != nil {
			label += " · " + m.sty.HeaderMeta.Render(tool.PrettyName)
			if !tool.WaitUntil.IsZero() && tool.WaitUntil.After(m.rollNow) {
				prefix = m.countdownBadge(tool.WaitUntil) + " " + prefix
				waitLabel := strings.TrimSuffix(tool.WaitLabel, ":")
				if waitLabel == "" {
					waitLabel = uiText("agent_cooldown")
				}
				label += " · " + m.sty.HeaderMeta.Render(waitLabel)
			}
		}
		if i == 0 {
			label += "  " + m.sty.DialogHint.Render(uiText("abort_keys"))
		}
		lines = append(lines, ansi.Truncate(prefix, width, "")+m.rollLine("active-status."+name, strings.TrimPrefix(label, " "), width-ansi.StringWidth(prefix), false))
	}
	if len(queued) > 0 {
		var line strings.Builder
		// The timeline is depth-first. Consume each member's child stages
		// and returns before printing its next parallel sibling.
		var writeStage func()
		writeStage = func() {
			step := queued[0]
			queued = queued[1:]
			if step.Parallel {
				line.WriteByte('[')
			}
			for j, member := range step.Members {
				if j > 0 {
					line.WriteString(" ∥ ")
				}
				name := oneLine(safeChatText(member.Name))
				if member.Active && !paused {
					name = agentStyle(member.Name).Render(name)
				}
				line.WriteString(name)
				if step.Review {
					continue
				}
				for len(queued) > 0 {
					next := queued[0]
					depth := len(step.Path)
					child := len(next.Path) == depth+1 && next.Path[depth] == member.Name
					review := next.Review && len(next.Path) == depth && len(next.Members) == 1 && next.Members[0].Name == member.Name
					if !child && !review {
						break
					}
					line.WriteString(" → ")
					writeStage()
				}
			}
			if step.Parallel {
				line.WriteByte(']')
			}
		}
		writeStage()
		for len(queued) > 0 {
			line.WriteString(" → ")
			writeStage()
		}
		title := uiText("queued_agents")
		if paused {
			title = uiText("paused_agents")
		}
		lines = append(lines, m.rollLine("agent-queue", title+" "+line.String(), width, false))
	}
	return lines
}

// Keep the composer visible when the activity rows exceed the terminal height.
func (m *Model) bottomWithActivity(parts []string, width int, status []string) string {
	if len(status) == 0 && m.activityRows() == 0 {
		return strings.Join(parts, "\n")
	}
	height := m.height
	if m.chatViewport == nil {
		height--
	}
	height = max(0, height)
	body := strings.Split(strings.Join(parts, "\n"), "\n")
	if len(body) > height {
		body = body[len(body)-height:]
	}
	rows := height - len(body)
	status = status[:min(len(status), rows)]
	leading := m.appendActivity(status, min(width, max(1, m.width)), rows-len(status))
	return strings.Join(append(leading, body...), "\n")
}

func (m *Model) renderOverlayWithActivity(width, height int) string {
	count := min(m.activityRows(), max(0, height-1))
	bodyRows := height - count
	body := fitLines(m.renderActiveOverlay(width, bodyRows), width)
	body = body[:min(len(body), bodyRows)]
	return strings.Join(m.appendActivity(body, width, count), "\n")
}

func (m *Model) renderEmbeddingDownload(width int) string {
	p := m.embeddingDownload
	label := fmt.Sprintf(uiText("embedding_model_d_d_s_s"), p.Index, p.Files, p.Model, p.File)
	return m.renderDownload(width, "embedding", label, m.downloadStarted, p.Bytes, p.Total)
}

func (m *Model) renderDownload(width int, slot, label string, started time.Time, bytes, totalBytes int64) string {
	m.rollVisible = true
	frame := int(max(0, m.rollNow.Sub(started)) / downloadFrameInterval())
	spinner := m.sty.DialogTitle.Render(brailleFrames[frame%len(brailleFrames)])
	byteCount := formatDownloadBytes(bytes)
	var numbers string
	percent := 0
	if totalBytes > 0 {
		percent = int(min(bytes, totalBytes) * 100 / totalBytes)
		numbers = fmt.Sprintf("%3d%%", percent)
		if width >= 70 {
			total := formatDownloadBytes(totalBytes)
			numbers += fmt.Sprintf("  %*s/%s", len(total), byteCount, total)
		}
	} else if bytes > 0 {
		numbers = fmt.Sprintf("%10s", byteCount)
	}

	meter := ""
	if width >= 42 || slot == "app-update" && width >= 18 {
		barWidth := min(14, width/6)
		filled := percent * barWidth / 100
		if totalBytes <= 0 {
			pos := frame % barWidth
			meter = m.sty.DialogHint.Render(strings.Repeat("░", pos)) +
				m.sty.DialogTitle.Render("━") +
				m.sty.DialogHint.Render(strings.Repeat("░", barWidth-pos-1))
		} else {
			if filled > 0 {
				meter = m.sty.DialogTitle.Render(strings.Repeat("━", filled-1)) +
					m.sty.HeaderMeta.Foreground(lipgloss.Color(m.sty.Palette.Secondary)).Bold(true).Render("╸")
			}
			meter += m.sty.DialogHint.Render(strings.Repeat("░", barWidth-filled))
		}
	}
	right := meter
	if numbers != "" {
		if right != "" {
			right += "  "
		}
		right += numbers
	}
	available := width - ansi.StringWidth(right) - 2
	if right != "" {
		available -= 2
		right = "  " + right
	}
	if available < 4 {
		return ansi.Truncate(spinner+" "+strings.TrimSpace(numbers), width, "")
	}
	line := m.rollLine(slot, oneLine(label), available, false)
	return spinner + " " + line + strings.Repeat(" ", max(0, available-ansi.StringWidth(line))) + right
}

func formatDownloadBytes(n int64) string {
	const mib = 1 << 20
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	if n < mib {
		return fmt.Sprintf(uiText("d_kib"), n/1024)
	}
	return fmt.Sprintf(uiText("d_d_mib"), n/mib, n%mib*10/mib)
}

func subagentPhaseLabel(event react.SubagentProgress) string {
	phase := uiText("subagent_activity_thinking")
	switch event.Phase {
	case react.SubagentScreening:
		phase = uiText("research_screening")
	case react.SubagentRetrying:
		phase = uiText("research_retrying")
	case react.SubagentComplete:
		phase = "✓"
	case react.SubagentFailed:
		phase = "✗"
	case react.SubagentQueued:
		phase = uiText("subagent_activity_queued")
	case react.SubagentTool:
		phase = oneLine(safeChatText(PrettyToolName(event.Tool)))
	case react.SubagentReporting:
		phase = uiText("subagent_activity_reporting")
	}

	return phase
}

func (m *Model) workerPanel(events map[uint64]react.SubagentProgress, expanded bool, width, rows int, slot string) []string {
	if rows <= 0 || width <= 0 {
		return nil
	}
	ids := make([]uint64, 0, len(events))
	complete := 0
	for id, ev := range events {
		if ev.EvidenceTarget > 0 {
			ids = append(ids, id)
			if ev.Phase == react.SubagentComplete {
				complete++
			}
		}
	}
	var lines []string
	if len(ids) > 0 {
		slices.Sort(ids)
		heading := fmt.Sprintf(uiText("research_workers_progress"), len(ids), complete)
		lines = append(lines, m.sty.DialogTitle.Render(ansi.Truncate(heading, width, "…")))
		rows--
	}
	if len(ids) < len(events) && rows > 0 {
		if slot == "subagents" {
			lines = append(lines, m.renderSubagentProgress(width))
		} else {
			lines = append(lines, m.renderBanner(slot, m.sty.DialogTitle.Render(uiText("subagent_activity_title")), formatSubagentProgress(events), width, false))
		}
		rows--
	}
	// Preserve every bar before spending scarce terminal rows on details.
	details := expanded && rows >= 2*len(ids)
	for _, id := range ids[:min(len(ids), rows)] {
		ev := events[id]
		lines = append(lines, m.researchBar(ev, width))
		if details {
			detail := oneLine(safeChatText(ev.Detail))
			if detail == "" {
				detail = oneLine(safeChatText(ev.ResearchTask))
			}
			lines = append(lines, m.sty.HeaderMeta.Render(ansi.Truncate("  ↳ "+detail, width, "…")))
		}
	}
	return lines
}

func (m *Model) researchBar(ev react.SubagentProgress, width int) string {
	pct := min(100, 100*ev.EvidenceTokens/ev.EvidenceTarget)
	suffix := fmt.Sprintf(" %3d%%", pct)
	if width >= 45 {
		suffix += fmt.Sprintf(" %*d/%d", len(strconv.Itoa(ev.EvidenceTarget)), ev.EvidenceTokens, ev.EvidenceTarget)
	}
	field := func(text string, n int) string {
		text = ansi.Truncate(oneLine(safeChatText(text)), n, "…")
		return text + strings.Repeat(" ", max(0, n-ansi.StringWidth(text)))
	}
	if width >= 22 {
		suffix += " " + field(subagentPhaseLabel(ev), min(12, width/4))
	}
	label := ev.WorkerID
	space := width - ansi.StringWidth(suffix) - 2
	if space >= 13 {
		label += " " + field(ev.ResearchTask, min(28, space/2))
	}
	n := max(1, width-ansi.StringWidth(label+suffix)-1)
	filled := n * pct / 100
	bar := m.sty.DialogTitle.Render(strings.Repeat("█", filled)) + m.sty.HeaderMeta.Render(strings.Repeat("░", n-filled))
	return ansi.Truncate(label+" "+bar+suffix, width, "")
}
