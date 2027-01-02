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
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/contractor"
)

// --- Overlay Pickers (Themes, Agents, Sessions) ---

type overlayKind int

const (
	overlayNone overlayKind = iota
	overlayTheme
	overlayAgents
	overlayTeams
	overlayTeamConflict
	overlayRunSetup
	overlaySessions
	overlayInnerLife
	overlaySettingsForm
	overlayHighlight
	overlayMCP
	overlayGitCredentials
	overlayTools
	overlayIDE
	overlaySecrets
	overlaySchedules
	overlayBackground
	overlayDispatchPolicy
	overlayContractors
	overlayVoiceWizard
)

type SessionEntry struct {
	SessionID string
	Title     string
	Agent     string
	FilePath  string
	ModTime   string
	IsNoMem   bool
}

func LoadSessionEntries(paths *config.Paths) []SessionEntry {
	nameMap := map[string]string{}
	if raw, err := os.ReadFile(filepath.Join(paths.TeamDir(), "session_names.json")); err == nil {
		_ = json.Unmarshal(raw, &nameMap)
	}

	var entries []SessionEntry
	type rawStat struct {
		entry SessionEntry
		unix  int64
	}
	var all []rawStat

	for _, pair := range []struct {
		dir   string
		noMem bool
	}{
		{paths.SessionsDir(), false},
		{paths.NoMemSessionsDir(), true},
	} {
		files, err := os.ReadDir(pair.dir)
		if err != nil {
			continue
		}
		for _, f := range files {
			if f.IsDir() || !strings.HasSuffix(f.Name(), ".json") {
				continue
			}
			info, err := f.Info()
			if err != nil {
				continue
			}
			base := strings.TrimSuffix(f.Name(), ".json")
			parts := strings.Split(base, "_")
			if len(parts) < 3 {
				continue
			}
			var sid, ag string
			if len(parts) >= 4 && parts[1] == "nomem" {
				sid = strings.Join(parts[:3], "_")
				ag = strings.Join(parts[3:], " ")
			} else {
				sid = strings.Join(parts[:2], "_")
				ag = strings.Join(parts[2:], " ")
			}
			title := nameMap[sid]
			if title == "" {
				title = sid
			}
			if pair.noMem {
				title += uiText("nomem")
			}
			all = append(all, rawStat{
				entry: SessionEntry{
					SessionID: sid,
					Title:     title,
					Agent:     ag,
					FilePath:  filepath.Join(pair.dir, f.Name()),
					ModTime:   info.ModTime().Format("Jan 02 15:04"),
					IsNoMem:   pair.noMem,
				},
				unix: info.ModTime().Unix(),
			})
		}
	}

	sort.Slice(all, func(i, j int) bool {
		return all[i].unix > all[j].unix
	})
	for _, a := range all {
		entries = append(entries, a.entry)
	}
	return entries
}

// Lip Gloss Width includes padding but excludes borders and margins.
func fullWidthDialog(style lipgloss.Style, width int) (lipgloss.Style, int) {
	width = max(1, width)
	if width <= style.GetHorizontalFrameSize() {
		style = style.Padding(0)
	}
	if width <= style.GetHorizontalFrameSize() {
		style = style.Border(lipgloss.Border{})
	}
	frame := style.GetHorizontalFrameSize()
	border := style.GetBorderLeftSize() + style.GetBorderRightSize() + style.GetMarginLeft() + style.GetMarginRight()
	return style.Width(max(1, width-border)).MaxWidth(width), max(1, width-frame)
}

// Modal rows reserve two cells for the selection marker, in addition to
// the row style's own padding. Bubbles draws the prompt and cursor outside Width.
func modalRowWidth(style lipgloss.Style, inner int) int {
	return max(0, inner-style.GetHorizontalFrameSize()-2)
}

func (m *Model) modalInputView(field *textinput.Model, width int) string {
	_, inner := fullWidthDialog(m.sty.DialogBox, width)
	available := modalRowWidth(m.sty.PopupNormal, inner)
	cells := max(1, available-ansi.StringWidth(field.Prompt)-1)
	if field.Width != cells {
		// Recompute the horizontal scroll window after a terminal resize.
		pos := field.Position()
		field.Width = cells
		field.CursorEnd()
		field.SetCursor(pos)
	}
	return ansi.Truncate(field.View(), available, "")
}

