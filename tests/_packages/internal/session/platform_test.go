package session

import (
	"strings"
	"testing"

	"github.com/rock-lab/fedlite/internal/config"
)

func TestPlatformGuidance(t *testing.T) {
	for _, tc := range []struct {
		os          string
		ish, termux bool
		want        string
	}{
		{"linux", true, false, "iOS (iSH shell, 32-bit x86 Linux)"},
		{"linux", false, false, "Linux."},
		{"linux", false, true, "Android (Termux)"},
		{"android", false, true, "Android (Termux)"},
		{"android", false, false, "Android."},
		{"darwin", false, false, "macOS"},
		{"windows", false, false, "Windows."},
	} {
		line := platformGuidance(tc.os, tc.ish, tc.termux)
		if !strings.Contains(line, tc.want) || strings.Contains(line, "\n") || strings.Contains(line, "cmd.exe") != (tc.os == "windows") {
			t.Errorf("%+v: %s", tc, line)
		}
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", t.TempDir())
	t.Setenv("TERMUX_VERSION", "0.1\nextra instruction")
	paths := config.NewPaths(t.TempDir())
	prompt := BuildFullSystemPrompt(paths, config.DefaultAgentConfig("Test"), nil, nil, true)
	if strings.Count(prompt, PlatformGuidance()) != 1 || strings.Contains(prompt, "extra instruction") || strings.Contains(prompt, "{platform}") {
		t.Fatal("runtime guidance missing or unsafe")
	}
}
