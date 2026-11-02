package worker

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"needsim/protocol"
	"needsim/worker/fixtures"
	"needsim/worker/talents"
)

// specDefinition describes one class specialization the engine knows. Specs are
// recognized from talents and named explicitly by the export settings, but only
// those marked Verified can be simulated: each verified spec needs its own
// rotation, options and reference run (chunks 23–25). The table of recognized
// specs, their talent trees and engine spec directories follows the official
// WoWSims exporter addon (github.com/wowsims/exporter, MIT) and the engine's
// proto.Player spec field list.
type specDefinition struct {
	Class       string // addon class token, e.g. "WARRIOR"
	Name        string // rotation name in the export settings, e.g. "fury"
	EngineClass string // proto Class, e.g. "ClassWarrior"
	EngineSpec  string // proto Spec, e.g. "SpecDpsWarrior"
	PlayerField string // field of the native player holding spec options
	Trees       []int  // talent trees whose dominance identifies the spec
	Chunk       string // where support for an unverified spec is planned

	Verified bool
	// The fields below apply to verified specs only.
	//
	// Template returns the reference native job whose rotation, consumables,
	// encounter and simulation settings every export of this spec starts from.
	Template func() string
	// Presets are the simulation presets an export may select.
	Presets []preset
	// BuildOptions produces the native options block from the export.
	BuildOptions func(c protocol.Character) map[string]any
	Requires     *requiredTalent
	// Loadout is the weapon arrangement the validated rotation uses: dual wield
	// (two one-handed weapons) or two_handed (one two-hander, empty off hand).
	Loadout string
	// ValidateOptions checks the spec's native options block.
	ValidateOptions func(player map[string]json.RawMessage) *protocol.Error
	// CheckCharacter refuses an export that lacks a learned choice this class's
	// options need. Nil when the class collects none.
	CheckCharacter func(c protocol.Character) *protocol.Error
}

// preset is a named simulation preset. Consumables presets copy the template's
// consumables; if those include an explosive the character needs Engineering 300.
type preset struct {
	Name        string
	Consumables bool
}

func (s specDefinition) preset(name string) (preset, bool) {
	for _, candidate := range s.Presets {
		if candidate.Name == name {
			return candidate, true
		}
	}
	return preset{}, false
}

func (s specDefinition) presetNames() []string {
	names := make([]string, len(s.Presets))
	for i, candidate := range s.Presets {
		names[i] = candidate.Name
	}
	return names
}

// requiredTalent is a talent the spec's rotation depends on, found by spell ID
// rather than position so reordering the mapping cannot change what is required.
type requiredTalent struct {
	Tree    int
	SpellID int
	Name    string
}

const (
	loadoutDualWield = "dual_wield"
	loadoutTwoHanded = "two_handed"
	// mortalStrikeSpellID is the Arms capstone the validated rotation depends on.
	mortalStrikeSpellID = 12294
)

func (s specDefinition) Key() string { return strings.ToLower(s.Class) + "/" + s.Name }

