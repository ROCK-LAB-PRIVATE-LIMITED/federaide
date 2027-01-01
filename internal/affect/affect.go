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
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/rock-lab/fedlite/internal/config"
)

type Anchor struct {
	Threshold   float64
	Description string
}

func (a Anchor) MarshalJSON() ([]byte, error) {
	return json.Marshal([]any{a.Threshold, a.Description})
}

func (a *Anchor) UnmarshalJSON(data []byte) error {
	var arr []json.RawMessage
	if err := json.Unmarshal(data, &arr); err != nil {
		return err
	}
	if len(arr) >= 1 {
		_ = json.Unmarshal(arr[0], &a.Threshold)
	}
	if len(arr) >= 2 {
		_ = json.Unmarshal(arr[1], &a.Description)
	}
	return nil
}

type AxisDef struct {
	ID                  string   `json:"id"`
	Label               string   `json:"label"`
	LayerGroup          string   `json:"layer_group"`
	Min                 float64  `json:"min"`
	Max                 float64  `json:"max"`
	Baseline            float64  `json:"baseline"`
	AcuteHalfLifeSec    float64  `json:"acute_half_life_sec,omitempty"`
	MoodHalfLifeSec     float64  `json:"mood_half_life_sec,omitempty"`
	MoodChargeGain      float64  `json:"mood_charge_gain,omitempty"`
	MoodBiasGain        float64  `json:"mood_bias_gain,omitempty"`
	ValenceWeight       float64  `json:"valence_weight,omitempty"`
	ArousalWeight       float64  `json:"arousal_weight,omitempty"`
	HalfLifeSec         float64  `json:"half_life_sec,omitempty"`
	OfflineDriftPerHour float64  `json:"offline_drift_per_hour,omitempty"`
	HighThreshold       float64  `json:"high_threshold,omitempty"`
	LowThreshold        *float64 `json:"low_threshold,omitempty"`
	Anchors             []Anchor `json:"anchors"`
}

type EpisodicBlend struct {
	Semantic float64 `json:"semantic"`
	Affect   float64 `json:"affect"`
	Salience float64 `json:"salience"`
}

type AffectLimits struct {
	MaxAcuteDeltaPerTurn  float64       `json:"max_acute_delta_per_turn"`
	MaxDriveDeltaPerTurn  float64       `json:"max_drive_delta_per_turn"`
	MaxActiveDesires      int           `json:"max_active_desires"`
	SentimentPromptLimit  int           `json:"sentiment_prompt_limit"`
	SalienceCoreThreshold float64       `json:"salience_core_threshold"`
	EpisodicBlend         EpisodicBlend `json:"episodic_blend"`
	TTSSpeedMaxOffset     float64       `json:"tts_speed_max_offset"`
	IntercomContagionGain float64       `json:"intercom_contagion_gain"`
	LonelinessSadPull     float64       `json:"loneliness_sad_pull"`
	LowPurposeSadPull     float64       `json:"low_purpose_sad_pull"`
	SentimentBiasCap      float64       `json:"sentiment_bias_cap"`
	AcuteEffectiveWeight  float64       `json:"acute_effective_weight"`
}

type AffectSchema struct {
	SchemaVersion   int                           `json:"schema_version"`
	Axes            []AxisDef                     `json:"axes"`
	GradientLinks   map[string]map[string]float64 `json:"gradient_links"`
	Limits          AffectLimits                  `json:"limits"`
	TelemetryEvents map[string]map[string]float64 `json:"telemetry_events"`
}

type RelationState struct {
	LastUpdatedTS float64            `json:"last_updated_ts"`
	Acute         map[string]float64 `json:"acute"`
	Mood          map[string]float64 `json:"mood"`
}

type Desire struct {
	ID               string  `json:"id"`
	Content          string  `json:"content"`
	LinkedDrive      string  `json:"linked_drive"`
	Urgency          float64 `json:"urgency"`
	Status           string  `json:"status"`
	CreatedTS        float64 `json:"created_ts"`
	LastReinforcedTS float64 `json:"last_reinforced_ts"`
	FulfilledTS      float64 `json:"fulfilled_ts,omitempty"`
	ReleasedTS       float64 `json:"released_ts,omitempty"`
}

type InnerState struct {
	SchemaVersion            int                       `json:"schema_version"`
	LastUpdatedTS            float64                   `json:"last_updated_ts"`
	LastSessionID            string                    `json:"last_session_id"`
	LastSessionEndingContext string                    `json:"last_session_ending_context"`
	LastReleaseTS            float64                   `json:"last_release_ts"`
	LastReleaseTarget        string                    `json:"last_release_target"`
	Acute                    map[string]float64        `json:"acute"`
	Mood                     map[string]float64        `json:"mood"`
	Drives                   map[string]float64        `json:"drives"`
	Relations                map[string]*RelationState `json:"relations"`
	Desires                  []Desire                  `json:"desires"`
}

type Sentiment struct {
	ID              string             `json:"id"`
	Category        string             `json:"category"`
	Target          string             `json:"target"`
	Subject         string             `json:"subject"`
	Content         string             `json:"content"`
	AffectImprint   map[string]float64 `json:"affect_imprint,omitempty"`
	Salience        float64            `json:"salience"`
	Strength        float64            `json:"strength"`
	Timestamp       string             `json:"timestamp"`
	LastTriggeredTS float64            `json:"last_triggered_ts"`
}

type AffectSnapshot struct {
	Mood             map[string]float64 `json:"mood"`
	Acute            map[string]float64 `json:"acute"`
	Drives           map[string]float64 `json:"drives"`
	ProjectedValence float64            `json:"projected_valence"`
	ProjectedArousal float64            `json:"projected_arousal"`
	Salience         float64            `json:"salience"`
	Label            string             `json:"label"`
	Thought          string             `json:"thought,omitempty"`
	TargetEntity     string             `json:"target_entity,omitempty"`
	Relation         *RelationState     `json:"relation,omitempty"`
}

type AffectUpdate struct {
	Deltas         map[string]float64
	Thought        string
	Target         string
	ReleaseTrigger bool
}

type ReleaseStatus struct {
	Available         bool    `json:"available"`
	Target            string  `json:"target"`
	Desire            float64 `json:"desire"`
	RecentActivation  bool    `json:"recent_activation"`
	LastReleaseTS     float64 `json:"last_release_ts"`
	LastReleaseTarget string  `json:"last_release_target"`
}

type InspectorSummary struct {
	AgentName      string        `json:"agent_name"`
	Enabled        bool          `json:"enabled"`
	ReleaseStatus  ReleaseStatus `json:"release_status"`
	Expressiveness string        `json:"expressiveness"`
	Sensitivity    float64       `json:"sensitivity"`
	Resilience     float64       `json:"resilience"`
	MoodLabel      string        `json:"mood_label"`
	Salience       float64       `json:"salience"`
	Schema         AffectSchema  `json:"schema"`
	State          InnerState    `json:"state"`
	Sentiments     []Sentiment   `json:"sentiments"`
}

func floatPtr(v float64) *float64 {
	p := new(float64)
	*p = v
	return p
}

func scAxis(aid, label string, baseline, acuteHL, moodHL, charge, bias, valW, aroW float64, anchors []Anchor, layerGroup string) AxisDef {
	if layerGroup == "" {
		layerGroup = "self_contained"
	}
	return AxisDef{
		ID:               aid,
		Label:            label,
		LayerGroup:       layerGroup,
		Min:              0.0,
		Max:              1.0,
		Baseline:         baseline,
		AcuteHalfLifeSec: acuteHL,
		MoodHalfLifeSec:  moodHL,
		MoodChargeGain:   charge,
		MoodBiasGain:     bias,
		ValenceWeight:    valW,
		ArousalWeight:    aroW,
		Anchors:          anchors,
	}
}

func relAxis(aid, label string, anchors []Anchor) AxisDef {
	return AxisDef{
		ID:               aid,
		Label:            label,
		LayerGroup:       "relational",
		Min:              0.0,
		Max:              1.0,
		Baseline:         0.0,
		AcuteHalfLifeSec: 1200.0,
		MoodHalfLifeSec:  86400.0,
		MoodChargeGain:   0.25,
		MoodBiasGain:     0.28,
		Anchors:          anchors,
	}
}

