package worker

import (
	"encoding/json"

	"needsim/protocol"
)

// A Balance Druid has no learned choice to collect: the engine's only option is whom a gifted
// Innervate goes to, and the references leave it empty (Innervate on the druid itself).
func balanceDruidOptions(protocol.Character) map[string]any {
	return map[string]any{"options": map[string]any{"classOptions": map[string]any{}}}
}

func validateBalanceDruidOptions(player map[string]json.RawMessage) *protocol.Error {
	var options struct {
		Options *struct {
			ClassOptions *json.RawMessage `json:"classOptions"`
		} `json:"options"`
	}
	if json.Unmarshal(player["balanceDruid"], &options) != nil || options.Options == nil || options.Options.ClassOptions == nil {
		return problem("invalid_native_input", "Balance Druid options.classOptions must be present.")
	}
	return nil
}

func balanceDruidAssumptions(c protocol.Character, _ *RunOptions, _ *itemCatalog) []string {
	return []string{"Innervate is assumed to be cast on the druid itself, with no gifted target."}
}

// A Feral Bear's options are upstream's: it starts the fight with 25 rage, and the target is not assumed to bleed
// unless the person says so (run option AssumeBleedActive). Nothing is collected from the game.
func feralBearOptions(protocol.Character) map[string]any {
	return map[string]any{"options": map[string]any{"classOptions": map[string]any{}, "startingRage": 25}}
}

func validateFeralBearOptions(player map[string]json.RawMessage) *protocol.Error {
	var options struct {
		Options *struct {
			ClassOptions *json.RawMessage `json:"classOptions"`
		} `json:"options"`
	}
	if json.Unmarshal(player["feralBearDruid"], &options) != nil || options.Options == nil || options.Options.ClassOptions == nil {
		return problem("invalid_native_input", "Feral Bear options.classOptions must be present.")
	}
	return nil
}

func feralBearAssumptions(c protocol.Character, options *RunOptions, catalog *itemCatalog) []string {
	notes := []string{"The bear starts the fight with 25 rage, as upstream's tank settings do."}
	if options != nil && options.AssumeBleedActive {
		notes = append(notes, "The target is assumed to be bleeding whatever bleeds are on it (set under Fight and buffs), which Rend and Tear and the rotation's bleed checks then rely on.")
	} else {
		notes = append(notes, "The target bleeds only from what the bear itself puts on it.")
	}
	return append(notes, tankAssumptions(c, options, catalog)...)
}