func (m *Model) renderOverlayModal(title, subtitle string, rows []string, cursor int, footer string, maxW, maxH int) string {
	sty := m.sty
	box, innerW := fullWidthDialog(sty.DialogBox, maxW)
	hdr := TruncateANSI(
		RenderGradient(title, sty.Palette.Primary, sty.Palette.Secondary)+" "+
			RenderGradient("╱╱╱", sty.Palette.Secondary, sty.Palette.Accent),
		innerW, "…",
	)
	var parts []string
	parts = append(parts, hdr)
	subH := 0
	if subtitle != "" {
		sub := sty.DialogHint.Width(innerW).Render(subtitle)
		subH = len(strings.Split(sub, "\n"))
		parts = append(parts, sub)
	}
	parts = append(parts, sty.Divider.Render(strings.Repeat("─", innerW)))

	footerRendered := sty.DialogHint.Render(m.rollLine("modal.shortcuts", footer, innerW, false))
	footerH := len(strings.Split(footerRendered, "\n"))
	maxRows := maxInt(1, maxH-(box.GetVerticalFrameSize()+3+subH+footerH))
	start := 0
	if cursor >= maxRows {
		start = cursor - maxRows + 1
	}
	end := minInt(len(rows), start+maxRows)
	for i := start; i < end; i++ {
		if i == cursor {
			line := m.rollLine("modal.selected", rows[i], modalRowWidth(sty.PopupSelected, innerW), false)
			parts = append(parts, sty.PopupSelected.Width(innerW).Render("› "+line))
		} else {
			line := TruncateANSI(rows[i], modalRowWidth(sty.PopupNormal, innerW), "…")
			parts = append(parts, sty.PopupNormal.Width(innerW).Render("  "+line))
		}
	}
	if len(rows) == 0 {
		parts = append(parts, sty.DialogHint.Render(uiText("no_items_found")))
	}
	parts = append(parts, sty.Divider.Render(strings.Repeat("─", innerW)))
	parts = append(parts, footerRendered)
	return box.Render(strings.Join(parts, "\n"))
}

// --- Inline Interactive Cards (Confirm, Clarify, Dispatch, Unlock, Setup, Settings) ---

func contractorApprovalDetails(req confirmReqMsg) string {
	if !strings.HasPrefix(req.toolName, contractor.Prefix) {
		return ""
	}
	if prompt, _ := req.args["request"].(string); prompt != "" {
		return contractor.SafeText(fmt.Sprintf(uiText("contractor_approval_detail"), PrettyToolName(req.toolName), req.args["job_id"], prompt))
	}
	action, _ := req.args["action"].(string)
	var lines []string
	switch action {
	case "start", "background":
		label := "contractor_launch_wait"
		if action == "background" {
			label = "contractor_launch_background"
		}
		lines = append(lines, uiText(label))
		if folder, _ := req.args["folder"].(string); folder != "" {
			lines = append(lines, fmt.Sprintf(uiText("contractor_approval_folder"), folder))
		}
		if prompt, _ := req.args["prompt"].(string); prompt != "" {
			lines = append(lines, uiText("contractor_launch_task")+" · "+prompt)
		}
	case "resume", "interject":
		label := "contractor_approval_resume_job"
		if action == "interject" {
			label = "contractor_approval_interject_job"
		}
		lines = append(lines, fmt.Sprintf(uiText(label), req.args["job_id"]))
		if prompt, _ := req.args["prompt"].(string); prompt != "" {
			lines = append(lines, prompt)
		}
	case "input", "stop":
		label := "contractor_approval_send_input"
		if action == "stop" {
			label = "contractor_approval_stop_job"
		}
		lines = append(lines, fmt.Sprintf(uiText(label), req.args["job_id"]))
		if action == "input" {
			if input, _ := req.args["input"].(string); input != "" {
				lines = append(lines, input)
			}
		}
	}
	return contractor.SafeText(strings.Join(lines, "\n"))
}

func showContractorApprovalDetails(req confirmReqMsg) (confirmReqMsg, string) {
	if req.args["approval_view"] != contractor.ApprovalFull {
		return req, ""
	}
	detail := contractorApprovalDetails(req)
	req.detailsShown = detail != ""
	return req, detail
}

