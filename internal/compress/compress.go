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

package compress

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/rock-lab/fedlite/internal/affect"
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/i18n"
	"github.com/rock-lab/fedlite/internal/llm"
	"github.com/rock-lab/fedlite/internal/session"
	"github.com/rock-lab/fedlite/internal/store"
)

var (
	summaryHeaderRe  = regexp.MustCompile(`(?i)^(?:#+\s*)?\[?SYSTEM HISTORICAL RECALL SUMMARY\]?:?\s*`)
	watermarkTagRe   = regexp.MustCompile(`<!--\s*WATERMARK:[^>]*-->\s*`)
	stubIDRe         = regexp.MustCompile(`id="(\d+)"`)
	fullStubTagRe    = regexp.MustCompile(`(?s)<AGENT_INTERCOM_TOOL_RESPONSE[^>]*id="(\d+)"[^>]*>.*?</AGENT_INTERCOM_TOOL_RESPONSE>`)
	attachedImgRe    = regexp.MustCompile(`\[Attached Image:\s*(.*?)\]`)
	b64ImgTagRe      = regexp.MustCompile(`\[ImageBase64:\s*(data:image/([a-zA-Z0-9+.-]+);base64,([^\]]+))\]`)
	b64ImgStripRe    = regexp.MustCompile(`\[ImageBase64:\s*data:image/[a-zA-Z0-9+.-]+;base64,[^\]]+\]`)
	intercomSenderRe = regexp.MustCompile(`<AGENT_INTERCOM\s+sender="([^"]+)">`)
	intercomToolAgRe = regexp.MustCompile(`<AGENT_INTERCOM_TOOL_RESPONSE\s+agent="([^"]+)"`)
)

func EstimateHistoryTokens(history []session.HistoryMessage, agent config.AgentConfig) float64 {
	charPerTok := agent.TokenEquivalentCharNumber
	if charPerTok <= 0 {
		charPerTok = 3.9
	}
	totalChars := 0
	for _, hm := range history {
		totalChars += len(hm.Content) + len(hm.SentAt)
		if hm.Turn != nil {
			totalChars += len(hm.Turn.Assignment)
			if agent.EnableEmotions && agent.AffectHistory == "persistent" {
				totalChars += len(hm.Turn.InnerState)
			}
		}
		if len(hm.ToolCalls) > 0 {
			if b, err := json.Marshal(hm.ToolCalls); err == nil {
				totalChars += len(b)
			}
		}
		for _, out := range hm.ToolOutputs {
			if out.CompressedContent != "" {
				totalChars += len(out.CompressedContent)
			} else {
				totalChars += len(out.Content)
			}
			for _, remark := range out.UserRemarks {
				totalChars += len(remark)
			}
		}
	}
	return float64(totalChars) / charPerTok
}

