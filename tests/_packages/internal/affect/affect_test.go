/*
 * FEDERaiDE-Lite is a TUI agent harness that runs (almost) everywhere.
 * Copyright (C) 2026-2027  ROCK LAB PRIVATE LIMITED
 *
 * This program is free software: you can redistribute it and/or modify
 * it under the terms of the GNU Affero General Public License as published
 * by the Free Software Foundation, either version 3 of the License, or
 * (at your option) any later version.
 *
 * This program is distributed in the hope that it will be useful,
 * but WITHOUT ANY WARRANTY; without even the implied warranty of
 * MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
 * GNU Affero General Public License for more details.
 *
 * You should have received a copy of the GNU Affero General Public License
 * along with this program.  If not, see <https://www.gnu.org/licenses/>.
 */

package affect

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rock-lab/fedlite/internal/config"
)

func TestSpeechStageDirectionsDoNotInterfereWithAffectUpdates(t *testing.T) {
	filter := NewAffectStreamFilter()
	visible := filter.Feed(`[laughs] That's a relief. <AFFECT_UPDATE relief="+0.18" target="User" /> [sighs]`)
	tail, updates := filter.FinalizeSegment()
	if got := visible + tail; got != "[laughs] That's a relief.  [sighs]" {
		t.Fatalf("unexpected visible text: %q", got)
	}
	if len(updates) != 1 || updates[0].Deltas["relief"] != 0.18 {
		t.Fatalf("unexpected affect updates: %+v", updates)
	}
}

func TestStreamFilterPartialAndComplete(t *testing.T) {
	f := NewAffectStreamFilter()
	chunks := []string{
		"Hello there! ",
		"<AFF",
		"ECT_UPDATE relief=\"+0.18\" satisfaction=\"+0.12\" ",
		"target=\"User\" admiration=\"+0.10\" thought=\"Nice fix\" />",
		" Trailing",
	}
	var out strings.Builder
	for _, c := range chunks {
		out.WriteString(f.Feed(c))
	}
	rem, upds := f.FinalizeSegment()
	out.WriteString(rem)

	if got := out.String(); got != "Hello there!  Trailing" {
		t.Fatalf("unexpected visible stream output: %q", got)
	}
	if len(upds) != 1 {
		t.Fatalf("expected 1 affect update, got %d", len(upds))
	}
	if upds[0].Target != "User" || upds[0].Thought != "Nice fix" || upds[0].Deltas["relief"] != 0.18 {
		t.Fatalf("unexpected parsed update: %+v", upds[0])
	}
}

func TestTurnsGradientAndTimeEvolution(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	paths := config.NewPaths(tmp)
	paths.SetTeamDir(tmp + "/team")

	ag := config.DefaultAgentConfig("Rita")
	writeAgentAxes(t, paths, ag.Name, "romance", "sexual_desire")
	ag.Pronouns = "she/her"
	all := []config.AgentConfig{ag}

	OnTurnStart(paths, ag, "Hello Rita!", false, "sess_1", all)
	upds := []AffectUpdate{{
		Deltas:  map[string]float64{"joy": 0.25, "excitement": 0.40, "romance": 0.50, "sexual_desire": 0.85},
		Target:  "User",
		Thought: "Energized",
	}}
	OnTurnComplete(paths, ag, upds, false, true, "User", false, "sess_1", all)

	lbl := GetMoodLabel(paths, ag, false, "sess_1")
	if lbl == "" || lbl == "steady" {
		t.Fatalf("expected active mood label, got %q", lbl)
	}
	prior := LoadInnerState(paths, ag.Name, false, "sess_1")
	st, _ := advanceTimeUnlocked(paths, ag, prior.LastUpdatedTS+12*3600, true, false, "sess_1")
	if st == nil || st.Drives["connection_hunger"] <= 0.10 {
		t.Fatalf("expected offline time simulation to evolve drives: %+v", st)
	}
	snap := GetAffectSnapshot(paths, ag, "", false, "sess_1", "User", all)
	if snap == nil || ComputeAffectSimilarity(snap, snap) < 0.99 {
		t.Fatalf("expected self-similarity ~1.0, got %+v", snap)
	}

	sOut := ManageSentiment(paths, ag, false, "sess_1", "add", "bond", "User", "Trust", "We debugged cleanly together.", "", all)
	if !strings.Contains(sOut, "Saved bond sentiment") {
		t.Fatalf("unexpected sentiment output: %s", sOut)
	}
	dOut := ManageDesire(paths, ag, false, "sess_1", "add", "Explore Go tests", "curiosity", 0.7, "", all)
	if !strings.Contains(dOut, "formed") {
		t.Fatalf("unexpected desire output: %s", dOut)
	}

	block := BuildTurnInnerStateBlock(paths, ag, []string{"User"}, "hi", false, "sess_1", all)
	if !strings.Contains(block, "<INNER_STATE") || !strings.Contains(block, "Enduring Sentiments") {
		t.Fatalf("unexpected inner state block:\n%s", block)
	}
	tag := FormatIntercomTag("Rita", ag, "Hi", snap, false)
	if !strings.Contains(tag, `mood="`) {
		t.Fatalf("expected mood attribute on intercom tag: %s", tag)
	}
}

