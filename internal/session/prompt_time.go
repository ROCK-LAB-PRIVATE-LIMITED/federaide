package session

import (
	"regexp"
	"time"
)

const UserPromptTimeLayout = "[Time: 15:04:05 Date: 2006-01-02 -07:00]\n"

var userPromptTimePrefix = regexp.MustCompile(`(?i)^\[Time:[ \t]*\d{1,2}:\d{2}(?::\d{2}(?:\.\d+)?)?(?:[ \t]+Date:[ \t]*(?:\d{2}/\d{2}/\d{4}|\d{4}-\d{2}-\d{2} [+-]\d{2}:\d{2}))?\](?:\r?\n|$)`)

// StripUserPromptTime removes one harness-generated timestamp for presentation.
func StripUserPromptTime(text string) string {
	if end := userPromptTimePrefix.FindStringIndex(text); end != nil {
		return text[end[1]:]
	}
	return text
}

func StampUserPrompt(text string, at time.Time) string {
	return at.Format(UserPromptTimeLayout) + text
}