// ApplyMinicompressIfNeeded mirrors toolbox.apply_minicompress_if_needed verbatim.
func ApplyMinicompressIfNeeded(
	ctx context.Context,
	client *llm.Client,
	pacer *llm.Pacer,
	toolName string,
	toolArgs map[string]any,
	resultStr string,
	agent config.AgentConfig,
	logFn func(string),
) (compressedOrOrig string, rawOrig string) {
	if resultStr == "" {
		return resultStr, resultStr
	}
	maxTokens := agent.MaxTokens
	if maxTokens <= 0 {
		maxTokens = 256000
	}
	charPerTok := agent.TokenEquivalentCharNumber
	if charPerTok <= 0 {
		charPerTok = 3.9
	}
	totalChars := len(resultStr)
	estTokens := float64(totalChars) / charPerTok
	if estTokens <= float64(maxTokens) {
		return resultStr, resultStr
	}

	if logFn != nil {
		logFn(fmt.Sprintf("Minicompress: Tool '%s' output (%.0f tokens) exceeds %s's max_tokens (%d). Summarizing...",
			toolName, estTokens, agent.Name, maxTokens))
	}

	model, baseURL, apiKey := client.ResolveEndpoint(agent)
	if apiKey == "" {
		return resultStr, resultStr
	}

	argsBytes, _ := json.MarshalIndent(toolArgs, "", "  ")
	argsStr := string(argsBytes)

	maxChunkChars := int(float64(maxTokens) * charPerTok)
	effChunkChars := maxChunkChars - 4000
	if effChunkChars < 1000 {
		effChunkChars = 1000
	}

	startIdx := 0
	endIdx := totalChars
	if effChunkChars < endIdx {
		endIdx = effChunkChars
	}
	chunk := resultStr[startIdx:endIdx]
	pct := int((float64(endIdx) / float64(totalChars)) * 100)
	if logFn != nil {
		logFn(fmt.Sprintf("Minicompress (%s): Pass 1 (chars %d..%d/%d, %d%% covered)...", toolName, startIdx, endIdx, totalChars, pct))
	}

	prompt1 := fmt.Sprintf(`You are an autonomous AI summarization agent performing a minicompress operation on a large tool output.

ORIGINAL TOOL CALL:
Tool Name: %s
Arguments: %s

TOOL OUTPUT (CHUNK: characters %d to %d of %d, end of output):
"""
%s
"""

TASK:
Provide a concise, highly technical summary of this tool output. Retain all key facts, error messages, findings, code snippets, numbers, file paths, and actionable data relevant to the original tool call.`,
		toolName, argsStr, startIdx, endIdx, totalChars, chunk)

	res, err := llm.ResilientInvoke(ctx, client, pacer, llm.ChatRequest{
		TimeoutSeconds:  agent.RequestTimeoutSeconds(),
		Model:           model,
		BaseURL:         baseURL,
		APIKey:          apiKey,
		Messages:        []llm.Message{{Role: llm.RoleUser, Content: prompt1}},
		Temperature:     0.0,
		ReasoningEffort: agent.ReasoningEffort,
	}, logFn)
	if err != nil {
		if logFn != nil {
			logFn(fmt.Sprintf("Minicompress failed: %v. Returning original output.", err))
		}
		return resultStr, resultStr
	}
	summary := strings.TrimSpace(res.Content)
	if summary == "" || res.OutputLimitReached {
		return resultStr, resultStr
	}

	passNum := 1
	for endIdx < totalChars {
		if ctx.Err() != nil {
			return resultStr, resultStr
		}
		passNum++
		startIdx = endIdx
		avail := maxChunkChars - len(summary) - 4000
		if avail < 1000 {
			avail = 1000
		}
		endIdx = startIdx + avail
		if endIdx > totalChars {
			endIdx = totalChars
		}
		chunk = resultStr[startIdx:endIdx]
		pct = int((float64(endIdx) / float64(totalChars)) * 100)
		if logFn != nil {
			logFn(fmt.Sprintf("Minicompress (%s): Pass %d (chars %d..%d/%d, %d%% covered)...", toolName, passNum, startIdx, endIdx, totalChars, pct))
		}

		promptN := fmt.Sprintf(`You are an autonomous AI summarization agent performing a minicompress operation on a large tool output.

ORIGINAL TOOL CALL:
Tool Name: %s
Arguments: %s

EXISTING SUMMARY (of preceding tool output):
"""
%s
"""

SUBSEQUENT TOOL OUTPUT CHUNK (characters %d to %d of %d):
"""
%s
"""

TASK:
Analyze the subsequent tool output chunk above. Determine if this subsequent content contains relevant information that should be integrated into the summary.
Update and synthesize the summary so that it accurately and comprehensively covers all relevant information from both the existing summary and the subsequent chunk. Retain all critical technical details, errors, paths, and results relevant to the original tool call.`,
			toolName, argsStr, summary, startIdx, endIdx, totalChars, chunk)

		res, err = llm.ResilientInvoke(ctx, client, pacer, llm.ChatRequest{
			TimeoutSeconds:  agent.RequestTimeoutSeconds(),
			Model:           model,
			BaseURL:         baseURL,
			APIKey:          apiKey,
			Messages:        []llm.Message{{Role: llm.RoleUser, Content: promptN}},
			Temperature:     0.0,
			ReasoningEffort: agent.ReasoningEffort,
		}, logFn)
		if err != nil {
			if logFn != nil {
				logFn(fmt.Sprintf("Minicompress failed: %v. Returning original output.", err))
			}
			return resultStr, resultStr
		}
		summary = strings.TrimSpace(res.Content)
		if summary == "" || res.OutputLimitReached {
			return resultStr, resultStr
		}
	}

	if logFn != nil {
		logFn(fmt.Sprintf("Minicompress (%s) complete: Condensed %d chars into %d chars.", toolName, totalChars, len(summary)))
	}
	finalSummary := fmt.Sprintf("[MINICOMPRESS SUMMARY - Output exceeded agent token limit (%.0f tokens > %d tokens max)]\nOriginal Tool: %s\n\n%s",
		estTokens, maxTokens, toolName, summary)
	return finalSummary, resultStr
}