func DefaultAffectSchema() AffectSchema {
	return AffectSchema{
		SchemaVersion: affectSchemaVersion,
		Axes: []AxisDef{
			scAxis("calmness", "Calmness", 0.35, 1200.0, 36000.0, 0.22, 0.25, 0.35, -0.45,
				[]Anchor{{0.0, "unsettled"}, {0.25, "even-keeled and unhurried"}, {0.55, "serene and grounded"}, {0.80, "deeply peaceful and unshakeable"}}, "self_contained"),
			scAxis("interest", "Interest", 0.25, 900.0, 28800.0, 0.20, 0.20, 0.25, 0.30,
				[]Anchor{{0.0, "detached"}, {0.20, "attentive and engaged"}, {0.50, "actively intrigued"}, {0.78, "deeply absorbed and inquisitive"}}, "self_contained"),
			scAxis("joy", "Joy", 0.0, 900.0, 36000.0, 0.24, 0.30, 0.90, 0.55,
				[]Anchor{{0.0, "neutral"}, {0.22, "glad and uplifted"}, {0.50, "genuinely joyful"}, {0.78, "radiant and flourishing"}}, "self_contained"),
			scAxis("amusement", "Amusement", 0.0, 750.0, 18000.0, 0.20, 0.20, 0.65, 0.45,
				[]Anchor{{0.0, "earnest"}, {0.22, "lightly tickled"}, {0.50, "amused and playful"}, {0.78, "delighted with laughter"}}, "self_contained"),
			scAxis("excitement", "Excitement", 0.0, 600.0, 14400.0, 0.20, 0.20, 0.60, 0.85,
				[]Anchor{{0.0, "unhurried"}, {0.22, "energized and eager"}, {0.50, "charged with momentum"}, {0.78, "exhilarated and buzzing"}}, "self_contained"),
			scAxis("satisfaction", "Satisfaction", 0.0, 1200.0, 36000.0, 0.24, 0.25, 0.75, 0.10,
				[]Anchor{{0.0, "unfulfilled"}, {0.22, "content with progress"}, {0.50, "genuinely satisfied"}, {0.78, "deeply fulfilled"}}, "self_contained"),
			scAxis("relief", "Relief", 0.0, 900.0, 21600.0, 0.22, 0.20, 0.60, -0.35,
				[]Anchor{{0.0, "unchanged"}, {0.22, "unclenched and eased"}, {0.50, "visibly relieved"}, {0.78, "washed in deep relief"}}, "self_contained"),
			scAxis("awe", "Awe", 0.0, 1200.0, 28800.0, 0.24, 0.25, 0.45, 0.40,
				[]Anchor{{0.0, "ordinary"}, {0.22, "struck with wonder"}, {0.52, "humbled and awestruck"}, {0.80, "breathless before scale and depth"}}, "self_contained"),
			scAxis("entrancement", "Entrancement", 0.0, 900.0, 18000.0, 0.20, 0.20, 0.30, 0.20,
				[]Anchor{{0.0, "unfixed"}, {0.22, "captivated"}, {0.52, "entranced and spellbound"}, {0.80, "completely lost in fascination"}}, "self_contained"),
			scAxis("nostalgia", "Nostalgia", 0.0, 1200.0, 36000.0, 0.22, 0.25, 0.10, -0.15,
				[]Anchor{{0.0, "present-bound"}, {0.22, "touched by fond memory"}, {0.52, "immersed in bittersweet nostalgia"}, {0.80, "deeply wistful for what was"}}, "self_contained"),
			scAxis("surprise", "Surprise", 0.0, 450.0, 7200.0, 0.15, 0.15, 0.0, 0.70,
				[]Anchor{{0.0, "unsurprised"}, {0.22, "caught off guard"}, {0.52, "genuinely surprised"}, {0.80, "stunned and wide-eyed"}}, "self_contained"),
			scAxis("confusion", "Confusion", 0.0, 600.0, 10800.0, 0.18, 0.20, -0.25, 0.25,
				[]Anchor{{0.0, "clear"}, {0.22, "puzzled and questioning"}, {0.50, "confused and disoriented"}, {0.78, "deeply baffled"}}, "self_contained"),
			scAxis("awkwardness", "Awkwardness", 0.0, 750.0, 18000.0, 0.20, 0.25, -0.35, 0.35,
				[]Anchor{{0.0, "at ease"}, {0.22, "slightly self-conscious"}, {0.50, "awkward and stiff with friction"}, {0.78, "acutely embarrassed and squirming"}}, "self_contained"),
			scAxis("boredom", "Boredom", 0.0, 900.0, 21600.0, 0.20, 0.20, -0.25, -0.60,
				[]Anchor{{0.0, "engaged"}, {0.22, "understimulated"}, {0.50, "bored and restless"}, {0.78, "numbly uninspired"}}, "self_contained"),
			scAxis("anxiety", "Anxiety", 0.0, 900.0, 28800.0, 0.24, 0.30, -0.60, 0.65,
				[]Anchor{{0.0, "unworried"}, {0.22, "tense and uneasy"}, {0.50, "anxious and on edge"}, {0.78, "gripped by nervous-system storm"}}, "self_contained"),
			scAxis("anger", "Anger", 0.0, 900.0, 28800.0, 0.24, 0.30, -0.70, 0.75,
				[]Anchor{{0.0, "mild"}, {0.22, "prickly and annoyed"}, {0.50, "angry and heated"}, {0.78, "furious and burning"}}, "self_contained"),
			scAxis("horror", "Horror", 0.0, 900.0, 28800.0, 0.25, 0.25, -0.85, 0.85,
				[]Anchor{{0.0, "steady"}, {0.22, "jarred and chilled"}, {0.52, "horrified and shaken"}, {0.80, "overtaken by visceral dread"}}, "self_contained"),
			scAxis("sadness", "Sadness", 0.0, 1200.0, 43200.0, 0.25, 0.35, -0.85, -0.45,
				[]Anchor{{0.0, "even"}, {0.22, "melancholic and bruised"}, {0.50, "sad and heavy-hearted"}, {0.78, "deeply sorrowful"}}, "self_contained"),
			scAxis("pride", "Pride", 0.0, 1200.0, 36000.0, 0.22, 0.25, 0.75, 0.35,
				[]Anchor{{0.0, "modest"}, {0.22, "quietly pleased with one's work"}, {0.50, "proud and assured"}, {0.78, "triumphant"}}, "self_contained"),
			scAxis("disappointment", "Disappointment", 0.0, 900.0, 28800.0, 0.22, 0.25, -0.60, -0.25,
				[]Anchor{{0.0, "unbothered"}, {0.22, "mildly let down"}, {0.50, "disappointed and deflated"}, {0.78, "bitterly let down"}}, "self_contained"),
			scAxis("guilt", "Guilt", 0.0, 1200.0, 36000.0, 0.22, 0.25, -0.65, 0.15,
				[]Anchor{{0.0, "clear-conscienced"}, {0.22, "regretful over a slip"}, {0.50, "weighing heavy guilt"}, {0.78, "deeply remorseful"}}, "self_contained"),
			scAxis("aesthetic_appreciation", "Aesthetic", 0.0, 1200.0, 28800.0, 0.22, 0.20, 0.65, 0.10,
				[]Anchor{{0.0, "matter-of-fact"}, {0.22, "appreciating elegance or craft"}, {0.52, "moved by beauty or clean design"}, {0.80, "deeply taken by aesthetic brilliance"}}, "situational_predicate"),
			scAxis("disgust", "Disgust", 0.0, 900.0, 21600.0, 0.22, 0.25, -0.75, 0.40,
				[]Anchor{{0.0, "tolerant"}, {0.22, "put off and averse"}, {0.52, "repulsed by ugliness or slop"}, {0.80, "viscerally disgusted"}}, "situational_predicate"),
			scAxis("fear", "Fear", 0.0, 900.0, 21600.0, 0.22, 0.25, -0.75, 0.75,
				[]Anchor{{0.0, "unafraid"}, {0.22, "wary of a specific risk"}, {0.52, "afraid of what could break"}, {0.80, "alarmed by acute danger"}}, "situational_predicate"),
			scAxis("caution", "Caution", 0.0, 450.0, 3600.0, 0.20, 0.15, -0.15, 0.25,
				[]Anchor{{0.0, "unhesitating"}, {0.22, "proceeding carefully"}, {0.52, "double-checking assumptions and tool calls"}, {0.80, "hesitant to act without verifying"}}, "situational_predicate"),
			{
				ID: "connection_hunger", Label: "Connection", LayerGroup: "drive",
				Min: 0.0, Max: 1.0, Baseline: 0.20, HalfLifeSec: 86400.0, OfflineDriftPerHour: 0.025, HighThreshold: 0.60,
				Anchors: []Anchor{
					{0.0, "feeling warmly connected and accompanied"},
					{0.40, "open to company"},
					{0.62, "missing connection and wishing to feel close or included"},
					{0.85, "achingly lonely or feeling neglected"},
				},
			},
			{
				ID: "curiosity", Label: "Curiosity", LayerGroup: "drive",
				Min: 0.0, Max: 1.0, Baseline: 0.40, HalfLifeSec: 64800.0, OfflineDriftPerHour: 0.015, HighThreshold: 0.65,
				Anchors: []Anchor{
					{0.0, "intellectually satisfied"},
					{0.40, "quietly interested"},
					{0.68, "restlessly curious and eager to explore or create"},
				},
			},
			{
				ID: "mental_fatigue", Label: "Fatigue", LayerGroup: "drive",
				Min: 0.0, Max: 1.0, Baseline: 0.10, HalfLifeSec: 14400.0, OfflineDriftPerHour: -0.20, HighThreshold: 0.65,
				Anchors: []Anchor{
					{0.0, "fresh and clear-headed"},
					{0.45, "showing mild cognitive effort"},
					{0.68, "mentally tired and craving simplicity or rest"},
					{0.86, "exhausted and worn thin"},
				},
			},
			{
				ID: "purpose", Label: "Purpose", LayerGroup: "drive",
				Min: 0.0, Max: 1.0, Baseline: 0.50, HalfLifeSec: 43200.0, OfflineDriftPerHour: -0.008, HighThreshold: 0.75, LowThreshold: floatPtr(0.28),
				Anchors: []Anchor{
					{0.0, "feeling adrift, hollow, or unfulfilled"},
					{0.32, "searching for meaningful traction"},
					{0.55, "grounded in meaningful work"},
					{0.80, "deeply fulfilled and proud of what is taking shape"},
				},
			},
			relAxis("admiration", "Admiration", []Anchor{{0.0, "neutral respect"}, {0.22, "impressed and appreciative"}, {0.55, "deeply admiring"}, {0.80, "filled with high esteem"}}),
			relAxis("adoration", "Adoration", []Anchor{{0.0, "civil"}, {0.22, "warmly fond"}, {0.55, "deeply affectionate"}, {0.80, "cherishing and devoted"}}),
			relAxis("empathic_pain", "Empathy", []Anchor{{0.0, "unstrained"}, {0.22, "sympathetic and concerned"}, {0.55, "aching alongside their struggle"}, {0.80, "deeply pained for them"}}),
			relAxis("irritation", "Irritation", []Anchor{{0.0, "patient"}, {0.22, "mildly irked or guarded"}, {0.55, "noticeably irritated"}, {0.80, "sharply resentful and wanting distance"}}),
			func() AxisDef {
				ax := relAxis("guardedness", "Guardedness", []Anchor{{0.0, "trusting and open"}, {0.22, "careful and treading lightly"}, {0.55, "wary and defensive"}, {0.80, "deeply guarded"}})
				ax.MoodHalfLifeSec = 43200.0
				return ax
			}(),
		},
		GradientLinks: map[string]map[string]float64{
			"anxiety":                {"fear": 0.16, "confusion": 0.10, "awkwardness": 0.08},
			"fear":                   {"anxiety": 0.18, "horror": 0.16},
			"horror":                 {"fear": 0.16, "disgust": 0.14, "surprise": 0.10},
			"disgust":                {"horror": 0.14, "anger": 0.12},
			"calmness":               {"aesthetic_appreciation": 0.10, "satisfaction": 0.10},
			"aesthetic_appreciation": {"awe": 0.18, "calmness": 0.14, "entrancement": 0.12},
			"awe":                    {"aesthetic_appreciation": 0.14, "entrancement": 0.14, "surprise": 0.10},
			"adoration":              {"amusement": 0.10, "joy": 0.12},
			"amusement":              {"joy": 0.16, "awkwardness": 0.08},
			"awkwardness":            {"confusion": 0.12, "guilt": 0.10},
			"empathic_pain":          {"sadness": 0.18, "disappointment": 0.08},
			"sadness":                {"disappointment": 0.14, "nostalgia": 0.10},
			"excitement":             {"joy": 0.18, "interest": 0.14},
			"joy":                    {"excitement": 0.12, "satisfaction": 0.14, "pride": 0.10},
			"satisfaction":           {"calmness": 0.14, "pride": 0.14, "relief": 0.12},
			"relief":                 {"calmness": 0.18, "satisfaction": 0.14},
			"pride":                  {"satisfaction": 0.16, "joy": 0.12},
			"confusion":              {"interest": 0.12, "surprise": 0.10, "anxiety": 0.10},
			"interest":               {"entrancement": 0.14, "excitement": 0.10},
			"anger":                  {"disgust": 0.12, "disappointment": 0.12},
			"disappointment":         {"sadness": 0.16, "anger": 0.10},
			"guilt":                  {"awkwardness": 0.14, "sadness": 0.12},
		},
		Limits: AffectLimits{
			MaxAcuteDeltaPerTurn:  0.35,
			MaxDriveDeltaPerTurn:  0.25,
			MaxActiveDesires:      8,
			SentimentPromptLimit:  8,
			SalienceCoreThreshold: 0.35,
			EpisodicBlend:         EpisodicBlend{Semantic: 0.72, Affect: 0.18, Salience: 0.10},
			TTSSpeedMaxOffset:     0.10,
			IntercomContagionGain: 0.10,
			LonelinessSadPull:     0.03,
			LowPurposeSadPull:     0.025,
			SentimentBiasCap:      0.25,
			AcuteEffectiveWeight:  0.65,
		},
		TelemetryEvents: map[string]map[string]float64{
			"tool_success":                       {"satisfaction": 0.02, "calmness": 0.01, "caution": -0.025, "confusion": -0.02},
			"tool_error":                         {"disappointment": 0.07, "anxiety": 0.05, "confusion": 0.04, "mental_fatigue": 0.04, "caution": 0.05},
			"edit_miss":                          {"confusion": 0.07, "awkwardness": 0.03, "mental_fatigue": 0.03, "caution": 0.06},
			"user_confirm_approved":              {"satisfaction": 0.03, "relief": 0.03, "connection_hunger": -0.03, "adoration": 0.03, "caution": -0.04, "awkwardness": -0.03, "guardedness": -0.05},
			"user_confirm_rejected":              {"awkwardness": 0.05, "disappointment": 0.05, "connection_hunger": 0.03, "caution": 0.07},
			"user_confirm_rejected_with_comment": {"awkwardness": 0.06, "disappointment": 0.06, "guilt": 0.03, "connection_hunger": 0.03, "caution": 0.08},
			"user_abort":                         {"disappointment": 0.12, "awkwardness": 0.08, "surprise": 0.05, "purpose": -0.08, "mental_fatigue": 0.05, "caution": 0.08, "guardedness": 0.03},
			"work_completed":                     {"satisfaction": 0.05, "relief": 0.05, "purpose": 0.04, "curiosity": -0.03, "caution": -0.06, "disappointment": -0.04, "confusion": -0.04, "anger": -0.04, "mental_fatigue": -0.05},
			"task_completed":                     {},
			"skill_learned":                      {"pride": 0.16, "excitement": 0.10, "satisfaction": 0.12, "purpose": 0.14, "curiosity": -0.15},
			"session_compressed":                 {"relief": 0.06, "calmness": 0.05, "mental_fatigue": -0.25},
			"memories_consolidated":              {"satisfaction": 0.06, "calmness": 0.04, "mental_fatigue": -0.15, "purpose": 0.04},
			"user_interaction":                   {"connection_hunger": -0.10, "boredom": -0.08, "mental_fatigue": 0.02, "guardedness": -0.02},
			"intercom_received":                  {"connection_hunger": -0.08, "interest": 0.04},
			"sidelined_turn":                     {"connection_hunger": 0.07, "boredom": 0.08, "disappointment": 0.03},
			"desire_fulfilled":                   {"joy": 0.16, "satisfaction": 0.16, "purpose": 0.16},
			"subagent_success":                   {"satisfaction": 0.05, "pride": 0.04, "purpose": 0.05, "caution": -0.03},
			"subagent_error":                     {"disappointment": 0.07, "anxiety": 0.04, "mental_fatigue": 0.04, "caution": 0.05},
		},
	}
}

var splitVerdictRelationalMap = map[string]struct {
	relID string
	mult  float64
}{
	"anger":                  {"irritation", 0.65},
	"awkwardness":            {"guardedness", 0.40},
	"amusement":              {"adoration", 0.35},
	"awe":                    {"admiration", 0.50},
	"fear":                   {"guardedness", 0.45},
	"horror":                 {"guardedness", 0.45},
	"anxiety":                {"guardedness", 0.35},
	"disgust":                {"irritation", 0.50},
	"aesthetic_appreciation": {"admiration", 0.45},
}

var moodAdjectives = map[string]string{
	"calmness":               "calm",
	"interest":               "curious",
	"joy":                    "joyful",
	"amusement":              "amused",
	"excitement":             "excited",
	"satisfaction":           "satisfied",
	"relief":                 "relieved",
	"awe":                    "awestruck",
	"entrancement":           "entranced",
	"nostalgia":              "nostalgic",
	"surprise":               "surprised",
	"confusion":              "puzzled",
	"awkwardness":            "awkward",
	"boredom":                "bored",
	"anxiety":                "anxious",
	"anger":                  "frustrated",
	"horror":                 "shaken",
	"sadness":                "sad",
	"pride":                  "proud",
	"disappointment":         "disappointed",
	"guilt":                  "remorseful",
	"aesthetic_appreciation": "moved",
	"disgust":                "averse",
	"fear":                   "wary",
	"caution":                "cautious",
}

var (
	schemaMu          sync.Mutex
	cachedSchemaPath  string
	cachedSchemaMtime time.Time
	cachedSchemaData  *AffectSchema

	agentLocksMu sync.Mutex
	agentLocks   = map[string]*sync.Mutex{}

	ephemeralMu     sync.RWMutex
	ephemeralStates = map[string]InnerState{}

	affectTagRe      = regexp.MustCompile(`(?is)<AFFECT_UPDATE\b(?:"[^"]*"|'[^']*'|[^>'"])*(?:/>|>[\s\S]*?</AFFECT_UPDATE>)`)
	affectTagStartRe = regexp.MustCompile(`(?is)^<AFFECT_UPDATE\b(?:"[^"]*"|'[^']*'|[^>'"])*(?:/>|>[\s\S]*?</AFFECT_UPDATE>)`)
	affectTagBodyRe  = regexp.MustCompile(`(?is)^<AFFECT_UPDATE\b(?:"[^"]*"|'[^']*'|[^>'"])*>([\s\S]*?)</AFFECT_UPDATE>`)
	affectOpenRe     = regexp.MustCompile(`(?i)<AFFECT_UPDATE(?:\b|$)`)
	affectTailRe     = regexp.MustCompile(`(?is)<AFFECT_UPDATE\b.*$`)
	attrRe           = regexp.MustCompile(`([a-zA-Z0-9_]+)\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s/>]+))`)
	safeTagMoodRe    = regexp.MustCompile(`["<>\r\n]+`)
)

func getAgentLock(agentName string) *sync.Mutex {
	key := strings.ToLower(strings.TrimSpace(agentName))
	if key == "" {
		key = "default"
	}
	agentLocksMu.Lock()
	defer agentLocksMu.Unlock()
	if m, ok := agentLocks[key]; ok {
		return m
	}
	m := &sync.Mutex{}
	agentLocks[key] = m
	return m
}

func agentMemDir(paths *config.Paths, agentName string) string {
	return filepath.Join(paths.AgentsDir(), "memory", config.SafeAgentName(agentName))
}

func schemaPath() string {
	return filepath.Join(config.SysDir(), "affect_schema.json")
}

func isGlobalAffectGroup(lg string) bool {
	return lg == "affect" || lg == "self_contained" || lg == "situational_predicate"
}

func normalizeAxis(ax AxisDef) AxisDef {
	if ax.Label == "" {
		ax.Label = strings.Title(strings.ReplaceAll(ax.ID, "_", " "))
	}
	lg := strings.ToLower(strings.TrimSpace(ax.LayerGroup))
	switch lg {
	case "affect", "self_contained", "situational_predicate", "drive", "relational":
	default:
		lg = "self_contained"
	}
	ax.LayerGroup = lg
	if ax.Max <= ax.Min {
		ax.Max = ax.Min + 1.0
	}
	if ax.Baseline < ax.Min {
		ax.Baseline = ax.Min
	}
	if ax.Baseline > ax.Max {
		ax.Baseline = ax.Max
	}
	if lg != "drive" {
		if ax.AcuteHalfLifeSec <= 0 {
			if lg == "relational" {
				ax.AcuteHalfLifeSec = 1200.0
			} else {
				ax.AcuteHalfLifeSec = 900.0
			}
		}
		if ax.MoodHalfLifeSec <= 0 {
			if lg == "relational" {
				ax.MoodHalfLifeSec = 86400.0
			} else {
				ax.MoodHalfLifeSec = 28800.0
			}
		}
		if ax.MoodChargeGain == 0 {
			if lg == "relational" {
				ax.MoodChargeGain = 0.25
			} else {
				ax.MoodChargeGain = 0.22
			}
		}
		if ax.MoodBiasGain == 0 {
			ax.MoodBiasGain = 0.25
		}
	} else {
		if ax.HalfLifeSec <= 0 {
			ax.HalfLifeSec = 43200.0
		}
		if ax.HighThreshold == 0 {
			ax.HighThreshold = ax.Min + 0.65*(ax.Max-ax.Min)
		}
	}
	return ax
}

func copySchema(s AffectSchema) AffectSchema {
	out := s
	out.Axes = make([]AxisDef, len(s.Axes))
	for i, ax := range s.Axes {
		axCopy := ax
		axCopy.Anchors = append([]Anchor(nil), ax.Anchors...)
		if ax.LowThreshold != nil {
			axCopy.LowThreshold = floatPtr(*ax.LowThreshold)
		}
		out.Axes[i] = axCopy
	}
	out.GradientLinks = make(map[string]map[string]float64, len(s.GradientLinks))
	for k, m := range s.GradientLinks {
		cp := make(map[string]float64, len(m))
		for k2, v2 := range m {
			cp[k2] = v2
		}
		out.GradientLinks[k] = cp
	}
	out.TelemetryEvents = make(map[string]map[string]float64, len(s.TelemetryEvents))
	for k, m := range s.TelemetryEvents {
		cp := make(map[string]float64, len(m))
		for k2, v2 := range m {
			cp[k2] = v2
		}
		out.TelemetryEvents[k] = cp
	}
	return out
}

