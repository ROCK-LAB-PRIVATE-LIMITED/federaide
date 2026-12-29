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
	"regexp"
	"strings"
	"time"

	"github.com/rock-lab/fedlite/internal/affect"
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/session"
	"github.com/rock-lab/fedlite/internal/tools"
)

var (
	replayIntercomRe     = regexp.MustCompile(`(?s)^<AGENT_INTERCOM\s+sender="([^"]+)"[^>]*>([\s\S]*?)</AGENT_INTERCOM>$`)
	replayIntercomToolRe = regexp.MustCompile(`(?s)^<AGENT_INTERCOM_TOOL_RESPONSE\s+agent="([^"]+)"\s+tool="([^"]+)"[^>]*>([\s\S]*?)</AGENT_INTERCOM_TOOL_RESPONSE>$`)
	replayTimePrefixRe   = regexp.MustCompile(`(?i)^\s*(?:\[(?:Time|Today's date)[^\]]*\]\s*)+`)
	replayTimeExtractRe  = regexp.MustCompile(`(?i)\[Time:\s*(\d{1,2}:\d{2})(?::\d{2}(?:\.\d+)?)?(?:\s+Date:\s*(?:\d{2}/\d{2}/\d{4}|\d{4}-\d{2}-\d{2} [+-]\d{2}:\d{2}))?\]`)
	replayB64TagRe       = regexp.MustCompile(`\[ImageBase64:\s*[^\]]+\]`)
	replayB64DataRe      = regexp.MustCompile(`data:image/[a-zA-Z]+;base64,[A-Za-z0-9+/=\s]{20,}`)
	replayAttachDirRe    = regexp.MustCompile(`(?s)<!--\s*FEDLITE_ATTACH_DIR\s+path="([^"]*)"\s+count="(\d+)"\s+files="([^"]*)"\s*-->[\s\S]*?<!--\s*/FEDLITE_ATTACH_DIR\s*-->`)
	replayAttachFileRe   = regexp.MustCompile(`(?s)<!--\s*FEDLITE_ATTACH_FILE\s+path="([^"]*)"\s+lines="(\d+)"\s*-->[\s\S]*?<!--\s*/FEDLITE_ATTACH_FILE\s*-->`)
	replayLegacyFileRe   = regexp.MustCompile(`(?s)---\s+Content of\s+([^\n]+?)\s+---\n[\s\S]*?\n---\s+End of\s+[^\n]+?\s+---`)
	replayAttachImgRe    = regexp.MustCompile(`\[Attached Image:\s*([^\]]+)\]`)
	replayPasteWrapRe    = regexp.MustCompile(`(?s)<!--\s*FEDLITE_PASTE\s+label="([^"]*)"\s*-->[\s\S]*?<!--\s*/FEDLITE_PASTE\s*-->`)
	replayImgB64TokenRe  = regexp.MustCompile(`\[ImageBase64:\s*data:image/[^\]]+\]`)
)

func cleanReplayUserAttachments(s string) string {
	s = replayPasteWrapRe.ReplaceAllString(s, "$1")
	s = replayImgB64TokenRe.ReplaceAllString(s, uiText("image_pasted_label"))
	s = replayAttachDirRe.ReplaceAllStringFunc(s, func(m string) string {
		sub := replayAttachDirRe.FindStringSubmatch(m)
		if len(sub) != 4 {
			return uiText("attached_folder_generic")
		}
		return fmt.Sprintf(uiText("attached_folder_fmt"), sub[1], sub[2], sub[3])
	})
	s = replayAttachFileRe.ReplaceAllStringFunc(s, func(m string) string {
		sub := replayAttachFileRe.FindStringSubmatch(m)
		if len(sub) != 3 {
			return uiText("attached_file_generic")
		}
		return fmt.Sprintf(uiText("attached_file_lines_fmt"), sub[1], sub[2])
	})
	s = replayLegacyFileRe.ReplaceAllString(s, fmt.Sprintf(uiText("attached_file_fmt"), "$1"))
	s = replayAttachImgRe.ReplaceAllString(s, uiText("image_pasted_label"))
	return strings.TrimSpace(s)
}

