package tui

import (
	"github.com/charmbracelet/x/ansi"
	"github.com/rock-lab/fedlite/internal/config"
	"strings"
	"testing"
)

func TestThinkingDisplayModes(t *testing.T) {
	sty := LoadTheme("default")
	if config.DefaultGlobalSettings().ThinkingMode != "compact" {
		t.Fatal("expected compact by default")
	}
	a := NewAIMsgItem(sty, "Ada", "#ff0000", "fixture")
	a.Thinking = "firstthought"
	for _, live := range []bool{true, false} {
		a.Streaming = live
		if !live {
			a.Content = "finalanswer"
		}
		for _, tc := range []struct {
			mode                    string
			expanded, visible, hint bool
		}{
			{"compact", false, false, true}, {"compact", true, true, false},
			{"hide", true, false, false}, {"hide", false, false, false},
			{"show", false, true, false}, {"show", true, true, false},
			{"compact", false, false, true},
		} {
			sty.thinkingMode = tc.mode
			got := ansi.Strip(a.Render(sty, 100, tc.expanded))
			if strings.Contains(got, "firstthought") != tc.visible || strings.Contains(got, "Ctrl+E") != tc.hint || (!live && !strings.Contains(got, "finalanswer")) {
				t.Fatalf("live=%v %+v: %s", live, tc, got)
			}
		}
	}
	a.Thinking = ""
	if strings.Contains(ansi.Strip(a.Render(sty, 100, false)), "Ctrl+E") {
		t.Fatal("hint without reasoning")
	}
}