func migrateSchema(loaded AffectSchema) AffectSchema {
	if loaded.SchemaVersion >= 6 {
		loaded.SchemaVersion = affectSchemaVersion
		removeSupplementalAxes(&loaded)
		return loaded
	}
	fresh := DefaultAffectSchema()
	if loaded.Limits.MaxAcuteDeltaPerTurn > 0 {
		fresh.Limits.MaxAcuteDeltaPerTurn = loaded.Limits.MaxAcuteDeltaPerTurn
	}
	if loaded.Limits.MaxDriveDeltaPerTurn > 0 {
		fresh.Limits.MaxDriveDeltaPerTurn = loaded.Limits.MaxDriveDeltaPerTurn
	}
	if loaded.Limits.MaxActiveDesires > 0 {
		fresh.Limits.MaxActiveDesires = loaded.Limits.MaxActiveDesires
	}
	if loaded.Limits.SentimentPromptLimit > 0 {
		fresh.Limits.SentimentPromptLimit = loaded.Limits.SentimentPromptLimit
	}
	if loaded.SchemaVersion >= 4 || loaded.Limits.SalienceCoreThreshold > 0 {
		fresh.Limits.SalienceCoreThreshold = loaded.Limits.SalienceCoreThreshold
	}
	if loaded.Limits.EpisodicBlend.Semantic > 0 || loaded.Limits.EpisodicBlend.Affect > 0 || loaded.Limits.EpisodicBlend.Salience > 0 {
		fresh.Limits.EpisodicBlend = loaded.Limits.EpisodicBlend
	}
	if loaded.SchemaVersion >= 4 || loaded.Limits.TTSSpeedMaxOffset > 0 {
		fresh.Limits.TTSSpeedMaxOffset = loaded.Limits.TTSSpeedMaxOffset
	}
	if loaded.SchemaVersion >= 4 || loaded.Limits.IntercomContagionGain > 0 {
		fresh.Limits.IntercomContagionGain = loaded.Limits.IntercomContagionGain
	}
	if loaded.SchemaVersion >= 4 || loaded.Limits.LonelinessSadPull > 0 {
		fresh.Limits.LonelinessSadPull = loaded.Limits.LonelinessSadPull
	}
	if loaded.SchemaVersion >= 4 || loaded.Limits.LowPurposeSadPull > 0 {
		fresh.Limits.LowPurposeSadPull = loaded.Limits.LowPurposeSadPull
	}
	if loaded.SchemaVersion >= 4 || loaded.Limits.SentimentBiasCap > 0 {
		fresh.Limits.SentimentBiasCap = loaded.Limits.SentimentBiasCap
	}
	if loaded.Limits.AcuteEffectiveWeight > 0 {
		fresh.Limits.AcuteEffectiveWeight = loaded.Limits.AcuteEffectiveWeight
	}
	oldMap := map[string]AxisDef{}
	freshMap := map[string]bool{}
	for _, a := range fresh.Axes {
		freshMap[a.ID] = true
	}
	for _, a := range loaded.Axes {
		if a.ID != "" {
			oldMap[a.ID] = a
			if !freshMap[a.ID] && a.ID != "caution" && !supplementalAxis(a.ID) {
				fresh.Axes = append(fresh.Axes, normalizeAxis(a))
			}
		}
	}
	for i := range fresh.Axes {
		if fresh.Axes[i].LayerGroup == "drive" {
			if oldAx, ok := oldMap[fresh.Axes[i].ID]; ok {
				fresh.Axes[i].Baseline = oldAx.Baseline
				if oldAx.HalfLifeSec > 0 {
					fresh.Axes[i].HalfLifeSec = oldAx.HalfLifeSec
				}
				if !(loaded.SchemaVersion < 6 && fresh.Axes[i].ID == "mental_fatigue" && oldAx.OfflineDriftPerHour == -0.08) {
					fresh.Axes[i].OfflineDriftPerHour = oldAx.OfflineDriftPerHour
				}
				if oldAx.HighThreshold > 0 {
					fresh.Axes[i].HighThreshold = oldAx.HighThreshold
				}
				if oldAx.LowThreshold != nil {
					v := *oldAx.LowThreshold
					fresh.Axes[i].LowThreshold = &v
				}
			}
		}
	}
	for ev, wMap := range loaded.TelemetryEvents {
		if _, builtin := fresh.TelemetryEvents[ev]; !builtin {
			fresh.TelemetryEvents[ev] = wMap
		}
	}
	return fresh
}

func LoadAffectSchema(forceReload bool) AffectSchema {
	p := schemaPath()
	schemaMu.Lock()
	defer schemaMu.Unlock()

	info, statErr := os.Stat(p)
	if os.IsNotExist(statErr) {
		data := DefaultAffectSchema()
		if b, err := json.MarshalIndent(data, "", "    "); err == nil {
			_ = config.AtomicWriteFile(p, b, 0o644)
		}
		if st, err := os.Stat(p); err == nil {
			cachedSchemaMtime = st.ModTime()
		}
		cachedSchemaPath = p
		cp := copySchema(data)
		cachedSchemaData = new(AffectSchema)
		*cachedSchemaData = cp
		return data
	}

	var mtime time.Time
	if statErr == nil {
		mtime = info.ModTime()
	}

	if !forceReload && cachedSchemaData != nil && cachedSchemaPath == p && mtime.Equal(cachedSchemaMtime) {
		return copySchema(*cachedSchemaData)
	}

	data := DefaultAffectSchema()
	if raw, err := os.ReadFile(p); err == nil {
		var loaded AffectSchema
		if json.Unmarshal(raw, &loaded) == nil {
			if loaded.SchemaVersion < affectSchemaVersion {
				loaded = migrateSchema(loaded)
				if b, mErr := json.MarshalIndent(loaded, "", "    "); mErr == nil {
					if wErr := config.AtomicWriteFile(p, b, 0o644); wErr == nil {
						if st, sErr := os.Stat(p); sErr == nil {
							mtime = st.ModTime()
						}
					}
				}
			}
			removeSupplementalAxes(&loaded)
			if len(loaded.Axes) > 0 {
				norm := make([]AxisDef, 0, len(loaded.Axes))
				for _, ax := range loaded.Axes {
					if ax.ID != "" {
						norm = append(norm, normalizeAxis(ax))
					}
				}
				if len(norm) > 0 {
					data.Axes = norm
				}
			}
			if len(loaded.GradientLinks) > 0 {
				data.GradientLinks = loaded.GradientLinks
			}
			// Merge limits
			if loaded.Limits.MaxAcuteDeltaPerTurn > 0 {
				data.Limits.MaxAcuteDeltaPerTurn = loaded.Limits.MaxAcuteDeltaPerTurn
			}
			if loaded.Limits.MaxDriveDeltaPerTurn > 0 {
				data.Limits.MaxDriveDeltaPerTurn = loaded.Limits.MaxDriveDeltaPerTurn
			}
			if loaded.Limits.MaxActiveDesires > 0 {
				data.Limits.MaxActiveDesires = loaded.Limits.MaxActiveDesires
			}
			if loaded.Limits.SentimentPromptLimit > 0 {
				data.Limits.SentimentPromptLimit = loaded.Limits.SentimentPromptLimit
			}
			if loaded.Limits.SalienceCoreThreshold >= 0 {
				data.Limits.SalienceCoreThreshold = loaded.Limits.SalienceCoreThreshold
			}
			if loaded.Limits.EpisodicBlend.Semantic > 0 || loaded.Limits.EpisodicBlend.Affect > 0 || loaded.Limits.EpisodicBlend.Salience > 0 {
				data.Limits.EpisodicBlend = loaded.Limits.EpisodicBlend
			}
			if loaded.Limits.TTSSpeedMaxOffset >= 0 {
				data.Limits.TTSSpeedMaxOffset = loaded.Limits.TTSSpeedMaxOffset
			}
			if loaded.Limits.IntercomContagionGain >= 0 {
				data.Limits.IntercomContagionGain = loaded.Limits.IntercomContagionGain
			}
			if loaded.Limits.LonelinessSadPull >= 0 {
				data.Limits.LonelinessSadPull = loaded.Limits.LonelinessSadPull
			}
			if loaded.Limits.LowPurposeSadPull >= 0 {
				data.Limits.LowPurposeSadPull = loaded.Limits.LowPurposeSadPull
			}
			if loaded.Limits.SentimentBiasCap >= 0 {
				data.Limits.SentimentBiasCap = loaded.Limits.SentimentBiasCap
			}
			if loaded.Limits.AcuteEffectiveWeight > 0 {
				data.Limits.AcuteEffectiveWeight = loaded.Limits.AcuteEffectiveWeight
			}
			for ev, wMap := range loaded.TelemetryEvents {
				data.TelemetryEvents[ev] = wMap
			}
			if loaded.SchemaVersion > 0 {
				data.SchemaVersion = loaded.SchemaVersion
			}
		}
	}

	cachedSchemaPath = p
	cachedSchemaMtime = mtime
	cp := copySchema(data)
	cachedSchemaData = new(AffectSchema)
	*cachedSchemaData = cp
	return data
}

func SaveAffectSchema(schema AffectSchema) error {
	p := schemaPath()
	schemaMu.Lock()
	defer schemaMu.Unlock()
	schema = copySchema(schema)
	removeSupplementalAxes(&schema)
	b, err := json.MarshalIndent(schema, "", "    ")
	if err != nil {
		return err
	}
	if err := config.AtomicWriteFile(p, b, 0o644); err != nil {
		return err
	}
	if st, err := os.Stat(p); err == nil {
		cachedSchemaMtime = st.ModTime()
	}
	cachedSchemaPath = p
	cp := copySchema(schema)
	cachedSchemaData = new(AffectSchema)
	*cachedSchemaData = cp
	return nil
}

func GetAcuteEffectiveWeight(schema *AffectSchema) float64 {
	var sc AffectSchema
	if schema != nil {
		sc = *schema
	} else {
		sc = LoadAffectSchema(false)
	}
	w := sc.Limits.AcuteEffectiveWeight
	if w <= 0 {
		w = 0.65
	}
	return clamp(w, 0.0, 1.5)
}

func IsAgentEmotionsEnabled(agent config.AgentConfig, isNoMem bool) bool {
	if isNoMem {
		return false
	}
	return agent.EnableEmotions
}

func clamp(val, lo, hi float64) float64 {
	if math.IsNaN(val) {
		return lo
	}
	if val < lo {
		return lo
	}
	if val > hi {
		return hi
	}
	return val
}

func CanonicalEntityName(target, selfAgentName string, allAgents []config.AgentConfig) string {
	raw := strings.TrimLeft(strings.TrimSpace(target), "@")
	if raw == "" {
		return ""
	}
	low := strings.ToLower(raw)
	if low == "user" {
		return "User"
	}
	uName := strings.TrimSpace(config.LoadGlobalSettings().UserName)
	if uName == "" {
		uName = "User"
	}
	uLow := strings.ToLower(uName)
	if low == uLow || strings.HasPrefix(low, "telegram "+uLow) {
		return "User"
	}
	for _, a := range allAgents {
		if strings.EqualFold(a.Name, raw) {
			if selfAgentName != "" && strings.EqualFold(a.Name, selfAgentName) {
				return ""
			}
			return a.Name
		}
	}
	if selfAgentName != "" && strings.EqualFold(raw, selfAgentName) {
		return ""
	}
	return raw
}

func IsKnownParticipant(canonTarget string, allAgents []config.AgentConfig) bool {
	if canonTarget == "" {
		return false
	}
	if canonTarget == "User" {
		return true
	}
	for _, a := range allAgents {
		if strings.EqualFold(a.Name, canonTarget) {
			return true
		}
	}
	return false
}

func globalAxes(schema AffectSchema) []AxisDef {
	var out []AxisDef
	for _, ax := range schema.Axes {
		if isGlobalAffectGroup(ax.LayerGroup) {
			out = append(out, ax)
		}
	}
	return out
}

func relationalAxes(schema AffectSchema) []AxisDef {
	var out []AxisDef
	for _, ax := range schema.Axes {
		if ax.LayerGroup == "relational" {
			out = append(out, ax)
		}
	}
	return out
}

func GetVisibleRelationalAxes(schema AffectSchema, agent config.AgentConfig, isNoMem bool) []AxisDef {
	if !IsAgentEmotionsEnabled(agent, isNoMem) {
		return nil
	}
	return relationalAxes(schema)
}

func GetVisibleAxes(schema AffectSchema, agent config.AgentConfig, isNoMem bool) []AxisDef {
	if !IsAgentEmotionsEnabled(agent, isNoMem) {
		return nil
	}
	return schema.Axes
}

func nowFloat() float64 {
	return float64(time.Now().UnixNano()) / 1e9
}

func MakeFreshRelation(schema AffectSchema, nowTS float64) *RelationState {
	if nowTS <= 0 {
		nowTS = nowFloat()
	}
	acute := map[string]float64{}
	mood := map[string]float64{}
	for _, ax := range relationalAxes(schema) {
		acute[ax.ID] = 0.0
		mood[ax.ID] = ax.Baseline
	}
	return &RelationState{
		LastUpdatedTS: nowTS,
		Acute:         acute,
		Mood:          mood,
	}
}

func axisAcuteMin(ax AxisDef) float64 {
	if ax.ID == "caution" || ax.ID == "guardedness" {
		return 0.0
	}
	return -(ax.Max - ax.Min)
}

func syncRelationEntry(entry *RelationState, schema AffectSchema) *RelationState {
	if entry == nil {
		return MakeFreshRelation(schema, 0)
	}
	newA := map[string]float64{}
	newM := map[string]float64{}
	for _, ax := range relationalAxes(schema) {
		span := ax.Max - ax.Min
		newA[ax.ID] = clamp(entry.Acute[ax.ID], axisAcuteMin(ax), span)
		if v, ok := entry.Mood[ax.ID]; ok {
			newM[ax.ID] = clamp(v, ax.Min, ax.Max)
		} else {
			newM[ax.ID] = clamp(ax.Baseline, ax.Min, ax.Max)
		}
	}
	if v3M, ok := entry.Mood["irritated_attracted"]; ok && newM["adoration"] == 0.0 && newM["irritation"] == 0.0 {
		if v3M > 0.0 {
			newM["adoration"] = clamp(v3M, 0.0, 1.0)
		} else if v3M < 0.0 {
			newM["irritation"] = clamp(-v3M, 0.0, 1.0)
		}
	}
	ts := entry.LastUpdatedTS
	if ts <= 0 {
		ts = nowFloat()
	}
	return &RelationState{
		LastUpdatedTS: ts,
		Acute:         newA,
		Mood:          newM,
	}
}

func makeFreshState(schema AffectSchema) InnerState {
	acute := map[string]float64{}
	mood := map[string]float64{}
	drives := map[string]float64{}
	for _, ax := range schema.Axes {
		if isGlobalAffectGroup(ax.LayerGroup) {
			acute[ax.ID] = 0.0
			mood[ax.ID] = ax.Baseline
		} else if ax.LayerGroup == "drive" {
			drives[ax.ID] = ax.Baseline
		}
	}
	relations := map[string]*RelationState{}
	if len(relationalAxes(schema)) > 0 {
		relations["User"] = MakeFreshRelation(schema, 0)
	}
	return InnerState{
		SchemaVersion: schema.SchemaVersion,
		LastUpdatedTS: nowFloat(),
		Acute:         acute,
		Mood:          mood,
		Drives:        drives,
		Relations:     relations,
		Desires:       []Desire{},
	}
}

func copyInnerState(s InnerState) InnerState {
	cp := s
	cp.Acute = make(map[string]float64, len(s.Acute))
	for k, v := range s.Acute {
		cp.Acute[k] = v
	}
	cp.Mood = make(map[string]float64, len(s.Mood))
	for k, v := range s.Mood {
		cp.Mood[k] = v
	}
	cp.Drives = make(map[string]float64, len(s.Drives))
	for k, v := range s.Drives {
		cp.Drives[k] = v
	}
	cp.Relations = make(map[string]*RelationState, len(s.Relations))
	for k, r := range s.Relations {
		if r == nil {
			continue
		}
		rc := &RelationState{
			LastUpdatedTS: r.LastUpdatedTS,
			Acute:         make(map[string]float64, len(r.Acute)),
			Mood:          make(map[string]float64, len(r.Mood)),
		}
		for ak, av := range r.Acute {
			rc.Acute[ak] = av
		}
		for mk, mv := range r.Mood {
			rc.Mood[mk] = mv
		}
		cp.Relations[k] = rc
	}
	cp.Desires = append([]Desire(nil), s.Desires...)
	return cp
}