var specs = []specDefinition{
	{Class: "DRUID", Name: "balance", EngineClass: "ClassDruid", EngineSpec: "SpecBalanceDruid", PlayerField: "balanceDruid", Trees: []int{0}, Chunk: "24"},
	{Class: "DRUID", Name: "feral_cat", EngineClass: "ClassDruid", EngineSpec: "SpecFeralCatDruid", PlayerField: "feralCatDruid", Trees: []int{1}, Chunk: "23"},
	{Class: "DRUID", Name: "feral_bear", EngineClass: "ClassDruid", EngineSpec: "SpecFeralBearDruid", PlayerField: "feralBearDruid", Trees: []int{1}, Chunk: "25"},
	{Class: "DRUID", Name: "restoration", EngineClass: "ClassDruid", EngineSpec: "SpecRestorationDruid", PlayerField: "restorationDruid", Trees: []int{2}, Chunk: "25"},
	{Class: "HUNTER", Name: "beast_mastery", EngineClass: "ClassHunter", EngineSpec: "SpecHunter", PlayerField: "hunter", Trees: []int{0}, Chunk: "23"},
	{Class: "HUNTER", Name: "marksmanship", EngineClass: "ClassHunter", EngineSpec: "SpecHunter", PlayerField: "hunter", Trees: []int{1}, Chunk: "23"},
	{Class: "HUNTER", Name: "survival", EngineClass: "ClassHunter", EngineSpec: "SpecHunter", PlayerField: "hunter", Trees: []int{2}, Chunk: "23"},
	{Class: "MAGE", Name: "arcane", EngineClass: "ClassMage", EngineSpec: "SpecMage", PlayerField: "mage", Trees: []int{0}, Chunk: "24"},
	{Class: "MAGE", Name: "fire", EngineClass: "ClassMage", EngineSpec: "SpecMage", PlayerField: "mage", Trees: []int{1}, Chunk: "24"},
	{Class: "MAGE", Name: "frost", EngineClass: "ClassMage", EngineSpec: "SpecMage", PlayerField: "mage", Trees: []int{2}, Chunk: "24"},
	{Class: "PALADIN", Name: "holy", EngineClass: "ClassPaladin", EngineSpec: "SpecHolyPaladin", PlayerField: "holyPaladin", Trees: []int{0}, Chunk: "25"},
	{Class: "PALADIN", Name: "protection", EngineClass: "ClassPaladin", EngineSpec: "SpecProtectionPaladin", PlayerField: "protectionPaladin", Trees: []int{1}, Chunk: "25"},
	{Class: "PALADIN", Name: "retribution", EngineClass: "ClassPaladin", EngineSpec: "SpecRetributionPaladin", PlayerField: "retributionPaladin", Trees: []int{2}, Chunk: "23"},
	{Class: "PRIEST", Name: "shadow", EngineClass: "ClassPriest", EngineSpec: "SpecDpsPriest", PlayerField: "dpsPriest", Trees: []int{2}, Chunk: "24"},
	{Class: "PRIEST", Name: "holy_discipline", EngineClass: "ClassPriest", EngineSpec: "SpecHealerPriest", PlayerField: "healerPriest", Trees: []int{0, 1}, Chunk: "25"},
	{Class: "ROGUE", Name: "assassination", EngineClass: "ClassRogue", EngineSpec: "SpecRogue", PlayerField: "rogue", Trees: []int{0}, Chunk: "23",
		Verified: true, Template: fixtures.Rogue, BuildOptions: rogueOptions, Loadout: loadoutDualWield,
		// No unbuffed preset: the poisons are consumables and would be dropped silently.
		Presets:         []preset{{Name: "assassination-reference-v1", Consumables: true}},
		ValidateOptions: validateRogueOptions},
	{Class: "ROGUE", Name: "combat", EngineClass: "ClassRogue", EngineSpec: "SpecRogue", PlayerField: "rogue", Trees: []int{1}, Chunk: "23",
		Verified: true, Template: fixtures.Rogue, BuildOptions: rogueOptions, Loadout: loadoutDualWield,
		// No unbuffed preset: the poisons are consumables and would be dropped silently.
		Presets:         []preset{{Name: "combat-reference-v1", Consumables: true}},
		ValidateOptions: validateRogueOptions},
	{Class: "ROGUE", Name: "subtlety", EngineClass: "ClassRogue", EngineSpec: "SpecRogue", PlayerField: "rogue", Trees: []int{2}, Chunk: "23",
		Verified: true, Template: fixtures.Rogue, BuildOptions: rogueOptions, Loadout: loadoutDualWield,
		// No unbuffed preset: the poisons are consumables and would be dropped silently.
		Presets:         []preset{{Name: "subtlety-reference-v1", Consumables: true}},
		ValidateOptions: validateRogueOptions},
	{Class: "SHAMAN", Name: "elemental", EngineClass: "ClassShaman", EngineSpec: "SpecElementalShaman", PlayerField: "elementalShaman", Trees: []int{0}, Chunk: "24"},
	{Class: "SHAMAN", Name: "enhancement", EngineClass: "ClassShaman", EngineSpec: "SpecEnhancementShaman", PlayerField: "enhancementShaman", Trees: []int{1}, Chunk: "23"},
	{Class: "SHAMAN", Name: "restoration", EngineClass: "ClassShaman", EngineSpec: "SpecRestorationShaman", PlayerField: "restorationShaman", Trees: []int{2}, Chunk: "25"},
	{Class: "WARLOCK", Name: "affliction", EngineClass: "ClassWarlock", EngineSpec: "SpecWarlock", PlayerField: "warlock", Trees: []int{0}, Chunk: "24"},
	{Class: "WARLOCK", Name: "demonology", EngineClass: "ClassWarlock", EngineSpec: "SpecWarlock", PlayerField: "warlock", Trees: []int{1}, Chunk: "24"},
	{Class: "WARLOCK", Name: "destruction", EngineClass: "ClassWarlock", EngineSpec: "SpecWarlock", PlayerField: "warlock", Trees: []int{2}, Chunk: "24"},
	{Class: "WARRIOR", Name: "arms", EngineClass: "ClassWarrior", EngineSpec: "SpecDpsWarrior", PlayerField: "dpsWarrior", Trees: []int{0}, Chunk: "23",
		Verified: true, Template: fixtures.WarriorArms, BuildOptions: warriorOptions, Loadout: loadoutTwoHanded,
		Presets: []preset{{Name: "arms-reference-v1", Consumables: true}, {Name: "unbuffed-v1"}},
		// Arms' APL is built around Mortal Strike.
		Requires:        &requiredTalent{Tree: 0, SpellID: mortalStrikeSpellID, Name: "Mortal Strike"},
		ValidateOptions: validateWarriorOptions, CheckCharacter: checkWarriorCharacter},
	{Class: "WARRIOR", Name: "fury", EngineClass: "ClassWarrior", EngineSpec: "SpecDpsWarrior", PlayerField: "dpsWarrior", Trees: []int{1},
		Verified: true, Template: fixtures.WarriorFury, BuildOptions: warriorOptions, Loadout: loadoutDualWield,
		Presets: []preset{{Name: "fury-reference-v1", Consumables: true}, {Name: "unbuffed-v1"}},
		// Fury's APL calls Bloodthirst; a build without it must not quietly use it.
		Requires:        &requiredTalent{Tree: 1, SpellID: bloodthirstSpellID, Name: "Bloodthirst"},
		ValidateOptions: validateWarriorOptions, CheckCharacter: checkWarriorCharacter},
	{Class: "WARRIOR", Name: "protection", EngineClass: "ClassWarrior", EngineSpec: "SpecProtectionWarrior", PlayerField: "protectionWarrior", Trees: []int{2}, Chunk: "25"},
}

