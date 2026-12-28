package session

import (
	"testing"
	"time"
)

func TestUserPromptTimestamp(t *testing.T) {
	at := time.Date(2026, time.December, 13, 23, 59, 21, 0, time.FixedZone("local", 19800))
	body := "First line\n[Time: 03:42]\nKeep this line."
	stamped := StampUserPrompt(body, at)
	if want := "[Time: 23:59:21 Date: 2026-12-13 +05:30]\n" + body; stamped != want {
		t.Fatalf("stamped prompt = %q, want %q", stamped, want)
	}
	for _, input := range []string{stamped, "[Time: 03:42]\n" + body, "[Time: 03:42:18.123]\r\n" + body, body} {
		if got := StripUserPromptTime(input); got != body {
			t.Errorf("display prompt = %q, want %q", got, body)
		}
	}
}