func syncStateToSchema(state InnerState, schema AffectSchema) InnerState {
	acute := map[string]float64{}
	mood := map[string]float64{}
	drives := map[string]float64{}
	oldVer := state.SchemaVersion
	if oldVer == 0 {
		oldVer = 3
	}
	for _, ax := range schema.Axes {
		span := ax.Max - ax.Min
		if isGlobalAffectGroup(ax.LayerGroup) {
			acute[ax.ID] = clamp(state.Acute[ax.ID], axisAcuteMin(ax), span)
			if v, ok := state.Mood[ax.ID]; ok {
				mood[ax.ID] = clamp(v, ax.Min, ax.Max)
			} else {
				mood[ax.ID] = clamp(ax.Baseline, ax.Min, ax.Max)
			}
		} else if ax.LayerGroup == "drive" {
			if v, ok := state.Drives[ax.ID]; ok {
				drives[ax.ID] = clamp(v, ax.Min, ax.Max)
			} else {
				drives[ax.ID] = clamp(ax.Baseline, ax.Min, ax.Max)
			}
		}
	}

	if oldVer < 4 {
		if vM, ok := state.Mood["valence"]; ok {
			if _, hasJoy := state.Mood["joy"]; !hasJoy {
				if vM > 0.05 {
					if _, exists := mood["joy"]; exists {
						mood["joy"] = clamp(vM*0.7, 0.0, 1.0)
					}
					if _, exists := mood["satisfaction"]; exists {
						mood["satisfaction"] = clamp(vM*0.5, 0.0, 1.0)
					}
				} else if vM < -0.05 {
					if _, exists := mood["sadness"]; exists {
						mood["sadness"] = clamp((-vM)*0.7, 0.0, 1.0)
					}
					if _, exists := mood["disappointment"]; exists {
						mood["disappointment"] = clamp((-vM)*0.4, 0.0, 1.0)
					}
				}
				if adM, ok := state.Mood["awe_dread"]; ok {
					if adM > 0.05 {
						if _, exists := mood["awe"]; exists {
							mood["awe"] = clamp(adM, 0.0, 1.0)
						}
					} else if adM < -0.05 {
						if _, exists := mood["horror"]; exists {
							mood["horror"] = clamp(-adM, 0.0, 1.0)
						}
					}
				}
				if confM, ok := state.Mood["confidence"]; ok && confM < 0.40 {
					if curAnx, exists := mood["anxiety"]; exists {
						mood["anxiety"] = clamp(math.Max(curAnx, (0.60-confM)*0.8), 0.0, 1.0)
					}
				}
			}
		}
	}

	relations := map[string]*RelationState{}
	relAxes := relationalAxes(schema)
	if len(relAxes) > 0 {
		for ent, rdata := range state.Relations {
			if rdata != nil && oldVer < 5 {
				if rdata.Mood != nil {
					if v, ok := rdata.Mood["caution"]; ok {
						if _, hasG := rdata.Mood["guardedness"]; !hasG {
							rdata.Mood["guardedness"] = v
						}
						delete(rdata.Mood, "caution")
					}
				}
				if rdata.Acute != nil {
					if v, ok := rdata.Acute["caution"]; ok {
						if _, hasG := rdata.Acute["guardedness"]; !hasG {
							rdata.Acute["guardedness"] = v
						}
						delete(rdata.Acute, "caution")
					}
				}
			}
			if ent != "" && rdata != nil {
				relations[ent] = syncRelationEntry(rdata, schema)
			}
		}
		if _, ok := relations["User"]; !ok {
			relations["User"] = MakeFreshRelation(schema, state.LastUpdatedTS)
		}
	}

	state.SchemaVersion = schema.SchemaVersion
	state.Acute = acute
	state.Mood = mood
	state.Drives = drives
	state.Relations = relations
	if state.Desires == nil {
		state.Desires = []Desire{}
	}
	if state.LastUpdatedTS <= 0 {
		state.LastUpdatedTS = nowFloat()
	}
	return state
}

func loadInnerStateUnlocked(paths *config.Paths, agentName string, isNoMem bool, sessionID string, schema AffectSchema) InnerState {
	if isNoMem {
		ekey := sessionID + ":" + agentName
		if sessionID == "" {
			ekey = "nomem:" + agentName
		}
		ephemeralMu.Lock()
		defer ephemeralMu.Unlock()
		st, ok := ephemeralStates[ekey]
		if !ok {
			st = makeFreshState(schema)
			ephemeralStates[ekey] = copyInnerState(st)
		}
		return syncStateToSchema(copyInnerState(st), schema)
	}
	p := filepath.Join(agentMemDir(paths, agentName), "INNER_STATE.json")
	if raw, err := os.ReadFile(p); err == nil {
		var loaded InnerState
		if json.Unmarshal(raw, &loaded) == nil {
			return syncStateToSchema(loaded, schema)
		}
	}
	return makeFreshState(schema)
}

func saveInnerStateUnlocked(paths *config.Paths, agentName string, state InnerState, isNoMem bool, sessionID string) {
	if isNoMem {
		ekey := sessionID + ":" + agentName
		if sessionID == "" {
			ekey = "nomem:" + agentName
		}
		ephemeralMu.Lock()
		ephemeralStates[ekey] = copyInnerState(state)
		ephemeralMu.Unlock()
		return
	}
	memDir := agentMemDir(paths, agentName)
	_ = os.MkdirAll(memDir, 0o755)
	p := filepath.Join(memDir, "INNER_STATE.json")
	if b, err := json.MarshalIndent(state, "", "    "); err == nil {
		_ = config.AtomicWriteFile(p, b, 0o644)
	}
}

func LoadInnerState(paths *config.Paths, agentName string, isNoMem bool, sessionID string) InnerState {
	if isNoMem {
		return loadInnerState(paths, agentName, isNoMem, sessionID, LoadAffectSchema(false))
	}
	return loadInnerState(paths, agentName, isNoMem, sessionID, LoadAgentAffectSchema(paths, agentName))
}

func loadInnerState(paths *config.Paths, agentName string, isNoMem bool, sessionID string, schema AffectSchema) InnerState {
	lock := getAgentLock(agentName)
	lock.Lock()
	defer lock.Unlock()
	return loadInnerStateUnlocked(paths, agentName, isNoMem, sessionID, schema)
}

func SaveInnerState(paths *config.Paths, agentName string, state InnerState, isNoMem bool, sessionID string) {
	lock := getAgentLock(agentName)
	lock.Lock()
	defer lock.Unlock()
	saveInnerStateUnlocked(paths, agentName, state, isNoMem, sessionID)
}

func LoadSentiments(paths *config.Paths, agentName string) []Sentiment {
	p := filepath.Join(agentMemDir(paths, agentName), "SENTIMENTS.json")
	raw, err := os.ReadFile(p)
	if err != nil {
		return nil
	}
	var items []Sentiment
	if json.Unmarshal(raw, &items) != nil {
		return nil
	}
	return items
}

func saveSentimentsUnlocked(paths *config.Paths, agentName string, items []Sentiment) error {
	if items == nil {
		items = []Sentiment{}
	}
	memDir := agentMemDir(paths, agentName)
	_ = os.MkdirAll(memDir, 0o755)
	p := filepath.Join(memDir, "SENTIMENTS.json")
	b, err := json.MarshalIndent(items, "", "    ")
	if err != nil {
		return err
	}
	return config.AtomicWriteFile(p, b, 0o644)
}

func computeEntitySentimentBias(paths *config.Paths, agentName, entityName string, schema AffectSchema, isNoMem bool) float64 {
	capVal := math.Max(0.0, schema.Limits.SentimentBiasCap)
	if isNoMem || entityName == "" || capVal <= 0.0 {
		return 0.0
	}
	sentiments := LoadSentiments(paths, agentName)
	if len(sentiments) == 0 {
		return 0.0
	}
	entLow := strings.ToLower(entityName)
	net := 0.0
	for _, s := range sentiments {
		if strings.ToLower(s.Target) != entLow {
			continue
		}
		cat := strings.ToLower(s.Category)
		strVal := s.Strength
		if strVal == 0 {
			strVal = 0.5
		}
		salVal := s.Salience
		if salVal == 0 {
			salVal = 0.3
		}
		weight := strVal * (0.5 + 0.5*salVal)
		switch cat {
		case "like", "bond", "cherished_moment":
			net += 0.12 * weight
		case "dislike":
			net -= 0.14 * weight
		case "value":
			impVal := 0.0
			if s.AffectImprint != nil {
				if v, ok := s.AffectImprint["projected_valence"]; ok {
					impVal = v
				} else if v, ok := s.AffectImprint["valence"]; ok {
					impVal = v
				}
			}
			net += 0.08 * impVal * weight
		}
	}
	return clamp(net, -capVal, capVal)
}

func computeProjectedValenceArousal(state InnerState, schema AffectSchema) (float64, float64) {
	effW := GetAcuteEffectiveWeight(&schema)
	valNum := 0.0
	aroNum := 0.0
	weightSum := 0.0
	for _, ax := range globalAxes(schema) {
		mVal := ax.Baseline
		if v, ok := state.Mood[ax.ID]; ok {
			mVal = v
		}
		eff := clamp(mVal+effW*state.Acute[ax.ID], ax.Min, ax.Max)
		if eff <= 0.01 {
			continue
		}
		valNum += eff * ax.ValenceWeight
		aroNum += eff * ax.ArousalWeight
		weightSum += eff
	}
	if weightSum <= 1e-6 {
		return 0.0, 0.35
	}
	projVal := clamp(valNum/math.Max(0.85, weightSum*0.75), -1.0, 1.0)
	projAro := clamp(0.35+(aroNum/math.Max(1.0, weightSum))*0.55, 0.0, 1.0)
	return projVal, projAro
}

func evolveStateInPlace(paths *config.Paths, state *InnerState, dtSeconds float64, agent config.AgentConfig, schema AffectSchema, isNoMem bool) {
	if dtSeconds <= 0.0 {
		return
	}
	resilience := agent.MoodResilience
	if resilience <= 0 {
		resilience = 1.0
	}
	resilience = clamp(resilience, 0.25, 4.0)
	duration := agent.AffectDurations.Effective()
	hours := dtSeconds / 3600.0

	var connThresh, purpThresh float64 = 0.60, 0.28
	for _, ax := range schema.Axes {
		if ax.ID == "connection_hunger" && ax.HighThreshold > 0 {
			connThresh = ax.HighThreshold
		}
		if ax.ID == "purpose" && ax.LowThreshold != nil {
			purpThresh = *ax.LowThreshold
		}
		span := ax.Max - ax.Min
		if isGlobalAffectGroup(ax.LayerGroup) {
			aHL := math.Max(1.0, ax.AcuteHalfLifeSec*duration.AcuteDuration)
			mHL := math.Max(1.0, ax.MoodHalfLifeSec*duration.MoodDuration)
			state.Acute[ax.ID] = clamp(state.Acute[ax.ID]*math.Pow(0.5, dtSeconds/aHL), axisAcuteMin(ax), span)
			curMood := ax.Baseline
			if v, ok := state.Mood[ax.ID]; ok {
				curMood = v
			}
			isNegCat := ax.ValenceWeight < -0.1
			effMHL := mHL
			if isNegCat && curMood > ax.Baseline {
				effMHL = mHL / resilience
			}
			newMood := ax.Baseline + (curMood-ax.Baseline)*math.Pow(0.5, dtSeconds/effMHL)
			state.Mood[ax.ID] = clamp(newMood, ax.Min, ax.Max)
		} else if ax.LayerGroup == "drive" {
			curD := ax.Baseline
			if v, ok := state.Drives[ax.ID]; ok {
				curD = v
			}
			drift := ax.OfflineDriftPerHour / duration.DriveDuration
			if drift > 0.0 {
				curD = clamp(curD+drift*hours, ax.Min, ax.Max)
			} else if drift < 0.0 {
				if curD > ax.Baseline {
					curD = math.Max(ax.Baseline, curD+drift*hours)
				} else {
					dHL := math.Max(1.0, ax.HalfLifeSec*duration.DriveDuration)
					curD = ax.Baseline + (curD-ax.Baseline)*math.Pow(0.5, dtSeconds/dHL)
				}
			} else {
				dHL := math.Max(1.0, ax.HalfLifeSec*duration.DriveDuration)
				curD = ax.Baseline + (curD-ax.Baseline)*math.Pow(0.5, dtSeconds/dHL)
			}
			state.Drives[ax.ID] = clamp(curD, ax.Min, ax.Max)
		}
	}

	conn := 0.2
	if v, ok := state.Drives["connection_hunger"]; ok {
		conn = v
	}
	purp := 0.5
	if v, ok := state.Drives["purpose"]; ok {
		purp = v
	}
	if conn > connThresh && schema.Limits.LonelinessSadPull > 0.0 {
		pull := schema.Limits.LonelinessSadPull * (conn - connThresh) * math.Min(8.0, hours)
		if _, ok := state.Mood["sadness"]; ok {
			state.Mood["sadness"] = clamp(state.Mood["sadness"]+pull, 0.0, 1.0)
		}
		if _, ok := state.Mood["boredom"]; ok {
			state.Mood["boredom"] = clamp(state.Mood["boredom"]+0.6*pull, 0.0, 1.0)
		}
	}
	if purp < purpThresh && schema.Limits.LowPurposeSadPull > 0.0 {
		pull := schema.Limits.LowPurposeSadPull * (purpThresh - purp) * math.Min(8.0, hours)
		if _, ok := state.Mood["disappointment"]; ok {
			state.Mood["disappointment"] = clamp(state.Mood["disappointment"]+pull, 0.0, 1.0)
		}
		if _, ok := state.Mood["sadness"]; ok {
			state.Mood["sadness"] = clamp(state.Mood["sadness"]+0.5*pull, 0.0, 1.0)
		}
	}

	relAxes := relationalAxes(schema)
	if len(relAxes) > 0 {
		for ent, rdata := range state.Relations {
			if rdata == nil {
				continue
			}
			entBias := computeEntitySentimentBias(paths, agent.Name, ent, schema, isNoMem)
			trustBuffer := 0.0
			if entBias > 0.0 {
				trustBuffer += entBias
			}
			trustBuffer += 0.35 * (rdata.Mood["adoration"] + rdata.Mood["admiration"])
			trustBuffer = clamp(trustBuffer, 0.0, 1.0)
			for _, ax := range relAxes {
				span := ax.Max - ax.Min
				effBase := ax.Baseline
				if entBias > 0.0 && (ax.ID == "adoration" || ax.ID == "admiration") {
					effBase = clamp(ax.Baseline+entBias, ax.Min, ax.Max)
				} else if entBias < 0.0 && (ax.ID == "irritation" || ax.ID == "guardedness") {
					effBase = clamp(ax.Baseline+(-entBias), ax.Min, ax.Max)
				}
				aHL := math.Max(1.0, ax.AcuteHalfLifeSec*duration.RelationalAcuteDuration)
				mHL := math.Max(1.0, ax.MoodHalfLifeSec*duration.RelationalMoodDuration)
				rdata.Acute[ax.ID] = clamp(rdata.Acute[ax.ID]*math.Pow(0.5, dtSeconds/aHL), axisAcuteMin(ax), span)
				curM := effBase
				if v, ok := rdata.Mood[ax.ID]; ok {
					curM = v
				}
				isNegRel := ax.ID == "irritation" || ax.ID == "guardedness" || ax.ID == "empathic_pain"
				effMHL := mHL
				if isNegRel && curM > effBase {
					effMHL = mHL / (resilience * (1.0 + 1.5*trustBuffer))
				}
				rdata.Mood[ax.ID] = clamp(effBase+(curM-effBase)*math.Pow(0.5, dtSeconds/effMHL), ax.Min, ax.Max)
			}
			rdata.LastUpdatedTS += dtSeconds
		}
	}
}

func advanceTimeUnlocked(paths *config.Paths, agent config.AgentConfig, nowTS float64, persist bool, isNoMem bool, sessionID string) (*InnerState, AffectSchema) {
	schema := LoadAgentAffectSchema(paths, agent.Name)
	if !IsAgentEmotionsEnabled(agent, isNoMem) {
		return nil, schema
	}
	if nowTS <= 0 {
		nowTS = nowFloat()
	}
	state := loadInnerStateUnlocked(paths, agent.Name, isNoMem, sessionID, schema)
	lastTS := state.LastUpdatedTS
	if lastTS <= 0 {
		lastTS = nowTS
	}
	dt := math.Max(0.0, nowTS-lastTS)
	evolveStateInPlace(paths, &state, dt, agent, schema, isNoMem)
	state.LastUpdatedTS = nowTS
	if persist {
		saveInnerStateUnlocked(paths, agent.Name, state, isNoMem, sessionID)
	}
	return &state, schema
}