// rogueOptions builds the Rogue options block. The engine has no learned class
// choices to set: RogueOptions is empty at the pinned revision.
func rogueOptions(protocol.Character) map[string]any {
	return map[string]any{"options": map[string]any{"classOptions": map[string]any{}}}
}

func validateRogueOptions(player map[string]json.RawMessage) *protocol.Error {
	var options struct {
		Options *struct {
			ClassOptions *json.RawMessage `json:"classOptions"`
		} `json:"options"`
	}
	if json.Unmarshal(player["rogue"], &options) != nil || options.Options == nil || options.Options.ClassOptions == nil {
		return problem("invalid_native_input", "Rogue options.classOptions must be present.")
	}
	return nil
}

func checkWarriorCharacter(c protocol.Character) *protocol.Error {
	if c.Warrior == nil || c.Warrior.HasBattleShoutRank7 == nil {
		return exportProblem("character.warrior", "The learned Battle Shout rank must be collected explicitly.")
	}
	return nil
}

// warriorOptions builds the learned class options shared by the Warrior specs.
func warriorOptions(c protocol.Character) map[string]any {
	return map[string]any{"options": map[string]any{"classOptions": map[string]any{
		"defaultStance": "WarriorStanceBerserker", "startingRage": 0, "stanceSnapshot": false, "hasBsT2": false,
		"useBattleShout": true, "queueDelay": 0, "hasBattleShoutRank7": *c.Warrior.HasBattleShoutRank7}}}
}

