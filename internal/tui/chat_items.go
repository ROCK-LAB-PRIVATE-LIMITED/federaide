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
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/rock-lab/fedlite"
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/contractor"
)

type ToolStatus int

const (
	ToolStatusQueued ToolStatus = iota
	ToolStatusRunning
	ToolStatusAwaitingPermission
	ToolStatusSuccess
	ToolStatusError
	ToolStatusCanceled
)

type ChatItem interface {
	Render(sty Styles, width int, expanded bool) string
	IsSpinning() bool
	Advance() bool
	Restyle(sty Styles)
}

var (
	chatWidthPct     atomic.Int64
	chatAlignmentVal atomic.Value
)

func SetChatAlignment(mode string) {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "user_right", "agents_right", "both_left", "both_right":
		chatAlignmentVal.Store(strings.ToLower(strings.TrimSpace(mode)))
	default:
		chatAlignmentVal.Store("user_right")
	}
}

func GetChatAlignment() string {
	if v, ok := chatAlignmentVal.Load().(string); ok && v != "" {
		return v
	}
	return "user_right"
}

func isUserRightAligned() bool {
	a := GetChatAlignment()
	return a == "user_right" || a == "both_right"
}

func isAgentRightAligned() bool {
	a := GetChatAlignment()
	return a == "agents_right" || a == "both_right"
}

func SetChatWidthPercent(pct int) {
	if pct <= 0 {
		pct = 80
	}
	if pct < 20 {
		pct = 20
	}
	if pct > 100 {
		pct = 100
	}
	chatWidthPct.Store(int64(pct))
}

func GetChatWidthPercent() int {
	p := int(chatWidthPct.Load())
	if p <= 0 {
		return 80
	}
	return p
}

func capChatWidth(totalWidth int) int {
	pct := GetChatWidthPercent()
	w := (totalWidth * pct) / 100
	if w > totalWidth {
		w = totalWidth
	}
	if w < 24 {
		w = minInt(24, totalWidth)
	}
	return w
}

func formatDur(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	if d < time.Second {
		return fmt.Sprintf("%dms", d.Milliseconds())
	}
	if d < time.Minute {
		return fmt.Sprintf("%.1fs", d.Seconds())
	}
	m := int(d.Minutes())
	s := int(d.Seconds()) % 60
	return fmt.Sprintf("%dm%02ds", m, s)
}

func prefixBorderLines(rendered, bar string) string {
	lines := strings.Split(rendered, "\n")
	for i, l := range lines {
		lines[i] = bar + l
	}
	return strings.Join(lines, "\n")
}

func alignDivision(rendered, bar string, onRight bool, cw, totalWidth int) string {
	if !onRight {
		return prefixBorderLines(rendered, bar)
	}
	barW := lipgloss.Width(bar)
	divInnerW := maxInt(1, cw-barW)
	leftMargin := maxInt(0, totalWidth-cw)
	marginPad := strings.Repeat(" ", leftMargin)
	lines := strings.Split(rendered, "\n")
	for i, l := range lines {
		lw := lipgloss.Width(l)
		rightPad := maxInt(0, divInnerW-lw)
		lines[i] = marginPad + l + strings.Repeat(" ", rightPad) + bar
	}
	return strings.Join(lines, "\n")
}

func isTerminalStreamTool(name string) bool {
	switch name {
	case "run_terminal_command", "resume_terminal_command", "resume_background_terminal":
		return true
	}
	return false
}

func responseHeading(sty Styles, name, color, badge string, onRight bool, width int) (string, string) {
	ink := ContrastInk(color, sty.Palette.OnPrimary, sty.Palette.FgBase)
	pill := lipgloss.NewStyle().Background(lipgloss.Color(color)).Foreground(lipgloss.Color(ink)).
		Padding(0, 1).Bold(true).Render(oneLine(safeChatText(name)))
	style := lipgloss.NewStyle().Foreground(lipgloss.Color(color))
	if badge != "" {
		if onRight {
			badge += " "
		} else {
			badge = " " + badge
		}
	}
	ruleLen := maxInt(0, maxInt(4, width-lipgloss.Width(pill)-5)-lipgloss.Width(badge))
	rule := style.Render(strings.Repeat("─", ruleLen))
	if onRight {
		return rule + " " + badge + pill, style.Bold(true).Render(" ┃")
	}
	return pill + badge + " " + rule, style.Bold(true).Render("┃ ")
}

// --- User Message Item ---

type UserMsgItem struct {
	receipt   <-chan time.Time
	frame     int
	cancelled bool
	Author    string
	Color     string
	Text      string
	Timestamp time.Time

	cachedOut       string
	cachedWidth     int
	cachedTheme     string
	cachedAlign     string
	cachedPct       int
	cachedHighlight string
}

