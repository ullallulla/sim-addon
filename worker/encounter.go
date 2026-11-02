package worker

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"

	"needsim/protocol"
	"needsim/worker/schema"
)

// The encounter features the engine has, beyond the fight length: the fight's length variation, the execute
// windows, a fight that ends when the targets' health runs out, the zone's area types, and the targets themselves
// (any number, each with its level, creature type, stats, auto-attack, and the custom inputs of the engine's own
// preset encounters: Movement, Dynamic Adds and Custom Boss).
//
// Every target is the engine's own Target message, checked against the pinned schema; nothing is invented here. The
// presets are the engine's database ones, kept in fixtures/encounters.v1.json and checked against it by a test.

//go:embed fixtures/encounters.v1.json
var encounterPresetsJSON []byte

// EncounterPreset is one of the engine's saved encounters.
type EncounterPreset struct {
	Path    string            `json:"path"`
	Targets []json.RawMessage `json:"targets"`
}

func encounterPresets() []EncounterPreset {
	var presets []EncounterPreset
	_ = json.Unmarshal(encounterPresetsJSON, &presets)
	return presets
}

// Stat indexes of the engine's UnitStats that a target uses.
const (
	statArmor  = 27
	statHealth = 29
)

const maxTargets = 10

// EncounterOptions change the fight beyond its length. Every field left out keeps the preset's value (one level 63
// mechanical target with 3731 armor, upstream's "Raid Target", which the verified results use).
type EncounterOptions struct {
	// Preset names the engine encounter the targets came from, for display ("Default/Movement"); it changes nothing by
	// itself. The targets decide the fight.
	Preset string `json:"preset,omitempty"`
	// Targets replace the preset's targets. Each is a native Target message.
	Targets []json.RawMessage `json:"targets,omitempty"`
	// DurationVariationSeconds varies each iteration's length by up to this many seconds.
	DurationVariationSeconds *float64 `json:"duration_variation_seconds,omitempty"`
	// Execute20Percent and Execute35Percent are the share of the fight (0 to 100) the targets spend at or below
	// 20% and 35% health.
	Execute20Percent *float64 `json:"execute_20_percent,omitempty"`
	Execute35Percent *float64 `json:"execute_35_percent,omitempty"`
	// UseHealth ends the fight when the targets' health is gone instead of at the duration.
	UseHealth bool `json:"use_health,omitempty"`
	// AreaTypes are the zone kinds the fight is in (engine AreaType names), which some effects depend on.
	AreaTypes []string `json:"area_types,omitempty"`
}

func (e *EncounterOptions) isZero() bool {
	return e == nil || (e.Preset == "" && len(e.Targets) == 0 && e.DurationVariationSeconds == nil && e.Execute20Percent == nil &&
		e.Execute35Percent == nil && !e.UseHealth && len(e.AreaTypes) == 0)
}

