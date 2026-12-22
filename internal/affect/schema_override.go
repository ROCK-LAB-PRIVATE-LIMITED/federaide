package affect

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/rock-lab/fedlite/internal/config"
)

const affectSchemaVersion = 7

func supplementalAxis(id string) bool {
	return id == "romance" || id == "sexual_desire"
}

func removeSupplementalAxes(schema *AffectSchema) {
	schema.Axes = slices.DeleteFunc(schema.Axes, func(axis AxisDef) bool {
		return supplementalAxis(axis.ID)
	})
	for source, links := range schema.GradientLinks {
		if supplementalAxis(source) {
			delete(schema.GradientLinks, source)
			continue
		}
		for target := range links {
			if supplementalAxis(target) {
				delete(links, target)
			}
		}
	}
}

// LoadAgentAffectSchema extends the base schema with axes from the agent's team.
func LoadAgentAffectSchema(paths *config.Paths, agentName string) AffectSchema {
	schema := LoadAffectSchema(false)
	if paths == nil || agentName == "" || strings.ContainsAny(agentName, "/\\:\x00") {
		return schema
	}
	raw, err := os.ReadFile(filepath.Join(paths.TeamDir(), "affect", agentName+".json"))
	if err != nil {
		return schema
	}

	var override struct {
		Axes []AxisDef `json:"axes"`
	}
	if json.Unmarshal(raw, &override) != nil {
		return schema
	}
	axes := make(map[string]AxisDef, 2)
	for _, axis := range override.Axes {
		if !supplementalAxis(axis.ID) || axis.LayerGroup != "relational" {
			continue
		}
		if axis.Label == "" && axis.ID == "sexual_desire" {
			axis.Label = "Desire"
		}
		if axis.MoodBiasGain == 0 {
			axis.MoodBiasGain = 0.28
		}
		axes[axis.ID] = normalizeAxis(axis)
	}
	if len(axes) == 0 {
		return schema
	}

	schema = copySchema(schema)
	for _, id := range []string{"romance", "sexual_desire"} {
		if axis, ok := axes[id]; ok {
			schema.Axes = append(schema.Axes, axis)
		}
	}
	links := map[string]map[string]float64{
		"adoration":     {"romance": 0.12},
		"excitement":    {"sexual_desire": 0.08},
		"romance":       {"adoration": 0.18, "joy": 0.10, "sexual_desire": 0.14},
		"sexual_desire": {"excitement": 0.14, "romance": 0.14},
	}
	for source, targets := range links {
		if _, ok := axes[source]; supplementalAxis(source) && !ok {
			continue
		}
		for target, weight := range targets {
			if _, ok := axes[target]; supplementalAxis(target) && !ok {
				continue
			}
			if schema.GradientLinks[source] == nil {
				schema.GradientLinks[source] = make(map[string]float64)
			}
			schema.GradientLinks[source][target] = weight
		}
	}
	return schema
}

func hasReleaseAxes(schema AffectSchema) bool {
	romance, desire := false, false
	for _, axis := range schema.Axes {
		if axis.LayerGroup == "relational" {
			romance = romance || axis.ID == "romance"
			desire = desire || axis.ID == "sexual_desire"
		}
	}
	return romance && desire
}
