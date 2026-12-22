package tui

import (
	"github.com/charmbracelet/x/ansi"
	"strings"
	"testing"
)

func TestRegressionMarkdownLayout(t *testing.T) {
	m := regModel(t)
	for _, quiet := range []bool{true, false} {
		for _, w := range []int{12, 34, 120} {
			for level := 1; level <= 6; level++ {
				s := "alpha bravo charlie delta echo foxtrot"
				got := ansi.Strip(renderMarkdownInternal(m.sty, strings.Repeat("#", level)+" "+s, w, quiet))
				if !strings.Contains(strings.Join(strings.Fields(got), " "), s) {
					t.Fatalf("heading lost %q", got)
				}
			}
			md := "  - alpha bravo charlie delta echo foxtrot\n  - [x] fixed\n  * [ ] pending\n  1. numbered item with a lengthy continuation\n\n\\[x+y\\]\n$$a+b$$\n\n```txt\nfinal"
			got := ansi.Strip(renderMarkdownInternal(m.sty, md, w, quiet))
			for _, word := range []string{"alpha", "foxtrot", "fixed", "pending", "numbered", "final"} {
				if strings.Count(got, word) != 1 {
					t.Errorf("missing or repeated %s in %q", word, got)
				}
			}
		}
	}
}
func TestRegressionDistinctToolLabels(t *testing.T) {
	m := regModel(t)
	labels := map[string]string{}
	for _, name := range strings.Fields("read run_terminal_command edit_file save_file renderpdf fetch_url search_web dispatch_subagent send_team_dispatch update_core_memory search_episodic_memory retrieve_episodic_memory get_toolresult set_toolresult get_user_clarification save_skill read_skill list_skills searchcommonsweskills distill_journey delete_passive_skill mark_quagmire") {
		label := PrettyToolName(name)
		if label == "" || strings.Contains(label, "_") || labels[label] != "" {
			t.Errorf("ambiguous label %q for %s and %s", label, name, labels[label])
		}
		labels[label] = name
		item := NewToolCallItem(m.sty, "Rita", "red", name, map[string]any{"path": "sample.txt"}, false)
		if s := ansi.Strip(item.Render(m.sty, 120, true)); !strings.Contains(strings.ToLower(s), strings.ToLower(label)) {
			t.Errorf("missing %s in %.160s", label, s)
		}
	}
}
