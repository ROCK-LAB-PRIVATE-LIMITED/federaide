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
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/rock-lab/fedlite/internal/i18n"
)

const defaultGeminiBaseURL = "https://generativelanguage.googleapis.com/v1beta"

var geminiDataURIRe = regexp.MustCompile(`(?s)^data:([^;]+);base64,(.+)$`)

func IsGeminiOfficialURL(baseURL string) bool {
	low := strings.ToLower(strings.TrimSpace(baseURL))
	return strings.Contains(low, "generativelanguage.googleapis.com") && !strings.Contains(low, "/openai")
}

func normalizeGeminiBase(baseURL string) string {
	clean := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if clean == "" {
		return defaultGeminiBaseURL
	}
	low := strings.ToLower(clean)
	if idx := strings.Index(low, "/v1beta"); idx != -1 {
		return clean[:idx+len("/v1beta")]
	}
	return clean + "/v1beta"
}

func extractMsgText(m Message) string {
	if len(m.Parts) > 0 {
		var out []string
		for _, p := range m.Parts {
			if p.Type == "text" && p.Text != "" {
				out = append(out, p.Text)
			}
		}
		return strings.Join(out, "\n")
	}
	return m.Content
}

func (c *Client) buildGeminiRequest(ctx context.Context, req ChatRequest, stream bool) (*http.Request, error) {
	model := strings.TrimSpace(req.Model)
	model = strings.TrimPrefix(model, "models/")
	if model == "" {
		model = "gemini-3.5-flash-lite"
	}

	base := normalizeGeminiBase(req.BaseURL)
	action := "generateContent"
	if stream {
		action = "streamGenerateContent?alt=sse"
	}
	endpoint := fmt.Sprintf("%s/models/%s:%s", base, model, action)

	var sysTexts []string
	var contents []map[string]any
	toolCallIDToName := map[string]string{}

	appendContent := func(gRole string, gParts []map[string]any) {
		if len(contents) > 0 && contents[len(contents)-1]["role"] == gRole {
			existing, _ := contents[len(contents)-1]["parts"].([]map[string]any)
			combined := append(existing, gParts...)
			if gRole == "user" {
				var frParts, otherParts []map[string]any
				for _, p := range combined {
					if _, isFR := p["functionResponse"]; isFR {
						frParts = append(frParts, p)
					} else {
						otherParts = append(otherParts, p)
					}
				}
				combined = append(frParts, otherParts...)
			}
			contents[len(contents)-1]["parts"] = combined
		} else {
			contents = append(contents, map[string]any{
				"role":  gRole,
				"parts": gParts,
			})
		}
	}

	for _, m := range req.Messages {
		switch m.Role {
		case RoleSystem:
			if txt := strings.TrimSpace(extractMsgText(m)); txt != "" {
				sysTexts = append(sysTexts, txt)
			}
		case RoleUser:
			var parts []map[string]any
			if len(m.Parts) > 0 {
				for _, p := range m.Parts {
					switch p.Type {
					case "text":
						if p.Text != "" {
							parts = append(parts, map[string]any{"text": p.Text})
						}
					case "image_url":
						if p.ImageURL == nil {
							continue
						}
						u := strings.TrimSpace(p.ImageURL.URL)
						if u == "" {
							continue
						}
						if mm := geminiDataURIRe.FindStringSubmatch(u); len(mm) == 3 {
							parts = append(parts, map[string]any{
								"inlineData": map[string]any{
									"mimeType": strings.TrimSpace(mm[1]),
									"data":     strings.TrimSpace(mm[2]),
								},
							})
						} else {
							parts = append(parts, map[string]any{
								"fileData": map[string]any{"fileUri": u},
							})
						}
					}
				}
			} else if m.Content != "" {
				parts = append(parts, map[string]any{"text": m.Content})
			}
			if len(parts) == 0 {
				parts = append(parts, map[string]any{"text": " "})
			}
			appendContent("user", parts)

		case RoleAssistant:
			var parts []map[string]any
			if txt := extractMsgText(m); txt != "" {
				parts = append(parts, map[string]any{"text": txt})
			}
			turnHasRealSig := false
			for idx, tc := range m.ToolCalls {
				fnName := strings.TrimSpace(tc.Function.Name)
				if fnName == "" {
					fnName = "unknown_tool"
				}
				if tc.ID != "" {
					toolCallIDToName[tc.ID] = fnName
				}
				fnArgs := strings.TrimSpace(tc.Function.Arguments)
				argsObj := map[string]any{}
				if fnArgs != "" {
					var anyVal any
					if json.Unmarshal([]byte(fnArgs), &anyVal) == nil {
						if mVal, ok := anyVal.(map[string]any); ok {
							argsObj = mVal
						} else if anyVal != nil {
							argsObj = map[string]any{"value": anyVal}
						}
					}
				}
				fcPart := map[string]any{
					"functionCall": map[string]any{
						"name": fnName,
						"args": argsObj,
					},
				}
				var sig string
				if tc.ExtraContent != nil {
					if gMap, ok := tc.ExtraContent["google"].(map[string]any); ok {
						sig, _ = gMap["thought_signature"].(string)
					}
				}
				if sig != "" && sig != "skip_thought_signature_validator" {
					fcPart["thoughtSignature"] = sig
					turnHasRealSig = true
				} else if idx == 0 && !turnHasRealSig {
					fcPart["thoughtSignature"] = "skip_thought_signature_validator"
				}
				parts = append(parts, fcPart)
			}
			if len(parts) == 0 {
				parts = append(parts, map[string]any{"text": " "})
			}
			appendContent("model", parts)

		case RoleTool:
			fnName := strings.TrimSpace(m.Name)
			if fnName == "" {
				fnName = toolCallIDToName[m.ToolCallID]
			}
			if fnName == "" {
				fnName = "unknown_tool"
			}
			parts := []map[string]any{{
				"functionResponse": map[string]any{
					"name":     fnName,
					"response": map[string]any{"result": m.Content},
				},
			}}
			appendContent("user", parts)
		}
	}

	if len(contents) == 0 {
		contents = []map[string]any{{"role": "user", "parts": []map[string]any{{"text": "Hello"}}}}
	}

	geminiBody := map[string]any{
		"contents": contents,
	}
	if len(sysTexts) > 0 {
		geminiBody["systemInstruction"] = map[string]any{
			"parts": []map[string]any{{"text": strings.Join(sysTexts, "\n\n")}},
		}
	}

	genCfg := map[string]any{
		"temperature": req.Temperature,
	}
	if req.MaxOutputTokens > 0 {
		genCfg["maxOutputTokens"] = req.MaxOutputTokens
	}
	if eff := strings.ToLower(strings.TrimSpace(req.ReasoningEffort)); eff != "" && eff != "none" {
		if strings.Contains(model, "2.5") {
			budget := 8192
			switch eff {
			case "minimal":
				budget = 512
			case "low":
				budget = 1024
			case "high":
				budget = 24576
			}
			genCfg["thinkingConfig"] = map[string]any{"thinkingBudget": budget}
		} else {
			lvl := strings.ToUpper(eff)
			if lvl == "MINIMAL" || lvl == "LOW" || lvl == "MEDIUM" || lvl == "HIGH" {
				genCfg["thinkingConfig"] = map[string]any{"thinkingLevel": lvl}
			}
		}
	}
	geminiBody["generationConfig"] = genCfg

	if len(req.Tools) > 0 {
		var fnDecls []map[string]any
		for _, td := range req.Tools {
			fnName := td.Function.Name
			if fnName == "" {
				fnName = "tool"
			}
			decl := map[string]any{
				"name":        fnName,
				"description": td.Function.Description,
			}
			if td.Function.Parameters != nil {
				props, _ := td.Function.Parameters["properties"].(map[string]any)
				typ, _ := td.Function.Parameters["type"].(string)
				if len(props) > 0 || typ == "object" {
					decl["parametersJsonSchema"] = td.Function.Parameters
				}
			}
			fnDecls = append(fnDecls, decl)
		}
		if len(fnDecls) > 0 {
			geminiBody["tools"] = []map[string]any{{"functionDeclarations": fnDecls}}
		}
	}

	payload, err := json.Marshal(geminiBody)
	if err != nil {
		return nil, err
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
	if stream {
		httpReq.Header.Set("Accept", "text/event-stream")
	} else {
		httpReq.Header.Set("Accept", "application/json")
	}
	if req.APIKey != "" {
		httpReq.Header.Set("x-goog-api-key", req.APIKey)
	}
	return httpReq, nil
}

type geminiPart struct {
	Text             string `json:"text"`
	Thought          bool   `json:"thought"`
	ThoughtSignature string `json:"thoughtSignature"`
	FunctionCall     *struct {
		ID   string         `json:"id"`
		Name string         `json:"name"`
		Args map[string]any `json:"args"`
	} `json:"functionCall"`
}

type geminiResponsePayload struct {
	PromptFeedback struct {
		BlockReason string `json:"blockReason"`
	} `json:"promptFeedback"`
	Candidates []struct {
		FinishReason string `json:"finishReason"`
		Content      struct {
			Parts []geminiPart `json:"parts"`
		} `json:"content"`
	} `json:"candidates"`
	Error *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func (r geminiResponsePayload) promptBlockError() error {
	if reason := r.PromptFeedback.BlockReason; reason != "" && reason != "BLOCK_REASON_UNSPECIFIED" {
		return fmt.Errorf(i18n.T("error_gemini_prompt_blocked", "Gemini blocked the prompt (%s)."), reason)
	}
	return nil
}

func (c *Client) invokeGemini(ctx context.Context, req ChatRequest) (ChatResponse, error) {
	httpReq, err := c.buildGeminiRequest(ctx, req, false)
	if err != nil {
		return ChatResponse{}, err
	}
	resp, err := c.requestClient(req).Do(httpReq)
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

	var parsed geminiResponsePayload
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return ChatResponse{}, fmt.Errorf("failed to parse Gemini JSON response: %w", err)
	}
	if parsed.Error != nil && parsed.Error.Message != "" {
		return ChatResponse{}, fmt.Errorf("Gemini API error (%d): %s", parsed.Error.Code, parsed.Error.Message)
	}
	if err := parsed.promptBlockError(); err != nil {
		return ChatResponse{}, err
	}
	if len(parsed.Candidates) == 0 {
		return ChatResponse{}, fmt.Errorf("Gemini API returned zero candidates")
	}

	var contentBuf, thoughtBuf strings.Builder
	var toolCalls []ToolCall
	nowMS := time.Now().UnixMilli()
	for idx, part := range parsed.Candidates[0].Content.Parts {
		if part.Thought {
			thoughtBuf.WriteString(part.Text)
			continue
		}
		if part.Text != "" {
			contentBuf.WriteString(part.Text)
		}
		if part.FunctionCall != nil {
			fnName := part.FunctionCall.Name
			if fnName == "" {
				fnName = "unknown_tool"
			}
			callID := part.FunctionCall.ID
			if callID == "" {
				callID = fmt.Sprintf("call_%s_%d_%d", fnName, idx, nowMS)
			}
			argsBytes, _ := json.Marshal(part.FunctionCall.Args)
			if len(argsBytes) == 0 || string(argsBytes) == "null" {
				argsBytes = []byte("{}")
			}
			tc := ToolCall{
				ID:       callID,
				Type:     "function",
				Function: FunctionCall{Name: fnName, Arguments: string(argsBytes)},
			}
			if part.ThoughtSignature != "" {
				tc.ExtraContent = map[string]any{
					"google": map[string]any{"thought_signature": part.ThoughtSignature},
				}
			}
			toolCalls = append(toolCalls, tc)
		}
	}
	return ChatResponse{
		Content:            contentBuf.String(),
		Thought:            thoughtBuf.String(),
		ToolCalls:          toolCalls,
		OutputLimitReached: parsed.Candidates[0].FinishReason == "MAX_TOKENS",
	}, nil
}

func (c *Client) streamGemini(ctx context.Context, req ChatRequest, onText func(delta string), onThought func(thought string)) (ChatResponse, error) {
	httpReq, err := c.buildGeminiRequest(ctx, req, true)
	if err != nil {
		return ChatResponse{}, err
	}
	resp, err := c.requestClient(req).Do(httpReq)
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

	var contentBuf, thoughtBuf strings.Builder
	var toolCalls []ToolCall
	outputLimitReached := false

	for scanner.Scan() {
		select {
		case <-ctx.Done():
			return ChatResponse{}, ctx.Err()
		default:
		}
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, ":") || !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "" || data == "[DONE]" {
			continue
		}
		var chunk geminiResponsePayload
		if json.Unmarshal([]byte(data), &chunk) != nil {
			continue
		}
		if chunk.Error != nil && chunk.Error.Message != "" {
			return ChatResponse{}, fmt.Errorf("Gemini stream API error (%d): %s", chunk.Error.Code, chunk.Error.Message)
		}
		if err := chunk.promptBlockError(); err != nil {
			return ChatResponse{}, err
		}
		if len(chunk.Candidates) == 0 {
			continue
		}
		outputLimitReached = outputLimitReached || chunk.Candidates[0].FinishReason == "MAX_TOKENS"
		nowMS := time.Now().UnixMilli()
		for _, part := range chunk.Candidates[0].Content.Parts {
			if part.Thought {
				if part.Text != "" {
					thoughtBuf.WriteString(part.Text)
					if onThought != nil {
						onThought(part.Text)
					}
				}
				continue
			}
			if part.Text != "" {
				contentBuf.WriteString(part.Text)
				if onText != nil {
					onText(part.Text)
				}
			}
			if part.FunctionCall != nil {
				fnName := part.FunctionCall.Name
				if fnName == "" {
					fnName = "unknown_tool"
				}
				callID := part.FunctionCall.ID
				if callID == "" {
					callID = fmt.Sprintf("call_%s_%d_%d", fnName, len(toolCalls), nowMS)
				}
				argsBytes, _ := json.Marshal(part.FunctionCall.Args)
				if len(argsBytes) == 0 || string(argsBytes) == "null" {
					argsBytes = []byte("{}")
				}
				tc := ToolCall{
					ID:       callID,
					Type:     "function",
					Function: FunctionCall{Name: fnName, Arguments: string(argsBytes)},
				}
				if part.ThoughtSignature != "" {
					tc.ExtraContent = map[string]any{
						"google": map[string]any{"thought_signature": part.ThoughtSignature},
					}
				}
				toolCalls = append(toolCalls, tc)
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return ChatResponse{}, err
	}
	return ChatResponse{
		Content:            contentBuf.String(),
		Thought:            thoughtBuf.String(),
		ToolCalls:          toolCalls,
		OutputLimitReached: outputLimitReached,
	}, nil
}