func (u *UserMsgItem) IsSpinning() bool { return u.receipt != nil }
func (u *UserMsgItem) Advance() bool {
	if u.receipt == nil {
		return false
	}
	select {
	case stamp, ok := <-u.receipt:
		u.Timestamp = stamp
		u.cancelled = !ok
		u.receipt = nil
	default:
		u.frame = (u.frame + 1) % len(brailleFrames)
	}
	u.cachedOut = ""
	return true
}
func (u *UserMsgItem) Restyle(_ Styles) { u.cachedOut = "" }
func (u *UserMsgItem) Render(sty Styles, width int, _ bool) string {
	align := GetChatAlignment()
	pct := GetChatWidthPercent()
	if u.cachedOut != "" && u.cachedWidth == width && u.cachedTheme == sty.ThemeName &&
		u.cachedAlign == align && u.cachedPct == pct && u.cachedHighlight == sty.userMessageHighlight {
		return u.cachedOut
	}
	cw := capChatWidth(width)
	onRight := isUserRightAligned()
	accent := u.Color
	if accent == "" {
		accent = sty.Palette.Primary
	}
	ink := ContrastInk(accent, sty.Palette.OnPrimary, sty.Palette.FgBase)

	pill := lipgloss.NewStyle().
		Background(lipgloss.Color(accent)).
		Foreground(lipgloss.Color(ink)).
		Padding(0, 1).
		Bold(true).
		Render(u.Author)
	tsPart := ""
	if u.IsSpinning() {
		tsPart = " " + lipgloss.NewStyle().Foreground(lipgloss.Color(accent)).Render(brailleFrames[u.frame])
	} else if u.cancelled {
		tsPart = " " + uiText("steering_cancelled")
	} else if !u.Timestamp.IsZero() {
		tsPart = " " + lipgloss.NewStyle().Foreground(lipgloss.Color(accent)).Render(u.Timestamp.Format("15:04:05"))
	}
	ruleLen := maxInt(4, cw-lipgloss.Width(pill)-lipgloss.Width(tsPart)-5)
	rule := lipgloss.NewStyle().Foreground(lipgloss.Color(accent)).Render(strings.Repeat("─", ruleLen))

	bodyW := maxInt(16, cw-4)
	bodyStyle := sty.userMessageFill
	if sty.userMessageHighlight == "" {
		bodyStyle = lipgloss.NewStyle().Foreground(lipgloss.Color(sty.Palette.FgBase)).Bold(true)
	}
	body := bodyStyle.Width(bodyW).Render(safeChatText(u.Text))

	var out string
	if onRight {
		hdr := rule + tsPart + " " + pill
		bar := lipgloss.NewStyle().Foreground(lipgloss.Color(accent)).Bold(true).Render(" ┃")
		out = alignDivision(hdr+"\n"+body, bar, true, cw, width)
	} else {
		hdr := pill + tsPart + " " + rule
		bar := lipgloss.NewStyle().Foreground(lipgloss.Color(accent)).Bold(true).Render("┃ ")
		out = alignDivision(hdr+"\n"+body, bar, false, cw, width)
	}
	u.cachedOut = out
	u.cachedWidth = width
	u.cachedTheme = sty.ThemeName
	u.cachedAlign = align
	u.cachedPct = pct
	u.cachedHighlight = sty.userMessageHighlight
	return out
}

// --- AI Message Item ---

type AIMsgItem struct {
	AgentName     string
	AgentColor    string
	ModelName     string
	Thinking      string
	Content       string
	Streaming     bool
	StartedAt     time.Time
	FinishedAt    time.Time
	TurnStartedAt time.Time
	WaitDuration  time.Duration
	ToolDuration  time.Duration
	ToolCount     int
	ThinkAnim     *Anim
	GenAnim       *Anim

	pendingContent   string
	speechWaitMark   string
	speechLines      int
	speechScanned    int
	speechParagraphs *voiceParagraphQueue
	overflow         []chatOverflowRow

	cachedThinkSrc   string
	cachedThinkOut   string
	cachedThinkW     int
	cachedThinkTheme string
	cachedThinkExp   bool

	cachedBodySrc       string
	cachedBodyOut       string
	cachedBodyW         int
	cachedBodyTheme     string
	cachedBodyHighlight string

	cachedFinalOut          string
	cachedFinalW            int
	cachedFinalTheme        string
	cachedFinalExp          bool
	cachedFinalAlign        string
	cachedFinalPct          int
	cachedFinalThinkingMode string
	cachedFinalThinkSrc     string
	cachedFinalHighlight    string
}

func NewAIMsgItem(sty Styles, agentName, agentColor, modelName string) *AIMsgItem {
	item := &AIMsgItem{
		AgentName:  agentName,
		AgentColor: agentColor,
		ModelName:  modelName,
		Streaming:  true,
		StartedAt:  time.Now(),
	}
	timerFn := func() string {
		if !item.Streaming || item.StartedAt.IsZero() {
			return ""
		}
		return formatDur(time.Since(item.StartedAt))
	}
	item.ThinkAnim = NewAnim(AnimSettings{
		ID:          "think-" + agentName + "-" + fmt.Sprintf("%d", item.StartedAt.UnixNano()),
		Label:       uiText("thinking"),
		LabelColor:  sty.Palette.FgMoreSubtle,
		GradColorA:  sty.Palette.Primary,
		GradColorB:  sty.Palette.Secondary,
		Suffix:      timerFn,
		SuffixColor: sty.Palette.FgMostSubtle,
	})
	item.GenAnim = NewAnim(AnimSettings{
		ID:          "gen-" + agentName + "-" + fmt.Sprintf("%d", item.StartedAt.UnixNano()),
		Label:       uiText("responding"),
		LabelColor:  sty.Palette.FgSubtle,
		GradColorA:  sty.Palette.Primary,
		GradColorB:  sty.Palette.Accent,
		Suffix:      timerFn,
		SuffixColor: sty.Palette.FgMostSubtle,
	})
	return item
}

func (a *AIMsgItem) IsSpinning() bool {
	return a.Streaming
}

func (a *AIMsgItem) Advance() bool {
	if !a.Streaming {
		return false
	}
	c1 := a.ThinkAnim.Advance()
	c2 := a.GenAnim.Advance()
	return c1 || c2
}

func (a *AIMsgItem) Restyle(sty Styles) {
	a.cachedThinkOut = ""
	a.cachedBodyOut = ""
	a.cachedFinalOut = ""
	if a.ThinkAnim != nil {
		a.ThinkAnim.SetLabel(uiText("thinking"))
		a.ThinkAnim.SetColors(sty.Palette.FgMoreSubtle, sty.Palette.Primary, sty.Palette.Secondary, sty.Palette.FgMostSubtle)
	}
	if a.GenAnim != nil {
		a.GenAnim.SetLabel(uiText("responding"))
		a.GenAnim.SetColors(sty.Palette.FgSubtle, sty.Palette.Primary, sty.Palette.Accent, sty.Palette.FgMostSubtle)
	}
}