func TestToolFailuresAndRejectionsStayOffRelationalGuardedness(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	paths := config.NewPaths(tmp)
	paths.SetTeamDir(filepath.Join(tmp, "team"))

	ag := config.DefaultAgentConfig("Rita")
	all := []config.AgentConfig{ag}

	ApplyTelemetryEvent(paths, ag, "tool_error", 1.0, true, false, "sess_r1", nil, "", all)
	ApplyTelemetryEvent(paths, ag, "edit_miss", 1.0, true, false, "sess_r1", nil, "", all)
	ApplyTelemetryEvent(paths, ag, "user_confirm_rejected", 1.0, true, false, "sess_r1", nil, "User", all)
	ApplyTelemetryEvent(paths, ag, "user_confirm_rejected_with_comment", 1.0, true, false, "sess_r1", nil, "User", all)

	// Untargeted anxiety/caution/awkwardness from LLM must stay global and not leak into Relations["User"].
	OnTurnComplete(paths, ag, []AffectUpdate{{
		Deltas: map[string]float64{"anxiety": 0.25, "caution": 0.20, "awkwardness": 0.15},
	}}, false, false, "User", false, "sess_r1", all)

	st := LoadInnerState(paths, ag.Name, false, "sess_r1")
	if st.Acute["caution"] <= 0.20 || st.Mood["caution"] <= 0 {
		t.Fatalf("expected global situational caution to rise, got acute=%v mood=%v", st.Acute["caution"], st.Mood["caution"])
	}
	if rel := st.Relations["User"]; rel != nil && (rel.Acute["guardedness"] != 0 || rel.Mood["guardedness"] != 0) {
		t.Fatalf("expected User relational guardedness to stay 0, got acute=%v mood=%v", rel.Acute["guardedness"], rel.Mood["guardedness"])
	}

	// Explicit target="User" caution/guardedness does affect Relations["User"].guardedness.
	OnTurnComplete(paths, ag, []AffectUpdate{{
		Target: "User",
		Deltas: map[string]float64{"caution": 0.25},
	}}, false, false, "User", false, "sess_r1", all)
	st = LoadInnerState(paths, ag.Name, false, "sess_r1")
	rel := st.Relations["User"]
	if rel == nil || rel.Acute["guardedness"] <= 0 || rel.Mood["guardedness"] <= 0 {
		t.Fatalf("expected explicit targeted caution to raise User guardedness, got %+v", rel)
	}

	prevCaution := st.Acute["caution"]
	prevGuard := rel.Acute["guardedness"]
	ApplyTelemetryEvent(paths, ag, "user_confirm_approved", 1.0, true, false, "sess_r1", nil, "User", all)
	ApplyTelemetryEvent(paths, ag, "tool_success", 1.0, true, false, "sess_r1", nil, "", all)
	ApplyTelemetryEvent(paths, ag, "work_completed", 1.0, true, false, "sess_r1", nil, "", all)

	st = LoadInnerState(paths, ag.Name, false, "sess_r1")
	if st.Acute["caution"] >= prevCaution {
		t.Fatalf("expected situational caution to recover after approval/success: before=%v after=%v", prevCaution, st.Acute["caution"])
	}
	if st.Relations["User"].Acute["guardedness"] >= prevGuard {
		t.Fatalf("expected User guardedness to recover after approval: before=%v after=%v", prevGuard, st.Relations["User"].Acute["guardedness"])
	}

	assertNonnegativeAcute := func(stage string, state *InnerState) {
		t.Helper()
		if state.Acute["caution"] < 0 || state.Relations["User"].Acute["guardedness"] < 0 {
			t.Fatalf("%s drove acute below zero: caution=%v guardedness=%v", stage,
				state.Acute["caution"], state.Relations["User"].Acute["guardedness"])
		}
	}
	// Check returned state because loading it would clamp negative values.
	var updated *InnerState
	for range 10 {
		assertNonnegativeAcute("approval", ApplyTelemetryEvent(paths, ag, "user_confirm_approved", 1.0, true, false, "sess_r1", nil, "User", all))
		assertNonnegativeAcute("tool success", ApplyTelemetryEvent(paths, ag, "tool_success", 1.0, true, false, "sess_r1", nil, "", all))
		updated = ApplyTelemetryEvent(paths, ag, "user_interaction", 1.0, true, false, "sess_r1", nil, "User", all)
		assertNonnegativeAcute("user interaction", updated)
	}
	if updated.Acute["caution"] != 0 || updated.Relations["User"].Acute["guardedness"] != 0 {
		t.Fatalf("expected acute caution and guardedness to clear: caution=%v guardedness=%v",
			updated.Acute["caution"], updated.Relations["User"].Acute["guardedness"])
	}
}

