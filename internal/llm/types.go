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
	"encoding/json"
	"fmt"
	"strings"
)

type Role string

const (
	RoleSystem    Role = "system"
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
	RoleTool      Role = "tool"
)

type ImageURL struct {
	URL    string `json:"url"`
	Detail string `json:"detail,omitempty"`
}

type ContentPart struct {
	Type     string    `json:"type"`
	Text     string    `json:"text,omitempty"`
	ImageURL *ImageURL `json:"image_url,omitempty"`
}

type FunctionCall struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type ToolCall struct {
	Index        *int           `json:"index,omitempty"`
	ID           string         `json:"id"`
	Type         string         `json:"type"`
	Function     FunctionCall   `json:"function"`
	ExtraContent map[string]any `json:"extra_content,omitempty"`
}

// ParsedArgs unmarshals the JSON arguments string into a map safely.
func (tc ToolCall) ParsedArgs() map[string]any {
	out := map[string]any{}
	raw := strings.TrimSpace(tc.Function.Arguments)
	if raw == "" {
		return out
	}
	_ = json.Unmarshal([]byte(raw), &out)
	return out
}

func (tc ToolCall) ParseArgsStrict() (map[string]any, error) {
	out := map[string]any{}
	raw := strings.TrimSpace(tc.Function.Arguments)
	if raw == "" {
		return out, nil
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, fmt.Errorf("invalid JSON arguments: %w", err)
	}
	if out == nil {
		return nil, fmt.Errorf("tool arguments must be a JSON object, got null")
	}
	return out, nil
}

type ToolDefinition struct {
	Type     string             `json:"type"`
	Function FunctionDefinition `json:"function"`
}

type FunctionDefinition struct {
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	Parameters  map[string]any `json:"parameters,omitempty"`
}

// TurnContext belongs to the responding agent. The runner projects it at
// the input boundary without changing the original message or peer copies.
type TurnContext struct {
	ID         string `json:"id,omitempty"`
	Assignment string `json:"assignment,omitempty"`
	InnerState string `json:"inner_state,omitempty"`
	Suffix     bool   `json:"suffix,omitempty"`
}

type Message struct {
	Turn   *TurnContext `json:"turn_context,omitempty"`
	SentAt string       `json:"sent_at,omitempty"`

	Role       Role          `json:"role"`
	Name       string        `json:"name,omitempty"`
	Content    string        `json:"content,omitempty"`
	Parts      []ContentPart `json:"-"`
	ToolCalls  []ToolCall    `json:"tool_calls,omitempty"`
	ToolCallID string        `json:"tool_call_id,omitempty"`
	PromptID   string        `json:"prompt_id,omitempty"`
}

// MarshalWire converts Message to OpenAI Chat Completions wire JSON, applying
// Gemini thought_signature preservation and empty-name sanitization verbatim.
func (m Message) MarshalWire() map[string]any {
	out := map[string]any{
		"role": string(m.Role),
	}

	if m.Role == RoleTool {
		name := m.Name
		if strings.TrimSpace(name) == "" {
			name = "unknown_tool"
		}
		out["name"] = name
		out["tool_call_id"] = m.ToolCallID
	} else if m.Name != "" {
		out["name"] = m.Name
	}

	if len(m.Parts) > 0 {
		out["content"] = m.Parts
	} else {
		out["content"] = m.Content
	}

	if len(m.ToolCalls) > 0 {
		wireCalls := make([]map[string]any, 0, len(m.ToolCalls))
		for _, tc := range m.ToolCalls {
			fnName := tc.Function.Name
			if strings.TrimSpace(fnName) == "" {
				fnName = "unknown_tool"
			}
			fnArgs := tc.Function.Arguments
			if strings.TrimSpace(fnArgs) == "" {
				fnArgs = "{}"
			}
			// Gemini thought_signature preservation (mirrors _patched_convert_message_to_dict)
			sig := "skip_thought_signature_validator"
			if tc.ExtraContent != nil {
				if googleMap, ok := tc.ExtraContent["google"].(map[string]any); ok {
					if rawSig, ok := googleMap["thought_signature"].(string); ok && rawSig != "" {
						sig = rawSig
					}
				}
			}

			wireCalls = append(wireCalls, map[string]any{
				"id":   tc.ID,
				"type": "function",
				"function": map[string]any{
					"name":      fnName,
					"arguments": fnArgs,
				},
				"extra_content": map[string]any{
					"google": map[string]any{
						"thought_signature": sig,
					},
				},
			})
		}
		out["tool_calls"] = wireCalls
	}

	return out
}

type ChatRequest struct {
	TimeoutSeconds  int
	Model           string
	BaseURL         string
	APIKey          string
	Messages        []Message
	Tools           []ToolDefinition
	Temperature     float64
	ReasoningEffort string
	MaxOutputTokens int
	Stream          bool
}

type ChatResponse struct {
	Content            string
	Thought            string
	ToolCalls          []ToolCall
	OutputLimitReached bool
}
