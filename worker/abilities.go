package worker

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Ability is one source of damage in a run: a spell, an item, an auto attack, or a pet's
// attack. Counts are per fight (averaged over the iterations) and DPS is the damage it
// adds to the target per second. The abilities of a run add up to its DPS.
type Ability struct {
	Name   string  `json:"name"`
	Kind   string  `json:"kind"`             // spell, item or other
	Source string  `json:"source,omitempty"` // the pet's name; empty for the player
	ID     int     `json:"id,omitempty"`     // the spell or item ID
	Tag    int     `json:"tag,omitempty"`    // distinguishes versions of one action (the hand of an auto attack)
	Casts  float64 `json:"casts"`
	Hits   float64 `json:"hits"`
	Crits  float64 `json:"crits"`
	Misses float64 `json:"misses"`
	DPS    float64 `json:"dps"`
}

// Key identifies the same ability in two runs, so they can be compared.
func (a Ability) Key() string {
	return fmt.Sprintf("%s|%s|%d|%d|%s", a.Source, a.Kind, a.ID, a.Tag, a.Name)
}

// maxAbilities bounds what a result carries.
const maxAbilities = 60

type nativeAction struct {
	ID struct {
		SpellID int    `json:"spellId"`
		ItemID  int    `json:"itemId"`
		OtherID string `json:"otherId"`
		Tag     int    `json:"tag"`
		Rank    int    `json:"rank"`
	} `json:"id"`
	Targets []struct {
		UnitIndex int     `json:"unitIndex"`
		Casts     float64 `json:"casts"`
		Hits      float64 `json:"hits"`
		Crits     float64 `json:"crits"`
		Misses    float64 `json:"misses"`
		Damage    float64 `json:"damage"`
	} `json:"targets"`
}

type nativeUnit struct {
	Name    string         `json:"name"`
	Actions []nativeAction `json:"actions"`
}

// abilitiesFrom reads the per-ability damage out of a native result. Only damage dealt to
// the encounter's targets counts: the player's own actions also land on other units (a
// self-damaging explosive, for example), and DPS leaves those out, so they would not add up.
// The names come from the pinned spell and item tables; an ID with no name is shown as its number.
func abilitiesFrom(data []byte, iterations int, name func(kind string, id int) string) []Ability {
	var native struct {
		Raid struct {
			Parties []struct {
				Players []struct {
					nativeUnit
					Pets []nativeUnit `json:"pets"`
				} `json:"players"`
			} `json:"parties"`
		} `json:"raidMetrics"`
		Encounter struct {
			Targets []struct {
				UnitIndex int `json:"unitIndex"`
			} `json:"targets"`
		} `json:"encounterMetrics"`
		Duration float64 `json:"avgIterationDuration"`
	}
	if json.Unmarshal(data, &native) != nil || len(native.Raid.Parties) == 0 || len(native.Raid.Parties[0].Players) == 0 ||
		iterations <= 0 || !finite(native.Duration) || native.Duration <= 0 {
		return nil
	}
	enemies := map[int]bool{}
	for _, target := range native.Encounter.Targets {
		enemies[target.UnitIndex] = true
	}
	player := native.Raid.Parties[0].Players[0]
	scale := float64(iterations)
	byKey := map[string]*Ability{}
	read := func(source string, actions []nativeAction) {
		for _, action := range actions {
			ability := Ability{Source: source, Tag: action.ID.Tag}
			switch {
			case action.ID.SpellID != 0:
				ability.Kind, ability.ID = "spell", action.ID.SpellID
				ability.Name = name("spell", action.ID.SpellID)
				if action.ID.Rank > 0 {
					ability.Name += " (rank " + strconv.Itoa(action.ID.Rank) + ")"
				}
				ability.Tag = 0 // a spell's tag only separates internal variants of the same spell
			case action.ID.ItemID != 0:
				ability.Kind, ability.ID = "item", action.ID.ItemID
				ability.Name = name("item", action.ID.ItemID)
			default:
				ability.Kind, ability.Name = "other", otherActionName(action.ID.OtherID, action.ID.Tag)
				ability.Tag = 0
			}
			total := 0.0
			for _, target := range action.Targets {
				if !enemies[target.UnitIndex] {
					continue
				}
				ability.Casts += target.Casts / scale
				ability.Hits += target.Hits / scale
				ability.Crits += target.Crits / scale
				ability.Misses += target.Misses / scale
				total += target.Damage
			}
			ability.DPS = total / scale / native.Duration
			if !finite(ability.DPS) || (ability.DPS == 0 && ability.Casts == 0) {
				continue
			}
			key := ability.Key()
			if existing := byKey[key]; existing != nil {
				existing.Casts += ability.Casts
				existing.Hits += ability.Hits
				existing.Crits += ability.Crits
				existing.Misses += ability.Misses
				existing.DPS += ability.DPS
				continue
			}
			copied := ability
			byKey[key] = &copied
		}
	}
	read("", player.Actions)
	for _, pet := range player.Pets {
		read(pet.Name, pet.Actions)
	}
	abilities := make([]Ability, 0, len(byKey))
	for _, ability := range byKey {
		ability.DPS = math.Round(ability.DPS*1000) / 1000
		abilities = append(abilities, *ability)
	}
	sort.Slice(abilities, func(i, j int) bool {
		if abilities[i].DPS != abilities[j].DPS {
			return abilities[i].DPS > abilities[j].DPS
		}
		return abilities[i].Key() < abilities[j].Key()
	})
	if len(abilities) > maxAbilities {
		abilities = abilities[:maxAbilities]
	}
	return abilities
}