func validateWarriorOptions(player map[string]json.RawMessage) *protocol.Error {
	var options struct {
		Options *struct {
			ClassOptions *struct {
				DefaultStance string `json:"defaultStance"`
			} `json:"classOptions"`
		} `json:"options"`
	}
	if json.Unmarshal(player["dpsWarrior"], &options) != nil || options.Options == nil || options.Options.ClassOptions == nil {
		return problem("invalid_native_input", "Warrior options.classOptions must be present.")
	}
	stance := options.Options.ClassOptions.DefaultStance
	if stance != "WarriorStanceBerserker" && stance != "WarriorStanceBattle" {
		return problem("invalid_native_input", "Warrior defaultStance must be Battle or Berserker.")
	}
	return nil
}

func specsOfClass(class string) []specDefinition {
	var found []specDefinition
	for _, spec := range specs {
		if spec.Class == class {
			found = append(found, spec)
		}
	}
	return found
}

// resolveSpec turns an export's class and the explicitly selected rotation into
// a verified specialization, refusing every other combination with a message
// that says what is recognized and what is not. Nothing is ever chosen silently.
func resolveSpec(class, rotation string) (specDefinition, *protocol.Error) {
	candidates := specsOfClass(class)
	if len(candidates) == 0 {
		return specDefinition{}, problem("unsupported_character", "The class is not one the engine simulates.")
	}
	verified := false
	chunks := map[string]bool{}
	for _, spec := range candidates {
		verified = verified || spec.Verified
		if spec.Chunk != "" {
			chunks[spec.Chunk] = true
		}
	}
	if !verified {
		// A class with no verified spec has no rotation the user could choose.
		var planned []string
		for chunk := range chunks {
			planned = append(planned, chunk)
		}
		sort.Strings(planned)
		return specDefinition{}, problem("unsupported_character", fmt.Sprintf("%s is recognized but not verified yet (planned in chunk %s). Only level-60 %s can be simulated today.", titleCase(class), strings.Join(planned, ", "), verifiedSummary()))
	}
	var names []string
	for _, spec := range candidates {
		names = append(names, spec.Name)
		if spec.Name != rotation {
			continue
		}
		if !spec.Verified {
			return specDefinition{}, problem("unsupported_export_settings", fmt.Sprintf("%s %s is recognized but not verified yet (planned in chunk %s). Only verified specs can be simulated.", titleCase(class), spec.Name, spec.Chunk))
		}
		return spec, nil
	}
	return specDefinition{}, problem("unsupported_export_settings", fmt.Sprintf("Select a rotation explicitly for this class: %s. Verified for this class: %s.", strings.Join(names, ", "), strings.Join(verifiedNames(candidates), ", ")))
}

// verifiedNames lists the verified specs among the candidates, by rotation name.
func verifiedNames(candidates []specDefinition) []string {
	var names []string
	for _, spec := range candidates {
		if spec.Verified {
			names = append(names, spec.Name)
		}
	}
	return names
}

