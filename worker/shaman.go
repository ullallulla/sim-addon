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

// An Enhancement Shaman's one learned choice is the main-hand weapon imbue, which an export does not carry and which
// moves DPS a great deal. The reference uses upstream's primary option set, Windfury Weapon, and says so.
func enhancementShamanOptions(protocol.Character) map[string]any {
	return map[string]any{"options": map[string]any{"classOptions": map[string]any{"imbueMh": "WindfuryWeapon"}}}
}

func validateEnhancementShamanOptions(player map[string]json.RawMessage) *protocol.Error {
	var options struct {
		Options *struct {
			ClassOptions *struct {
				ImbueMh string `json:"imbueMh"`
			} `json:"classOptions"`
		} `json:"options"`
	}
	if json.Unmarshal(player["enhancementShaman"], &options) != nil || options.Options == nil || options.Options.ClassOptions == nil || options.Options.ClassOptions.ImbueMh == "" {
		return problem("invalid_native_input", "Enhancement Shaman options.classOptions.imbueMh must be present.")
	}
	return nil
}

// shamanImbues are the engine's weapon imbues a run can choose.
var shamanImbues = []string{"WindfuryWeapon", "FlametongueWeapon", "FrostbrandWeapon", "RockbiterWeapon"}

func enhancementShamanAssumptions(_ protocol.Character, options *RunOptions, _ *itemCatalog) []string {
	if options != nil && options.Imbue != "" {
		return []string{"The main-hand weapon imbue was set to " + words(options.Imbue) + " on the dashboard; it is not read from the game."}
	}
	return []string{"The main-hand weapon imbue is assumed to be Windfury Weapon, upstream's primary option set; your actual imbue is not read from the game and Flametongue, Frostbrand or Rockbiter score very differently in upstream's own runs."}
}
