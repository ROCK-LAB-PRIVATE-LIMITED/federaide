package affect

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rock-lab/fedlite/internal/config"
)

func TestParseAffectToolArgs(t *testing.T) {
	upd, err := ParseAffectToolArgs(nil)
	if err != nil {
		t.Fatalf("nil args failed: %v", err)
	}
	if len(upd.Deltas) != 0 || upd.Thought != "" || upd.Target != "" || upd.ReleaseTrigger {
		t.Fatalf("expected empty AffectUpdate for nil args, got %+v", upd)
	}

	upd, err = ParseAffectToolArgs(map[string]any{
		"deltas": map[string]any{
			"Joy":     0.2,
			"Relief":  json.Number("0.15"),
			"Pride":   1,
			"ignored": nil,
		},
		"target":          " Ada ",
		"thought":         " Helpful fix ",
		"release_trigger": true,
		"ignored_top":     nil,
	})
	if err != nil {
		t.Fatalf("structured args failed: %v", err)
	}
	if upd.Deltas["joy"] != 0.2 || upd.Deltas["relief"] != 0.15 || upd.Deltas["pride"] != 1 {
		t.Fatalf("unexpected deltas: %+v", upd.Deltas)
	}
	if upd.Target != "Ada" || upd.Thought != "Helpful fix" || !upd.ReleaseTrigger {
		t.Fatalf("unexpected metadata: %+v", upd)
	}

	upd, err = ParseAffectToolArgs(map[string]any{
		"deltas": `{"admiration": 0.08, "target": "User", "thought": "Solid", "release_trigger": "yes"}`,
	})
	if err != nil {
		t.Fatalf("JSON string deltas failed: %v", err)
	}
	if upd.Deltas["admiration"] != 0.08 || upd.Target != "User" || upd.Thought != "Solid" || !upd.ReleaseTrigger {
		t.Fatalf("unexpected parsed JSON string deltas: %+v", upd)
	}

	upd, err = ParseAffectToolArgs(map[string]any{
		"curiosity":       "0.12",
		"release_trigger": "on",
		"entity":          "User",
		"reason":          "Flattened",
	})
	if err != nil {
		t.Fatalf("flattened args failed: %v", err)
	}
	if upd.Deltas["curiosity"] != 0.12 || !upd.ReleaseTrigger || upd.Target != "User" || upd.Thought != "Flattened" {
		t.Fatalf("unexpected flattened update: %+v", upd)
	}

	invalidCases := []map[string]any{
		{"deltas": "{not-json"},
		{"deltas": 42},
		{"deltas": map[string]any{"joy": "high"}},
		{"joy": "high"},
	}
	for i, tc := range invalidCases {
		if _, err := ParseAffectToolArgs(tc); err == nil {
			t.Errorf("case %d: expected error for invalid args %#v", i, tc)
		}
	}
}

func TestUpdateAffectPromptAndTurnLifecycle(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	paths := config.NewPaths(t.TempDir())
	agent := config.DefaultAgentConfig("Ada")
	agent.EnableEmotions = true

	prompt := GetSystemPromptSection(paths, agent, false)
	if !strings.Contains(prompt, "update_affect") || strings.Contains(prompt, `<AFFECT_UPDATE target="Ada"`) {
		t.Fatalf("unexpected prompt affect guidance:\n%s", prompt)
	}
	if got := GetSystemPromptSection(paths, agent, true); got != "" {
		t.Fatalf("expected empty prompt in no-memory mode, got %q", got)
	}
	disabled := agent
	disabled.EnableEmotions = false
	if got := GetSystemPromptSection(paths, disabled, false); got != "" {
		t.Fatalf("expected empty prompt when emotions disabled, got %q", got)
	}

	overrideDir := filepath.Join(paths.TeamDir(), "affect")
	if err := os.MkdirAll(overrideDir, 0o755); err != nil {
		t.Fatal(err)
	}
	override := `{
		"axes": [
			{"id": "romance", "label": "Romance", "layer_group": "relational", "min": 0, "max": 1, "baseline": 0, "anchors": [[0, "platonic"], [0.5, "fond"]]},
			{"id": "sexual_desire", "label": "Desire", "layer_group": "relational", "min": 0, "max": 1, "baseline": 0, "anchors": [[0, "calm"], [0.75, "intense"]]}
		]
	}`
	if err := os.WriteFile(filepath.Join(overrideDir, "Ada.json"), []byte(override), 0o644); err != nil {
		t.Fatal(err)
	}

	all := []config.AgentConfig{agent}
	upd, err := ParseAffectToolArgs(map[string]any{
		"deltas":  map[string]any{"excitement": 0.35, "romance": 0.35, "sexual_desire": 0.35},
		"target":  "User",
		"thought": "Strong connection",
	})
	if err != nil {
		t.Fatal(err)
	}
	OnTurnComplete(paths, agent, []AffectUpdate{upd}, false, false, "User", false, "sess_1", all)
	OnTurnComplete(paths, agent, []AffectUpdate{upd}, false, false, "User", false, "sess_1", all)
	updLow, _ := ParseAffectToolArgs(map[string]any{
		"deltas": map[string]any{"sexual_desire": 0.25},
		"target": "User",
	})
	OnTurnComplete(paths, agent, []AffectUpdate{updLow}, false, false, "User", false, "sess_1", all)

	block := BuildTurnInnerStateBlock(paths, agent, []string{"User"}, "hello", false, "sess_1", all)
	if !strings.Contains(block, "release_trigger=true") || !strings.Contains(block, "update_affect") {
		t.Fatalf("expected update_affect release trigger hint in inner state:\n%s", block)
	}

	releaseUpd, err := ParseAffectToolArgs(map[string]any{
		"target":          "User",
		"release_trigger": true,
	})
	if err != nil {
		t.Fatal(err)
	}
	state := OnTurnComplete(paths, agent, []AffectUpdate{releaseUpd}, false, false, "User", false, "sess_1", all)
	if state == nil || state.LastReleaseTarget != "User" || state.LastReleaseTS <= 0 {
		t.Fatalf("expected release discharge to record User target, got %+v", state)
	}
	if state.Relations["User"].Mood["sexual_desire"] != 0 || state.Relations["User"].Acute["sexual_desire"] != 0 {
		t.Fatalf("expected sexual_desire reset after release, got %+v", state.Relations["User"])
	}
}