// verifiedSummary describes every verified spec for messages, built from the
// registry so it can never lag behind it: "Rogue assassination, combat; Warrior arms, fury".
func verifiedSummary() string {
	byClass := map[string][]string{}
	var order []string
	for _, spec := range specs {
		if !spec.Verified {
			continue
		}
		if _, seen := byClass[spec.Class]; !seen {
			order = append(order, spec.Class)
		}
		byClass[spec.Class] = append(byClass[spec.Class], spec.Name)
	}
	sort.Strings(order)
	parts := make([]string, len(order))
	for i, class := range order {
		sort.Strings(byClass[class])
		parts[i] = titleCase(class) + " " + strings.Join(byClass[class], ", ")
	}
	return strings.Join(parts, "; ")
}

// titleCase renders a class token or spec name for a message: "WARRIOR" and
// "feral_cat" become "Warrior" and "Feral cat".
func titleCase(name string) string {
	name = strings.ReplaceAll(strings.ToLower(name), "_", " ")
	return strings.ToUpper(name[:1]) + name[1:]
}

// specsByTalents lists every recognized spec of the class whose talent tree
// holds the most points. A tie, or an empty build, identifies none: callers must
// then rely on the explicit selection alone.
func specsByTalents(class string, treePoints []int) []specDefinition {
	dominant, best, tied := -1, 0, false
	for tree, points := range treePoints {
		switch {
		case points > best:
			dominant, best, tied = tree, points, false
		case points == best && points > 0:
			tied = true
		}
	}
	if dominant < 0 || tied {
		return nil
	}
	var found []specDefinition
	for _, spec := range specsOfClass(class) {
		for _, tree := range spec.Trees {
			if tree == dominant {
				found = append(found, spec)
			}
		}
	}
	return found
}

// talentRank reads one talent's rank out of a positional talent string, found
// by spell ID in the class mapping.
func talentRank(mapping *talents.Mapping, talentsString string, tree, spellID int) int {
	parts := strings.Split(talentsString, "-")
	if tree >= len(parts) || tree >= len(mapping.Trees) {
		return 0
	}
	for position, node := range mapping.Trees[tree] {
		if node.SpellID == spellID && position < len(parts[tree]) {
			return int(parts[tree][position] - '0')
		}
	}
	return 0
}

// specForNativePlayer finds the verified spec a native player describes. Specs
// can share a player field (Arms and Fury are both dpsWarrior), so the talent
// string decides: exactly one verified spec's required talent must be present.
// No match, or more than one, identifies nothing.
func specForNativePlayer(class string, player map[string]json.RawMessage, talentsString, revision string) (specDefinition, bool) {
	var found []specDefinition
	for _, spec := range specs {
		if !spec.Verified || spec.EngineClass != class {
			continue
		}
		if _, present := player[spec.PlayerField]; !present {
			continue
		}
		if spec.Requires != nil {
			mapping, failure := loadTalentMapping(spec.Class, revision)
			if failure != nil || talentRank(mapping, talentsString, spec.Requires.Tree, spec.Requires.SpellID) == 0 {
				continue
			}
		}
		found = append(found, spec)
	}
	if len(found) == 0 {
		return specDefinition{}, false
	}
	// Specs that share a player field and have no distinguishing talent (the
	// three Rogue trees, which share one upstream APL) behave identically once
	// converted, so any of them describes the native player. A mix with a
	// spec that does require a talent is still ambiguous.
	for _, other := range found[1:] {
		if len(found) > 1 && (other.Requires != nil || found[0].Requires != nil || other.EngineSpec != found[0].EngineSpec || other.PlayerField != found[0].PlayerField || other.Loadout != found[0].Loadout) {
			return specDefinition{}, false
		}
	}
	return found[0], true
}

// describeSpecs names the specs a build's talent points suggest, for messages.
func describeSpecs(class string, treePoints []int) string {
	found := specsByTalents(class, treePoints)
	if len(found) == 0 {
		return "no single specialization"
	}
	names := make([]string, len(found))
	for i, spec := range found {
		names[i] = spec.Name
	}
	return strings.Join(names, " or ")
}
