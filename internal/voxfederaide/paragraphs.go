package voxfederaide

import "strings"

// SpeechParagraphs returns speakable lines, ignoring an unfinished final line.
func SpeechParagraphs(raw string, final bool) []string {
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	raw = strings.ReplaceAll(raw, "\r", "\n")
	if !final {
		last := strings.LastIndexByte(raw, '\n')
		if last < 0 {
			return nil
		}
		raw = raw[:last+1]
	}
	var parts []string
	for line := range strings.SplitSeq(cleanSpeechText(raw), "\n") {
		if clean := strings.Join(strings.Fields(line), " "); clean != "" {
			parts = append(parts, clean)
		}
	}
	return parts
}