func (a *AIMsgItem) Render(sty Styles, width int, expanded bool) string {
	align := GetChatAlignment()
	pct := GetChatWidthPercent()
	if !a.Streaming && a.speechWaitMark == "" && a.cachedFinalOut != "" &&
		a.cachedFinalW == width && a.cachedFinalTheme == sty.ThemeName &&
		a.cachedFinalExp == expanded && a.cachedFinalAlign == align && a.cachedFinalPct == pct &&
		a.cachedFinalThinkingMode == sty.thinkingMode && a.cachedFinalHighlight == sty.agentMessageHighlight &&
		a.cachedFinalThinkSrc == a.Thinking && a.cachedBodySrc == a.Content {
		return a.cachedFinalOut
	}
	cw := capChatWidth(width)
	c := safeColor(a.AgentColor)
	if c == "39" {
		c = sty.Palette.Success
	}
	onRight := isAgentRightAligned()
	mark := lipgloss.NewStyle().Foreground(lipgloss.Color(c)).Render(a.speechWaitMark)
	agBadge, bar := responseHeading(sty, a.AgentName, c, mark, onRight, cw)

	var parts []string
	parts = append(parts, agBadge)

	if strings.TrimSpace(a.Thinking) != "" {
		switch {
		case sty.thinkingMode == "hide":
		// Keep the live activity indicator below independent of reasoning visibility.
		case !expanded && sty.thinkingMode != "show":
			parts = append(parts, sty.ThinkingLabel.Render(uiText("thinking_hint")))
		default:
			thinkW := maxInt(16, cw-6)
			if a.cachedThinkOut == "" || a.cachedThinkSrc != a.Thinking || a.cachedThinkW != thinkW || a.cachedThinkTheme != sty.ThemeName || a.cachedThinkExp != expanded {
				renderedThink := RenderQuietMarkdown(sty, strings.TrimSpace(a.Thinking), thinkW)
				tLines := strings.Split(renderedThink, "\n")
				if !expanded && len(tLines) > 8 {
					hidden := len(tLines) - 8
					tLines = append(tLines[len(tLines)-8:], sty.ThinkingLabel.Render(fmt.Sprintf(uiText("d_earlier_thinking_lines_hidden"), hidden)))
				}
				thinkBar := lipgloss.NewStyle().Foreground(lipgloss.Color(sty.Palette.FgMostSubtle)).Render("┆ ")
				a.cachedThinkOut = prefixBorderLines(strings.Join(tLines, "\n"), thinkBar)
				a.cachedThinkSrc = a.Thinking
				a.cachedThinkW = thinkW
				a.cachedThinkTheme = sty.ThemeName
				a.cachedThinkExp = expanded
			}
			parts = append(parts, a.cachedThinkOut)
		}
		if a.Streaming && strings.TrimSpace(a.Content) == "" {
			parts = append(parts, a.ThinkAnim.Render())
		}
	}

	if strings.TrimSpace(a.Content) != "" {
		bodyW := maxInt(16, cw-4)
		if a.cachedBodyOut == "" || a.cachedBodySrc != a.Content || a.cachedBodyW != bodyW ||
			a.cachedBodyTheme != sty.ThemeName || a.cachedBodyHighlight != sty.agentMessageHighlight {
			bodyStyles := sty
			if sty.agentMessageHighlight != "" {
				bodyStyles.Palette.FgBase = sty.agentMessageInk
				if fill, ok := sty.agentMessageFill.GetBackground().(lipgloss.Color); ok {
					bodyStyles.Palette.BgBase = string(fill)
				}
			}
			a.cachedBodyOut = RenderMarkdown(bodyStyles, a.Content, bodyW)
			if sty.agentMessageHighlight != "" {
				a.cachedBodyOut = sty.agentMessageFill.Width(bodyW).Render(a.cachedBodyOut)
			}
			a.cachedBodyHighlight = sty.agentMessageHighlight
			a.cachedBodySrc = a.Content
			a.cachedBodyW = bodyW
			a.cachedBodyTheme = sty.ThemeName
		}
		parts = append(parts, a.cachedBodyOut)
	} else if a.Streaming && strings.TrimSpace(a.Thinking) == "" {
		parts = append(parts, a.GenAnim.Render())
	}

	out := alignDivision(strings.Join(parts, "\n"), bar, onRight, cw, width)
	a.overflow = a.overflow[:0]
	if !a.Streaming && !a.FinishedAt.IsZero() && strings.TrimSpace(a.Content) != "" {
		out += a.renderFooter(sty, out, bar, onRight, cw, width)
	}
	if !a.Streaming && a.speechWaitMark == "" {
		a.cachedFinalOut = out
		a.cachedFinalW = width
		a.cachedFinalTheme = sty.ThemeName
		a.cachedFinalExp = expanded
		a.cachedFinalAlign = align
		a.cachedFinalPct = pct
		a.cachedFinalThinkSrc = a.Thinking
		a.cachedFinalThinkingMode = sty.thinkingMode
		a.cachedFinalHighlight = sty.agentMessageHighlight
	}
	return out
}

func (a *AIMsgItem) overflowRows() []chatOverflowRow { return a.overflow }

