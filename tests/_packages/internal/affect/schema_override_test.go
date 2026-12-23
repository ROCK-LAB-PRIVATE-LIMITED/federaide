package affect

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rock-lab/fedlite/internal/config"
)

func writeAgentAxes(t *testing.T, paths *config.Paths, name string, ids ...string) {
	t.Helper()
	axes := make([]AxisDef, 0, len(ids))
	for _, id := range ids {
		axes = append(axes, AxisDef{ID: id, LayerGroup: "relational", MoodBiasGain: 0.28})
	}
	raw, err := json.Marshal(AffectSchema{Axes: axes})
	if err != nil {
		t.Fatal(err)
	}
	if err := config.AtomicWriteFile(filepath.Join(paths.TeamDir(), "affect", name+".json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestAgentSchemaControlsRelationAndResolution(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	paths := config.NewPaths(home)
	paths.SetTeamDir(filepath.Join(home, "first"))
	rita := config.DefaultAgentConfig("Rita")
	other := config.DefaultAgentConfig("Mira")
	agents := []config.AgentConfig{rita, other}

	// Axes from an older global schema must not become a global opt-in.
	legacy := DefaultAffectSchema()
	legacy.SchemaVersion = 6
	legacy.Axes = append(legacy.Axes, relAxis("romance", "Romance", nil), relAxis("sexual_desire", "Desire", nil))
	raw, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if err := config.AtomicWriteFile(schemaPath(), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	base := LoadAffectSchema(true)
	if hasReleaseAxes(base) || base.SchemaVersion != affectSchemaVersion {
		t.Fatalf("legacy bundled axes were not removed on load")
	}

	writeAgentAxes(t, paths, rita.Name, "sexual_desire")
	oneAxis := GetInspectorSummary(paths, rita, false, "sess_test", agents)
	if hasReleaseAxes(oneAxis.Schema) || oneAxis.ReleaseStatus.Available {
		t.Fatal("a single axis enabled the resolution rule")
	}
	if _, ok := oneAxis.State.Relations["User"].Mood["sexual_desire"]; !ok {
		t.Fatal("the agent's single configured axis was missing")
	}

	writeAgentAxes(t, paths, rita.Name, "romance", "sexual_desire")
	schema := LoadAgentAffectSchema(paths, rita.Name)
	if !hasReleaseAxes(schema) || !strings.Contains(GetSystemPromptSection(paths, rita, false), "romance, sexual_desire") {
		t.Fatal("the two configured axes were not available in agent context")
	}
	if hasReleaseAxes(LoadAgentAffectSchema(paths, other.Name)) {
		t.Fatal("the override leaked to another agent")
	}
	sibling := config.NewPaths(home)
	sibling.SetTeamDir(filepath.Join(home, "second"))
	if hasReleaseAxes(LoadAgentAffectSchema(sibling, rita.Name)) {
		t.Fatal("the override leaked to another team")
	}
	if got := GetInspectorSummary(paths, rita, true, "sess_nomem_test", agents); got.Enabled || hasReleaseAxes(got.Schema) {
		t.Fatal("a temporary chat exposed the override")
	}

	state := makeFreshState(schema)
	state.Mood["excitement"] = 0.5
	state.Relations["User"].Mood["romance"] = 0.6
	state.Relations["User"].Mood["sexual_desire"] = 0.85
	SaveInnerState(paths, rita.Name, state, false, "sess_test")
	if status := GetReleaseStatus(paths, rita, "", nil, false, "sess_test", agents); !status.Available || status.Target != "User" {
		t.Fatalf("resolution was not available: %+v", status)
	}

	OnTurnComplete(paths, rita, []AffectUpdate{{Target: "User", ReleaseTrigger: true}}, false, false, "User", false, "sess_test", agents)
	status := GetReleaseStatus(paths, rita, "", nil, false, "sess_test", agents)
	if status.Available || !status.RecentActivation {
		t.Fatalf("expected afterglow following resolution: %+v", status)
	}
	current := LoadInnerState(paths, rita.Name, false, "sess_test")
	if relation := current.Relations["User"]; relation.Mood["sexual_desire"] != 0 || relation.Mood["romance"] == 0 {
		t.Fatalf("resolution did not reset the drive and preserve the relationship: %+v", relation)
	}
	if err := os.Remove(filepath.Join(paths.TeamDir(), "affect", rita.Name+".json")); err != nil {
		t.Fatal(err)
	}
	if status := GetReleaseStatus(paths, rita, "", nil, false, "sess_test", agents); status.Available || status.RecentActivation {
		t.Fatal("deleting the override did not hide the resolution state")
	}
}

func TestCachedSchemaIsIndependent(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	initial := LoadAffectSchema(true)
	copy := LoadAffectSchema(false)
	copy.Axes[0].ID = "modified"
	if LoadAffectSchema(false).Axes[0].ID != initial.Axes[0].ID {
		t.Fatal("cached axis mutated")
	}
}