func GetLastResponderAgent(
	sm *session.SessionManager,
	am *session.AgentManager,
	client *llm.Client,
	currentAgentName string,
) *config.AgentConfig {
	history := sm.GetHistory(currentAgentName)
	for i := len(history) - 1; i >= 0; i-- {
		msg := history[i]
		if msg.Role == "human" && msg.Content != "" {
			if m := intercomSenderRe.FindStringSubmatch(msg.Content); len(m) > 1 {
				sName := strings.TrimSpace(m[1])
				if sName != currentAgentName {
					if a, ok := am.GetAgent(sName); ok {
						if _, _, key := client.ResolveEndpoint(a); key != "" {
							return &a
						}
					}
				}
			}
			if m := intercomToolAgRe.FindStringSubmatch(msg.Content); len(m) > 1 {
				sName := strings.TrimSpace(m[1])
				if sName != currentAgentName {
					if a, ok := am.GetAgent(sName); ok {
						if _, _, key := client.ResolveEndpoint(a); key != "" {
							return &a
						}
					}
				}
			}
		} else if msg.Role == "ai" {
			break
		}
	}

	for _, oName := range sm.ActiveAgentNames() {
		if oName == currentAgentName {
			continue
		}
		oHist := sm.GetHistory(oName)
		if len(oHist) > 0 && oHist[len(oHist)-1].Role == "ai" {
			if a, ok := am.GetAgent(oName); ok {
				if _, _, key := client.ResolveEndpoint(a); key != "" {
					return &a
				}
			}
		}
	}
	return nil
}

func CheckAndRunPrecompress(
	ctx context.Context,
	paths *config.Paths,
	db *store.DB,
	sm *session.SessionManager,
	am *session.AgentManager,
	client *llm.Client,
	pacer *llm.Pacer,
	agent config.AgentConfig,
	incomingPrompt string,
	logFn func(string),
) {
	history := sm.GetHistory(agent.Name)
	if len(history) <= 1 {
		return
	}
	maxTokens := agent.MaxTokens
	if maxTokens <= 0 {
		maxTokens = 256000
	}
	charPerTok := agent.TokenEquivalentCharNumber
	if charPerTok <= 0 {
		charPerTok = 3.9
	}
	estTokens := EstimateHistoryTokens(history, agent) + (float64(len(incomingPrompt)) / charPerTok)
	if estTokens > float64(maxTokens) {
		mode := strings.ToLower(config.LoadGlobalSettings().PrecompressMode)
		var borrowed *config.AgentConfig
		if mode == "borrow" {
			borrowed = GetLastResponderAgent(sm, am, client, agent.Name)
		}
		if logFn != nil {
			borrowMsg := " (using self fallback)"
			if borrowed != nil {
				borrowMsg = fmt.Sprintf(" (delegating to %s's model)", borrowed.Name)
			}
			logFn(fmt.Sprintf("Pre-compress: %s's context (%.0f tokens) exceeds limit (%d)%s. Compressing history before execution...",
				agent.Name, estTokens, maxTokens, borrowMsg))
		}
		CompressHistory(ctx, paths, db, sm, client, pacer, agent, true, incomingPrompt, borrowed, logFn)
	}
}

func CheckAndRunAutocompress(
	ctx context.Context,
	paths *config.Paths,
	db *store.DB,
	sm *session.SessionManager,
	client *llm.Client,
	pacer *llm.Pacer,
	agent config.AgentConfig,
	logFn func(string),
) {
	history := sm.GetHistory(agent.Name)
	if len(history) <= 1 {
		return
	}
	maxTokens := agent.MaxTokens
	if maxTokens <= 0 {
		maxTokens = 256000
	}
	estTokens := EstimateHistoryTokens(history, agent)
	if estTokens > float64(maxTokens) {
		if logFn != nil {
			logFn(fmt.Sprintf("Post-compress: %s's context (%.0f tokens) exceeded max_tokens (%d). Running autocompress...",
				agent.Name, estTokens, maxTokens))
		}
		CompressHistory(ctx, paths, db, sm, client, pacer, agent, true, "", nil, logFn)
	}
}