// normalize validates the encounter and returns it in a form that fingerprints equally for equal choices.
func (e *EncounterOptions) normalize(engineRevision string) (*EncounterOptions, *protocol.Error) {
	if e.isZero() {
		return nil, nil
	}
	bad := func(message string) *protocol.Error {
		return &protocol.Error{Code: "unsupported_export_settings", Message: message}
	}
	cleaned := &EncounterOptions{UseHealth: e.UseHealth}
	if e.Preset != "" {
		known := false
		for _, preset := range encounterPresets() {
			known = known || preset.Path == e.Preset
		}
		if !known && e.Preset != "Custom" {
			return nil, bad(fmt.Sprintf("%q is not an encounter the engine has.", e.Preset))
		}
		cleaned.Preset = e.Preset
	}
	number := func(name string, value *float64, low, high float64) (*float64, *protocol.Error) {
		if value == nil {
			return nil, nil
		}
		if math.IsNaN(*value) || *value < low || *value > high {
			return nil, bad(fmt.Sprintf("%s must be between %g and %g.", name, low, high))
		}
		v := *value
		return &v, nil
	}
	var failure *protocol.Error
	if cleaned.DurationVariationSeconds, failure = number("The fight length variation", e.DurationVariationSeconds, 0, MaxEncounterSeconds); failure != nil {
		return nil, failure
	}
	if cleaned.Execute20Percent, failure = number("The 20% execute share", e.Execute20Percent, 0, 100); failure != nil {
		return nil, failure
	}
	if cleaned.Execute35Percent, failure = number("The 35% execute share", e.Execute35Percent, 0, 100); failure != nil {
		return nil, failure
	}
	if len(e.Targets) > maxTargets {
		return nil, bad(fmt.Sprintf("An encounter has at most %d targets.", maxTargets))
	}
	for index, target := range e.Targets {
		normalized, err := schema.NormalizeMessage(target, engineRevision, "Target")
		if err != nil {
			return nil, bad(fmt.Sprintf("Target %d is not a valid engine target: %v", index+1, err))
		}
		var fields struct {
			Level  int       `json:"level"`
			Stats  []float64 `json:"stats"`
			Swing  float64   `json:"swingSpeed"`
			Damage float64   `json:"minBaseDamage"`
		}
		_ = json.Unmarshal(normalized, &fields)
		if fields.Level < 1 || fields.Level > 73 {
			return nil, bad(fmt.Sprintf("Target %d needs a level between 1 and 73.", index+1))
		}
		if fields.Swing < 0 || fields.Damage < 0 {
			return nil, bad(fmt.Sprintf("Target %d cannot have negative damage or swing speed.", index+1))
		}
		for _, stat := range fields.Stats {
			if stat < 0 || math.IsInf(stat, 0) {
				return nil, bad(fmt.Sprintf("Target %d cannot have negative stats.", index+1))
			}
		}
		cleaned.Targets = append(cleaned.Targets, normalized)
	}
	if e.UseHealth {
		// The engine sums the targets' health; with none it would run a zero-length fight.
		for _, target := range cleaned.Targets {
			var fields struct {
				Stats []float64 `json:"stats"`
			}
			_ = json.Unmarshal(target, &fields)
			if len(fields.Stats) <= statHealth || fields.Stats[statHealth] <= 0 {
				return nil, bad("Ending the fight by health needs every target to have health.")
			}
		}
		if len(cleaned.Targets) == 0 {
			return nil, bad("Ending the fight by health needs the targets listed with their health.")
		}
	}
	if len(e.AreaTypes) > 0 {
		names, err := schema.EnumNames(engineRevision, "AreaType")
		if err != nil {
			return nil, problem("worker_unavailable", "The engine schema is unavailable: "+err.Error())
		}
		for _, name := range e.AreaTypes {
			if !slices.Contains(names, name) || name == "AreaTypeUnknown" {
				return nil, bad(fmt.Sprintf("%q is not an area type the engine has.", name))
			}
			if !slices.Contains(cleaned.AreaTypes, name) {
				cleaned.AreaTypes = append(cleaned.AreaTypes, name)
			}
		}
		slices.Sort(cleaned.AreaTypes)
	}
	return cleaned, nil
}

// apply writes the encounter choices into the native request's encounter.
func (e *EncounterOptions) apply(encounter map[string]any) {
	if e == nil {
		return
	}
	if len(e.Targets) > 0 {
		targets := make([]any, 0, len(e.Targets))
		for _, target := range e.Targets {
			var value map[string]any
			_ = json.Unmarshal(target, &value)
			targets = append(targets, value)
		}
		encounter["targets"] = targets
	}
	if e.DurationVariationSeconds != nil {
		encounter["durationVariation"] = *e.DurationVariationSeconds
	}
	if e.Execute20Percent != nil {
		encounter["executeProportion20"] = *e.Execute20Percent / 100
	}
	if e.Execute35Percent != nil {
		encounter["executeProportion35"] = *e.Execute35Percent / 100
	}
	if e.UseHealth {
		encounter["useHealth"] = true
	}
	if len(e.AreaTypes) > 0 {
		areas := make([]any, 0, len(e.AreaTypes))
		for _, name := range e.AreaTypes {
			areas = append(areas, name)
		}
		encounter["areaTypes"] = areas
	}
}

// note words the encounter for a result, since none of it is part of upstream's recorded lines.
func (e *EncounterOptions) note() string {
	if e == nil {
		return ""
	}
	var parts []string
	if e.Preset != "" {
		parts = append(parts, e.Preset)
	}
	if len(e.Targets) > 0 {
		parts = append(parts, fmt.Sprintf("%d target(s) set by hand or from a preset", len(e.Targets)))
	}
	if e.DurationVariationSeconds != nil {
		parts = append(parts, fmt.Sprintf("fight length varying by up to %g s", *e.DurationVariationSeconds))
	}
	if e.Execute20Percent != nil {
		parts = append(parts, fmt.Sprintf("%g%% of the fight below 20%% health", *e.Execute20Percent))
	}
	if e.Execute35Percent != nil {
		parts = append(parts, fmt.Sprintf("%g%% of the fight below 35%% health", *e.Execute35Percent))
	}
	if e.UseHealth {
		parts = append(parts, "the fight ends when the targets' health runs out")
	}
	if len(e.AreaTypes) > 0 {
		parts = append(parts, "area: "+strings.Join(e.AreaTypes, ", "))
	}
	if len(parts) == 0 {
		return ""
	}
	return "The encounter was changed on the dashboard (" + strings.Join(parts, "; ") + "). The engine runs it, but upstream's recorded results only cover its default single Raid Target, so these numbers are not checked against them."
}
