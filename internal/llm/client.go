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

package llm

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/i18n"
)

var (
	imageBase64Re = regexp.MustCompile(`\[ImageBase64:\s*(data:image/[a-zA-Z0-9+.-]+;base64,[^\]]+)\]`)
)

// ErrEmptyResponse identifies a successful provider envelope with no reply.
var ErrEmptyResponse = errors.New("API returned zero choices")

type Client struct {
	httpClient *http.Client
	keystore   *config.Keystore
	oauthStore *OAuthTokenStore
}

func NewClient(ks *config.Keystore, oauth *OAuthTokenStore) *Client {
	return &Client{
		httpClient: &http.Client{Timeout: config.DefaultTimeoutSeconds * time.Second},
		keystore:   ks,
		oauthStore: oauth,
	}
}

func (c *Client) ResolveEndpoint(agent config.AgentConfig) (model, baseURL, apiKey string) {
	backup := agent.UseBackup && strings.TrimSpace(agent.BackupModel) != ""
	model, baseURL = agent.ActiveModel(), strings.TrimSpace(agent.BaseURL)
	if backup {
		if url := strings.TrimSpace(agent.BackupBaseURL); url != "" {
			baseURL = url
		}
	}
	if IsChatGPTOAuthAgent(agent) {
		// The login is shared. A team-scoped sentinel can disappear when a
		// keychain is reset, or outlive a login that has been removed.
		if c.oauthStore.HasSession() {
			apiKey = ChatGPTOAuthMarkerKey
		}
	} else {
		apiKey = c.keystore.GetAgentAPIKey(agent.Name, backup)
		if backup && apiKey == "" {
			apiKey = c.keystore.GetAgentAPIKey(agent.Name, false)
		}
		if apiKey == ChatGPTOAuthMarkerKey {
			apiKey = ""
		}
	}
	if baseURL == "" {
		baseURL = "https://openrouter.ai/api/v1"
	}
	return model, baseURL, apiKey
}

// ForwardedFileTextStart identifies a user message containing literal file text.
const ForwardedFileTextStart = "\n\n<!-- FEDLITE_PASTE label=\"Forwarded file contents\" -->\n"

// PreprocessMessages mirrors agent_core.py preprocess_messages & screenshot deduplication.
func (c *Client) PreprocessMessages(ctx context.Context, msgs []Message, isVisionCapable bool, workspaceDir string) []Message {
	return c.PreprocessMessagesWithAttachmentWarnings(ctx, msgs, isVisionCapable, workspaceDir, nil)
}