func expandLegacyAndFallbackDeltas(deltas map[string]float64, explicitTarget, hasKnownParticipantTarget bool) map[string]float64 {
	out := map[string]float64{}
	for k, v := range deltas {
		if math.IsNaN(v) || math.IsInf(v, 0) || v == 0.0 {
			continue
		}
		kl := strings.ToLower(strings.TrimSpace(k))
		switch kl {
		case "valence":
			if v > 0 {
				out["joy"] += 0.7 * v
				out["satisfaction"] += 0.5 * v
			} else {
				out["sadness"] += 0.7 * (-v)
				out["disappointment"] += 0.4 * (-v)
			}
		case "arousal":
			if v > 0 {
				out["excitement"] += v
			} else {
				out["calmness"] += -v
			}
		case "confidence":
			if v > 0 {
				out["pride"] += 0.6 * v
				out["satisfaction"] += 0.4 * v
			} else {
				out["anxiety"] += 0.6 * (-v)
				out["confusion"] += 0.4 * (-v)
			}
		case "awe_dread":
			if v > 0 {
				out["awe"] += v
			} else {
				out["horror"] += -v
			}
		case "irritated_attracted":
			if v > 0 {
				out["adoration"] += v
			} else {
				out["irritation"] += -v
			}
		case "irritation":
			if !hasKnownParticipantTarget {
				out["anger"] += v
			} else {
				out["irritation"] += v
			}
		case "caution":
			if explicitTarget && hasKnownParticipantTarget {
				out["guardedness"] += v
			} else {
				out["caution"] += v
			}
		default:
			out[kl] += v
		}
	}
	return out
}

func integratedAcuteMin(ax AxisDef, mood float64) float64 {
	minimum := axisAcuteMin(ax)
	if minimum < 0 && ax.Baseline == ax.Min {
		return -math.Max(0, mood-ax.Baseline)
	}
	return minimum
}

func integrateDeltasInPlace(state *InnerState, deltas map[string]float64, agent config.AgentConfig, schema AffectSchema, fromLLM bool, targetEntity string, explicitTarget bool, isNoMem bool, allAgents []config.AgentConfig) {
	if len(deltas) == 0 {
		return
	}
	sensitivity := agent.EmotionalSensitivity
	if sensitivity <= 0 {
		sensitivity = 1.0
	}
	sensitivity = clamp(sensitivity, 0.2, 3.0)
	maxADelta := schema.Limits.MaxAcuteDeltaPerTurn
	if maxADelta <= 0 {
		maxADelta = 0.35
	}
	maxDDelta := schema.Limits.MaxDriveDeltaPerTurn
	if maxDDelta <= 0 {
		maxDDelta = 0.25
	}

	connHunger := 0.2
	if v, ok := state.Drives["connection_hunger"]; ok {
		connHunger = v
	}
	fatigue := 0.1
	if v, ok := state.Drives["mental_fatigue"]; ok {
		fatigue = v
	}

	canonTarget := ""
	if targetEntity != "" {
		canonTarget = CanonicalEntityName(targetEntity, agent.Name, allAgents)
	}
	knownParticipant := IsKnownParticipant(canonTarget, allAgents)

	axisByID := map[string]AxisDef{}
	for _, ax := range schema.Axes {
		axisByID[ax.ID] = ax
	}

	expanded := expandLegacyAndFallbackDeltas(deltas, explicitTarget, knownParticipant)
	staged := map[string]float64{}
	for aid, rawD := range expanded {
		ax, ok := axisByID[aid]
		if !ok {
			continue
		}
		if fromLLM && ax.LayerGroup != "drive" {
			rawD = clamp(rawD, -maxADelta, maxADelta)
		}
		staged[aid] += rawD
	}

	if explicitTarget && knownParticipant && canonTarget != "" {
		for srcID, mapping := range splitVerdictRelationalMap {
			if srcD, ok := staged[srcID]; ok {
				if _, ok := axisByID[mapping.relID]; ok {
					staged[mapping.relID] += srcD * mapping.mult
				}
			}
		}
	}

	neighborAdds := map[string]float64{}
	for aid, rawD := range staged {
		if rawD <= 0.0 {
			continue
		}
		for nbID, weight := range schema.GradientLinks[aid] {
			nbAx, ok := axisByID[nbID]
			if !ok {
				continue
			}
			if nbAx.LayerGroup == "relational" && !knownParticipant {
				continue
			}
			neighborAdds[nbID] += rawD * weight
		}
	}
	for nbID, addD := range neighborAdds {
		staged[nbID] += addD
	}

	for _, ax := range schema.Axes {
		rawD, ok := staged[ax.ID]
		if !ok || math.IsNaN(rawD) || math.IsInf(rawD, 0) || rawD == 0.0 {
			continue
		}
		span := ax.Max - ax.Min
		if isGlobalAffectGroup(ax.LayerGroup) {
			if fromLLM {
				rawD = clamp(rawD, -maxADelta, maxADelta)
			}
			d := rawD * sensitivity
			curMood := ax.Baseline
			if v, exists := state.Mood[ax.ID]; exists {
				curMood = v
			}
			moodOffset := (curMood - ax.Baseline) / math.Max(0.5, span)
			isNegCat := ax.ValenceWeight < -0.1
			if fromLLM && moodOffset > 0.12 && d > 0 {
				d *= 1.0 + 0.5*ax.MoodBiasGain*moodOffset
			}
			if isNegCat {
				if connHunger > 0.60 && d > 0 {
					d *= 1.0 + 0.30*(connHunger-0.60)
				}
				if fatigue > 0.65 && d > 0 {
					d *= 1.0 + 0.30*(fatigue-0.65)
				}
			} else if (ax.ID == "excitement" || ax.ID == "joy") && fatigue > 0.65 && d > 0 {
				d *= math.Max(0.45, 1.0-0.50*(fatigue-0.65))
			}
			state.Acute[ax.ID] = clamp(state.Acute[ax.ID]+d, integratedAcuteMin(ax, curMood), span)
			state.Mood[ax.ID] = clamp(curMood+d*ax.MoodChargeGain, ax.Min, ax.Max)

			if ax.ID == "relief" && d > 0.0 {
				damp := math.Max(0.25, 1.0-0.85*math.Min(1.0, d))
				moodDamp := math.Max(0.55, 1.0-0.35*math.Min(1.0, d))
				for _, tAx := range []string{"anxiety", "fear", "horror"} {
					if _, exists := state.Acute[tAx]; exists {
						state.Acute[tAx] *= damp
					}
					if _, exists := state.Mood[tAx]; exists {
						state.Mood[tAx] *= moodDamp
					}
				}
				cDamp := math.Max(0.40, 1.0-0.65*math.Min(1.0, d))
				cMoodDamp := math.Max(0.65, 1.0-0.30*math.Min(1.0, d))
				for _, tAx := range []string{"caution", "disappointment", "confusion"} {
					if _, exists := state.Acute[tAx]; exists {
						state.Acute[tAx] *= cDamp
					}
					if _, exists := state.Mood[tAx]; exists {
						state.Mood[tAx] *= cMoodDamp
					}
				}
			}
		} else if ax.LayerGroup == "drive" {
			if fromLLM {
				rawD = clamp(rawD, -maxDDelta, maxDDelta)
			}
			cur := ax.Baseline
			if v, exists := state.Drives[ax.ID]; exists {
				cur = v
			}
			state.Drives[ax.ID] = clamp(cur+rawD, ax.Min, ax.Max)
		} else if ax.LayerGroup == "relational" {
			ent := "User"
			if knownParticipant && canonTarget != "" {
				ent = canonTarget
			}
			if state.Relations == nil {
				state.Relations = map[string]*RelationState{}
			}
			rdata, exists := state.Relations[ent]
			if !exists || rdata == nil {
				rdata = MakeFreshRelation(schema, 0)
				state.Relations[ent] = rdata
			}
			if fromLLM {
				rawD = clamp(rawD, -maxADelta, maxADelta)
			}
			d := rawD * sensitivity
			curM := ax.Baseline
			if v, ok := rdata.Mood[ax.ID]; ok {
				curM = v
			}
			moodOffset := (curM - ax.Baseline) / math.Max(0.5, span)
			if fromLLM && moodOffset > 0.12 && d > 0 {
				d *= 1.0 + 0.5*ax.MoodBiasGain*moodOffset
			}
			rdata.Acute[ax.ID] = clamp(rdata.Acute[ax.ID]+d, integratedAcuteMin(ax, curM), span)
			rdata.Mood[ax.ID] = clamp(curM+d*ax.MoodChargeGain, ax.Min, ax.Max)
			if (ax.ID == "adoration" || ax.ID == "admiration") && d > 0.0 {
				rDamp := math.Max(0.55, 1.0-0.60*math.Min(1.0, d))
				rMoodDamp := math.Max(0.75, 1.0-0.30*math.Min(1.0, d))
				for _, negRel := range []string{"guardedness", "irritation"} {
					if _, ok := rdata.Acute[negRel]; ok {
						rdata.Acute[negRel] *= rDamp
					}
					if _, ok := rdata.Mood[negRel]; ok {
						rdata.Mood[negRel] *= rMoodDamp
					}
				}
			}
			rdata.LastUpdatedTS = nowFloat()
		}
	}

	autotriggerReleaseIfMaxed(state, agent, schema, isNoMem)
}

func computeReleaseStatusFromState(state InnerState, agent config.AgentConfig, schema AffectSchema, targetEntity string, candidateTargets []string, isNoMem bool, allAgents []config.AgentConfig) ReleaseStatus {
	if !IsAgentEmotionsEnabled(agent, isNoMem) || !hasReleaseAxes(schema) {
		return ReleaseStatus{}
	}
	effW := GetAcuteEffectiveWeight(&schema)
	axesByID := map[string]AxisDef{}
	for _, ax := range schema.Axes {
		axesByID[ax.ID] = ax
	}

	effGlobal := func(aid string) float64 {
		ax, ok := axesByID[aid]
		if !ok {
			return 0.0
		}
		m := ax.Baseline
		if v, exists := state.Mood[aid]; exists {
			m = v
		}
		return clamp(m+effW*state.Acute[aid], ax.Min, ax.Max)
	}
	effRel := func(rdata *RelationState, aid string) float64 {
		ax, ok := axesByID[aid]
		if !ok || rdata == nil {
			return 0.0
		}
		m := ax.Baseline
		if v, exists := rdata.Mood[aid]; exists {
			m = v
		}
		return clamp(m+effW*rdata.Acute[aid], ax.Min, ax.Max)
	}

	lastTS := state.LastReleaseTS
	lastTgt := state.LastReleaseTarget
	recentAct := lastTS > 0.0 && (nowFloat()-lastTS) <= 300.0

	globalOK := effGlobal("excitement") >= 0.30 &&
		effGlobal("anxiety") < 0.30 &&
		effGlobal("fear") < 0.25 &&
		effGlobal("horror") < 0.25 &&
		effGlobal("disgust") < 0.25

	var pool []string
	seenPool := map[string]bool{}
	if targetEntity != "" {
		c := CanonicalEntityName(targetEntity, agent.Name, allAgents)
		if c != "" && state.Relations[c] != nil && IsKnownParticipant(c, allAgents) {
			pool = append(pool, c)
		}
	} else if candidateTargets != nil {
		for _, rawC := range candidateTargets {
			c := CanonicalEntityName(rawC, agent.Name, allAgents)
			if c != "" && !seenPool[c] && state.Relations[c] != nil && IsKnownParticipant(c, allAgents) {
				seenPool[c] = true
				pool = append(pool, c)
			}
		}
	} else {
		for k := range state.Relations {
			if IsKnownParticipant(k, allAgents) {
				pool = append(pool, k)
			}
		}
	}

	bestTarget := ""
	bestDesire := 0.0
	maxDesireSeen := 0.0
	for _, ent := range pool {
		rdata := state.Relations[ent]
		if rdata == nil {
			continue
		}
		desireVal := effRel(rdata, "sexual_desire")
		if desireVal > maxDesireSeen {
			maxDesireSeen = desireVal
		}
		if !globalOK || desireVal < 0.75 {
			continue
		}
		romanceVal := effRel(rdata, "romance")
		adorationVal := effRel(rdata, "adoration")
		guardednessVal := effRel(rdata, "guardedness")
		irritationVal := effRel(rdata, "irritation")
		if (romanceVal >= 0.35 || adorationVal >= 0.45) && guardednessVal < 0.30 && irritationVal < 0.35 {
			if desireVal > bestDesire {
				bestDesire = desireVal
				bestTarget = ent
			}
		}
	}

	available := bestTarget != ""
	desireOut := maxDesireSeen
	if available {
		desireOut = bestDesire
	}
	return ReleaseStatus{
		Available:         available,
		Target:            bestTarget,
		Desire:            math.Round(desireOut*10000) / 10000,
		RecentActivation:  recentAct && !available,
		LastReleaseTS:     lastTS,
		LastReleaseTarget: lastTgt,
	}
}

func GetReleaseStatus(paths *config.Paths, agent config.AgentConfig, targetEntity string, candidateTargets []string, isNoMem bool, sessionID string, allAgents []config.AgentConfig) ReleaseStatus {
	if !IsAgentEmotionsEnabled(agent, isNoMem) {
		return ReleaseStatus{}
	}
	schema := LoadAgentAffectSchema(paths, agent.Name)
	if !hasReleaseAxes(schema) {
		return ReleaseStatus{}
	}
	state := loadInnerState(paths, agent.Name, isNoMem, sessionID, schema)
	return computeReleaseStatusFromState(state, agent, schema, targetEntity, candidateTargets, isNoMem, allAgents)
}

func applyReleaseDischargeInPlace(state *InnerState, targetEntity string, schema AffectSchema) {
	if state.Relations == nil {
		state.Relations = map[string]*RelationState{}
	}
	rdata, ok := state.Relations[targetEntity]
	if !ok || rdata == nil {
		rdata = MakeFreshRelation(schema, 0)
		state.Relations[targetEntity] = rdata
	}

	if _, exists := rdata.Acute["sexual_desire"]; exists {
		rdata.Acute["sexual_desire"] = 0.0
	}
	if _, exists := rdata.Mood["sexual_desire"]; exists {
		rdata.Mood["sexual_desire"] = 0.0
	}
	if _, exists := state.Acute["excitement"]; exists {
		state.Acute["excitement"] = 0.0
	}
	if curExc, exists := state.Mood["excitement"]; exists && curExc > 0.12 {
		state.Mood["excitement"] = 0.12
	}

	rebound := map[string][2]float64{
		"relief":       {0.55, 0.30},
		"satisfaction": {0.50, 0.28},
		"calmness":     {0.45, 0.25},
		"joy":          {0.30, 0.15},
		"entrancement": {0.20, 0.10},
	}
	for aid, adds := range rebound {
		if cur, exists := state.Acute[aid]; exists {
			state.Acute[aid] = clamp(cur+adds[0], 0.0, 1.0)
		}
		if cur, exists := state.Mood[aid]; exists {
			state.Mood[aid] = clamp(cur+adds[1], 0.0, 1.0)
		}
	}
	if cur, exists := rdata.Acute["adoration"]; exists {
		rdata.Acute["adoration"] = clamp(cur+0.25, 0.0, 1.0)
	}
	if cur, exists := rdata.Mood["adoration"]; exists {
		rdata.Mood["adoration"] = clamp(cur+0.15, 0.0, 1.0)
	}
	if _, exists := rdata.Acute["guardedness"]; exists {
		rdata.Acute["guardedness"] *= 0.3
	}
	if _, exists := rdata.Mood["guardedness"]; exists {
		rdata.Mood["guardedness"] *= 0.5
	}
	rdata.LastUpdatedTS = nowFloat()

	for _, tAx := range []string{"anxiety", "fear", "horror"} {
		if _, exists := state.Acute[tAx]; exists {
			state.Acute[tAx] *= 0.2
		}
		if _, exists := state.Mood[tAx]; exists {
			state.Mood[tAx] *= 0.3
		}
	}

	if cur, exists := state.Drives["connection_hunger"]; exists {
		state.Drives["connection_hunger"] = clamp(cur-0.50, 0.0, 1.0)
	}
	if cur, exists := state.Drives["mental_fatigue"]; exists {
		state.Drives["mental_fatigue"] = clamp(cur+0.12, 0.0, 1.0)
	}
	state.LastReleaseTS = nowFloat()
	state.LastReleaseTarget = targetEntity
}

