package affect

import (
	"github.com/rock-lab/fedlite/internal/config"
	"math"
	"strings"
	"testing"
)

func TestRelationshipGuidance(t *testing.T) {
	p := config.NewPaths(t.TempDir())
	a := config.DefaultAgentConfig("Rita")
	a.EnableEmotions = true
	for _, mode := range []string{"ephemeral", "persistent"} {
		a.AffectHistory = mode
		prompt := GetSystemPromptSection(p, a, false)
		if !strings.Contains(prompt, "persist across conversations") || !strings.Contains(prompt, `<AFFECT_UPDATE target="Ada"`) {
			t.Errorf("missing relationship guidance in %s mode", mode)
		}
	}
	if GetSystemPromptSection(p, a, true) != "" {
		t.Error("unexpected guidance in no-memory chat")
	}
	a.EnableEmotions = false
	if GetSystemPromptSection(p, a, false) != "" {
		t.Error("unexpected guidance with emotions disabled")
	}
}

func TestRegressionInnerLife(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	p := config.NewPaths(t.TempDir())
	a := config.DefaultAgentConfig("Rita")
	b := config.DefaultAgentConfig("Ada")
	agents := []config.AgentConfig{a, b}
	sentiment := func(action, cat, text, id string) string {
		return ManageSentiment(p, a, false, "s", action, cat, "Ada", "music", text, id, agents)
	}
	for _, cat := range strings.Fields("like dislike bond cherished_moment value") {
		if s := sentiment("add", cat, "shared music "+cat, ""); !strings.Contains(s, "Saved") {
			t.Fatal(s)
		}
	}
	items := LoadSentiments(p, a.Name)
	if len(items) != 5 {
		t.Fatal(items)
	}
	id := items[2].ID
	for _, action := range []string{"edit", "delete"} {
		for _, invalid := range []string{"", "unknown"} {
			if s := sentiment(action, "bond", "replacement", invalid); !strings.Contains(s, "Error") {
				t.Fatal(s)
			}
		}
	}
	if s := sentiment("edit", "bond", "replacement", id); LoadSentiments(p, a.Name)[2].Content != "replacement" {
		t.Fatal(s)
	}
	if s := sentiment("delete", "", "", id); len(LoadSentiments(p, a.Name)) != 4 {
		t.Fatal(s)
	}
	desire := func(action, id string, urgency float64) string {
		return ManageDesire(p, a, false, "s", action, "learn piano", "", urgency, id, agents)
	}
	state := func() InnerState { return LoadInnerState(p, a.Name, false, "s") }
	for _, action := range strings.Fields("reinforce fulfill release delete") {
		for _, id := range []string{"", "unknown"} {
			if s := desire(action, id, 0); !strings.Contains(s, "Error") {
				t.Fatal(s)
			}
		}
	}
	for _, status := range []string{"fulfilled", "released"} {
		desire("add", "", 0.4)
		items := state().Desires
		d := items[len(items)-1]
		if d.Status != "active" || d.LinkedDrive != "curiosity" {
			t.Fatal(d)
		}
		desire("reinforce", d.ID, 2)
		if v := state().Desires[len(items)-1].Urgency; v <= d.Urgency || v > 1 {
			t.Fatal(v)
		}
		desire(map[string]string{"fulfilled": "fulfill", "released": "release"}[status], d.ID, 0)
		if got := state().Desires[len(items)-1].Status; got != status {
			t.Fatal(got)
		}
	}
	desire("delete", "d1", 0)
	if len(state().Desires) != 1 || state().Desires[0].ID != "d2" {
		t.Fatal(state().Desires)
	}
	for i := 0; i < 20; i++ {
		desire("add", "", float64(i+1)/20)
	}
	if got := len(state().Desires); got != 1+LoadAgentAffectSchema(p, a.Name).Limits.MaxActiveDesires {
		t.Fatal(got)
	}
	if GetSystemPromptSection(p, a, false) == "" || BuildTurnInnerStateBlock(p, a, []string{"Ada"}, "music", false, "s", agents) == "" {
		t.Fatal("no prompt context")
	}
	if OnTurnStart(p, a, "private", true, "s", agents) != nil || OnTurnComplete(p, a, nil, false, true, "", true, "s", agents) != nil || NotifyIntercomReceived(p, b, nil, a.Name, true, "s", agents) != nil {
		t.Fatal("memory disabled")
	}
	{
		const private = false
		if OnTurnStart(p, a, "@Ada play music", private, "conversation", agents) == nil {
			t.Fatal("turn start")
		}
		update := AffectUpdate{Target: "Ada", Thought: "enjoying it", Deltas: map[string]float64{"valence": .7, "arousal": .5, "awe_dread": .4, "confidence": .6, "irritation": .2, "caution": .1, "irritated_attracted": .3}}
		if OnTurnComplete(p, a, []AffectUpdate{update}, false, true, "Ada", private, "conversation", agents) == nil {
			t.Fatal("completion")
		}
		snap := GetAffectSnapshot(p, a, "thought", private, "conversation", "Ada", agents)
		if snap == nil || !strings.Contains(FormatIntercomTag(a.Name, b, "hello", snap, private), "hello") {
			t.Fatal(snap)
		}
		if NotifyIntercomReceived(p, b, snap, a.Name, private, "conversation", agents) == nil {
			t.Fatal("delivery")
		}
		OnTurnAbort(p, a, private, "conversation", agents)
		prior := LoadInnerState(p, a.Name, private, "conversation")
		later, _ := advanceTimeUnlocked(p, a, prior.LastUpdatedTS+24*3600, true, private, "conversation")
		if later == nil || later.LastUpdatedTS < prior.LastUpdatedTS {
			t.Fatal("time reversed")
		}
		for _, values := range []map[string]float64{later.Acute, later.Mood, later.Drives} {
			for key, v := range values {
				if math.IsNaN(v) || math.IsInf(v, 0) {
					t.Fatal(key, v)
				}
			}
		}
		summary := GetInspectorSummary(p, a, private, "conversation", agents)
		if !summary.Enabled || summary.AgentName != a.Name || summary.MoodLabel == "" {
			t.Fatal(summary)
		}
	}
	a.EnableEmotions = false
	if GetMoodLabel(p, a, false, "s") != "" || GetAffectSnapshot(p, a, "", false, "s", "", agents) != nil || !strings.Contains(desire("add", "", 1), "disabled") || !strings.Contains(sentiment("add", "like", "x", ""), "disabled") {
		t.Fatal("disabled agent still processes emotions")
	}
}