func (a *AIMsgItem) renderFooter(sty Styles, rendered, bar string, onRight bool, cw, width int) string {
	dur := a.FinishedAt.Sub(a.StartedAt)
	if !a.TurnStartedAt.IsZero() {
		dur = a.FinishedAt.Sub(a.TurnStartedAt) - a.WaitDuration
	}
	dur = max(0, dur, a.ToolDuration)

	const diamond = "◇ "
	available := max(1, cw-ansi.StringWidth(bar))
	done := fmt.Sprintf(uiText("done_in_s"), formatDur(dur))
	labels := []string{done}
	if a.ToolCount > 0 {
		toolWord := uiText("tool_plural")
		if a.ToolCount == 1 {
			toolWord = uiText("tool_singular")
		}
		tools := fmt.Sprintf(uiText("d_s_in_s"), a.ToolCount, toolWord, formatDur(a.ToolDuration))
		if combined := done + "  " + diamond + tools; ansi.StringWidth(diamond+combined) <= available {
			labels[0] = combined
		} else {
			labels = append(labels, tools)
		}
	}

	var footer strings.Builder
	offset := strings.Count(rendered, "\n") + 1
	labelWidth := max(1, available-ansi.StringWidth(diamond))
	for i, label := range labels {
		line := chatLine{prefix: sty.AIFooter.Render(diamond), text: label, style: sty.AIFooter, width: labelWidth}
		footer.WriteByte('\n')
		footer.WriteString(alignDivision(line.preview(), bar, onRight, cw, width))
		if ansi.StringWidth(label) > labelWidth {
			row := line.overflowAt(offset+i, a.GenAnim.settings.ID+"-footer-"+strconv.Itoa(i))
			row.wrapInScrollback = true
			if onRight {
				row.prefix = strings.Repeat(" ", max(0, width-cw)) + row.prefix
				row.rightBorder = bar
			} else {
				row.prefix = bar + row.prefix
			}
			a.overflow = append(a.overflow, row)
		}
	}
	return footer.String()
}

// --- Tool Call Item ---

type ToolCallItem struct {
	AgentName  string
	AgentColor string
	ToolName   string
	PrettyName string
	Args       map[string]any
	Summary    string
	Status     ToolStatus
	WaitLabel  string
	WaitUntil  time.Time
	StartedAt  time.Time
	FinishedAt time.Time
	Anim       *Anim

	preview               string
	searchCount, searchOK int
	fileChanges           string
	checkingIDE           bool
	params                string
	overflow              []chatOverflowRow

	cachedBodySummary string
	cachedBodyStatus  ToolStatus
	cachedBodyW       int
	cachedBodyTheme   string
	cachedBodyOut     []chatLine

	cachedFinalOut   string
	cachedFinalW     int
	cachedFinalTheme string
	cachedFinalExp   bool
	cachedFinalAlign string
	cachedFinalPct   int
}

func toolResultStatus(name, summary string) ToolStatus {
	if result, ok := decodeContractorResult(name, summary); ok {
		switch result.State {
		case "failed", "timed_out", "permission_unavailable", "rate_limited":
			return ToolStatusError
		case "cancelled":
			return ToolStatusCanceled
		}
	}
	if strings.HasPrefix(summary, "Error:") || strings.HasPrefix(summary, "MCP Error:") ||
		strings.HasPrefix(summary, "MCP Tool Execution Failed:") ||
		(isTerminalStreamTool(name) && strings.Contains(summary, "\nEXIT_ERROR: ")) {
		return ToolStatusError
	}
	return ToolStatusSuccess
}

func NewToolCallItem(sty Styles, agentName, agentColor, toolName string, args map[string]any, queued bool) *ToolCallItem {
	st := ToolStatusRunning
	if queued {
		st = ToolStatusQueued
	}
	item := &ToolCallItem{
		AgentName:  agentName,
		AgentColor: agentColor,
		ToolName:   toolName,
		PrettyName: PrettyToolName(toolName),
		Args:       args,
		Status:     st,
		StartedAt:  time.Now(),
	}
	item.params = item.formatParams()
	item.Anim = NewAnim(AnimSettings{
		ID:         "tool-" + agentName + "-" + toolName + "-" + fmt.Sprintf("%d", item.StartedAt.UnixNano()),
		GradColorA: sty.Palette.Primary,
		GradColorB: sty.Palette.Secondary,
		LabelColor: sty.Palette.FgSubtle,
		Suffix: func() string {
			if item.Status != ToolStatusRunning && item.Status != ToolStatusAwaitingPermission {
				return ""
			}
			if !item.WaitUntil.IsZero() {
				rem := time.Until(item.WaitUntil)
				if rem > 0 {
					return fmt.Sprintf(uiText("ds_remaining"), int(rem.Seconds()+0.9))
				}
				return "0s"
			}
			return formatDur(time.Since(item.StartedAt))
		},
		SuffixColor: sty.Palette.Attention,
	})
	return item
}

func (t *ToolCallItem) IsSpinning() bool {
	return t.Status == ToolStatusRunning || t.Status == ToolStatusAwaitingPermission
}

func (t *ToolCallItem) Advance() bool {
	if !t.IsSpinning() {
		return false
	}
	if !t.WaitUntil.IsZero() && time.Until(t.WaitUntil) > 0 {
		if t.WaitLabel != "" {
			t.Anim.SetLabel(t.WaitLabel)
		} else {
			t.Anim.SetLabel(uiText("rate_limit_cooldown"))
		}
	} else if t.WaitLabel != "" {
		t.Anim.SetLabel(t.WaitLabel)
	} else {
		t.Anim.SetLabel("")
	}
	return t.Anim.Advance()
}

func (t *ToolCallItem) Restyle(sty Styles) {
	t.cachedBodyOut = nil
	t.cachedBodyW = 0
	t.PrettyName = PrettyToolName(t.ToolName)
	t.cachedFinalOut = ""
	if t.Anim != nil {
		t.Anim.SetColors(sty.Palette.FgSubtle, sty.Palette.Primary, sty.Palette.Secondary, sty.Palette.Attention)
	}
}