func TestWorkCompletedPreservesBaselineAcuteFloor(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	paths := config.NewPaths(tmp)
	paths.SetTeamDir(filepath.Join(tmp, "team"))
	agent := config.DefaultAgentConfig("Rita")

	state := ApplyTelemetryEvent(paths, agent, "work_completed", 1, false, false, "sess_fresh", nil, "", []config.AgentConfig{agent})
	for _, axis := range []string{"anger", "confusion", "disappointment"} {
		if state.Acute[axis] != 0 {
			t.Errorf("work_completed from baseline changed acute %s to %v", axis, state.Acute[axis])
		}
	}
}

func TestSchemaV4ToV5Migration(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	paths := config.NewPaths(tmp)
	paths.SetTeamDir(filepath.Join(tmp, "team"))

	v4Schema := map[string]any{
		"schema_version": 4,
		"axes": []map[string]any{
			{"id": "caution", "label": "Caution", "layer_group": "relational", "min": 0.0, "max": 1.0, "baseline": 0.0},
			{"id": "curiosity", "label": "Curiosity", "layer_group": "drive", "min": 0.0, "max": 1.0, "baseline": 0.55},
		},
		"limits": map[string]any{"max_acute_delta_per_turn": 0.35, "salience_core_threshold": 0.35},
		"telemetry_events": map[string]any{
			"user_confirm_rejected": map[string]float64{"caution": 0.06},
		},
	}
	b, _ := json.MarshalIndent(v4Schema, "", "  ")
	if err := config.AtomicWriteFile(filepath.Join(config.SysDir(), "affect_schema.json"), b, 0o644); err != nil {
		t.Fatal(err)
	}

	schema := LoadAffectSchema(true)
	if schema.SchemaVersion != affectSchemaVersion {
		t.Fatalf("unexpected migrated schema version %d", schema.SchemaVersion)
	}
	var hasGlobalCaution, hasGuardedness bool
	for _, ax := range schema.Axes {
		if ax.ID == "caution" && ax.LayerGroup == "situational_predicate" {
			hasGlobalCaution = true
		}
		if ax.ID == "guardedness" && ax.LayerGroup == "relational" {
			hasGuardedness = true
		}
		if ax.ID == "curiosity" && ax.Baseline != 0.55 {
			t.Fatalf("expected custom drive baseline preserved, got %v", ax.Baseline)
		}
	}
	if !hasGlobalCaution || !hasGuardedness {
		t.Fatalf("missing migrated axes: globalCaution=%v guardedness=%v", hasGlobalCaution, hasGuardedness)
	}
	if schema.TelemetryEvents["user_confirm_rejected"]["guardedness"] != 0 {
		t.Fatalf("expected v5 telemetry without relational guardedness")
	}

	ag := config.DefaultAgentConfig("Rita")
	memDir := filepath.Join(paths.AgentsDir(), "memory", config.SafeAgentName(ag.Name))
	_ = os.MkdirAll(memDir, 0o755)
	v4State := map[string]any{
		"schema_version":  4,
		"last_updated_ts": 1.0,
		"relations": map[string]any{
			"User": map[string]any{
				"last_updated_ts": 1.0,
				"acute":           map[string]float64{"caution": 0.20},
				"mood":            map[string]float64{"caution": 0.45},
			},
		},
	}
	sb, _ := json.MarshalIndent(v4State, "", "  ")
	if err := config.AtomicWriteFile(filepath.Join(memDir, "INNER_STATE.json"), sb, 0o644); err != nil {
		t.Fatal(err)
	}
	st := LoadInnerState(paths, ag.Name, false, "sess_mig")
	rel := st.Relations["User"]
	if rel == nil || rel.Mood["guardedness"] != 0.45 || rel.Acute["guardedness"] != 0.20 {
		t.Fatalf("expected User caution migrated to guardedness, got %+v", rel)
	}
	if _, stillOld := rel.Mood["caution"]; stillOld {
		t.Fatalf("expected old relational caution key removed")
	}

	// Existing negative acute caution/guardedness values saved by v1.0.55 must clear to 0 on load.
	v5NegState := map[string]any{
		"schema_version":  5,
		"last_updated_ts": 1.0,
		"acute":           map[string]float64{"caution": -0.05},
		"mood":            map[string]float64{"caution": 0.10},
		"relations": map[string]any{
			"User": map[string]any{
				"last_updated_ts": 1.0,
				"acute":           map[string]float64{"guardedness": -0.0044},
				"mood":            map[string]float64{"guardedness": 0.05},
			},
		},
	}
	nb, _ := json.MarshalIndent(v5NegState, "", "  ")
	if err := config.AtomicWriteFile(filepath.Join(memDir, "INNER_STATE.json"), nb, 0o644); err != nil {
		t.Fatal(err)
	}
	stNeg := LoadInnerState(paths, ag.Name, false, "sess_v5neg")
	if stNeg.Acute["caution"] != 0 || stNeg.Relations["User"].Acute["guardedness"] != 0 {
		t.Fatalf("expected negative v1.0.55 acute values cleared to 0, got caution=%v guardedness=%v", stNeg.Acute["caution"], stNeg.Relations["User"].Acute["guardedness"])
	}
}