func renderConfirmCard(sty Styles, req confirmReqMsg, width int) string {
	box, innerW := fullWidthDialog(sty.DialogBox, width)
	hdr := sty.ToastWarn.Render(uiText("approval_required")) + " " +
		sty.ToolName.Render(req.agent+" → "+PrettyToolName(req.toolName))

	var preview string
	contractorDetails := contractorApprovalDetails(req)
	mcpDraft, _ := req.args["draft"].(string)
	if contractorDetails != "" {
		compact := contractorDetails
		if prompt, _ := req.args["request"].(string); prompt != "" {
			compact = contractor.ApprovalPreview(prompt)
		}
		lines := strings.SplitN(safeChatText(compact), "\n", 4)
		for i := range lines {
			lines[i] = TruncateANSI(strings.ReplaceAll(lines[i], "\n", " "), innerW, "…")
		}
		preview = sty.DialogHint.Render(strings.Join(lines, "\n"))
	} else {
		switch req.toolName {
		case "propose_mcp":
			review, _ := req.args["review"].(string)
			server, _ := req.args["server"].(string)
			preview = sty.DialogHint.Width(innerW).Render(safeChatText(server) + "\n" + safeChatText(review))
			if mcpDraft != "" {
				preview += "\n" + RenderCodePreview(sty, "mcp.json", mcpDraft, innerW, 8, false)
			}
		case "edit_file":
			fp, _ := req.args["filepath"].(string)
			s, _ := req.args["search"].(string)
			r, _ := req.args["replace"].(string)
			preview = sty.DialogHint.Render(uiText("file")+fp) + "\n" + RenderDiff(sty, s, r, innerW, false)
		case "save_file":
			fp, _ := req.args["filepath"].(string)
			c, _ := req.args["content"].(string)
			preview = sty.DialogHint.Render(uiText("file")+fp) + "\n" + RenderCodePreview(sty, fp, c, innerW, 8, false)
		case "read":
			p, _ := req.args["path"].(string)
			if p == "" {
				p = "."
			}
			preview = sty.DialogHint.Render(uiText("path") + p)
		case "perform_research":
			topic, _ := req.args["topic"].(string)
			instructions, _ := req.args["specific_instructions"].(string)
			preview = sty.DialogHint.Width(innerW).Render(uiText("research_confirmation") + "\n" + cleanMCPText(strings.TrimSpace(topic+"\n"+instructions)))
		case "search_web_images":
			q, _ := req.args["query"].(string)
			d, _ := req.args["download_dir"].(string)
			preview = sty.DialogHint.Width(innerW).Render(cleanMCPText(strings.TrimSpace(q + " " + d)))
		case "docx", "xlsx", "pptx":
			p, _ := req.args["path"].(string)
			out, _ := req.args["output_path"].(string)
			action, _ := req.args["action"].(string)
			label := action + " " + p
			if out != "" {
				label += " → " + out
			}
			preview = sty.DialogHint.Width(innerW).Render(cleanMCPText(label))
		case "renderpdf":
			outP, _ := req.args["output_path"].(string)
			mdP, _ := req.args["markdown_path"].(string)
			mdTxt, _ := req.args["markdown"].(string)
			if outP == "" {
				outP = uiText("default_in_workspace")
			}
			if mdP != "" {
				preview = sty.DialogHint.Render(uiText("output") + outP + uiText("dialog_source") + mdP)
			} else {
				preview = sty.DialogHint.Render(uiText("output")+outP) + "\n" + RenderCodePreview(sty, "doc.md", mdTxt, innerW, 8, false)
			}
		case "run_terminal_command":
			cmd, _ := req.args["command"].(string)
			preview = RenderCodePreview(sty, "cmd.sh", cmd, innerW, 6, false)
		default:
			b, _ := json.MarshalIndent(req.args, "", "  ")
			preview = RenderCodePreview(sty, "args.json", string(b), innerW, 8, false)
		}

	}
	hint := sty.DialogHint.Render(uiText("type_y_to_allow_n"))

	if contractorDetails != "" || req.toolName == "propose_mcp" && mcpDraft != "" {
		label := "contractor_expand_approval"
		if req.detailsShown {
			label = "contractor_review_full_request"
		}
		hint = sty.DialogHint.Width(innerW).Render(uiText(label)) + "\n" + hint
	}
	return box.
		BorderForeground(lipgloss.Color(sty.Palette.Warning)).
		Render(hdr + "\n\n" + preview + "\n\n" + hint)
}

