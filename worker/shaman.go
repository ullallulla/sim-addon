package worker

import (
	"encoding/json"

	"needsim/protocol"
)

// An Elemental Shaman has no learned choice to collect: the engine's class options are the weapon imbue and a
// shield proc rate, and upstream's suite sets neither (the Wizard Oil is a consumable). The rotation is the
// "testing" build's, taken unchanged.
func elementalShamanOptions(protocol.Character) map[string]any {
	return map[string]any{"options": map[string]any{"classOptions": map[string]any{}}}
}

func validateElementalShamanOptions(player map[string]json.RawMessage) *protocol.Error {
	var options struct {
		Options *struct {
			ClassOptions *json.RawMessage `json:"classOptions"`
		} `json:"options"`
	}
	if json.Unmarshal(player["elementalShaman"], &options) != nil || options.Options == nil || options.Options.ClassOptions == nil {
		return problem("invalid_native_input", "Elemental Shaman options.classOptions must be present.")
	}
	return nil
}

func elementalShamanAssumptions(protocol.Character, *RunOptions, *itemCatalog) []string {
	return []string{"No weapon imbue and no shield proc rate are set, as in upstream's suite; the shaman's totems are whatever the rotation casts."}
}
