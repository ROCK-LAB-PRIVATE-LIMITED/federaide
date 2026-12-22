package contractor

import (
	"strings"
	"unicode"

	"github.com/charmbracelet/x/ansi"
)

// Translate UTF-8 C1 introducers to their ANSI equivalents so Strip also
// consumes the payload of terminal control strings and sequences.
var c1Sequences = strings.NewReplacer(
	"\u0090", "\x1bP", "\u0098", "\x1bX", "\u009b", "\x1b[", "\u009c", "\x1b\\",
	"\u009d", "\x1b]", "\u009e", "\x1b^", "\u009f", "\x1b_",
)

// SafeText removes terminal controls from contractor data meant for display,
// history, and model context. The harness's protocol still uses the raw data.
func SafeText(text string) string {
	if strings.IndexFunc(text, func(r rune) bool {
		return r == unicode.ReplacementChar || contractorControl(r)
	}) < 0 {
		return text
	}

	text = ansi.Strip(c1Sequences.Replace(text))
	text = strings.ReplaceAll(text, "\r\n", "\n")
	return strings.Map(func(r rune) rune {
		if r == '\r' {
			return '\n'
		}
		if contractorControl(r) {
			return -1
		}
		return r
	}, text)
}

func contractorControl(r rune) bool {
	if r < ' ' {
		return r != '\n' && r != '\t'
	}
	return (r >= 0x7f && r <= 0x9f) || (r >= '\u061c' && unicode.Is(unicode.Bidi_Control, r))
}
