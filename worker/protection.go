package worker

import (
	"encoding/json"

	"needsim/protocol"
)

// A Protection Warrior's play-style options are the ones upstream's tank preset uses; only the Battle
// Shout rank is collected from the game. The T2 shout bonus is left to the engine, which applies it when
// the set is worn (upstream's own preset assumes it; a template that does cannot be a general export).
func protectionWarriorOptions(c protocol.Character) map[string]any {
	return map[string]any{"options": map[string]any{"classOptions": map[string]any{
		"defaultStance": "WarriorStanceDefensive", "startingRage": 0, "stanceSnapshot": true, "hasBsT2": false,
		"useBattleShout": true, "queueDelay": 250, "hasBattleShoutRank7": *c.Warrior.HasBattleShoutRank7}}}
}

func validateProtectionWarriorOptions(player map[string]json.RawMessage) *protocol.Error {
	var options struct {
		Options *struct {
			ClassOptions *struct {
				DefaultStance string `json:"defaultStance"`
			} `json:"classOptions"`
		} `json:"options"`
	}
	if json.Unmarshal(player["protectionWarrior"], &options) != nil || options.Options == nil || options.Options.ClassOptions == nil {
		return problem("invalid_native_input", "Protection Warrior options.classOptions must be present.")
	}
	switch options.Options.ClassOptions.DefaultStance {
	case "WarriorStanceDefensive", "WarriorStanceBattle", "WarriorStanceBerserker":
		return nil
	}
	return problem("invalid_native_input", "Warrior defaultStance must be Defensive, Battle or Berserker.")
}

func protectionWarriorAssumptions(c protocol.Character, options *RunOptions, catalog *itemCatalog) []string {
	return append([]string{"The warrior is simulated in Defensive Stance with upstream's tank settings (a 250 ms queue delay, the stance snapshot); the export does not carry how you play."},
		tankAssumptions(c, options, catalog)...)
}

// tankAssumptions are what every tank's result takes for granted about the fight.
func tankAssumptions(protocol.Character, *RunOptions, *itemCatalog) []string {
	return []string{
		"The boss is upstream's standard target (level 63, 2 second swing), the only thing hitting the tank, so damage taken is that target's damage alone.",
		"The tank is not standing in front of the boss unless you set that under Fight and buffs; upstream's tests and its page leave it off.",
	}
}

// A Protection Paladin has no learned choice to collect: the engine's class options are empty and the
// APL decides seals and auras itself.
func protectionPaladinOptions(protocol.Character) map[string]any {
	return map[string]any{"options": map[string]any{"classOptions": map[string]any{}}}
}

func validateProtectionPaladinOptions(player map[string]json.RawMessage) *protocol.Error {
	var options struct {
		Options *struct {
			ClassOptions *json.RawMessage `json:"classOptions"`
		} `json:"options"`
	}
	if json.Unmarshal(player["protectionPaladin"], &options) != nil || options.Options == nil || options.Options.ClassOptions == nil {
		return problem("invalid_native_input", "Protection Paladin options.classOptions must be present.")
	}
	return nil
}