func scrubReplayText(s string) string {
	s = replayB64TagRe.ReplaceAllString(s, "[ImageBase64: <data_transmitted>]")
	s = replayB64DataRe.ReplaceAllString(s, "<base64_data_omitted>")
	return s
}

func replayToolStatus(name, raw string) ToolStatus {
	if _, ok := decodeContractorResult(name, raw); ok {
		return toolResultStatus(name, raw)
	}
	t := strings.TrimSpace(raw)
	if (name == "search_web" && tools.SearchFailed(t)) || strings.HasPrefix(t, "Error:") || strings.HasPrefix(t, "Error ") ||
		strings.HasPrefix(t, "MCP Error:") || strings.HasPrefix(t, "MCP Tool Execution Failed:") {
		return ToolStatusError
	}
	return ToolStatusSuccess
}

func (m *Model) activeReplayHistory() (string, []session.HistoryMessage) {
	owner := m.orch.ActiveAgent().Name
	hist := m.orch.Sessions.GetHistory(owner)
	for _, hm := range hist {
		if hm.Role != "system" {
			return owner, hist
		}
	}
	for _, cand := range m.orch.Sessions.ActiveAgentNames() {
		ch := m.orch.Sessions.GetHistory(cand)
		for _, hm := range ch {
			if hm.Role != "system" {
				return cand, ch
			}
		}
	}
	return owner, hist
}

func (m *Model) hasChatHistory() bool {
	_, hist := m.activeReplayHistory()
	for _, hm := range hist {
		if hm.Role != "system" {
			return true
		}
	}
	return false
}

