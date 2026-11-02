package worker

import (
	"encoding/json"

	"needsim/protocol"
)

// A Mage's armor is a learned choice the export does not carry (the addon reads no auras), so it is
// the option upstream's own tests use, said in every result.
const defaultMageArmor = "MageArmorMageArmor"

func mageOptions(protocol.Character) map[string]any {
	return map[string]any{"options": map[string]any{"classOptions": map[string]any{"defaultMageArmor": defaultMageArmor}}}
}

func validateMageOptions(player map[string]json.RawMessage) *protocol.Error {
	var options struct {
		Options *struct {
			ClassOptions *struct {
				Armor string `json:"defaultMageArmor"`
			} `json:"classOptions"`
		} `json:"options"`
	}
	if json.Unmarshal(player["mage"], &options) != nil || options.Options == nil || options.Options.ClassOptions == nil {
		return problem("invalid_native_input", "Mage options.classOptions must be present.")
	}
	return nil
}

func mageAssumptions(c protocol.Character, _ *RunOptions, catalog *itemCatalog) []string {
	notes := []string{"The mage armor is assumed to be Mage Armor: the export does not say which armor is up."}
	return append(notes, wandAssumption(c, catalog)...)
}

// wandAssumption says what a wand in the ranged slot costs in certainty. The engine has a Wands
// skill, but the client's skill line ID for it is unknown, so the addon cannot report the rank and
// the engine's own full-skill default applies.
func wandAssumption(c protocol.Character, catalog *itemCatalog) []string {
	entry := c.Equipment[protocol.Ranged]
	if catalog == nil || entry.Status != "equipped" || entry.Item == nil || catalog.items[entry.Item.ID].RangedType != "RangedWeaponTypeWand" {
		return nil
	}
	return []string{"The wand skill is not read from the game (its skill line ID is not known yet), so the engine's full level-60 skill is used."}
}
