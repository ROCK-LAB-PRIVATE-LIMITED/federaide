package react

import (
	"slices"
	"strings"

	"github.com/rock-lab/fedlite/internal/llm"
)

// projectTurns decorates only the provider copy. The first assistant message
// marks the input boundary in both a multi-step checkpoint and a saved turn.
// The active turn has no such marker until the first model response.
func projectTurns(messages []llm.Message, live llm.TurnContext, stored *llm.TurnContext, persistent bool) []llm.Message {
	pending := true
	for i := 0; i <= len(messages); i++ {
		var turn llm.TurnContext
		if i == len(messages) {
			if !pending {
				break
			}
			turn = live
		} else {
			msg := &messages[i]
			if msg.SentAt != "" && (msg.Content != "" || len(msg.Parts) > 0) {
				decorateMessage(msg, "", "[Sent: "+msg.SentAt+"]")
			}
			if msg.Turn == nil {
				continue
			}
			if msg.Turn == stored {
				turn = live
				pending = false
			} else {
				turn = *msg.Turn
				if !persistent {
					turn.InnerState = ""
				}
			}
		}
		before, after := "", ""
		if turn.Assignment != "" {
			after = "<DISPATCH_NOTE>\n" + strings.TrimSpace(turn.Assignment) + "\n</DISPATCH_NOTE>"
		}
		if turn.Suffix {
			after = strings.TrimSpace(after + "\n\n" + turn.InnerState)
		} else {
			before = turn.InnerState
		}
		if before == "" && after == "" {
			continue
		}
		target := i - 1
		// Skip synthetic tool image companions. Never break a tool call/result pair.
		for target >= 0 && messages[target].Role == llm.RoleUser && messages[target].Content == "" && len(messages[target].Parts) > 0 {
			target--
		}
		if target >= 0 && messages[target].Role == llm.RoleUser {
			decorateMessage(&messages[target], before, after)
		} else {
			messages = slices.Insert(messages, i, llm.Message{Role: llm.RoleUser, Content: strings.TrimSpace(before + "\n\n" + after)})
			i++
		}
	}
	return messages
}

func decorateMessage(msg *llm.Message, before, after string) {
	if len(msg.Parts) > 0 {
		if before != "" {
			msg.Parts = append([]llm.ContentPart{{Type: "text", Text: before}}, msg.Parts...)
		}
		if after != "" {
			msg.Parts = append(msg.Parts, llm.ContentPart{Type: "text", Text: after})
		}
		return
	}
	if before != "" {
		msg.Content = before + "\n\n" + msg.Content
	}
	if after != "" {
		msg.Content += "\n\n" + after
	}
}