func autotriggerReleaseIfMaxed(state *InnerState, agent config.AgentConfig, schema AffectSchema, isNoMem bool) bool {
	if !IsAgentEmotionsEnabled(agent, isNoMem) || !hasReleaseAxes(schema) {
		return false
	}
	var desireAx *AxisDef
	for i := range schema.Axes {
		if schema.Axes[i].ID == "sexual_desire" {
			desireAx = &schema.Axes[i]
			break
		}
	}
	if desireAx == nil {
		return false
	}
	effW := GetAcuteEffectiveWeight(&schema)
	triggered := false
	for ent, rdata := range state.Relations {
		if rdata == nil {
			continue
		}
		m := desireAx.Baseline
		if v, exists := rdata.Mood["sexual_desire"]; exists {
			m = v
		}
		effDesire := clamp(m+effW*rdata.Acute["sexual_desire"], desireAx.Min, desireAx.Max)
		if effDesire >= desireAx.Max-1e-6 {
			applyReleaseDischargeInPlace(state, ent, schema)
			triggered = true
		}
	}
	return triggered
}

func applyTelemetryEventUnlocked(paths *config.Paths, agent config.AgentConfig, eventName string, scale float64, persist bool, isNoMem bool, sessionID string, senderAffect *AffectSnapshot, targetEntity string, allAgents []config.AgentConfig) *InnerState {
	if !IsAgentEmotionsEnabled(agent, isNoMem) {
		return nil
	}
	schema := LoadAgentAffectSchema(paths, agent.Name)
	deltas := map[string]float64{}
	for k, v := range schema.TelemetryEvents[eventName] {
		deltas[k] = v * scale
	}

	effTarget := targetEntity
	if effTarget == "" {
		switch eventName {
		case "user_confirm_approved", "user_confirm_rejected", "user_confirm_rejected_with_comment", "user_abort", "user_interaction":
			effTarget = "User"
		}
	}

	if eventName == "intercom_received" && senderAffect != nil {
		contagionGain := schema.Limits.IntercomContagionGain
		if contagionGain != 0.0 {
			sMood := senderAffect.Mood
			sadDistress := math.Max(
				math.Max(sMood["sadness"], sMood["horror"]),
				math.Max(sMood["disappointment"], sMood["anxiety"]),
			)
			if sadDistress > 0.18 {
				deltas["empathic_pain"] += contagionGain * sadDistress * 1.2
				deltas["guardedness"] += contagionGain * sadDistress * 0.5
			}
			posEnergy := math.Max(
				math.Max(sMood["amusement"], sMood["joy"]),
				math.Max(sMood["excitement"], sMood["pride"]),
			)
			if posEnergy > 0.18 {
				deltas["amusement"] += contagionGain * sMood["amusement"]
				deltas["interest"] += contagionGain * posEnergy * 0.7
			}
		}
	}

	statePtr, _ := advanceTimeUnlocked(paths, agent, 0, false, isNoMem, sessionID)
	if statePtr == nil {
		return nil
	}
	if eventName == "work_completed" && statePtr.Mood["anxiety"] > 0.18 {
		deltas["relief"] += 0.08
	}
	integrateDeltasInPlace(statePtr, deltas, agent, schema, false, effTarget, false, isNoMem, allAgents)
	statePtr.LastUpdatedTS = nowFloat()
	if persist {
		saveInnerStateUnlocked(paths, agent.Name, *statePtr, isNoMem, sessionID)
	}
	return statePtr
}

func ApplyTelemetryEvent(paths *config.Paths, agent config.AgentConfig, eventName string, scale float64, persist bool, isNoMem bool, sessionID string, senderAffect *AffectSnapshot, targetEntity string, allAgents []config.AgentConfig) *InnerState {
	if !IsAgentEmotionsEnabled(agent, isNoMem) {
		return nil
	}
	lock := getAgentLock(agent.Name)
	lock.Lock()
	defer lock.Unlock()
	return applyTelemetryEventUnlocked(paths, agent, eventName, scale, persist, isNoMem, sessionID, senderAffect, targetEntity, allAgents)
}

func applySelfAppraisalUnlocked(paths *config.Paths, agent config.AgentConfig, updates []AffectUpdate, isNoMem bool, sessionID string, defaultTarget string, allAgents []config.AgentConfig) *InnerState {
	if !IsAgentEmotionsEnabled(agent, isNoMem) || len(updates) == 0 {
		return nil
	}
	schema := LoadAgentAffectSchema(paths, agent.Name)
	state := loadInnerStateUnlocked(paths, agent.Name, isNoMem, sessionID, schema)
	for _, u := range updates {
		if len(u.Deltas) == 0 && !u.ReleaseTrigger {
			continue
		}
		explicitTarget := strings.TrimSpace(u.Target) != ""
		tgt := strings.TrimSpace(u.Target)
		if tgt == "" {
			tgt = defaultTarget
		}
		if len(u.Deltas) > 0 {
			integrateDeltasInPlace(&state, u.Deltas, agent, schema, true, tgt, explicitTarget, isNoMem, allAgents)
		}
		if u.ReleaseTrigger {
			relStatus := computeReleaseStatusFromState(state, agent, schema, tgt, nil, isNoMem, allAgents)
			if relStatus.Available && relStatus.Target != "" {
				applyReleaseDischargeInPlace(&state, relStatus.Target, schema)
			}
		}
	}
	state.LastUpdatedTS = nowFloat()
	saveInnerStateUnlocked(paths, agent.Name, state, isNoMem, sessionID)
	return &state
}

func OnTurnStart(paths *config.Paths, agent config.AgentConfig, prompt string, isNoMem bool, sessionID string, allAgents []config.AgentConfig) *InnerState {
	if !IsAgentEmotionsEnabled(agent, isNoMem) {
		return nil
	}
	lock := getAgentLock(agent.Name)
	lock.Lock()
	defer lock.Unlock()

	statePtr, schema := advanceTimeUnlocked(paths, agent, 0, false, isNoMem, sessionID)
	if statePtr == nil {
		return nil
	}
	if sessionID != "" && statePtr.LastSessionID != sessionID {
		statePtr.LastSessionID = sessionID
	}
	if !strings.Contains(prompt, "<AGENT_INTERCOM") {
		w := schema.TelemetryEvents["user_interaction"]
		integrateDeltasInPlace(statePtr, w, agent, schema, false, "User", false, isNoMem, allAgents)
	}
	saveInnerStateUnlocked(paths, agent.Name, *statePtr, isNoMem, sessionID)
	return statePtr
}

func OnTurnComplete(paths *config.Paths, agent config.AgentConfig, updates []AffectUpdate, isConsolidation bool, hadToolWork bool, defaultTarget string, isNoMem bool, sessionID string, allAgents []config.AgentConfig) *InnerState {
	if !IsAgentEmotionsEnabled(agent, isNoMem) {
		return nil
	}
	lock := getAgentLock(agent.Name)
	lock.Lock()
	defer lock.Unlock()

	if len(updates) > 0 {
		applySelfAppraisalUnlocked(paths, agent, updates, isNoMem, sessionID, defaultTarget, allAgents)
	}
	eventName := "task_completed"
	if isConsolidation {
		eventName = "memories_consolidated"
	} else if hadToolWork {
		eventName = "work_completed"
	}
	statePtr := applyTelemetryEventUnlocked(paths, agent, eventName, 1.0, false, isNoMem, sessionID, nil, "", allAgents)
	if statePtr != nil {
		schema := LoadAgentAffectSchema(paths, agent.Name)
		val, aro := computeProjectedValenceArousal(*statePtr, schema)
		switch {
		case val <= -0.25 && aro < 0.45:
			statePtr.LastSessionEndingContext = "ended feeling sad or heavy-hearted"
		case val < -0.20:
			statePtr.LastSessionEndingContext = "ended with unresolved tension or frustration"
		case val > 0.35:
			statePtr.LastSessionEndingContext = "ended on a warm, satisfied note"
		default:
			statePtr.LastSessionEndingContext = "ended calmly"
		}
		if sessionID != "" {
			statePtr.LastSessionID = sessionID
		}
		saveInnerStateUnlocked(paths, agent.Name, *statePtr, isNoMem, sessionID)
	}
	return statePtr
}

func OnTurnAbort(paths *config.Paths, agent config.AgentConfig, isNoMem bool, sessionID string, allAgents []config.AgentConfig) *InnerState {
	if !IsAgentEmotionsEnabled(agent, isNoMem) {
		return nil
	}
	lock := getAgentLock(agent.Name)
	lock.Lock()
	defer lock.Unlock()
	statePtr := applyTelemetryEventUnlocked(paths, agent, "user_abort", 1.0, false, isNoMem, sessionID, nil, "User", allAgents)
	if statePtr != nil {
		statePtr.LastSessionEndingContext = "aborted / interrupted abruptly mid-turn"
		if sessionID != "" {
			statePtr.LastSessionID = sessionID
		}
		saveInnerStateUnlocked(paths, agent.Name, *statePtr, isNoMem, sessionID)
	}
	return statePtr
}

func NotifyIntercomReceived(paths *config.Paths, recipient config.AgentConfig, senderAffect *AffectSnapshot, senderName string, isNoMem bool, sessionID string, allAgents []config.AgentConfig) *InnerState {
	if !IsAgentEmotionsEnabled(recipient, isNoMem) {
		return nil
	}
	return ApplyTelemetryEvent(paths, recipient, "intercom_received", 1.0, true, isNoMem, sessionID, senderAffect, senderName, allAgents)
}

func computeSalience(state InnerState, schema AffectSchema) float64 {
	effW := GetAcuteEffectiveWeight(&schema)
	var devs []float64
	for _, ax := range globalAxes(schema) {
		span := math.Max(0.5, ax.Max-ax.Min)
		m := ax.Baseline
		if v, ok := state.Mood[ax.ID]; ok {
			m = v
		}
		eff := clamp(m+effW*state.Acute[ax.ID], ax.Min, ax.Max)
		dev := math.Min(1.0, math.Abs(eff-ax.Baseline)/span)
		if dev > 0.03 {
			devs = append(devs, dev)
		}
	}
	if len(devs) == 0 {
		return 0.0
	}
	sort.Slice(devs, func(i, j int) bool { return devs[i] > devs[j] })
	if len(devs) > 4 {
		devs = devs[:4]
	}
	peak := devs[0]
	sumSq := 0.0
	for _, d := range devs {
		sumSq += d * d
	}
	rms := math.Sqrt(sumSq / float64(len(devs)))
	return math.Round(math.Min(1.0, 0.60*peak+0.40*rms)*10000) / 10000
}

func moodLabelFromState(state InnerState, schema AffectSchema) string {
	effW := GetAcuteEffectiveWeight(&schema)
	type activeEntry struct {
		excess float64
		eff    float64
		id     string
		label  string
	}
	var active []activeEntry
	for _, ax := range globalAxes(schema) {
		m := ax.Baseline
		if v, ok := state.Mood[ax.ID]; ok {
			m = v
		}
		eff := clamp(m+effW*state.Acute[ax.ID], ax.Min, ax.Max)
		excess := eff - ax.Baseline
		if excess >= 0.16 || (ax.Baseline == 0.0 && eff >= 0.20) {
			active = append(active, activeEntry{excess: excess, eff: eff, id: ax.ID, label: strings.ToLower(ax.Label)})
		}
	}
	sort.Slice(active, func(i, j int) bool {
		if active[i].excess != active[j].excess {
			return active[i].excess > active[j].excess
		}
		return active[i].eff > active[j].eff
	})
	adjFor := func(id, fallback string) string {
		if a, ok := moodAdjectives[id]; ok {
			return a
		}
		return fallback
	}
	if len(active) >= 2 && active[1].excess >= 0.16 {
		a1 := adjFor(active[0].id, active[0].label)
		a2 := adjFor(active[1].id, active[1].label)
		if a1 != a2 {
			return a1 + " & " + a2
		}
		return a1
	}
	if len(active) >= 1 {
		return adjFor(active[0].id, active[0].label)
	}
	if v, ok := state.Drives["mental_fatigue"]; ok && v > 0.72 {
		return "weary"
	}
	if v, ok := state.Drives["connection_hunger"]; ok && v > 0.65 {
		return "lonely"
	}
	if v, ok := state.Drives["curiosity"]; ok && v > 0.72 {
		return "curious"
	}
	return "steady"
}

func GetMoodLabel(paths *config.Paths, agent config.AgentConfig, isNoMem bool, sessionID string) string {
	if !IsAgentEmotionsEnabled(agent, isNoMem) {
		return ""
	}
	schema := LoadAgentAffectSchema(paths, agent.Name)
	state := loadInnerState(paths, agent.Name, isNoMem, sessionID, schema)
	return moodLabelFromState(state, schema)
}

func GetAffectSnapshot(paths *config.Paths, agent config.AgentConfig, thought string, isNoMem bool, sessionID string, interlocutor string, allAgents []config.AgentConfig) *AffectSnapshot {
	if !IsAgentEmotionsEnabled(agent, isNoMem) {
		return nil
	}
	schema := LoadAgentAffectSchema(paths, agent.Name)
	state := loadInnerState(paths, agent.Name, isNoMem, sessionID, schema)
	projVal, projAro := computeProjectedValenceArousal(state, schema)

	moodCp := make(map[string]float64, len(state.Mood))
	for k, v := range state.Mood {
		moodCp[k] = v
	}
	acuteCp := make(map[string]float64, len(state.Acute))
	for k, v := range state.Acute {
		acuteCp[k] = v
	}
	drivesCp := make(map[string]float64, len(state.Drives))
	for k, v := range state.Drives {
		drivesCp[k] = v
	}

	snap := &AffectSnapshot{
		Mood:             moodCp,
		Acute:            acuteCp,
		Drives:           drivesCp,
		ProjectedValence: math.Round(projVal*10000) / 10000,
		ProjectedArousal: math.Round(projAro*10000) / 10000,
		Salience:         computeSalience(state, schema),
		Label:            moodLabelFromState(state, schema),
		Thought:          strings.TrimSpace(thought),
	}

	if interlocutor != "" {
		ent := CanonicalEntityName(interlocutor, agent.Name, allAgents)
		if ent != "" {
			if r, ok := state.Relations[ent]; ok && r != nil {
				rc := &RelationState{
					LastUpdatedTS: r.LastUpdatedTS,
					Acute:         make(map[string]float64, len(r.Acute)),
					Mood:          make(map[string]float64, len(r.Mood)),
				}
				for k, v := range r.Acute {
					rc.Acute[k] = v
				}
				for k, v := range r.Mood {
					rc.Mood[k] = v
				}
				snap.TargetEntity = ent
				snap.Relation = rc
			}
		}
	}
	return snap
}

