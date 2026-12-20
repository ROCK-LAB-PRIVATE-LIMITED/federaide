package voxfederaide

import (
	"slices"
	"testing"
)

func TestSpeechParagraphsFollowLineBreaks(t *testing.T) {
	raw := "Dr. Rao paid 1.50. Still the first paragraph.\r\n\r\nNext paragraph without punctuation\nLast line"
	if got := SpeechParagraphs(raw, false); !slices.Equal(got, []string{"Dr. Rao paid 1.50. Still the first paragraph.", "Next paragraph without punctuation"}) {
		t.Fatalf("streamed paragraphs = %q", got)
	}
	if got := SpeechParagraphs(raw, true); len(got) != 3 || got[2] != "Last line" {
		t.Fatalf("final paragraphs = %q", got)
	}
	if got := SpokenText(raw); got != "Dr. Rao paid 1.50. Still the first paragraph. Next paragraph without punctuation Last line" {
		t.Fatalf("whole reply = %q", got)
	}
}

func TestSpeechParagraphsHideOpenCodeFence(t *testing.T) {
	raw := "Read this\n```go\nprivate code\n"
	if got := SpeechParagraphs(raw, false); !slices.Equal(got, []string{"Read this"}) {
		t.Fatalf("streamed paragraphs = %q", got)
	}
	if got := SpeechParagraphs(raw+"```\nSpeak this too", true); !slices.Equal(got, []string{"Read this", "Speak this too"}) {
		t.Fatalf("final paragraphs = %q", got)
	}
}