// A header or watermark alone cannot replace the original conversation.
func summaryBody(text string) string {
	text = summaryHeaderRe.ReplaceAllString(strings.TrimSpace(text), "")
	return strings.TrimSpace(watermarkTagRe.ReplaceAllString(text, ""))
}

func usableSummary(res llm.ChatResponse) bool {
	return !res.OutputLimitReached && summaryBody(res.Content) != ""
}

func CompressHistory(
	ctx context.Context,
	paths *config.Paths,
	db *store.DB,
	sm *session.SessionManager,
	client *llm.Client,
	pacer *llm.Pacer,
	agent config.AgentConfig,
	isAutocompress bool,
	incomingQuery string,
	borrowedAgent *config.AgentConfig,
	logFn func(string),
) {
	if logFn != nil {
		if isAutocompress {
			logFn(i18n.Tf("log_postcompress_analyzing", "Post-compress: Analyzing chat history for %s...", agent.Name))
		} else {
			logFn(i18n.Tf("log_analyzing_history", "Analyzing chat history for %s...", agent.Name))
		}
	}

	history := sm.GetHistory(agent.Name)
	if len(history) == 0 {
		return
	}
	defer llm.BeginActivity(ctx, "compression")()
	initialTokens := EstimateHistoryTokens(history, agent)

	existingSummary := ""
	startIdx := 1
	if len(history) > 1 && history[1].Role == "ai" && strings.Contains(history[1].Content, "[SYSTEM HISTORICAL RECALL SUMMARY]") {
		s := summaryHeaderRe.ReplaceAllString(history[1].Content, "")
		s = watermarkTagRe.ReplaceAllString(s, "")
		existingSummary = strings.TrimSpace(s)
		startIdx = 2
	}

	var toSummarize []session.HistoryMessage
	var verbatimSuffix []session.HistoryMessage
	if isAutocompress {
		if len(history) <= startIdx {
			return
		}
		toSummarize = history[startIdx:]
	} else {
		keepCount := config.LoadGlobalSettings().KeepVerbatimCount
		if keepCount < 1 {
			keepCount = 1
		}
		threshold := startIdx + keepCount
		if len(history) <= threshold {
			if logFn != nil {
				logFn(fmt.Sprintf("Chat history is too short to compress safely (requires > %d turns).", threshold))
			}
			return
		}
		split := len(history) - keepCount
		toSummarize = history[startIdx:split]
		verbatimSuffix = history[split:]
	}

	var formatted []string
	for _, msg := range toSummarize {
		roleDisp := "Agent"
		if msg.Role == "human" {
			roleDisp = "User"
		}
		txt := msg.Content
		for _, out := range msg.ToolOutputs {
			c := out.CompressedContent
			if c == "" {
				c = out.Content
			}
			c = session.AppendToolRemarks(c, out.UserRemarks)
			tName := out.Name
			if tName == "" {
				tName = "Unknown"
			}
			txt += fmt.Sprintf("\n[Tool %s Output]: %s", tName, c)
		}
		formatted = append(formatted, fmt.Sprintf("[%s]: %s", roleDisp, txt))
	}
	historyText := strings.Join(formatted, "\n")

	// Preserve tool stubs from the compressed region
	seenStubIDs := map[string]bool{}
	for _, msg := range verbatimSuffix {
		for _, out := range msg.ToolOutputs {
			if out.GlobalID != 0 {
				seenStubIDs[fmt.Sprintf("%d", out.GlobalID)] = true
			}
		}
		for _, m := range stubIDRe.FindAllStringSubmatch(msg.Content, -1) {
			seenStubIDs[m[1]] = true
		}
	}

	var preservedStubs []string
	for _, msg := range toSummarize {
		for _, out := range msg.ToolOutputs {
			if out.GlobalID != 0 {
				gidStr := fmt.Sprintf("%d", out.GlobalID)
				if !seenStubIDs[gidStr] {
					seenStubIDs[gidStr] = true
					tName := out.Name
					if tName == "" {
						tName = "tool"
					}
					argsStr := out.Args
					if argsStr == "" {
						argsStr = "None"
					}
					stub := fmt.Sprintf("[Tool Output Hidden]\n- Tool Name: %s\n- Result ID: %d\n- Arguments: %s\n- Time: %s\n- Action: Use get_toolresult(ids=[%d]) to read output. (Combine multiple IDs into one list e.g. ids=[%d, ...])",
						tName, out.GlobalID, argsStr, out.Timestamp, out.GlobalID, out.GlobalID)
					preservedStubs = append(preservedStubs, fmt.Sprintf("<AGENT_INTERCOM_TOOL_RESPONSE agent=\"%s\" tool=\"%s\" id=\"%d\">\n%s\n</AGENT_INTERCOM_TOOL_RESPONSE>",
						agent.Name, tName, out.GlobalID, stub))
				}
			}
		}
		if strings.Contains(msg.Content, "<AGENT_INTERCOM_TOOL_RESPONSE") {
			for _, m := range fullStubTagRe.FindAllStringSubmatch(msg.Content, -1) {
				if !seenStubIDs[m[1]] {
					seenStubIDs[m[1]] = true
					preservedStubs = append(preservedStubs, m[0])
				}
			}
		}
	}

	// Preserve image attachments and base64 images
	var extractedImageTags []string
	seenImg := map[string]bool{}

	for _, m := range attachedImgRe.FindAllStringSubmatch(historyText, -1) {
		tag := m[0]
		if !seenImg[tag] {
			seenImg[tag] = true
			extractedImageTags = append(extractedImageTags, tag)
		}
	}

	compressDir := filepath.Join(paths.SessionsDir(), "compressed_images")
	_ = os.MkdirAll(compressDir, 0o755)
	for _, m := range b64ImgTagRe.FindAllStringSubmatch(historyText, -1) {
		fullData := strings.NewReplacer("\n", "", "\r", "", " ", "").Replace(strings.TrimSpace(m[1]))
		ext := m[2]
		b64Data := strings.NewReplacer("\n", "", "\r", "", " ", "").Replace(strings.TrimSpace(m[3]))
		if strings.ContainsAny(fullData, "{}") || strings.Contains(fullData, "b64_str") || strings.Contains(fullData, "base64data") {
			continue
		}
		rawBytes, err := base64.StdEncoding.DecodeString(b64Data)
		if err != nil {
			continue
		}
		fname := fmt.Sprintf("compressed_%d_%d.%s", time.Now().UnixMilli(), len(extractedImageTags), ext)
		fpath := filepath.Join(compressDir, fname)
		if err := os.WriteFile(fpath, rawBytes, 0o644); err == nil {
			newTag := fmt.Sprintf("[Attached Image: %s]", fpath)
			if !seenImg[newTag] {
				seenImg[newTag] = true
				extractedImageTags = append(extractedImageTags, newTag)
			}
		}
	}
	historyText = b64ImgStripRe.ReplaceAllString(historyText, "[ImageBase64: <data_transmitted>]")

	var visionParts []llm.ContentPart
	if agent.IsCapableVision && len(extractedImageTags) > 0 {
		var imageTags []string
		for _, tag := range extractedImageTags {
			if !strings.HasSuffix(strings.ToLower(strings.TrimSuffix(tag, "]")), ".pdf") {
				imageTags = append(imageTags, tag)
			}
		}
		attachment := llm.Message{Role: llm.RoleUser, Content: strings.Join(imageTags, "\n")}
		processed := client.PreprocessMessages(ctx, []llm.Message{attachment}, true, paths.WorkspaceDir())
		visionParts = processed[0].Parts
	}

	buildPrompt := func(chunk string, isRolling bool, existingSum string) string {
		querySec := ""
		if strings.TrimSpace(incomingQuery) != "" {
			querySec = fmt.Sprintf("\nTARGET INCOMING USER QUERY / DIRECTIVE (Retain all context required to answer this):\n\"\"\"\n%s\n\"\"\"\n", strings.TrimSpace(incomingQuery))
		}
		if isRolling && existingSum != "" {
			return fmt.Sprintf(`You are an autonomous AI summarization worker compressing conversation history on behalf of %s.
Write from %s's first-person perspective ("I", "my") so %s seamlessly retains its memory.
%s
EXISTING SUMMARY OF PRIOR CONVERSATION:
"""
%s
"""

SUBSEQUENT CONVERSATION CHUNK:
"""
%s
"""

TASK:
Synthesize the existing summary and the subsequent conversation chunk into an updated, dense Markdown state summary from %s's perspective.
Preserve all user requirements, key actions, code decisions, file paths, variables, and context needed to address the incoming directive.`,
				agent.Name, agent.Name, agent.Name, querySec, existingSum, chunk, agent.Name)
		}
		return fmt.Sprintf(`You are an autonomous AI summarization worker compressing conversation history on behalf of %s.
Write the summary in the first-person perspective ("I", "my") from %s's perspective so %s seamlessly remembers its actions and dialogue.
%s
Analyze the conversation history below. Generate a dense, technical, and precise Markdown state summary.

The summary MUST capture:
1. User Directives & Intent: What the user asked for, constraints, and requirements.
2. Actions & Tool Outcomes: Actions/tools executed and findings.
3. Active project paths, files edited, and workspace parameters.
4. Hard technical decisions, architectures, and discovered issues.
5. Pending tasks and established facts.

If you see a message starting with [SYSTEM HISTORICAL RECALL SUMMARY], integrate its details while updating with new progress.
Do not lose technical specificity (filenames, code snippets, functions, paths).

CONVERSATION TO SUMMARIZE:
%s`, agent.Name, agent.Name, agent.Name, querySec, chunk)
	}

	var rawText string
	if borrowedAgent != nil {
		bModel, bURL, bKey := client.ResolveEndpoint(*borrowedAgent)
		if bKey != "" {
			p := buildPrompt(historyText, existingSummary != "", existingSummary)
			msg := llm.Message{Role: llm.RoleUser, Content: p}
			if agent.IsCapableVision && len(visionParts) > 0 {
				msg.Parts = append([]llm.ContentPart{{Type: "text", Text: p}}, visionParts...)
			}
			res, err := llm.ResilientInvoke(ctx, client, pacer, llm.ChatRequest{
				TimeoutSeconds:  borrowedAgent.RequestTimeoutSeconds(),
				Model:           bModel,
				BaseURL:         bURL,
				APIKey:          bKey,
				Messages:        []llm.Message{msg},
				Temperature:     0,
				ReasoningEffort: borrowedAgent.ReasoningEffort,
			}, logFn)
			if err == nil && usableSummary(res) {
				rawText = strings.TrimSpace(res.Content)
			} else if err != nil && logFn != nil {
				logFn(fmt.Sprintf("Delegated compression via %s failed (%v). Falling back to chunked compression...", borrowedAgent.Name, err))
			}
		}
	}

	if rawText == "" {
		model, baseURL, apiKey := client.ResolveEndpoint(agent)
		if apiKey == "" {
			if logFn != nil {
				logFn(fmt.Sprintf("Error: %s API key is missing. Compression aborted.", agent.Name))
			}
			return
		}
		charPerTok := agent.TokenEquivalentCharNumber
		if charPerTok <= 0 {
			charPerTok = 3.9
		}
		maxTok := agent.MaxTokens
		if maxTok <= 0 {
			maxTok = 256000
		}
		maxChunkChars := int(float64(maxTok)*charPerTok) - 6000
		if maxChunkChars < 2000 {
			maxChunkChars = 2000
		}

		if len(historyText) <= maxChunkChars {
			p := buildPrompt(historyText, existingSummary != "", existingSummary)
			msg := llm.Message{Role: llm.RoleUser, Content: p}
			if agent.IsCapableVision && len(visionParts) > 0 {
				msg.Parts = append([]llm.ContentPart{{Type: "text", Text: p}}, visionParts...)
			}
			res, err := llm.ResilientInvoke(ctx, client, pacer, llm.ChatRequest{
				TimeoutSeconds:  agent.RequestTimeoutSeconds(),
				Model:           model,
				BaseURL:         baseURL,
				APIKey:          apiKey,
				Messages:        []llm.Message{msg},
				Temperature:     0,
				ReasoningEffort: agent.ReasoningEffort,
			}, logFn)
			if err != nil {
				if logFn != nil {
					logFn(fmt.Sprintf("Inference compression error (%s): %v", agent.Name, err))
				}
				return
			}
			if !usableSummary(res) {
				return
			}
			rawText = strings.TrimSpace(res.Content)
		} else {
			rolling := existingSummary
			totalChunks := (len(historyText) + maxChunkChars - 1) / maxChunkChars
			for idx := 0; idx*maxChunkChars < len(historyText); idx++ {
				if ctx.Err() != nil {
					return
				}
				start := idx * maxChunkChars
				end := start + maxChunkChars
				if end > len(historyText) {
					end = len(historyText)
				}
				if logFn != nil {
					logFn(fmt.Sprintf("Chunked compress (%s): Pass %d/%d...", agent.Name, idx+1, totalChunks))
				}
				p := buildPrompt(historyText[start:end], idx > 0 || existingSummary != "", rolling)
				res, err := llm.ResilientInvoke(ctx, client, pacer, llm.ChatRequest{
					TimeoutSeconds:  agent.RequestTimeoutSeconds(),
					Model:           model,
					BaseURL:         baseURL,
					APIKey:          apiKey,
					Messages:        []llm.Message{{Role: llm.RoleUser, Content: p}},
					Temperature:     0,
					ReasoningEffort: agent.ReasoningEffort,
				}, logFn)
				if err != nil {
					if logFn != nil {
						logFn(fmt.Sprintf("Inference compression error (%s): %v", agent.Name, err))
					}
					return
				}
				if !usableSummary(res) {
					return
				}
				rolling = strings.TrimSpace(res.Content)
			}
			rawText = rolling
		}
	}

	cleanText := summaryBody(rawText)
	if cleanText == "" || ctx.Err() != nil {
		return
	}

	cutoffHash := ""
	for i := len(toSummarize) - 1; i >= 0; i-- {
		if strings.TrimSpace(toSummarize[i].Content) != "" {
			if norm := session.NormalizeMsgContent(toSummarize[i].Content); norm != "" {
				cutoffHash = session.CutoffHash(norm)
				break
			}
		}
	}

	var summaryContent string
	if cutoffHash != "" {
		summaryContent = fmt.Sprintf("### [SYSTEM HISTORICAL RECALL SUMMARY]\n<!-- WATERMARK: cutoff_hash=\"%s\" -->\n%s", cutoffHash, cleanText)
	} else {
		summaryContent = fmt.Sprintf("### [SYSTEM HISTORICAL RECALL SUMMARY]\n%s", cleanText)
	}

	newHist := []session.HistoryMessage{
		history[0],
		{Role: "ai", Content: summaryContent},
	}
	if len(extractedImageTags) > 0 {
		newHist = append(newHist, session.HistoryMessage{
			Role:    "human",
			Content: "### [Images preserved from compressed history]\n" + strings.Join(extractedImageTags, "\n"),
		})
	}
	for _, st := range preservedStubs {
		newHist = append(newHist, session.HistoryMessage{Role: "human", Content: st})
	}
	newHist = append(newHist, verbatimSuffix...)

	sm.SetHistory(agent.Name, newHist)
	if sm.IsCurrent() && affect.IsAgentEmotionsEnabled(agent, sm.IsNoMemory()) {
		affect.ApplyTelemetryEvent(paths, agent, "session_compressed", 1.0, true, sm.IsNoMemory(), sm.CurrentSessionID(), nil, "", nil)
	}
	finalTokens := EstimateHistoryTokens(newHist, agent)

	threadID := fmt.Sprintf("%s_%s", sm.ToolSessionID(), agent.Name)
	if err := sm.WhileCurrent(func() error { return db.DeleteThreadCheckpoints(threadID) }); err != nil && logFn != nil {
		logFn(fmt.Sprintf("Checkpointer sync error: %v", err))
	}
	if logFn != nil {
		status := "semantically"
		if isAutocompress {
			status = "automatically"
		}
		logFn(i18n.Tf("log_compressed_summary", "Chat context for %s successfully compressed %s (%.0f -> %.0f tokens).",
			agent.Name, status, initialTokens, finalTokens))
	}
}