func (t *ToolCallItem) formatParams() string {
	if t.ToolName == "search_web" {
		return ""
	}
	if strings.HasPrefix(t.ToolName, contractor.Prefix) {
		action, _ := t.Args["action"].(string)
		id, _ := t.Args["job_id"].(string)
		if id != "" {
			return oneLine(safeChatText(action + " · " + id))
		}
		prompt, _ := t.Args["prompt"].(string)
		if prompt != "" {
			return oneLine(safeChatText(action + " · " + prompt))
		}
	}
	if len(t.Args) == 0 {
		return ""
	}
	priorityKeys := []string{"filepath", "path", "command", "query", "url", "target_team", "skill_name", "section", "session_id"}
	var mainVal string
	used := map[string]bool{}
	for _, k := range priorityKeys {
		if v, ok := t.Args[k]; ok {
			s := fmt.Sprintf("%v", v)
			if s != "" {
				mainVal = strings.ReplaceAll(s, "\n", " ")
				used[k] = true
				break
			}
		}
	}
	var kvs []string
	var keys []string
	for k := range t.Args {
		if !used[k] && k != "content" && k != "search" && k != "replace" {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		kvs = append(kvs, fmt.Sprintf("%s=%v", k, t.Args[k]))
	}
	res := mainVal
	if len(kvs) > 0 {
		if res != "" {
			res += " (" + strings.Join(kvs, ", ") + ")"
		} else {
			res = "(" + strings.Join(kvs, ", ") + ")"
		}
	}
	return oneLine(safeChatText(res))
}

func (t *ToolCallItem) overflowRows() []chatOverflowRow { return t.overflow }

func (t *ToolCallItem) Render(sty Styles, width int, expanded bool) string {
	align := GetChatAlignment()
	pct := GetChatWidthPercent()
	finalized := t.Status == ToolStatusSuccess || t.Status == ToolStatusError || t.Status == ToolStatusCanceled
	if finalized && t.cachedFinalOut != "" &&
		t.cachedFinalW == width && t.cachedFinalTheme == sty.ThemeName &&
		t.cachedFinalExp == expanded && t.cachedFinalAlign == align && t.cachedFinalPct == pct &&
		t.cachedBodyStatus == t.Status && t.cachedBodySummary == t.Summary {
		return t.cachedFinalOut
	}
	cw := capChatWidth(width)

	var icon string
	switch t.Status {
	case ToolStatusSuccess:
		icon = sty.ToolSuccess.Render("✓")
	case ToolStatusError:
		icon = sty.ToolError.Render("×")
	case ToolStatusCanceled, ToolStatusQueued:
		icon = sty.ToolCanceled.Render("○")
	default:
		icon = sty.ToolPending.Render("●")
	}

	agTag := lipgloss.NewStyle().Foreground(lipgloss.Color(safeColor(t.AgentColor))).Render(oneLine(safeChatText(t.AgentName)))
	nameStr := sty.ToolName.Render(oneLine(safeChatText(t.PrettyName)))
	heading := fmt.Sprintf("%s %s %s %s", icon, agTag, sty.ToolTree.Render("→"), nameStr)
	duration := ""
	if !t.FinishedAt.IsZero() {
		duration = " " + sty.AIFooter.Render(formatDur(t.FinishedAt.Sub(t.StartedAt)))
	}

	header := []chatLine{{text: heading + duration}}
	if ansi.StringWidth(heading+duration) > cw {
		lead := icon + " "
		header[0] = chatLine{
			prefix: lead, text: strings.TrimPrefix(heading, lead), suffix: duration,
			width: max(1, cw-ansi.StringWidth(lead+duration)),
		}
	}
	expandedPhone := iphoneMode.Load() && expanded
	if t.params != "" {
		available := cw - ansi.StringWidth(heading+duration) - 1
		paramWidth := ansi.StringWidth(t.params)
		if expandedPhone && paramWidth > available {
			for text := range strings.SplitSeq(ansi.Wrap(t.params, max(1, cw-4), ""), "\n") {
				header = append(header, chatLine{prefix: "    ", text: sty.ToolParam.Render(text)})
			}
		} else if available >= min(8, paramWidth) {
			header[0] = chatLine{prefix: heading + " ", text: t.params, suffix: duration, style: sty.ToolParam, width: available}
		} else {
			header = append(header, chatLine{prefix: "    ", text: t.params, style: sty.ToolParam, width: max(1, cw-4)})
		}
	}

	summary, exitError := t.Summary, ""
	search := t.ToolName == "search_web"
	terminal := isTerminalStreamTool(t.ToolName) || t.ToolName == "background_terminal_job"
	if t.preview != "" && (!finalized || (!expanded && !strings.HasPrefix(t.ToolName, contractor.Prefix))) {
		summary = t.preview
	}
	if search {
		summary = ""
	}
	if finalized && terminal {
		// The terminal tool appends the exit status after the command output.
		trimmed := strings.TrimRight(summary, "\r\n")
		last := strings.LastIndexByte(trimmed, '\n') + 1
		if value, ok := strings.CutPrefix(trimmed[last:], "EXIT_ERROR:"); ok {
			summary = strings.TrimRight(trimmed[:last], "\r\n")
			exitError = oneLine(safeChatText(value))
		}
	}
	bodyW := max(16, cw-4)
	var body []chatLine
	result, structured := decodeContractorResult(t.ToolName, summary)
	threads, threadList := decodeContractorThreads(t.ToolName, summary)
	switch {
	case structured && finalized:
		body = contractorResultLines(sty, result, bodyW, expanded)
	case threadList && finalized:
		body = contractorThreadLines(sty, threads, bodyW, expanded)
	case search && finalized:
		body = appendStaticToolLines(body, ansi.Hardwrap(t.searchOutcome(), max(1, cw-4), true))
	case terminal && !expanded && (finalized || t.Status == ToolStatusRunning):
		if !finalized {
			body = append(body, chatLine{text: t.Anim.Render()})
		}
		if last := terminalLastLine(summary); last != "" {
			body = append(body, chatLine{text: last, style: sty.DialogHint, width: bodyW})
		}
	case t.Status == ToolStatusQueued:
		body = append(body, chatLine{text: sty.ToolCanceled.Render(uiText("queued_waiting_for_previous_tool"))})
	case t.Status == ToolStatusAwaitingPermission:
		if t.WaitLabel != "" {
			body = append(body, chatLine{text: sty.ToolWarnTag.Render(uiText("input")) + " " + t.Anim.Render()})
		} else {
			body = append(body, chatLine{text: sty.ToolWarnTag.Render(uiText("pending")) + " " + sty.DialogHint.Render(uiText("awaiting_approval")) + " " + t.Anim.Render()})
		}
	case t.Status == ToolStatusRunning:
		body = append(body, chatLine{text: t.Anim.Render()})
		if t.cachedBodyStatus != t.Status || t.cachedBodySummary != summary || t.cachedBodyW != bodyW || t.cachedBodyTheme != sty.ThemeName {
			t.cachedBodyOut = appendToolOutput(nil, sty, summary, bodyW, false)
			t.cachedBodyStatus = t.Status
			t.cachedBodySummary = summary
			t.cachedBodyW = bodyW
			t.cachedBodyTheme = sty.ThemeName
		}
		body = append(body, t.cachedBodyOut...)
	case t.Status == ToolStatusCanceled:
		body = append(body, chatLine{text: sty.ToolCanceled.Render(uiText("canceled"))})
	case t.Status == ToolStatusError:
		summary := strings.TrimSpace(safeChatText(summary))
		tag := sty.ToolErrTag.Render(uiText("error_174"))
		style := lipgloss.NewStyle().Foreground(lipgloss.Color(sty.Palette.FgSubtle))
		if strings.Contains(summary, "\n") {
			body = append(body, chatLine{text: tag})
			body = appendToolOutput(body, sty, summary, bodyW, expanded)
		} else if expanded {
			body = appendStaticToolLines(body, tag+" "+style.Width(max(10, bodyW-10)).Render(summary))
		} else {
			body = append(body, chatLine{prefix: tag + " ", text: oneLine(summary), style: style, width: max(1, bodyW-10)})
		}
	case t.Status == ToolStatusSuccess:
		switch t.ToolName {
		case "edit_file":
			fp, _ := t.Args["filepath"].(string)
			s, _ := t.Args["search"].(string)
			r, _ := t.Args["replace"].(string)
			if s != "" || r != "" {
				body = append(body, diffPreviewLines(sty, fp, s, r, bodyW, expanded)...)
			} else {
				body = appendToolOutput(body, sty, summary, bodyW, expanded)
			}
		case "save_file":
			fp, _ := t.Args["filepath"].(string)
			c, _ := t.Args["content"].(string)
			if c != "" {
				body = append(body, chatLine{text: FormatNewFileDiffHeader(sty, fp, c, bodyW)})
				body = append(body, codePreviewLines(sty, c, bodyW, 8, expanded)...)
			} else {
				body = appendToolOutput(body, sty, summary, bodyW, expanded)
			}
		default:
			body = appendToolOutput(body, sty, summary, bodyW, expanded)
		}
	}
	if !search && (!terminal || expanded) {
		body = appendToolOutput(body, sty, t.fileChanges, bodyW, expanded)
	}

	for i, line := range body {
		conn := "  │ "
		if i == len(body)-1 {
			conn = "  ╰ "
		}
		line.prefix = sty.ToolTree.Render(conn) + line.prefix
		body[i] = line
	}
	lines := append(header, body...)
	footerStart := len(lines)
	if exitError != "" && expanded {
		const padding = "    "
		label := sty.ToolError.Render(uiText("exit_error"))
		prefix := padding + label + " "
		if cw-ansi.StringWidth(prefix) < 4 {
			lines = append(lines, chatLine{text: padding + label})
			prefix = padding
		}
		available := max(1, cw-ansi.StringWidth(prefix))
		if expandedPhone && ansi.StringWidth(exitError) > available && prefix != padding {
			lines = append(lines, chatLine{text: padding + label})
			prefix, available = padding, max(1, cw-4)
		}
		if expandedPhone {
			for text := range strings.SplitSeq(ansi.Wrap(exitError, available, ""), "\n") {
				lines = append(lines, chatLine{prefix: prefix, text: sty.ToolParam.Render(text)})
			}
		} else {
			lines = append(lines, chatLine{prefix: prefix, text: exitError, style: sty.ToolParam, width: available})
		}
	}
	indent := ""
	if isAgentRightAligned() {
		indent = strings.Repeat(" ", max(0, width-cw))
	}

	clear(t.overflow)
	t.overflow = t.overflow[:0]
	rendered := make([]string, len(lines))
	for i, line := range lines {
		line.prefix = indent + line.prefix
		if line.width > 0 {
			line.width = max(1, min(line.width, width-ansi.StringWidth(line.prefix+line.suffix)))
			scroll := line.scroll || i < len(header) || i >= footerStart
			if scroll && ansi.StringWidth(line.text) > line.width {
				t.overflow = append(t.overflow, line.overflowAt(i, t.Anim.settings.ID+"-"+strconv.Itoa(i)))
			}
		}
		rendered[i] = line.preview()
	}
	out := strings.Join(rendered, "\n")
	if finalized {
		t.cachedBodyStatus = t.Status
		t.cachedBodySummary = t.Summary
		t.cachedFinalOut = out
		t.cachedFinalW = width
		t.cachedFinalTheme = sty.ThemeName
		t.cachedFinalExp = expanded
		t.cachedFinalAlign = align
		t.cachedFinalPct = pct
	}
	return out
}

// --- System / Log Item ---

type SystemLogItem struct {
	Source    string
	Text      string
	Timestamp time.Time

	cachedOut   string
	cachedWidth int
	cachedTheme string
	cachedPct   int
}

func (s *SystemLogItem) IsSpinning() bool { return false }
func (s *SystemLogItem) Advance() bool    { return false }
func (s *SystemLogItem) Restyle(_ Styles) { s.cachedOut = "" }
func (s *SystemLogItem) Render(sty Styles, width int, _ bool) string {
	pct := GetChatWidthPercent()
	if s.cachedOut != "" && s.cachedWidth == width && s.cachedTheme == sty.ThemeName && s.cachedPct == pct {
		return s.cachedOut
	}
	cw := capChatWidth(width)
	hdr := lipgloss.NewStyle().Foreground(lipgloss.Color(sty.Palette.Info)).Bold(true).Render(oneLine(safeChatText(s.Source)))
	if strings.EqualFold(s.Source, "SECURITY") {
		hdr = sty.ToastError.Render(uiText("security"))
	}
	text := safeChatText(s.Text)
	if _, pair := splitLogField(text); pair || strings.Contains(text, "\n") {
		return hdr + "\n" + renderLogBody(sty, text, max(1, cw-2))
	}
	txt := lipgloss.NewStyle().
		Foreground(lipgloss.Color(sty.Palette.FgMoreSubtle)).
		Width(maxInt(16, cw-lipgloss.Width(hdr)-2)).
		Render(s.Text)
	out := hdr + "  " + linkifyRenderedText(sty, txt)
	s.cachedOut = out
	s.cachedWidth = width
	s.cachedTheme = sty.ThemeName
	s.cachedPct = pct
	return out
}

// --- Banner Item ---

const brandColorScale = 256

type brandRGB [3]int

func brandColor(hex string, fallback brandRGB) brandRGB {
	if value, err := strconv.ParseUint(strings.TrimPrefix(hex, "#"), 16, 24); strings.HasPrefix(hex, "#") && len(hex) == 7 && err == nil {
		return brandRGB{int(value >> 16), int(value >> 8 & 255), int(value & 255)}
	}
	return fallback
}

func (c brandRGB) blend(to brandRGB, weight int) brandRGB {
	for i := range c {
		c[i] = (c[i]*(brandColorScale-weight) + to[i]*weight + brandColorScale/2) / brandColorScale
	}
	return c
}

func (c brandRGB) appendStripe(out *strings.Builder) {
	var buf [24]byte
	b := append(buf[:0], "\x1b[38;2;"...)
	for i, channel := range c {
		if i > 0 {
			b = append(b, ';')
		}
		b = strconv.AppendInt(b, int64(channel), 10)
	}
	b = append(b, 'm')
	b = append(b, "╱"...)
	out.Write(b)
}

const flourishProgressScale = 1 << 16

// The integral of log(1+9t)/log(10), sampled at 1/16 intervals and
// scaled to fixed point. This avoids per-frame logarithms in iPhone/iSH.
var logarithmicSpeedIntegral = [...]int64{0, 426, 1508, 3066, 4999, 7241, 9747, 12482, 15420, 18541, 21827, 25264, 28840, 32546, 36372, 40311, 44356}

type brandFlair struct {
	color                string
	start                time.Time
	sweep, cycle         time.Duration
	startSpeed, endSpeed int64
	logarithmic          bool
	painted              bool
}

func newBrandFlair(color string, settings config.AnimationSettings) brandFlair {
	duration, pause := settings.Flourish()
	startSpeed, endSpeed := settings.FlourishSpeeds()
	sweep := time.Duration(duration) * time.Millisecond
	return brandFlair{
		color: color, sweep: sweep, cycle: sweep + time.Duration(pause)*time.Millisecond,
		startSpeed: int64(startSpeed), endSpeed: int64(endSpeed),
		logarithmic: settings.FlourishCurve != config.FlourishCurveLinear,
	}
}

func (f brandFlair) active(now time.Time) bool {
	return !f.painted || now.Sub(f.start) < f.sweep
}

func (f brandFlair) distance(elapsed time.Duration, travel int64) int64 {
	const scale = flourishProgressScale
	t := max(0, min(elapsed, f.sweep)).Microseconds() * scale / f.sweep.Microseconds()
	// Integrate the relative speed, then divide by its full-sweep integral
	// so either curve reaches the same endpoint at the configured duration.
	integral, full := t*t/(2*scale), int64(scale/2)
	if f.logarithmic {
		const intervals = int64(len(logarithmicSpeedIntegral) - 1)
		full = logarithmicSpeedIntegral[intervals]
		bin, frac := t*intervals/scale, t*intervals%scale
		integral = logarithmicSpeedIntegral[bin]
		if bin < intervals {
			integral += (logarithmicSpeedIntegral[bin+1] - integral) * frac / scale
		}
	}
	delta := f.endSpeed - f.startSpeed
	distance := f.startSpeed*t + delta*integral
	return travel * distance / (f.startSpeed*scale + delta*full)
}

type brandTurnKey struct {
	chat  *backgroundChat // nil for a foreground turn
	agent string
}

type brandTurn struct {
	brandTurnKey
	color string
}

type brandLine struct {
	cachedOut   string
	cachedWidth int
	cachedTheme string
	prefix      string
	stripes     []brandRGB
	userFlairs  []brandFlair
	turns       []brandTurn
	current     brandTurnKey
	agentFlair  brandFlair
}

func (b *brandLine) flairActive(now time.Time) bool {
	return len(b.turns) > 0 || len(b.userFlairs) > 0 && b.userFlairs[len(b.userFlairs)-1].active(now)
}

func (b *brandLine) flash(color string, now time.Time, settings config.AnimationSettings) {
	b.discardSeenUserFlairs(now)
	b.userFlairs = append(b.userFlairs, newBrandFlair(color, settings))
	b.agentFlair = brandFlair{}
}

func (b *brandLine) startTurn(chat *backgroundChat, agent, color string) {
	key := brandTurnKey{chat, agent}
	for _, turn := range b.turns {
		if turn.brandTurnKey == key {
			return
		}
	}
	b.turns = append(b.turns, brandTurn{key, color})
}

func (b *brandLine) endTurns(chat *backgroundChat, agent string) {
	matches := func(key brandTurnKey) bool {
		return key.chat == chat && (agent == "" || key.agent == agent)
	}
	b.turns = slices.DeleteFunc(b.turns, func(turn brandTurn) bool { return matches(turn.brandTurnKey) })
	if matches(b.current) {
		b.current, b.agentFlair = brandTurnKey{}, brandFlair{}
	}
}

func (b *brandLine) discardSeenUserFlairs(now time.Time) {
	for len(b.userFlairs) > 0 && !b.userFlairs[0].active(now) {
		b.userFlairs[0] = brandFlair{}
		b.userFlairs = b.userFlairs[1:]
	}
}

func (b *brandLine) currentFlair(now time.Time, settings config.AnimationSettings) *brandFlair {
	b.discardSeenUserFlairs(now)
	if len(b.userFlairs) > 0 {
		return &b.userFlairs[0]
	}
	if len(b.turns) == 0 {
		return nil
	}
	if b.agentFlair.sweep == 0 || (b.agentFlair.painted && now.Sub(b.agentFlair.start) >= b.agentFlair.cycle) {
		turn := b.turns[0]
		copy(b.turns, b.turns[1:])
		b.turns[len(b.turns)-1] = turn
		b.current = turn.brandTurnKey
		b.agentFlair = newBrandFlair(turn.color, settings)
	}
	return &b.agentFlair
}

func (b *brandLine) render(sty Styles, width int, now time.Time, settings config.AnimationSettings) string {
	if b.cachedOut == "" || b.cachedWidth != width || b.cachedTheme != sty.ThemeName {
		b.cache(sty, width)
	}
	if len(b.stripes) == 0 {
		return b.cachedOut
	}
	flair := b.currentFlair(now, settings)
	if flair == nil {
		return b.cachedOut
	}

	// An iPhone scrollback repaint can delay the first visible frame.
	elapsed := now.Sub(flair.start)
	if flair.start.IsZero() || (!flair.painted && elapsed >= flair.sweep) {
		flair.start, elapsed = now, 0
	}
	if elapsed >= flair.sweep {
		return b.cachedOut
	}
	target := brandColor(flair.color, b.stripes[len(b.stripes)-1])
	radius := max(2, len(b.stripes)/4) * brandColorScale
	travel := int64((len(b.stripes)-1)*brandColorScale + 2*radius)
	center := int(flair.distance(elapsed, travel)) - radius
	var out strings.Builder
	out.Grow(len(b.cachedOut))
	out.WriteString(b.prefix)
	out.WriteString("\x1b[1m")
	for i, base := range b.stripes {
		distance := i*brandColorScale - center
		distance = max(distance, -distance)
		fade := max(0, brandColorScale-distance*brandColorScale/radius)
		weight := fade * fade * (3*brandColorScale - 2*fade) / (brandColorScale * brandColorScale)
		flair.painted = flair.painted || weight >= brandColorScale/4
		base.blend(target, weight).appendStripe(&out)
	}
	out.WriteString("\x1b[39;22m")
	return out.String()
}

func (b *brandLine) cache(sty Styles, width int) {
	w := max(1, width)
	label := uiText("fed_lite") + fedlite.Version()
	b.prefix = TruncateANSI(RenderGradient(label, sty.Palette.Primary, sty.Palette.Secondary), w, "…")
	b.stripes = nil
	b.cachedWidth, b.cachedTheme = width, sty.ThemeName
	if w <= len(label) {
		b.cachedOut = b.prefix
		return
	}
	b.prefix += " "
	secondary := brandColor(sty.Palette.Secondary, brandRGB{128, 128, 128})
	accent := brandColor(sty.Palette.Accent, secondary)
	count := w - len(label) - 1
	b.stripes = make([]brandRGB, count)
	var out strings.Builder
	out.WriteString(b.prefix)
	out.WriteString("\x1b[1m")
	for i := range b.stripes {
		b.stripes[i] = secondary.blend(accent, (i+1)*brandColorScale/(count))
		b.stripes[i].appendStripe(&out)
	}
	out.WriteString("\x1b[39;22m")
	b.cachedOut = out.String()
}

type BannerItem struct {
	cachedOut   string
	cachedWidth int
	cachedTheme string
}

func (b *BannerItem) IsSpinning() bool { return false }
func (b *BannerItem) Advance() bool    { return false }
func (b *BannerItem) Restyle(_ Styles) { b.cachedOut = "" }
func (b *BannerItem) Render(sty Styles, width int, _ bool) string {
	if b.cachedOut != "" && b.cachedWidth == width && b.cachedTheme == sty.ThemeName {
		return b.cachedOut
	}
	w := width
	if w < 16 {
		w = 16
	}
	name := strings.TrimSpace(uiText("fed_lite"))
	title := " " + name + " "
	titleW := len(title)
	var out string
	if w <= titleW+2 {
		out = TruncateANSI(RenderGradient(name, sty.Palette.Primary, sty.Palette.Secondary), w, "…")
	} else {
		slashes := w - titleW
		leftCount := slashes / 2
		rightCount := slashes - leftCount
		left := RenderGradient(strings.Repeat("╱", leftCount), sty.Palette.Primary, sty.Palette.Secondary)
		mid := lipgloss.NewStyle().Foreground(lipgloss.Color(sty.Palette.Accent)).Bold(true).Render(title)
		right := RenderGradient(strings.Repeat("╲", rightCount), sty.Palette.Secondary, sty.Palette.Primary)
		out = left + mid + right
	}
	b.cachedOut = out
	b.cachedWidth = width
	b.cachedTheme = sty.ThemeName
	return out
}
