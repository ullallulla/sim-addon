package worker

import (
	"encoding/json"

	"needsim/protocol"
)

// A Retribution Paladin has no learned choice to collect: the engine's class options are empty and the APL decides
// seals, auras and judgements itself.
func retributionOptions(protocol.Character) map[string]any {
	return map[string]any{"options": map[string]any{"classOptions": map[string]any{}}}
}

func validateRetributionOptions(player map[string]json.RawMessage) *protocol.Error {
	var options struct {
		Options *struct {
			ClassOptions *json.RawMessage `json:"classOptions"`
		} `json:"options"`
	}
	if json.Unmarshal(player["retributionPaladin"], &options) != nil || options.Options == nil || options.Options.ClassOptions == nil {
		return problem("invalid_native_input", "Retribution Paladin options.classOptions must be present.")
	}
	return nil
}

func retributionAssumptions(rotation string) func(protocol.Character, *RunOptions, *itemCatalog) []string {
	return func(protocol.Character, *RunOptions, *itemCatalog) []string {
		if rotation != "holy_shock" {
			return nil
		}
		return []string{"The Holy Shock rotation swaps weapons from an item-swap set (upstream's uses Shin Blade) that an export cannot carry, so here its swap actions do nothing; upstream's own run, with the swap set, scores about 1.4% to 2.6% higher."}
	}
}
