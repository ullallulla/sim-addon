package worker

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"needsim/protocol"
)

// Hunter class options the client reports and the engine's HunterOptions names.
// The engine's generated ammunition and quiver tables (sim/hunter/ammo_auto_gen.go)
// are the source of these item IDs; a changed table fails the pinned-source tests.

// arrowsByItemID are the arrows the engine models. The engine gives a gun the same
// ammunition damage as a bow ("a gun is taken to fire them too") and has no table for shot, so
// any other ammunition (a gun's shot) is simulated as defaultArrow unless the person picks one;
// the result says so.
var arrowsByItemID = map[int]string{
	274387: "SwiftfeatherArrow", 18042: "ThoriumHeadedArrow", 19316: "IceThreadedArrow", 10579: "ExplosiveArrow",
	11285: "JaggedArrow", 3464: "FeatheredArrow", 3030: "RazorArrow", 2515: "SharpArrow", 2512: "RoughArrow",
}

// defaultArrow stands in for ammunition the engine does not know: the engine's own usual choice
// (its tests and presets use it).
const defaultArrow = "ThoriumHeadedArrow"

// arrowNames lists the arrows best first, for the dashboard.
var arrowNames = []string{"SwiftfeatherArrow", "ThoriumHeadedArrow", "IceThreadedArrow", "ExplosiveArrow", "JaggedArrow", "FeatheredArrow", "RazorArrow", "SharpArrow", "RoughArrow"}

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

// The spells a pet's training is read from, by the ID the engine's spell data gives them
// (sim/hunter/spell_data_auto_gen.go). The addon reads the same IDs; a Go test keeps the lists equal.
const cobraReflexesSpell = 25077

// petAggressionSpells are still read by the addon, but since engine 2990867 the engine has no Pet Aggression option:
// it found no Beast Training spell in the game files that teaches it (sim/hunter/pets.go). The rank is reported and
// said in the result, not simulated.
var petAggressionSpells = []int{6311, 6314, 6315, 6316, 6317} // ranks 1 to 5

// petAttackSpeedSpells maps the Faster or Slower Attack passive a creature carries to the engine's option.
var petAttackSpeedSpells = []struct {
	ID   int
	Name string
}{
	{1263099, "FasterAttackI"}, {1263100, "FasterAttackII"}, {1263102, "FasterAttackIII"}, {1263104, "FasterAttackIV"},
	{1263107, "FasterAttackV"}, {1263109, "FasterAttackVI"}, {1263110, "FasterAttackVII"},
	{1263113, "SlowerAttackII"}, {1263114, "SlowerAttackIII"},
}

// PetTrainingSpellIDs lists every spell ID the addon reads for a pet's training, sorted.
func PetTrainingSpellIDs() []int {
	ids := []int{cobraReflexesSpell}
	ids = append(ids, petAggressionSpells...)
	for _, spell := range petAttackSpeedSpells {
		ids = append(ids, spell.ID)
	}
	sort.Ints(ids)
	return ids
}

// hunterClassOptions converts the reported ammunition, bags and pet. A pet is assumed
// to be out for the whole fight (petUptime 1); its training (Cobra Reflexes, attack-speed passives) is taken from the
// export when the addon read it, and otherwise stays at the engine's untrained default.
func hunterClassOptions(c protocol.Character) (map[string]any, *protocol.Error) {
	h := c.Hunter
	if h == nil || h.AmmoItemID == nil || h.PetFamily == nil || len(h.BagItemIDs) != 4 {
		return nil, exportProblem("character.hunter", "The ammunition, bags and pet must be collected explicitly.")
	}
	options := map[string]any{"ammo": "AmmoNone", "quiverBonus": "QuiverNone", "petType": "PetNone"}
	if *h.AmmoItemID != 0 {
		options["ammo"] = defaultArrow
		if name, ok := arrowsByItemID[*h.AmmoItemID]; ok {
			options["ammo"] = name
		}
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
		if training := h.PetTraining; training != nil {
			options["cobraReflexes"] = *training.CobraReflexes
			if id := *training.AttackSpeedSpellID; id != 0 {
				found := false
				for _, spell := range petAttackSpeedSpells {
					if spell.ID == id {
						options["petAttackSpeed"], found = spell.Name, true
					}
				}
				if !found {
					return nil, exportProblem("character.hunter.pet_training.attack_speed_spell_id", "This is not an attack-speed passive the engine models.")
				}
			}
		}
	}
	return options, nil
}

// hunterAssumptions lists what a Hunter's run takes for granted, shown with every result.
// The ammunition the person picked on the dashboard replaces whatever the game reported.
func hunterAssumptions(c protocol.Character, options *RunOptions, _ *itemCatalog) []string {
	h := c.Hunter
	if h == nil || h.AmmoItemID == nil || h.PetFamily == nil {
		return nil
	}
	var notes []string
	if options != nil && options.Ammo != "" {
		notes = append(notes, fmt.Sprintf("The ammunition was set to %s on the dashboard, whatever the game reported; the engine gives guns the same ammunition damage as bows.", words(options.Ammo)))
	} else if _, modeled := arrowsByItemID[*h.AmmoItemID]; *h.AmmoItemID != 0 && !modeled {
		notes = append(notes, fmt.Sprintf("The ammunition (item %d) is not one the engine knows (guns fire shot; its table has arrows only), so it is simulated as %s, the engine's usual choice, which it gives to guns as well. If your shot is a different tier, pick the equivalent arrow under Fight and buffs.", *h.AmmoItemID, words(defaultArrow)))
	}
	if strings.TrimSpace(*h.PetFamily) != "" {
		if training := h.PetTraining; training != nil {
			notes = append(notes, fmt.Sprintf("The pet is assumed to be out for the whole fight. Its training was read from its spell book (unverified in the live client): Cobra Reflexes %s, %s.",
				map[bool]string{true: "taught", false: "not taught"}[*training.CobraReflexes], attackSpeedPassiveText(*training.AttackSpeedSpellID)))
			if *training.PetAggression > 0 {
				notes = append(notes, fmt.Sprintf("The pet's Pet Aggression rank %d is not simulated: the engine finds no Beast Training spell in the game that teaches it.", *training.PetAggression))
			}
		} else {
			notes = append(notes, "The pet is assumed to be out for the whole fight and untrained (no Cobra Reflexes or attack-speed passive), so its damage may be understated.")
		}
	}
	return notes
}

func attackSpeedPassiveText(id int) string {
	for _, spell := range petAttackSpeedSpells {
		if spell.ID == id {
			return "the " + words(spell.Name) + " passive"
		}
	}
	return "no attack-speed passive"
}

// words turns "ThoriumHeadedArrow" into "Thorium Headed Arrow".
func words(identifier string) string {
	return camelBoundary.ReplaceAllString(identifier, "$1 $2")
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