func (m *Model) replayChat() {
	owner, hist := m.activeReplayHistory()
	m.activeAI = map[string]*AIMsgItem{}
	m.activeTools = map[string][]*ToolCallItem{}
	m.agentActivities = nil
	m.agentTurns = map[string]*agentTurnState{}
	m.brand.endTurns(nil, "")

	gs := config.LoadGlobalSettings()
	uName := gs.UserName
	if uName == "" {
		uName = "User"
	}
	uColor := gs.UserColor
	if uColor == "" {
		uColor = m.sty.Palette.Primary
	}

	agColor, agModel := m.agentMeta(owner)
	newItems := m.initialChatItems()
	secrets, err := m.orch.Keystore.ManagedSecretFilter(m.orch.Paths.TeamDir())
	if err != nil {
		m.items = newItems
		return
	}
	appendRemarks := func(remarks []string) {
		for _, remark := range remarks {
			newItems = append(newItems, &UserMsgItem{Author: uName, Color: uColor, Text: cleanReplayUserAttachments(secrets.Redact(session.StripUserPromptTime(remark)))})
		}
	}

	for idx := 0; idx < len(hist); idx++ {
		hm := hist[idx]
		hm.Content = secrets.Redact(hm.Content)
		if hm.Role == "system" {
			continue
		}

		switch hm.Role {
		case "ai":
			pending := append([]session.ToolOutputRecord(nil), hm.ToolOutputs...)
			for _, tc := range hm.ToolCalls {
				var matched *session.ToolOutputRecord
				for j, out := range pending {
					if (tc.ID != "" && out.ToolCallID == tc.ID) || (tc.ID == "" && out.Name == tc.Name) {
						matched = &out
						pending = append(pending[:j], pending[j+1:]...)
						break
					}
				}
				tcItem := NewToolCallItem(m.sty, owner, agColor, tc.Name, secrets.RedactArguments(tc.Args), false)
				tcItem.StartedAt = time.Time{}
				tcItem.FinishedAt = time.Time{}
				if matched != nil {
					rawOut := matched.Content
					if rawOut == "" {
						rawOut = matched.CompressedContent
					}
					tcItem.Status = replayToolStatus(tcItem.ToolName, rawOut)
					if tcItem.ToolName != "search_web" {
						tcItem.Summary = scrubReplayText(secrets.Redact(rawOut))
					}
				} else if session.PrivateInternalTools[tc.Name] {
					tcItem.Status = ToolStatusSuccess
					tcItem.Summary = uiText("private_internal_tool_output")
				} else {
					tcItem.Status = ToolStatusCanceled
				}
				newItems = append(newItems, tcItem)
				if matched != nil {
					appendRemarks(matched.UserRemarks)
				}
			}
			for _, out := range pending {
				rawOut := out.Content
				if rawOut == "" {
					rawOut = out.CompressedContent
				}
				tcItem := NewToolCallItem(m.sty, owner, agColor, out.Name, nil, false)
				tcItem.StartedAt = time.Time{}
				tcItem.FinishedAt = time.Time{}
				tcItem.Status = replayToolStatus(tcItem.ToolName, rawOut)
				if tcItem.ToolName != "search_web" {
					tcItem.Summary = scrubReplayText(secrets.Redact(rawOut))
				}
				newItems = append(newItems, tcItem)
				appendRemarks(out.UserRemarks)
			}

			cleanAI := affect.StripAffectTags(hm.Content)
			if strings.TrimSpace(cleanAI) != "" {
				aiItem := NewAIMsgItem(m.sty, owner, agColor, agModel)
				aiItem.Streaming = false
				aiItem.StartedAt = time.Time{}
				aiItem.FinishedAt = time.Time{}
				aiItem.Content = cleanAI
				newItems = append(newItems, aiItem)
			}

		case "human":
			trimmed := strings.TrimSpace(hm.Content)
			if mm := replayIntercomRe.FindStringSubmatch(trimmed); len(mm) == 3 {
				sender := strings.TrimSpace(mm[1])
				body := strings.TrimSpace(replayTimePrefixRe.ReplaceAllString(mm[2], ""))
				sColor, sModel := m.agentMeta(sender)

				lookIdx := idx + 1
				for lookIdx < len(hist) && hist[lookIdx].Role == "human" {
					mTool := replayIntercomToolRe.FindStringSubmatch(strings.TrimSpace(hist[lookIdx].Content))
					if len(mTool) == 4 && strings.TrimSpace(mTool[1]) == sender {
						tName := strings.TrimSpace(mTool[2])
						tBody := strings.TrimSpace(mTool[3])
						tcItem := NewToolCallItem(m.sty, sender, sColor, tName, nil, false)
						tcItem.StartedAt = time.Time{}
						tcItem.FinishedAt = time.Time{}
						tcItem.Summary = scrubReplayText(tBody)
						tcItem.Status = replayToolStatus(tName, tBody)
						newItems = append(newItems, tcItem)
						lookIdx++
					} else {
						break
					}
				}

				body = affect.StripAffectTags(body)
				if strings.TrimSpace(body) != "" {
					aiItem := NewAIMsgItem(m.sty, sender, sColor, sModel)
					aiItem.Streaming = false
					aiItem.StartedAt = time.Time{}
					aiItem.FinishedAt = time.Time{}
					aiItem.Content = body
					newItems = append(newItems, aiItem)
				}
				idx = lookIdx - 1
				continue
			}

			if mTool := replayIntercomToolRe.FindStringSubmatch(trimmed); len(mTool) == 4 {
				tAgent := strings.TrimSpace(mTool[1])
				tName := strings.TrimSpace(mTool[2])
				tBody := strings.TrimSpace(mTool[3])
				sColor, _ := m.agentMeta(tAgent)
				tcItem := NewToolCallItem(m.sty, tAgent, sColor, tName, nil, false)
				tcItem.StartedAt = time.Time{}
				tcItem.FinishedAt = time.Time{}
				tcItem.Summary = scrubReplayText(tBody)
				tcItem.Status = replayToolStatus(tName, tBody)
				newItems = append(newItems, tcItem)
				continue
			}

			var ts time.Time
			if tm := replayTimeExtractRe.FindStringSubmatch(hm.Content); len(tm) > 1 {
				if parsed, err := time.Parse("15:04", tm[1]); err == nil {
					ts = parsed
				}
			}
			cleanUser := cleanReplayUserAttachments(strings.TrimSpace(replayTimePrefixRe.ReplaceAllString(hm.Content, "")))
			if cleanUser != "" {
				newItems = append(newItems, &UserMsgItem{
					Author:    uName,
					Color:     uColor,
					Text:      cleanUser,
					Timestamp: ts,
				})
			}
		}
	}

	m.items = newItems
	m.flushedCount = 0
	m.pendingClearBeforeFlush = true
	m.syncLayout()
}
