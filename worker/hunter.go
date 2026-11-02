package worker

import (
	"encoding/json"
	"strings"

	"needsim/protocol"
)

// Hunter class options the client reports and the engine's HunterOptions names.
// The engine's generated ammunition and quiver tables (sim/hunter/ammo_auto_gen.go)
// are the source of these item IDs; a changed table fails the pinned-source tests.

// arrowsByItemID are the arrows the engine models. Bullets and other ammunition are
// not modeled, so they are refused rather than simulated as no ammunition.
var arrowsByItemID = map[int]string{
	274387: "SwiftfeatherArrow", 18042: "ThoriumHeadedArrow", 19316: "IceThreadedArrow", 10579: "ExplosiveArrow",
	11285: "JaggedArrow", 3464: "FeatheredArrow", 3030: "RazorArrow", 2515: "SharpArrow", 2512: "RoughArrow",
}

// quiversByItemID lists the engine's quivers, fastest first. Only one applies, so
// the fastest one found in the bag slots is used.
var quiversByItemID = []struct {
	ID   int
	Name string
}{
	{18714, "AncientSinewWrappedLamina"}, {8217, "QuickdrawQuiver"}, {7371, "HeavyQuiver"},
	{3605, "QuiverOfTheNightWatch"}, {3573, "HuntingQuiver"},
}

// petFamilies maps the English family names the client reports to the engine's.
// A localized client reports other names; those are refused, not guessed.
var petFamilies = map[string]string{
	"bat": "Bat", "bear": "Bear", "bird of prey": "BirdOfPrey", "boar": "Boar", "carrion bird": "CarrionBird",
	"cat": "Cat", "core hound": "CoreHound", "crab": "Crab", "crocolisk": "Crocilisk", "fox": "Fox",
	"gorilla": "Gorilla", "hyena": "Hyena", "raptor": "Raptor", "scorpid": "Scorpid", "spider": "Spider",
	"tallstrider": "Tallstrider", "turtle": "Turtle", "wind serpent": "WindSerpent", "wolf": "Wolf",
}

// hunterClassOptions converts the reported ammunition, bags and pet. A pet is assumed
// to be out for the whole fight (petUptime 1); its training (Cobra Reflexes, Pet
// Aggression, attack-speed passives) is not collected and stays at the engine's untrained default.
func hunterClassOptions(c protocol.Character) (map[string]any, *protocol.Error) {
	h := c.Hunter
	if h == nil || h.AmmoItemID == nil || h.PetFamily == nil || len(h.BagItemIDs) != 4 {
		return nil, exportProblem("character.hunter", "The ammunition, bags and pet must be collected explicitly.")
	}
	options := map[string]any{"ammo": "AmmoNone", "quiverBonus": "QuiverNone", "petType": "PetNone"}
	if *h.AmmoItemID != 0 {
		name, ok := arrowsByItemID[*h.AmmoItemID]
		if !ok {
			return nil, exportProblem("character.hunter.ammo_item_id", "This ammunition is not modeled by the engine (only arrows are); it is not simulated as if there were none.")
		}
		options["ammo"] = name
	}
	for _, quiver := range quiversByItemID {
		for _, bag := range h.BagItemIDs {
			if bag == quiver.ID {
				options["quiverBonus"] = quiver.Name
				goto quiverFound
			}
		}
	}
quiverFound:
	if family := strings.ToLower(strings.TrimSpace(*h.PetFamily)); family != "" {
		name, ok := petFamilies[family]
		if !ok {
			return nil, exportProblem("character.hunter.pet_family", "The pet family \""+*h.PetFamily+"\" is not one of the engine's English family names; a localized client name cannot be matched.")
		}
		options["petType"], options["petUptime"] = name, 1
	}
	return options, nil
}

func hunterOptions(c protocol.Character) map[string]any {
	options, _ := hunterClassOptions(c)
	return map[string]any{"options": map[string]any{"classOptions": options}}
}

func checkHunterCharacter(c protocol.Character) *protocol.Error {
	_, failure := hunterClassOptions(c)
	return failure
}

func validateHunterOptions(player map[string]json.RawMessage) *protocol.Error {
	var options struct {
		Options *struct {
			ClassOptions *json.RawMessage `json:"classOptions"`
		} `json:"options"`
	}
	if json.Unmarshal(player["hunter"], &options) != nil || options.Options == nil || options.Options.ClassOptions == nil {
		return problem("invalid_native_input", "Hunter options.classOptions must be present.")
	}
	return nil
}