func (m *Model) renderClarifyCard(req clarifyReqMsg, selectedIdx int, typed string, width int) string {
	sty := m.sty
	box, innerW := fullWidthDialog(sty.DialogBox, width)
	hdr := sty.ToastInfo.Render(uiText("clarification")) + " " + sty.DialogTitle.Render(req.agent+uiText("asks"))

	var body []string
	body = append(body, hdr)
	if question := strings.TrimSpace(ansi.Strip(req.question)); question != "" {
		body = append(body, "", ansi.Hardwrap(question, innerW, false))
	}
	if len(req.options) > 0 {
		body = append(body, "")
		for i, opt := range req.options {
			mark := lipgloss.NewStyle().Foreground(lipgloss.Color(sty.Palette.FgMostSubtle)).Render("○")
			txtStyle := lipgloss.NewStyle().Foreground(lipgloss.Color(sty.Palette.FgSubtle))
			if typed == "" && i == selectedIdx {
				mark = lipgloss.NewStyle().Foreground(lipgloss.Color(sty.Palette.Secondary)).Bold(true).Render("◉")
				txtStyle = lipgloss.NewStyle().Foreground(lipgloss.Color(sty.Palette.FgBase)).Bold(true)
			}
			prefix := fmt.Sprintf("  %s %d) ", mark, i+1)
			opt = oneLine(opt)
			available := max(1, innerW-lipgloss.Width(prefix))
			if typed == "" && i == selectedIdx {
				opt = m.rollLine("clarify.selected", opt, available, false)
			} else {
				opt = TruncateANSI(opt, available, "…")
			}
			body = append(body, prefix+txtStyle.Render(opt))
		}
		body = append(body, "", sty.DialogHint.Render(uiText("use_enter_to_pick_an")))
	} else {
		body = append(body, "", sty.DialogHint.Render(uiText("type_your_response_and_press")))
	}
	return box.
		BorderForeground(lipgloss.Color(sty.Palette.Info)).
		Render(strings.Join(body, "\n"))
}

func renderDispatchCard(sty Styles, req dispatchReqMsg, width int) string {
	box, innerW := fullWidthDialog(sty.DialogBox, width)
	hdr := sty.ToastInfo.Render(uiText("incoming_team_dispatch")) + " " + sty.DialogTitle.Render(uiText("from_team")+req.sender)
	att := uiText("no_attachments")
	if len(req.attachments) > 0 {
		att = fmt.Sprintf(uiText("attachments_d_s"), len(req.attachments), strings.Join(req.attachments, ", "))
	}
	hint := sty.DialogHint.Render(uiText("press_enter_or_y_to"))
	return box.
		BorderForeground(lipgloss.Color(sty.Palette.Accent)).
		Render(hdr + "\n\n" + RenderMarkdown(sty, req.instruction, innerW) + "\n\n" + sty.DialogHint.Render(att) + "\n" + hint)
}

func renderTerminalInputCard(sty Styles, req termInputReqMsg, width int) string {
	box, innerW := fullWidthDialog(sty.DialogBox, width)
	badge := sty.ToastInfo.Render(uiText("terminal_input"))
	borderCol := sty.Palette.Info
	hint := uiText("enter_send_to_terminal_empty")
	if req.isSecret {
		badge = sty.ToastWarn.Render(uiText("terminal_password"))
		borderCol = sty.Palette.Warning
		hint = uiText("hidden_entry_sent_directly_to")
	}
	hdr := badge + "  " + sty.ToolName.Render(oneLine(safeChatText(req.agent+" → "+req.command))) + " " + sty.DialogHint.Render("["+oneLine(safeChatText(req.sessionID))+"]")
	preview := RenderCodePreview(sty, "pty.txt", req.prompt, innerW, 8, false)
	return box.
		BorderForeground(lipgloss.Color(borderCol)).
		Render(hdr + "\n\n" + preview + "\n\n" + sty.DialogHint.Render(hint))
}

func renderUnlockCard(sty Styles, width int) string {
	box, innerW := fullWidthDialog(sty.DialogBox, width)
	hdr := TruncateANSI(sty.ToastWarn.Render(uiText("keystore_locked"))+" "+sty.DialogTitle.Render(uiText("master_password_required")), innerW, "…")
	msg := uiText("enter_your_master_password_to_unlock_saved")
	return box.
		BorderForeground(lipgloss.Color(sty.Palette.Warning)).
		Render(hdr + "\n\n" + sty.DialogHint.Width(innerW).Render(msg))
}
