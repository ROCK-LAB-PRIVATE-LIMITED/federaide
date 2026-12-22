package session

import (
	"regexp"
	"time"
)

const userPromptTimeLayout = "[Time: 15:04 Date: 01/02/2006]\n"

var userPromptTimePrefix = regexp.MustCompile(`(?i)^\[Time:[ \t]*\d{1,2}:\d{2}(?::\d{2}(?:\.\d+)?)?(?:[ \t]+Date:[ \t]*\d{2}/\d{2}/\d{4})?\](?:\r?\n|$)`)

// StripUserPromptTime removes one harness-generated timestamp for presentation.
func StripUserPromptTime(text string) string {
	if end := userPromptTimePrefix.FindStringIndex(text); end != nil {
		return text[end[1]:]
	}
	return text
}

func StampUserPrompt(text string, at time.Time) string {
	return at.Format(userPromptTimeLayout) + text
}