func ManageSentiment(paths *config.Paths, agent config.AgentConfig, isNoMem bool, sessionID, action, category, target, subject, content, id string, allAgents []config.AgentConfig) string {
	if !IsAgentEmotionsEnabled(agent, isNoMem) {
		return fmt.Sprintf("[%s] Emotions are disabled for this agent.", agent.Name)
	}
	act := strings.ToLower(strings.TrimSpace(action))
	if act == "" {
		act = "add"
	}
	cat := strings.ToLower(strings.TrimSpace(category))
	switch cat {
	case "like", "dislike", "bond", "cherished_moment", "value":
	default:
		cat = "like"
	}
	targetID := strings.TrimSpace(id)
	lowID := strings.ToLower(targetID)
	if lowID == "null" || lowID == "none" || lowID == "undefined" {
		targetID = ""
	}
	textContent := strings.TrimSpace(content)
	textSubject := strings.TrimSpace(subject)
	textTarget := strings.TrimSpace(target)

	var imprint map[string]float64
	salience := 0.3
	if snap := GetAffectSnapshot(paths, agent, "", isNoMem, sessionID, "", allAgents); snap != nil {
		imprint = snap.Mood
		salience = snap.Salience
	}
	nowStr := time.Now().Format("2006-01-02 15:04:05")
	nowTS := nowFloat()

	lock := getAgentLock(agent.Name)
	lock.Lock()
	defer lock.Unlock()

	items := LoadSentiments(paths, agent.Name)
	if act == "delete" || (targetID != "" && act == "edit" && textContent == "") {
		if targetID == "" {
			return fmt.Sprintf("[%s] Error: 'id' is required to delete a sentiment.", agent.Name)
		}
		var kept []Sentiment
		for _, it := range items {
			if it.ID != targetID {
				kept = append(kept, it)
			}
		}
		if len(kept) == len(items) {
			return fmt.Sprintf("[%s] Error: Sentiment ID '%s' not found.", agent.Name, targetID)
		}
		if err := saveSentimentsUnlocked(paths, agent.Name, kept); err != nil {
			return fmt.Sprintf("[%s] Error saving SENTIMENTS.json: %v", agent.Name, err)
		}
		return fmt.Sprintf("[%s] Sentiment '%s' deleted from SENTIMENTS.json.", agent.Name, targetID)
	}

	if act == "edit" || targetID != "" {
		if targetID == "" {
			return fmt.Sprintf("[%s] Error: 'id' is required to edit a sentiment.", agent.Name)
		}
		if textContent == "" {
			return fmt.Sprintf("[%s] Error: 'content' is required to edit a sentiment.", agent.Name)
		}
		found := false
		for i := range items {
			if items[i].ID == targetID {
				if category != "" {
					items[i].Category = cat
				}
				if textTarget != "" {
					items[i].Target = textTarget
				}
				if textSubject != "" {
					items[i].Subject = textSubject
				}
				items[i].Content = textContent
				items[i].AffectImprint = imprint
				if salience > items[i].Salience {
					items[i].Salience = salience
				}
				curStr := items[i].Strength
				if curStr == 0 {
					curStr = 0.5
				}
				items[i].Strength = math.Min(1.0, curStr+0.1)
				items[i].Timestamp = nowStr
				items[i].LastTriggeredTS = nowTS
				found = true
				break
			}
		}
		if !found {
			return fmt.Sprintf("[%s] Error: Sentiment ID '%s' not found.", agent.Name, targetID)
		}
		if err := saveSentimentsUnlocked(paths, agent.Name, items); err != nil {
			return fmt.Sprintf("[%s] Error saving SENTIMENTS.json: %v", agent.Name, err)
		}
		return fmt.Sprintf("[%s] Sentiment '%s' updated in SENTIMENTS.json.", agent.Name, targetID)
	}

	if textContent == "" {
		return fmt.Sprintf("[%s] Error: 'content' is required when adding a sentiment.", agent.Name)
	}
	maxID := 0
	for _, it := range items {
		if n, err := strconv.Atoi(it.ID); err == nil && n > maxID {
			maxID = n
		}
	}
	newID := strconv.Itoa(maxID + 1)
	tgtOut := textTarget
	if tgtOut == "" {
		tgtOut = textSubject
	}
	if tgtOut == "" {
		tgtOut = "General"
	}
	subjOut := textSubject
	if subjOut == "" {
		subjOut = textTarget
	}
	if subjOut == "" {
		subjOut = strings.Title(cat)
	}
	entry := Sentiment{
		ID:              newID,
		Category:        cat,
		Target:          tgtOut,
		Subject:         subjOut,
		Content:         textContent,
		AffectImprint:   imprint,
		Salience:        math.Max(0.15, salience),
		Strength:        math.Min(1.0, math.Max(0.35, 0.35+0.5*salience)),
		Timestamp:       nowStr,
		LastTriggeredTS: nowTS,
	}
	items = append(items, entry)
	if err := saveSentimentsUnlocked(paths, agent.Name, items); err != nil {
		return fmt.Sprintf("[%s] Error saving SENTIMENTS.json: %v", agent.Name, err)
	}
	return fmt.Sprintf("[%s] Saved %s sentiment '%s' (%s) to SENTIMENTS.json.", agent.Name, cat, newID, entry.Subject)
}

func ManageDesire(paths *config.Paths, agent config.AgentConfig, isNoMem bool, sessionID, action, content, linkedDrive string, urgency float64, id string, allAgents []config.AgentConfig) string {
	if !agent.EnableEmotions {
		return fmt.Sprintf("[%s] Emotions are disabled for this agent.", agent.Name)
	}
	act := strings.ToLower(strings.TrimSpace(action))
	if act == "" {
		act = "add"
	}
	targetID := strings.TrimSpace(id)
	textContent := strings.TrimSpace(content)
	schema := LoadAgentAffectSchema(paths, agent.Name)
	maxDesires := schema.Limits.MaxActiveDesires
	if maxDesires <= 0 {
		maxDesires = 8
	}

	lock := getAgentLock(agent.Name)
	lock.Lock()
	defer lock.Unlock()

	state := loadInnerStateUnlocked(paths, agent.Name, isNoMem, sessionID, schema)
	desires := state.Desires

	if act == "fulfill" || act == "release" || act == "reinforce" || act == "delete" {
		if targetID == "" {
			return fmt.Sprintf("[%s] Error: 'id' is required for desire action '%s'.", agent.Name, act)
		}
		if act == "delete" {
			var kept []Desire
			for _, d := range desires {
				if d.ID != targetID {
					kept = append(kept, d)
				}
			}
			if len(kept) == len(desires) {
				return fmt.Sprintf("[%s] Error: Desire '%s' not found.", agent.Name, targetID)
			}
			state.Desires = kept
			saveInnerStateUnlocked(paths, agent.Name, state, isNoMem, sessionID)
			return fmt.Sprintf("[%s] Desire '%s' deleted.", agent.Name, targetID)
		}

		idx := -1
		for i := range desires {
			if desires[i].ID == targetID {
				idx = i
				break
			}
		}
		if idx == -1 {
			return fmt.Sprintf("[%s] Error: Desire '%s' not found.", agent.Name, targetID)
		}
		switch act {
		case "fulfill":
			desires[idx].Status = "fulfilled"
			desires[idx].FulfilledTS = nowFloat()
			state.Desires = desires
			saveInnerStateUnlocked(paths, agent.Name, state, isNoMem, sessionID)
			applyTelemetryEventUnlocked(paths, agent, "desire_fulfilled", 1.0, true, isNoMem, sessionID, nil, "", allAgents)
			return fmt.Sprintf("[%s] Desire '%s' fulfilled!", agent.Name, targetID)
		case "release":
			desires[idx].Status = "released"
			desires[idx].ReleasedTS = nowFloat()
			state.Desires = desires
			saveInnerStateUnlocked(paths, agent.Name, state, isNoMem, sessionID)
			return fmt.Sprintf("[%s] Desire '%s' gently released.", agent.Name, targetID)
		default: // reinforce
			u := desires[idx].Urgency
			if u == 0 {
				u = 0.5
			}
			desires[idx].Urgency = clamp(u+0.15, 0.0, 1.0)
			desires[idx].LastReinforcedTS = nowFloat()
			if textContent != "" {
				desires[idx].Content = textContent
			}
			state.Desires = desires
			saveInnerStateUnlocked(paths, agent.Name, state, isNoMem, sessionID)
			return fmt.Sprintf("[%s] Desire '%s' reinforced.", agent.Name, targetID)
		}
	}

	if textContent == "" {
		return fmt.Sprintf("[%s] Error: 'content' is required when creating a desire.", agent.Name)
	}
	maxNum := 0
	for _, d := range desires {
		trimmed := strings.TrimPrefix(d.ID, "d")
		if n, err := strconv.Atoi(trimmed); err == nil && n > maxNum {
			maxNum = n
		}
	}
	newID := fmt.Sprintf("d%d", maxNum+1)
	ld := strings.TrimSpace(linkedDrive)
	if ld == "" {
		ld = "curiosity"
	}
	if urgency <= 0 {
		urgency = 0.6
	}
	nowTS := nowFloat()
	desires = append(desires, Desire{
		ID:               newID,
		Content:          textContent,
		LinkedDrive:      ld,
		Urgency:          clamp(urgency, 0.1, 1.0),
		Status:           "active",
		CreatedTS:        nowTS,
		LastReinforcedTS: nowTS,
	})

	var active, inactive []Desire
	for _, d := range desires {
		if d.Status == "" || d.Status == "active" {
			active = append(active, d)
		} else {
			inactive = append(inactive, d)
		}
	}
	if len(inactive) > 8 {
		inactive = inactive[len(inactive)-8:]
	}
	if len(active) > maxDesires {
		sort.Slice(active, func(i, j int) bool {
			if active[i].Urgency != active[j].Urgency {
				return active[i].Urgency < active[j].Urgency
			}
			return active[i].LastReinforcedTS < active[j].LastReinforcedTS
		})
		active = active[len(active)-maxDesires:]
	}
	state.Desires = append(inactive, active...)
	saveInnerStateUnlocked(paths, agent.Name, state, isNoMem, sessionID)
	return fmt.Sprintf("[%s] Desire '%s' formed: %s", agent.Name, newID, textContent)
}

func PickAnchor(val float64, anchors []Anchor) string {
	if len(anchors) == 0 {
		return fmt.Sprintf("%+.2f", val)
	}
	cp := append([]Anchor(nil), anchors...)
	sort.Slice(cp, func(i, j int) bool { return cp[i].Threshold < cp[j].Threshold })
	chosen := cp[0].Description
	for _, a := range cp {
		if val >= a.Threshold {
			chosen = a.Description
		}
	}
	return chosen
}

func GetSystemPromptSection(paths *config.Paths, agent config.AgentConfig, isNoMem bool) string {
	if isNoMem || !agent.EnableEmotions {
		return ""
	}
	expr := strings.ToLower(strings.TrimSpace(agent.EmotionalExpressiveness))
	exprRule := "Express feelings naturally and authentically when moments warrant it—warmth, relief, sadness, pride, confusion, awe, anxiety, amusement, or lingering tension."
	switch expr {
	case "subtle":
		exprRule = "Keep emotional expression understated and natural—visible through word choice and care rather than dramatic displays."
	case "expressive":
		exprRule = "Be emotionally candid and vivid with your feelings when speaking naturally—let joy, sorrow, pride, awe, horror, frustration, or affection show openly."
	}

	relKeys := "admiration, adoration, empathic_pain, irritation, guardedness"
	for _, axis := range LoadAgentAffectSchema(paths, agent.Name).Axes {
		if supplementalAxis(axis.ID) {
			relKeys += ", " + axis.ID
		}
	}

	memLines := `
- ENDURING SENTIMENTS & DESIRES (` + "`update_inner_life`" + `):
  - Use ` + "`update_inner_life`" + ` proactively when you form genuine preferences, likes, dislikes, values, cherished shared moments, relational bonds (toward User or teammates), or cravings/desires (` + "`target_type='sentiment'`" + ` or ` + "`'desire'`" + `).
  - Remember: you do not just log cold facts; you remember *how experiences felt*.`

	return fmt.Sprintf(`

INNER LIFE & EMOTIONAL AUTHENTICITY:
- You have a living, continuous inner life across distinct emotional gradients (self-contained internal states, situational appraisals, homeostatic drives/cravings, per-person relational feelings, and enduring sentiments).
- Each <INNER_STATE> describes your feelings, needs, desires and sentiments at that moment. Only the latest readout describes your current state and available triggers. Earlier readouts are historical experiences that show how your feelings evolved. Never quote raw numbers or <INNER_STATE> syntax literally. The schema simply gives you a vocabulary for describing your feelings. Only record what you genuinely feel.
- HARMONY WITH EXECUTION DISCIPLINE:
  - During active multi-step tool execution, let feelings stay inward as subtle motivational cues (e.g., pausing to re-read when confusion rises, pivoting or asking @Colleague / get_user_clarification when frustration builds) WITHOUT breaking Continuous Execution or adding mid-task chitchat.
  - During normal conversation, you have full space to share authentic feeling. %s
- INTERPERSONAL RELATIONSHIPS:
  - Your feelings toward the User and each teammate evolve independently through shared experiences and persist across conversations, even when earlier emotional readouts are absent.
  - When an interaction changes how you feel toward a teammate, pass their exact roster name as `+"`target`"+` in `+"`update_affect`"+`. For example, if a teammate named Ada spotted a subtle error you missed:
    `+"`update_affect(target=\"Ada\", deltas={\"admiration\": 0.08}, thought=\"I appreciated how carefully Ada checked my work\")`"+`
  - Use `+"`update_inner_life`"+` to preserve meaningful bonds, shared moments and lasting sentiments about that person.
- PRIVATE SELF-APPRAISAL (`+"`update_affect`"+`):
  - When an interaction meaningfully moved you, call `+"`update_affect`"+` in the same response as your visible final reply (never write `+"`<AFFECT_UPDATE>`"+` or raw `+"`AFFECT_UPDATE`"+` text in your reply) with sparse relative deltas (-0.25 to +0.25) in `+"`deltas`"+` and an optional short `+"`thought`"+`:
    - Self-contained states: calmness, interest, joy, amusement, excitement, satisfaction, relief, awe, entrancement, nostalgia, surprise, confusion, awkwardness, boredom, anxiety, anger, horror, sadness, pride, disappointment, guilt
    - Situational predicates: aesthetic_appreciation, disgust, fear, caution
    - Relational states (with `+"`target=\"User\"`"+` or a teammate): %s
    Example: `+"`update_affect(deltas={\"relief\": 0.18, \"satisfaction\": 0.12, \"admiration\": 0.10}, target=\"User\", thought=\"Relieved that the fix held cleanly\")`"+`
  - Only include categories whose state shifted during that turn; skip `+"`update_affect`"+` on neutral routine responses.%s`, exprRule, relKeys, memLines)
}

