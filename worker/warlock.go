package worker

import (
	"encoding/json"
	"fmt"
	"strings"

	"needsim/protocol"
	"needsim/worker/fixtures"
)

// warlockBuilds are upstream's Warlock build files (ui/specs/warlock/dps/builds). Each bundles a rotation with the
// demon, sacrifice, armor, curse and soul shards it was written for; the rotation is taken from the file unchanged.
var warlockBuilds = []string{"aff_wrack", "demo_fire_brand", "demo_shadow_brand", "destro", "sm_ruin"}

// warlockTemplateOptions reads the Warlock block out of a build's reference job.
func warlockTemplateOptions(build string) map[string]any {
	var job Job
	if json.Unmarshal([]byte(fixtures.Warlock(build)), &job) != nil {
		return nil
	}
	var input struct {
		Raid struct {
			Parties []struct {
				Players []struct {
					Warlock map[string]any `json:"warlock"`
				} `json:"players"`
			} `json:"parties"`
		} `json:"raid"`
	}
	if json.Unmarshal(job.Input, &input) != nil || len(input.Raid.Parties) == 0 || len(input.Raid.Parties[0].Players) == 0 {
		return nil
	}
	return input.Raid.Parties[0].Players[0].Warlock
}

// warlockOptions gives a build's own options: the export carries neither the demon out nor the
// armor, curse or shards, so the build's are used and said in every result.
func warlockOptions(build string) func(protocol.Character) map[string]any {
	return func(protocol.Character) map[string]any { return warlockTemplateOptions(build) }
}

func validateWarlockOptions(player map[string]json.RawMessage) *protocol.Error {
	var options struct {
		Options *struct {
			ClassOptions *json.RawMessage `json:"classOptions"`
		} `json:"options"`
	}
	if json.Unmarshal(player["warlock"], &options) != nil || options.Options == nil || options.Options.ClassOptions == nil {
		return problem("invalid_native_input", "Warlock options.classOptions must be present.")
	}
	return nil
}

func warlockAssumptions(build string) func(protocol.Character, *RunOptions, *itemCatalog) []string {
	return func(c protocol.Character, _ *RunOptions, catalog *itemCatalog) []string {
		var parts []string
		if block, _ := warlockTemplateOptions(build)["options"].(map[string]any); block != nil {
			options, _ := block["classOptions"].(map[string]any)
			for _, field := range []struct{ key, label string }{{"summon", "demon out"}, {"sacrificedDemon", "sacrificed demon"}, {"armor", "armor"}, {"curseOptions", "assigned curse"}} {
				if value, ok := options[field.key].(string); ok {
					parts = append(parts, fmt.Sprintf("%s: %s", field.label, words(value)))
				}
			}
			if shards, ok := options["soulShards"].(float64); ok {
				parts = append(parts, fmt.Sprintf("%d soul shards", int(shards)))
			}
		}
		notes := []string{fmt.Sprintf("The warlock's choices are those of the %s build, not read from the game (%s).", build, strings.Join(parts, ", "))}
		return append(notes, wandAssumption(c, catalog)...)
	}
}
