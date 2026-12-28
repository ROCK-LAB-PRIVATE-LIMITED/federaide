package react

import (
	"github.com/rock-lab/fedlite/internal/llm"
	"strings"
	"testing"

	"github.com/rock-lab/fedlite/internal/session"
)

func TestTargetedPromptsWithSameTimestampKeepDistinctCheckpointKeys(t *testing.T) {
	text := "[Time: 23:59 Date: 12/13/2026]\nRun it again."
	messages := hydrateMessages([]session.HistoryMessage{
		{Role: "human", Content: text, Targeted: true, PromptID: "first"},
		{Role: "human", Content: text, Targeted: true, PromptID: "second"},
	}, false, nil, "")
	if len(messages) != 2 || messageKey(messages[0]) == messageKey(messages[1]) {
		t.Fatalf("targeted prompts need distinct checkpoint keys: %v", messages)
	}
	for _, message := range messages {
		wire := message.MarshalWire()
		if _, ok := wire["prompt_id"]; ok || wire["content"] != text {
			t.Fatalf("model should receive the timestamped prompt only: %v", wire)
		}
	}
}

func TestTurnPlacementAndHistory(t *testing.T) {
	for _, suffix := range []bool{false, true} {
		for _, persistent := range []bool{false, true} {
			saved := &llm.TurnContext{ID: "test", Suffix: suffix}
			if persistent {
				saved.InnerState = "state"
			}
			live := *saved
			live.InnerState = "state"
			raw := func() []llm.Message {
				return []llm.Message{{Role: llm.RoleUser, Content: "doc", Parts: []llm.ContentPart{{Type: "text", Text: "doc"}, {Type: "image_url"}}}}
			}
			first := projectTurns(raw(), live, saved, persistent)
			at := 0
			if suffix {
				at = 2
			}
			if len(first[0].Parts) != 3 || first[0].Parts[at].Text != "state" {
				t.Fatal("wrong multipart placement")
			}
			withTools := func() []llm.Message {
				return append(raw(), llm.Message{Role: llm.RoleAssistant, Turn: saved}, llm.Message{Role: llm.RoleTool, Content: "result"})
			}
			retry := projectTurns(withTools(), live, saved, persistent)
			if len(retry) != 3 || retry[0].Parts[at].Text != "state" || retry[2].Content != "result" {
				t.Fatal("readout moved during tool loop")
			}
			later := projectTurns(append(withTools(), llm.Message{Role: llm.RoleUser, Content: "next"}), llm.TurnContext{InnerState: "now"}, nil, persistent)
			if (len(later[0].Parts) == 3) != persistent || !strings.Contains(later[3].Content, "now") {
				t.Fatal("history mode ignored")
			}
		}
	}
}