// PreprocessMessagesWithAttachmentWarnings reports delivery problems with the
// index of the original message so the caller can limit notices to new input.
func (c *Client) PreprocessMessagesWithAttachmentWarnings(ctx context.Context, msgs []Message, isVisionCapable bool, workspaceDir string, warn func(int, string)) []Message {
	images := newImageParts(ctx)
	groups := make([][]Message, len(msgs))
	for i := len(msgs) - 1; i >= 0; i-- {
		copied := msgs[i]
		attachmentText, literalFileText := copied.Content, ""
		if copied.Role == RoleUser {
			if i := strings.Index(copied.Content, ForwardedFileTextStart); i >= 0 {
				attachmentText, literalFileText = copied.Content[:i], copied.Content[i:]
			}
		}
		report := func(issue string) {
			if warn != nil && ctx.Err() == nil {
				warn(i, issue)
			}
		}
		if !isVisionCapable {
			if copied.Role == RoleUser || copied.Role == RoleTool {
				attachmentText = userMediaTagRe.ReplaceAllString(attachmentText, visionUnavailable)
				copied.Content = stripBase64Data(attachmentText) + literalFileText
				if copied.Content != msgs[i].Content {
					report(i18n.T("log_attachment_vision_disabled", "Visual attachments could not be sent because vision is disabled for this agent."))
				}
			} else {
				copied.Content = stripBase64Data(copied.Content)
			}
		}
		groups[i] = []Message{copied}
		if !isVisionCapable {
			continue
		}

		switch copied.Role {
		case RoleTool:
			switch copied.Name {
			case "edit_file", "save_file", "list_files", "search_web", "fetch_url", "perform_research", "manage_agenda":
				continue
			}
			if parts := buildVisionParts(images, copied.Content, workspaceDir, false, report); len(parts) > 0 {
				groups[i][0].Content = imageBase64Re.ReplaceAllString(copied.Content, "[ImageBase64: <see attached image output>]")
				groups[i] = append(groups[i], Message{Role: RoleUser, Parts: parts})
			}
		case RoleUser:
			if parts := buildVisionParts(images, attachmentText, workspaceDir, true, report); len(parts) > 0 {
				if literalFileText != "" {
					parts = append(parts, ContentPart{Type: "text", Text: literalFileText})
				}
				groups[i][0].Parts = parts
			}
		}
	}
	var processed []Message
	for _, group := range groups {
		processed = append(processed, group...)
	}

	// Optimization Pass: strip older automated screenshots, keeping only the latest one.
	lastScreenIdx := -1
	for i, m := range processed {
		if m.Role == RoleUser && len(m.Parts) > 0 && strings.Contains(m.Content, "screenshots/screen_") {
			for _, p := range m.Parts {
				if p.Type == "image_url" {
					lastScreenIdx = i
					break
				}
			}
		}
	}
	if lastScreenIdx != -1 {
		for i := 0; i < lastScreenIdx; i++ {
			if processed[i].Role == RoleUser && len(processed[i].Parts) > 0 && strings.Contains(processed[i].Content, "screenshots/screen_") {
				for j := range processed[i].Parts {
					if processed[i].Parts[j].Type == "image_url" {
						processed[i].Parts[j] = ContentPart{
							Type: "text",
							Text: "[Historical screen state omitted to ensure focus on the latest state]",
						}
					}
				}
			}
		}
	}
	return processed
}

var base64StripRe = regexp.MustCompile(`data:(?:image(?:/[a-zA-Z0-9+.-]+)?|application/pdf);base64,[A-Za-z0-9+/=\r\n]+`)

const visionUnavailable = "[Visual attachment unavailable to this model because vision is disabled]"

func stripBase64Data(s string) string {
	return base64StripRe.ReplaceAllString(s, visionUnavailable)
}

var userMediaTagRe = regexp.MustCompile(`\[Attached Image:\s*(.*?)\]|\[ImageBase64:\s*(data:image/[a-zA-Z0-9+.-]+;base64,[^\]]+)\]`)

func buildVisionParts(images *imageParts, text, workspaceDir string, preserveText bool, report func(string)) []ContentPart {
	matches := userMediaTagRe.FindAllStringSubmatchIndex(text, -1)
	if len(matches) == 0 {
		return nil
	}
	var parts []ContentPart
	if !preserveText {
		parts = append(parts, ContentPart{Type: "text", Text: "[Attached visual output]"})
	}
	cursor := 0
	for _, loc := range matches {
		if before := strings.TrimSpace(text[cursor:loc[0]]); preserveText && before != "" {
			parts = append(parts, ContentPart{Type: "text", Text: before})
		}
		var attachment []ContentPart
		var err error
		if loc[2] >= 0 {
			fp := strings.TrimSpace(text[loc[2]:loc[3]])
			if !preserveText {
				parts = append(parts, ContentPart{Type: "text", Text: fmt.Sprintf("[Attached Image: %s]", fp)})
			}
			attachment, err = images.fromPath(fp, workspaceDir)
		} else {
			attachment, err = images.fromInline(text[loc[4]:loc[5]])
		}
		parts = append(parts, attachment...)
		if err != nil {
			report(i18n.Tf("log_attachment_delivery_failed", "A visual attachment could not be sent: %v", err))
			parts = append(parts, ContentPart{Type: "text", Text: fmt.Sprintf("[Failed to attach image: %v]", err)})
		}
		cursor = loc[1]
	}
	if tail := strings.TrimSpace(text[cursor:]); preserveText && tail != "" {
		parts = append(parts, ContentPart{Type: "text", Text: tail})
	}
	return parts
}