// otherActionName words the engine's built-in actions. The tag of an auto attack is the
// item slot of the hand that swung (14 main hand, 15 off hand).
func otherActionName(id string, tag int) string {
	switch id {
	case "OtherActionAttack":
		switch tag {
		case 14:
			return "Melee attack (main hand)"
		case 15:
			return "Melee attack (off hand)"
		}
		return "Melee attack"
	case "OtherActionShoot":
		return "Ranged auto attack"
	case "OtherActionPet":
		return "Pet"
	case "OtherActionNone", "":
		return "Other"
	}
	if name, ok := otherActionNames[id]; ok {
		return name
	}
	return wordsFromIdentifier(strings.TrimPrefix(id, "OtherAction"))
}

// otherActionNames words the rest of the engine's OtherAction values; a test holds them to the pinned schema, so an
// engine bump that adds one is noticed rather than shown raw.
var otherActionNames = map[string]string{
	"OtherActionDamageTaken": "Damage taken", "OtherActionDefensivePotion": "Defensive potion",
	"OtherActionEncounterStart": "Fight start", "OtherActionEnergyRegen": "Energy regeneration",
	"OtherActionFocusRegen": "Focus regeneration", "OtherActionHealingModel": "Incoming healing",
	"OtherActionHealthRegen": "Health regeneration", "OtherActionItemSwap": "Weapon swap", "OtherActionManaGain": "Mana gained", "OtherActionManaRegen": "Mana regeneration",
	"OtherActionMove": "Movement", "OtherActionOffensivePotion": "Offensive potion", "OtherActionPotion": "Potion",
	"OtherActionPrepull": "Before the pull", "OtherActionRageGain": "Rage gained", "OtherActionRefund": "Resource refund",
	"OtherActionResourcePotion": "Resource potion", "OtherActionWait": "Waiting",
}

// wordsFromIdentifier turns "ManaGain" into "Mana gain", so a value no table words yet still reads as words.
func wordsFromIdentifier(identifier string) string {
	var out []rune
	for i, r := range identifier {
		if i > 0 && r >= 'A' && r <= 'Z' {
			out = append(out, ' ', r+('a'-'A'))
			continue
		}
		out = append(out, r)
	}
	if len(out) == 0 {
		return "Other"
	}
	return string(out)
}

// names resolves spell and item IDs for ability breakdowns, from tables the engine's own
// database pins: spell names from its spell store inputs, item names from the item database.
func (r *Runner) abilityName(kind string, id int) string {
	switch kind {
	case "spell":
		r.spellOnce.Do(func() { r.spellNames = readSpellNames(r.manifest.SourcePath, r.manifest.InputSHA256) })
		if name := r.spellNames[id]; name != "" {
			return name
		}
		return "Spell " + strconv.Itoa(id)
	case "item":
		if catalog, failure := r.loadCatalog(); failure == nil {
			if item, ok := catalog.items[id]; ok && item.Name != "" {
				return item.Name
			}
		}
		r.consumableOnce.Do(func() { r.consumableNames = readConsumableNames(r.manifest.SourcePath) })
		if name := r.consumableNames[id]; name != "" {
			return name
		}
		return "Item " + strconv.Itoa(id)
	}
	return strconv.Itoa(id)
}

// consumablesPath is the engine's table of consumables, which are not in the item database.
const consumablesPath = "ui/features/settings/model/consumables_auto_gen.ts"

var consumableLine = regexp.MustCompile(`export const (\w+) = \{ id: (\d+) \}`)
var camelBoundary = regexp.MustCompile(`([a-z0-9])([A-Z])`)

// readConsumableNames words a consumable from its identifier in the engine's table
// ("ElixirOfTheMongoose" becomes "Elixir Of The Mongoose"). It only names a row in a
// breakdown; the file is not checksum-pinned and nothing is simulated from it.
func readConsumableNames(sourcePath string) map[int]string {
	data, err := os.ReadFile(filepath.Join(sourcePath, filepath.FromSlash(consumablesPath)))
	if err != nil || len(data) > 8*1024*1024 {
		return nil
	}
	names := map[int]string{}
	for _, match := range consumableLine.FindAllStringSubmatch(string(data), -1) {
		if id, err := strconv.Atoi(match[2]); err == nil {
			names[id] = camelBoundary.ReplaceAllString(match[1], "$1 $2")
		}
	}
	return names
}

const spellStorePath = "assets/db_inputs/spell_store_inputs.json"

// readSpellNames reads the "Names" table of the gzip-compressed spell store, after checking
// the file against the checksum the engine lock pins. Any problem leaves the names empty;
// the breakdown then shows spell numbers rather than failing a simulation.
func readSpellNames(sourcePath string, pinned map[string]string) map[int]string {
	data, err := os.ReadFile(filepath.Join(sourcePath, filepath.FromSlash(spellStorePath)))
	if err != nil || len(data) > 64*1024*1024 {
		return nil
	}
	digest := sha256.Sum256(data)
	if want := pinned[spellStorePath]; want != "" && hex.EncodeToString(digest[:]) != want {
		return nil
	}
	reader, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil
	}
	defer reader.Close()
	var store struct {
		Names map[string]string `json:"Names"`
	}
	if json.NewDecoder(io.LimitReader(reader, 256*1024*1024)).Decode(&store) != nil {
		return nil
	}
	names := make(map[int]string, len(store.Names))
	for key, name := range store.Names {
		if id, err := strconv.Atoi(key); err == nil {
			names[id] = name
		}
	}
	return names
}
