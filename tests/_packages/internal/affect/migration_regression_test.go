package affect

import (
	"github.com/rock-lab/fedlite/internal/config"
	"math"
	"strings"
	"testing"
)

func TestRegressionAffectMigration(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	p := config.NewPaths(t.TempDir())
	a := config.DefaultAgentConfig("Rita")
	a.EnableEmotions = true
	schema := LoadAgentAffectSchema(p, a.Name)
	for _, sign := range []float64{-1, 1} {
		state := InnerState{Mood: map[string]float64{"valence": sign, "awe_dread": sign, "confidence": 0.1}, Acute: map[string]float64{"joy": 0.1}, Drives: map[string]float64{"rest": 0.3}, Relations: map[string]*RelationState{"Ada": {Mood: map[string]float64{"caution": 0.6}, Acute: map[string]float64{"caution": 0.2}}, "empty": nil}, Desires: []Desire{{Content: "original"}}}
		copy := copyInnerState(state)
		copy.Desires[0].Content = "modified"
		copy.Acute["joy"] = 0
		copy.Drives["rest"] = 1
		next := syncStateToSchema(copy, schema)
		if state.Relations["Ada"].Mood["caution"] != 0.6 || state.Desires[0].Content != "original" || state.Acute["joy"] != 0.1 || state.Drives["rest"] != 0.3 {
			t.Fatal("migration mutated source")
		}
		check := map[string]float64{"joy": 0.7, "satisfaction": 0.5, "awe": 1}
		if sign < 0 {
			check = map[string]float64{"sadness": 0.7, "disappointment": 0.4, "horror": 1}
		}
		for axis, v := range check {
			if math.Abs(next.Mood[axis]-v) > 1e-8 {
				t.Errorf("migration of %s got %f", axis, next.Mood[axis])
			}
		}
		if next.Relations["Ada"].Mood["guardedness"] != 0.6 || next.SchemaVersion != schema.SchemaVersion || next.Mood["anxiety"] < 0.39 {
			t.Fatal("migration", next.Relations["Ada"])
		}
	}
	s := makeFreshState(schema)
	s.LastSessionEndingContext = "completed draft"
	s.Relations["Ada"] = MakeFreshRelation(schema, 0)
	for k := range s.Relations["Ada"].Mood {
		s.Relations["Ada"].Mood[k] = 0.9
	}
	for k := range s.Drives {
		s.Drives[k] = 1
	}
	for k := range s.Mood {
		s.Mood[k] = 0.8
	}
	SaveInnerState(p, a.Name, s, false, "s")
	agents := []config.AgentConfig{a, config.DefaultAgentConfig("Ada")}
	block := BuildTurnInnerStateBlock(p, a, []string{"Ada", "Ada"}, "hi", false, "s", agents)
	if !strings.Contains(block, "completed draft") || strings.Count(block, "Toward Ada:") != 1 {
		t.Fatal(block)
	}
	a.EnableEmotions = false
	if BuildTurnInnerStateBlock(p, a, nil, "hi", false, "s", agents) != "" {
		t.Fatal("disabled emotions leaked")
	}
}