func (c *Client) buildRequestPayload(req ChatRequest) ([]byte, string, bool, error) {
	wireMsgs := make([]map[string]any, 0, len(req.Messages))
	for _, m := range req.Messages {
		wireMsgs = append(wireMsgs, m.MarshalWire())
	}
	body := map[string]any{
		"model":       req.Model,
		"messages":    wireMsgs,
		"temperature": req.Temperature,
		"stream":      req.Stream,
	}
	if len(req.Tools) > 0 {
		body["tools"] = req.Tools
	}
	if req.MaxOutputTokens > 0 {
		field := "max_tokens"
		if parsedURL, err := url.Parse(req.BaseURL); err == nil && strings.EqualFold(parsedURL.Hostname(), "api.openai.com") {
			field = "max_completion_tokens"
		}
		body[field] = req.MaxOutputTokens
	}
	if req.ReasoningEffort != "" && req.ReasoningEffort != "none" {
		body["reasoning_effort"] = req.ReasoningEffort
	}

	b, err := json.Marshal(body)
	if err != nil {
		return nil, "", false, err
	}
	baseURL := strings.TrimRight(req.BaseURL, "/")
	if baseURL == "" {
		baseURL = "https://openrouter.ai/api/v1"
	}
	isCodexOAuth := strings.Contains(strings.ToLower(baseURL), "chatgpt.com") ||
		strings.Contains(strings.ToLower(baseURL), "oauth") ||
		req.APIKey == ChatGPTOAuthMarkerKey
	return b, baseURL + "/chat/completions", isCodexOAuth, nil
}

func (c *Client) redactPayload(payload []byte) ([]byte, error) {
	filter, err := c.keystore.ManagedSecretFilter("")
	if err != nil {
		return nil, err
	}
	return filter.RedactJSON(payload)
}

// Keep per-agent deadlines independent while sharing the underlying transport.
func (c *Client) requestClient(req ChatRequest) *http.Client {
	if req.TimeoutSeconds <= 0 {
		return c.httpClient
	}
	client := *c.httpClient
	client.Timeout = time.Duration(req.TimeoutSeconds) * time.Second
	return &client
}

func (c *Client) doHTTP(ctx context.Context, req ChatRequest) (*http.Response, error) {
	payload, endpoint, isCodexOAuth, err := c.buildRequestPayload(req)
	if err != nil {
		return nil, err
	}
	if isCodexOAuth && c.oauthStore != nil {
		return executeCodexRoundTrip(ctx, c.requestClient(req), c.oauthStore, payload, req.Stream, c.redactPayload)
	}
	payload, err = c.redactPayload(payload)
	if err != nil {
		return nil, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if req.Stream {
		httpReq.Header.Set("Accept", "text/event-stream")
	} else {
		httpReq.Header.Set("Accept", "application/json")
	}
	if req.APIKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+req.APIKey)
	}
	return c.requestClient(req).Do(httpReq)
}

type providerError struct {
	Message string          `json:"message"`
	Code    json.RawMessage `json:"code"`
}

func (e *providerError) Error() string {
	var status int
	if _, err := fmt.Sscanf(strings.Trim(string(e.Code), "\""), "%d", &status); err == nil && status >= 400 && status <= 599 {
		return fmt.Sprintf("HTTP %d: %s", status, e.Message)
	}
	return "API error: " + e.Message
}

