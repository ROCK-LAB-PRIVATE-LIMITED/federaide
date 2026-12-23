package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/rock-lab/fedlite/internal/config"
)

func TestInteractivePopupsUseTerminalWidth(t *testing.T) {
	sty := LoadTheme("kitt")
	m := Model{sty: sty, animation: config.AnimationSettings{StepMS: 30, IPhoneStepMS: 30}}
	items := []CompletionCandidate{{Label: "/help", Desc: "Show all commands"}}
	for _, width := range []int{12, 26, 160} {
		for name, view := range map[string]string{
			"slash":    renderSlashCompletionsPopup(sty, items, 0, width, 10, func(s string, n int) string { return TruncateANSI(s, n, "…") }),
			"unlock":   renderUnlockCard(sty, width),
			"confirm":  renderConfirmCard(sty, confirmReqMsg{agent: "Danny", toolName: "read"}, width),
			"clarify":  m.renderClarifyCard(clarifyReqMsg{agent: "Danny", options: []string{"Yes", "No"}}, 0, "", width),
			"terminal": renderTerminalInputCard(sty, termInputReqMsg{agent: "Danny", prompt: "Enter value:"}, width),
		} {
			for _, line := range strings.Split(view, "\n") {
				if got := lipgloss.Width(line); got != width {
					t.Errorf("%s: row width %d, want %d", name, got, width)
					break
				}
			}
		}
	}
}

func TestClarificationShowsQuestionBeforeChoices(t *testing.T) {
	m := Model{sty: LoadTheme("kitt")}
	for _, options := range [][]string{nil, {"First branch", "Second branch"}} {
		view := m.renderClarifyCard(clarifyReqMsg{agent: "Danny", question: "Which branch should I use?", options: options}, 0, "", 64)
		question := strings.Index(view, "Which branch should I use?")
		if question < 0 {
			t.Fatal("question is missing")
		}
		if len(options) > 0 && strings.Index(view, options[0]) <= question {
			t.Fatal("question must precede choices")
		}
	}
}