func TestAgentDurationMultipliers(t *testing.T) {
	schema := DefaultAffectSchema()
	paths := config.NewPaths(t.TempDir())
	agent := config.DefaultAgentConfig("Ada")
	// At one hour, these factors give each of the four emotional layers a
	// one-hour half-life. Both upward and downward drive drift run at half speed.
	agent.AffectDurations = config.AffectDurations{AcuteDuration: 4, MoodDuration: 0.1, RelationalAcuteDuration: 3, RelationalMoodDuration: 1.0 / 24, DriveDuration: 2}
	advance := func(a config.AgentConfig, fatigue float64) InnerState {
		s := makeFreshState(schema)
		s.Acute["joy"], s.Mood["joy"] = 1, 1
		s.Relations["User"].Acute["admiration"], s.Relations["User"].Mood["admiration"] = 1, 1
		s.Drives["mental_fatigue"] = fatigue
		evolveStateInPlace(paths, &s, 3600, a, schema, true)
		return s
	}
	s := advance(agent, 0.7)
	near := func(label string, got, want float64) {
		if math.Abs(got-want) > 1e-9 {
			t.Errorf("%s got %v want %v", label, got, want)
		}
	}
	near("acute", s.Acute["joy"], .5)
	near("mood", s.Mood["joy"], .5)
	near("relational acute", s.Relations["User"].Acute["admiration"], .5)
	near("relational mood", s.Relations["User"].Mood["admiration"], .5)
	near("rising drive", s.Drives["curiosity"], .4075)
	near("falling drive", s.Drives["mental_fatigue"], .6)
	near("drive decay", advance(agent, 0).Drives["mental_fatigue"], .1-.1*math.Pow(.5, 1.0/8))
	for _, a := range []config.AgentConfig{config.DefaultAgentConfig("Other"), {Name: "Legacy"}} {
		original := advance(a, .7)
		near("default acute", original.Acute["joy"], .0625)
		near("default mood", original.Mood["joy"], math.Pow(.5, .1))
		near("default drive", original.Drives["mental_fatigue"], .5)
	}
}