func (c *Client) Invoke(ctx context.Context, req ChatRequest) (ChatResponse, error) {
	if IsGeminiOfficialURL(req.BaseURL) {
		return c.invokeGemini(ctx, req)
	}
	req.Stream = false
	resp, err := c.doHTTP(ctx, req)
	if err != nil {
		return ChatResponse{}, err
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return ChatResponse{}, err
	}
	if resp.StatusCode >= 400 {
		return ChatResponse{}, fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var parsed struct {
		Choices []struct {
			FinishReason string `json:"finish_reason"`
			Message      struct {
				Content          string     `json:"content"`
				ReasoningContent string     `json:"reasoning_content"`
				ToolCalls        []ToolCall `json:"tool_calls"`
			} `json:"message"`
		} `json:"choices"`
		Error *providerError `json:"error"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return ChatResponse{}, fmt.Errorf("failed to parse LLM JSON response: %w", err)
	}
	if parsed.Error != nil {
		return ChatResponse{}, parsed.Error
	}
	if parsed.Choices == nil {
		return ChatResponse{}, fmt.Errorf("API response did not include choices")
	}
	if len(parsed.Choices) == 0 {
		return ChatResponse{}, ErrEmptyResponse
	}
	msg := parsed.Choices[0].Message
	return ChatResponse{
		Content:            msg.Content,
		Thought:            msg.ReasoningContent,
		ToolCalls:          msg.ToolCalls,
		OutputLimitReached: parsed.Choices[0].FinishReason == "length",
	}, nil
}

func (c *Client) Stream(ctx context.Context, req ChatRequest, onText func(delta string), onThought func(thought string)) (ChatResponse, error) {
	if IsGeminiOfficialURL(req.BaseURL) {
		return c.streamGemini(ctx, req, onText, onThought)
	}
	req.Stream = true
	resp, err := c.doHTTP(ctx, req)
	if err != nil {
		return ChatResponse{}, err
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		raw, _ := io.ReadAll(resp.Body)
		return ChatResponse{}, fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)

	var contentBuf strings.Builder
	var thoughtBuf strings.Builder
	tcMap := map[int]*ToolCall{}
	tcOrder := []int{}
	outputLimitReached := false

	for scanner.Scan() {
		select {
		case <-ctx.Done():
			return ChatResponse{}, ctx.Err()
		default:
		}
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, ":") {
			continue
		}
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "[DONE]" {
			break
		}
		var chunk struct {
			Choices []struct {
				FinishReason string `json:"finish_reason"`
				Delta        struct {
					Content          string     `json:"content"`
					ReasoningContent string     `json:"reasoning_content"`
					Thought          string     `json:"thought"`
					ToolCalls        []ToolCall `json:"tool_calls"`
				} `json:"delta"`
			} `json:"choices"`
			Error *providerError `json:"error"`
		}
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			continue
		}
		if chunk.Error != nil {
			return ChatResponse{}, chunk.Error
		}
		if len(chunk.Choices) == 0 {
			continue
		}
		delta := chunk.Choices[0].Delta
		outputLimitReached = outputLimitReached || chunk.Choices[0].FinishReason == "length"
		if t := delta.ReasoningContent; t != "" {
			thoughtBuf.WriteString(t)
			if onThought != nil {
				onThought(t)
			}
		}
		if t := delta.Thought; t != "" {
			thoughtBuf.WriteString(t)
			if onThought != nil {
				onThought(t)
			}
		}
		if delta.Content != "" {
			contentBuf.WriteString(delta.Content)
			if onText != nil {
				onText(delta.Content)
			}
		}
		for _, dtc := range delta.ToolCalls {
			idx := 0
			if dtc.Index != nil {
				idx = *dtc.Index
			}
			acc, exists := tcMap[idx]
			if !exists {
				acc = &ToolCall{Type: "function"}
				tcMap[idx] = acc
				tcOrder = append(tcOrder, idx)
			}
			if dtc.ID != "" {
				acc.ID = dtc.ID
			}
			if dtc.Type != "" {
				acc.Type = dtc.Type
			}
			if dtc.Function.Name != "" {
				acc.Function.Name += dtc.Function.Name
			}
			if dtc.Function.Arguments != "" {
				acc.Function.Arguments += dtc.Function.Arguments
			}
			if dtc.ExtraContent != nil {
				acc.ExtraContent = dtc.ExtraContent
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return ChatResponse{}, err
	}

	toolCalls := make([]ToolCall, 0, len(tcOrder))
	for _, idx := range tcOrder {
		tc := *tcMap[idx]
		if tc.ID == "" {
			tc.ID = fmt.Sprintf("call_%s_%d", tc.Function.Name, idx)
		}
		if tc.Type == "" {
			tc.Type = "function"
		}
		toolCalls = append(toolCalls, tc)
	}
	return ChatResponse{
		Content:            contentBuf.String(),
		Thought:            thoughtBuf.String(),
		ToolCalls:          toolCalls,
		OutputLimitReached: outputLimitReached,
	}, nil
}
