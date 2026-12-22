package react

import (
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