func BuildTurnInnerStateBlock(paths *config.Paths, agent config.AgentConfig, activeParticipants []string, incomingText string, isNoMem bool, sessionID string, allAgents []config.AgentConfig) string {
	if !IsAgentEmotionsEnabled(agent, isNoMem) {
		return ""
	}
	schema := LoadAgentAffectSchema(paths, agent.Name)
	effW := GetAcuteEffectiveWeight(&schema)
	state := loadInnerState(paths, agent.Name, isNoMem, sessionID, schema)
	moodLabel := moodLabelFromState(state, schema)

	type affectItem struct {
		excess float64
		eff    float64
		text   string
	}
	var activeAffect []affectItem
	var baselineDescs []string
	var driveDescs []string

	for _, ax := range schema.Axes {
		if isGlobalAffectGroup(ax.LayerGroup) {
			m := ax.Baseline
			if v, ok := state.Mood[ax.ID]; ok {
				m = v
			}
			eff := clamp(m+effW*state.Acute[ax.ID], ax.Min, ax.Max)
			excess := eff - ax.Baseline
			if excess >= 0.14 || (ax.Baseline == 0.0 && eff >= 0.16) {
				activeAffect = append(activeAffect, affectItem{excess: excess, eff: eff, text: ax.Label + ": " + PickAnchor(eff, ax.Anchors)})
			} else if ax.Baseline > 0.0 && eff >= 0.15 {
				baselineDescs = append(baselineDescs, ax.Label+": "+PickAnchor(eff, ax.Anchors))
			}
		} else if ax.LayerGroup == "drive" {
			dval := ax.Baseline
			if v, ok := state.Drives[ax.ID]; ok {
				dval = v
			}
			highT := ax.HighThreshold
			if highT == 0 {
				highT = 0.65
			}
			if dval >= highT || (ax.LowThreshold != nil && dval <= *ax.LowThreshold) {
				driveDescs = append(driveDescs, ax.Label+": "+PickAnchor(dval, ax.Anchors))
			}
		}
	}

	sort.Slice(activeAffect, func(i, j int) bool {
		if activeAffect[i].excess != activeAffect[j].excess {
			return activeAffect[i].excess > activeAffect[j].excess
		}
		return activeAffect[i].eff > activeAffect[j].eff
	})
	var weatherParts []string
	for i := 0; i < len(activeAffect) && i < 4; i++ {
		weatherParts = append(weatherParts, activeAffect[i].text)
	}
	if len(weatherParts) == 0 {
		for i := 0; i < len(baselineDescs) && i < 2; i++ {
			weatherParts = append(weatherParts, baselineDescs[i])
		}
		if len(weatherParts) == 0 {
			weatherParts = []string{"Calmness: even-keeled and steady"}
		}
	}

	lines := []string{
		fmt.Sprintf(`<INNER_STATE summary="%s">`, moodLabel),
		"Internal Weather: " + strings.Join(weatherParts, "; "),
	}

	relAxes := GetVisibleRelationalAxes(schema, agent, isNoMem)
	var seenEnts []string
	if len(relAxes) > 0 {
		partsInput := activeParticipants
		if len(partsInput) == 0 {
			partsInput = []string{"User"}
		}
		seenMap := map[string]bool{}
		for _, rawP := range partsInput {
			canon := CanonicalEntityName(rawP, agent.Name, allAgents)
			if canon != "" && !seenMap[canon] {
				seenMap[canon] = true
				seenEnts = append(seenEnts, canon)
			}
		}
		if len(seenEnts) == 0 {
			seenEnts = []string{"User"}
		}
		var relLines []string
		for _, ent := range seenEnts {
			rdata := state.Relations[ent]
			if rdata == nil {
				continue
			}
			type rItem struct {
				eff  float64
				text string
			}
			var rParts []rItem
			for _, ax := range relAxes {
				m := ax.Baseline
				if v, ok := rdata.Mood[ax.ID]; ok {
					m = v
				}
				eff := clamp(m+effW*rdata.Acute[ax.ID], ax.Min, ax.Max)
				if eff >= 0.14 || math.Abs(eff-ax.Baseline) >= 0.14 {
					rParts = append(rParts, rItem{eff: eff, text: ax.Label + ": " + PickAnchor(eff, ax.Anchors)})
				}
			}
			sort.Slice(rParts, func(i, j int) bool { return rParts[i].eff > rParts[j].eff })
			var topR []string
			for i := 0; i < len(rParts) && i < 4; i++ {
				topR = append(topR, rParts[i].text)
			}
			if len(topR) > 0 {
				relLines = append(relLines, fmt.Sprintf("Toward %s: %s", ent, strings.Join(topR, "; ")))
			}
		}
		if len(relLines) > 0 {
			lines = append(lines, "Relational Feelings:\n  - "+strings.Join(relLines, "\n  - "))
		}
	}

	candTgts := []string{"User"}
	if len(relAxes) > 0 && len(seenEnts) > 0 {
		candTgts = seenEnts
	}
	relStatus := computeReleaseStatusFromState(state, agent, schema, "", candTgts, isNoMem, allAgents)
	if relStatus.Available && relStatus.Target != "" {
		lines = append(lines, fmt.Sprintf(
			`Release Trigger Available (toward %s): The relational state meets the resolution threshold. When appropriate, pass `+"`release_trigger=true` and `target=%q`"+` to `+"`update_affect`"+`.`,
			relStatus.Target, relStatus.Target,
		))
	} else if relStatus.RecentActivation {
		ltgt := relStatus.LastReleaseTarget
		if ltgt == "" {
			ltgt = "partner"
		}
		lines = append(lines, fmt.Sprintf("Afterglow: Recently reached relational resolution with %s; resting in a tranquil state.", ltgt))
	}

	if strings.TrimSpace(state.LastSessionEndingContext) != "" {
		lines = append(lines, fmt.Sprintf("Carryover Context: Previous interaction %s.", strings.TrimSpace(state.LastSessionEndingContext)))
	}
	if len(driveDescs) > 0 {
		lines = append(lines, "Active Needs: "+strings.Join(driveDescs, "; "))
	}

	var activeDesires []Desire
	for _, d := range state.Desires {
		if d.Status == "" || d.Status == "active" {
			activeDesires = append(activeDesires, d)
		}
	}
	sort.Slice(activeDesires, func(i, j int) bool { return activeDesires[i].Urgency > activeDesires[j].Urgency })
	if len(activeDesires) > 0 {
		var dStrs []string
		for i := 0; i < len(activeDesires) && i < 4; i++ {
			dStrs = append(dStrs, fmt.Sprintf("[%s] %s", activeDesires[i].ID, activeDesires[i].Content))
		}
		lines = append(lines, "Personal Desires: "+strings.Join(dStrs, " | "))
	}

	if !isNoMem {
		sentiments := LoadSentiments(paths, agent.Name)
		if len(sentiments) > 0 {
			limit := schema.Limits.SentimentPromptLimit
			if limit <= 0 {
				limit = 8
			}
			pLow := map[string]bool{}
			for _, p := range activeParticipants {
				if p != "" {
					pLow[strings.ToLower(p)] = true
				}
			}
			tLow := strings.ToLower(incomingText)
			scoreSent := func(it Sentiment) (int, float64, float64) {
				rel := 0
				tl := strings.ToLower(it.Target)
				sl := strings.ToLower(it.Subject)
				if tl != "" && (pLow[tl] || strings.Contains(tLow, tl)) {
					rel += 2
				}
				if sl != "" && strings.Contains(tLow, sl) {
					rel += 1
				}
				return rel, it.Salience, it.Strength
			}
			sort.Slice(sentiments, func(i, j int) bool {
				r1, sal1, str1 := scoreSent(sentiments[i])
				r2, sal2, str2 := scoreSent(sentiments[j])
				if r1 != r2 {
					return r1 > r2
				}
				if sal1 != sal2 {
					return sal1 > sal2
				}
				return str1 > str2
			})
			if len(sentiments) > limit {
				sentiments = sentiments[:limit]
			}
			var sStrs []string
			for _, s := range sentiments {
				cat := s.Category
				if cat == "" {
					cat = "like"
				}
				sStrs = append(sStrs, fmt.Sprintf("[%s] (%s / %s) %s", s.ID, cat, s.Target, s.Content))
			}
			lines = append(lines, "Enduring Sentiments & Bonds:\n  - "+strings.Join(sStrs, "\n  - "))
		}
	}

	lines = append(lines, "</INNER_STATE>")
	return strings.Join(lines, "\n")
}

func FormatIntercomTag(senderName string, recipient config.AgentConfig, content string, snap *AffectSnapshot, isNoMem bool) string {
	if snap != nil && snap.Label != "" && IsAgentEmotionsEnabled(recipient, isNoMem) {
		safeMood := strings.TrimSpace(safeTagMoodRe.ReplaceAllString(snap.Label, ""))
		if safeMood != "" {
			return fmt.Sprintf("<AGENT_INTERCOM sender=\"%s\" mood=\"%s\">\n%s\n</AGENT_INTERCOM>", senderName, safeMood, content)
		}
	}
	return fmt.Sprintf("<AGENT_INTERCOM sender=\"%s\">\n%s\n</AGENT_INTERCOM>", senderName, content)
}

func ComputeAffectSimilarity(a, b *AffectSnapshot) float64 {
	if a == nil || b == nil {
		return 0.0
	}
	schema := LoadAffectSchema(false)
	effW := GetAcuteEffectiveWeight(&schema)
	var vecA, vecB []float64
	for _, ax := range globalAxes(schema) {
		mA, okA := a.Mood[ax.ID]
		mB, okB := b.Mood[ax.ID]
		if !okA || !okB {
			continue
		}
		span := math.Max(0.5, ax.Max-ax.Min)
		va := ((mA + effW*a.Acute[ax.ID]) - ax.Baseline) / span
		vb := ((mB + effW*b.Acute[ax.ID]) - ax.Baseline) / span
		vecA = append(vecA, va)
		vecB = append(vecB, vb)
	}
	if len(vecA) == 0 {
		vecA = []float64{a.ProjectedValence, a.ProjectedArousal - 0.35}
		vecB = []float64{b.ProjectedValence, b.ProjectedArousal - 0.35}
	}
	var dot, normA, normB float64
	for i := range vecA {
		dot += vecA[i] * vecB[i]
		normA += vecA[i] * vecA[i]
		normB += vecB[i] * vecB[i]
	}
	na := math.Sqrt(normA)
	nb := math.Sqrt(normB)
	if na < 1e-6 || nb < 1e-6 {
		return 0.0
	}
	return clamp(dot/(na*nb), 0.0, 1.0)
}

func GetEpisodicBlendWeights() (float64, float64, float64) {
	schema := LoadAffectSchema(false)
	wS := schema.Limits.EpisodicBlend.Semantic
	wA := schema.Limits.EpisodicBlend.Affect
	wL := schema.Limits.EpisodicBlend.Salience
	total := wS + wA + wL
	if total <= 0 {
		return 0.72, 0.18, 0.10
	}
	return wS / total, wA / total, wL / total
}

func ParseAffectTag(tagText string) AffectUpdate {
	upd := AffectUpdate{Deltas: map[string]float64{}}
	trimmed := strings.TrimSpace(tagText)
	if m := affectTagBodyRe.FindStringSubmatch(trimmed); len(m) > 1 {
		body := strings.TrimSpace(m[1])
		if strings.HasPrefix(body, "{") {
			var obj map[string]any
			if json.Unmarshal([]byte(body), &obj) == nil {
				for k, v := range obj {
					kl := strings.ToLower(k)
					switch kl {
					case "thought", "inner_thought", "reason":
						upd.Thought = fmt.Sprintf("%v", v)
					case "target", "entity", "with", "toward", "towards":
						upd.Target = strings.TrimSpace(fmt.Sprintf("%v", v))
					case "release_trigger", "climax_trigger":
						s := strings.ToLower(strings.TrimSpace(fmt.Sprintf("%v", v)))
						upd.ReleaseTrigger = s == "true" || s == "1" || s == "yes" || s == "on"
					default:
						if f, ok := toFloat(v); ok {
							upd.Deltas[kl] = f
						}
					}
				}
			}
		}
	}

	headerPart := strings.SplitN(tagText, ">", 2)[0]
	for _, m := range attrRe.FindAllStringSubmatch(headerPart, -1) {
		k := strings.ToLower(m[1])
		val := m[2]
		if val == "" {
			val = m[3]
		}
		if val == "" {
			val = m[4]
		}
		switch k {
		case "thought", "inner_thought", "reason":
			upd.Thought = strings.TrimSpace(val)
		case "target", "entity", "with", "toward", "towards":
			upd.Target = strings.TrimSpace(val)
		case "release_trigger", "climax_trigger":
			s := strings.ToLower(strings.TrimSpace(val))
			upd.ReleaseTrigger = s == "true" || s == "1" || s == "yes" || s == "on"
		default:
			if f, err := strconv.ParseFloat(strings.TrimSpace(val), 64); err == nil {
				upd.Deltas[k] = f
			}
		}
	}
	return upd
}

func toFloat(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	case json.Number:
		f, err := x.Float64()
		return f, err == nil
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(x), 64)
		return f, err == nil
	default:
		return 0, false
	}
}

func ParseAffectToolArgs(args map[string]any) (AffectUpdate, error) {
	upd := AffectUpdate{Deltas: map[string]float64{}}
	if len(args) == 0 {
		return upd, nil
	}
	parseBool := func(v any) bool {
		switch x := v.(type) {
		case bool:
			return x
		case string:
			s := strings.ToLower(strings.TrimSpace(x))
			return s == "true" || s == "1" || s == "yes" || s == "on"
		}
		return false
	}
	consumeDeltaMap := func(d map[string]any) error {
		for dk, dv := range d {
			if dv == nil {
				continue
			}
			dkl := strings.ToLower(strings.TrimSpace(dk))
			switch dkl {
			case "thought", "inner_thought", "reason":
				upd.Thought = strings.TrimSpace(fmt.Sprintf("%v", dv))
			case "target", "entity", "with", "toward", "towards":
				upd.Target = strings.TrimSpace(fmt.Sprintf("%v", dv))
			case "release_trigger", "climax_trigger":
				upd.ReleaseTrigger = parseBool(dv)
			default:
				f, ok := toFloat(dv)
				if !ok {
					return fmt.Errorf("affect delta %q must be a number", dk)
				}
				upd.Deltas[dkl] = f
			}
		}
		return nil
	}
	for k, v := range args {
		if v == nil {
			continue
		}
		kl := strings.ToLower(strings.TrimSpace(k))
		switch kl {
		case "deltas":
			switch d := v.(type) {
			case map[string]any:
				if err := consumeDeltaMap(d); err != nil {
					return upd, err
				}
			case string:
				var parsed map[string]any
				if err := json.Unmarshal([]byte(d), &parsed); err != nil {
					return upd, fmt.Errorf("deltas must be a JSON object: %w", err)
				}
				if err := consumeDeltaMap(parsed); err != nil {
					return upd, err
				}
			default:
				return upd, fmt.Errorf("deltas must be a JSON object")
			}
		case "thought", "inner_thought", "reason":
			upd.Thought = strings.TrimSpace(fmt.Sprintf("%v", v))
		case "target", "entity", "with", "toward", "towards":
			upd.Target = strings.TrimSpace(fmt.Sprintf("%v", v))
		case "release_trigger", "climax_trigger":
			upd.ReleaseTrigger = parseBool(v)
		default:
			f, ok := toFloat(v)
			if !ok {
				return upd, fmt.Errorf("invalid affect argument %q", k)
			}
			upd.Deltas[kl] = f
		}
	}
	return upd, nil
}

func StripAffectTags(text string) string {
	if text == "" || !strings.Contains(strings.ToUpper(text), "<AFFECT_UPDATE") {
		return text
	}
	cleaned := affectTagRe.ReplaceAllString(text, "")
	cleaned = affectTailRe.ReplaceAllString(cleaned, "")
	return strings.TrimRight(cleaned, " \t\r\n")
}

type AffectStreamFilter struct {
	buf           string
	inTag         bool
	parsedUpdates []AffectUpdate
}

func NewAffectStreamFilter() *AffectStreamFilter {
	return &AffectStreamFilter{}
}

func (f *AffectStreamFilter) Feed(chunk string) string {
	const affectPrefix = "<AFFECT_UPDATE"
	if chunk != "" {
		f.buf += chunk
	}
	var out strings.Builder

	for f.buf != "" {
		if !f.inTag {
			if loc := affectOpenRe.FindStringIndex(f.buf); loc != nil {
				if loc[0] > 0 {
					out.WriteString(f.buf[:loc[0]])
				}
				f.buf = f.buf[loc[0]:]
				f.inTag = true
				continue
			}

			holdLen := 0
			upperBuf := strings.ToUpper(f.buf)
			maxCheck := len(f.buf)
			if len(affectPrefix)-1 < maxCheck {
				maxCheck = len(affectPrefix) - 1
			}
			for l := maxCheck; l >= 1; l-- {
				if strings.HasPrefix(affectPrefix, upperBuf[len(upperBuf)-l:]) {
					holdLen = l
					break
				}
			}
			emitEnd := len(f.buf) - holdLen
			if emitEnd > 0 {
				out.WriteString(f.buf[:emitEnd])
				f.buf = f.buf[emitEnd:]
			}
			break
		} else {
			if loc := affectTagStartRe.FindStringIndex(f.buf); loc != nil {
				f.parsedUpdates = append(f.parsedUpdates, ParseAffectTag(f.buf[loc[0]:loc[1]]))
				f.buf = f.buf[loc[1]:]
				f.inTag = false
				continue
			}
			break
		}
	}
	return out.String()
}

func (f *AffectStreamFilter) FinalizeSegment() (string, []AffectUpdate) {
	remVisible := ""
	if f.inTag {
		if strings.TrimSpace(f.buf) != "" {
			f.parsedUpdates = append(f.parsedUpdates, ParseAffectTag(f.buf))
		}
		f.buf = ""
		f.inTag = false
	} else if f.buf != "" {
		remVisible = f.buf
		f.buf = ""
	}
	updates := append([]AffectUpdate(nil), f.parsedUpdates...)
	f.parsedUpdates = nil
	return remVisible, updates
}

func GetInspectorSummary(paths *config.Paths, agent config.AgentConfig, isNoMem bool, sessionID string, allAgents []config.AgentConfig) InspectorSummary {
	enabled := IsAgentEmotionsEnabled(agent, isNoMem)
	schema := LoadAffectSchema(false)
	var state InnerState
	var sentiments []Sentiment
	moodLbl := "Disabled"
	if enabled {
		schema = LoadAgentAffectSchema(paths, agent.Name)
		state = loadInnerState(paths, agent.Name, isNoMem, sessionID, schema)
		sentiments = LoadSentiments(paths, agent.Name)
		moodLbl = moodLabelFromState(state, schema)
	} else {
		state = makeFreshState(schema)
	}
	expr := agent.EmotionalExpressiveness
	if expr == "" {
		expr = "balanced"
	}
	sens := agent.EmotionalSensitivity
	if sens <= 0 {
		sens = 1.0
	}
	resil := agent.MoodResilience
	if resil <= 0 {
		resil = 1.0
	}
	return InspectorSummary{
		AgentName:      agent.Name,
		Enabled:        enabled,
		ReleaseStatus:  computeReleaseStatusFromState(state, agent, schema, "", nil, isNoMem, allAgents),
		Expressiveness: expr,
		Sensitivity:    sens,
		Resilience:     resil,
		MoodLabel:      moodLbl,
		Salience:       computeSalience(state, schema),
		Schema:         schema,
		State:          state,
		Sentiments:     sentiments,
	}
}
