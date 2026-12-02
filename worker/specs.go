package worker

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"needsim/protocol"
	"needsim/worker/fixtures"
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
	// ValidateOptions checks the spec's native options block.
	ValidateOptions func(player map[string]json.RawMessage) *protocol.Error
	// CheckCharacter refuses an export that lacks a learned choice this class's
	// options need. Nil when the class collects none.
	// ExplosiveNeedsNoEngineering marks a reference whose explosive upstream runs without Engineering
	// (its own suite uses Enchanting and Tailoring); every other explosive is taken to be an Engineering item.
	ExplosiveNeedsNoEngineering bool
	// Tank marks a tanking spec: its results carry threat and damage taken beside DPS, and the
	// reference raid names the player as its tank.
	Tank           bool
	CheckCharacter func(c protocol.Character) *protocol.Error
	// Assumptions words what a run takes for granted about this character (what the
	// engine cannot model or the export cannot say); they are shown with every result.
	Assumptions func(c protocol.Character, options *RunOptions, catalog *itemCatalog) []string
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

// upstreamStatus is how WoWSims Forever itself labels each spec's sim at the pinned revision
// (ui/sim/player/specs, a Go test keeps this equal to it): "alpha" (bugs are expected), "unlaunched" (a work
// in progress that should not be used for general purposes; none since engine f6ef2e6, where Feral Bear became
// alpha) or "gear_planner" (gear, enchants and talents only:
// upstream says no simulation is planned, which is the case for every healer).
var upstreamStatus = map[string]string{
	"SpecBalanceDruid": "alpha", "SpecFeralCatDruid": "alpha", "SpecFeralBearDruid": "alpha", "SpecRestorationDruid": "gear_planner",
	"SpecHunter": "alpha", "SpecMage": "alpha",
	"SpecHolyPaladin": "gear_planner", "SpecProtectionPaladin": "alpha", "SpecRetributionPaladin": "alpha",
	"SpecDpsPriest": "alpha", "SpecHealerPriest": "gear_planner",
	"SpecRogue": "alpha", "SpecElementalShaman": "alpha", "SpecEnhancementShaman": "alpha", "SpecRestorationShaman": "gear_planner",
	"SpecWarlock": "alpha", "SpecDpsWarrior": "alpha", "SpecProtectionWarrior": "alpha",
}

// UpstreamStatus is the spec's status in WoWSims Forever's own UI.
func (s specDefinition) UpstreamStatus() string { return upstreamStatus[s.EngineSpec] }

// GearPlannerOnly reports a spec upstream offers only as a gear planner, with no simulation planned (the healers).
func (s specDefinition) GearPlannerOnly() bool { return s.UpstreamStatus() == "gear_planner" }

// upstreamStatusNote words the status for a result, in the engine's own terms; alpha is said too, because
// "bugs are expected" is true of every spec here.
func upstreamStatusNote(s specDefinition) string {
	switch s.UpstreamStatus() {
	case "alpha":
		return "WoWSims Forever marks this spec's sim ALPHA: bugs are expected."
	case "unlaunched":
		return "WoWSims Forever marks this spec's sim a WORK IN PROGRESS: it is not fully developed and should not be used for general purposes."
	}
	return ""
}

func (s specDefinition) Key() string { return strings.ToLower(s.Class) + "/" + s.Name }

var specs = []specDefinition{
	{Class: "DRUID", Name: "balance", EngineClass: "ClassDruid", EngineSpec: "SpecBalanceDruid", PlayerField: "balanceDruid", Trees: []int{0}, Chunk: "24",
		Verified: true, Template: fixtures.DruidBalance, BuildOptions: balanceDruidOptions, ExplosiveNeedsNoEngineering: true,
		Presets:         []preset{{Name: "balance-reference-v1", Consumables: true}, {Name: "unbuffed-v1"}},
		ValidateOptions: validateBalanceDruidOptions, Assumptions: balanceDruidAssumptions},
	{Class: "DRUID", Name: "feral_cat", EngineClass: "ClassDruid", EngineSpec: "SpecFeralCatDruid", PlayerField: "feralCatDruid", Trees: []int{1}, Chunk: "23",
		Verified: true, Template: fixtures.DruidFeralCat, BuildOptions: feralCatOptions,
		Presets:         []preset{{Name: "feral_cat-reference-v1", Consumables: true}, {Name: "unbuffed-v1"}},
		ValidateOptions: validateFeralCatOptions, Assumptions: feralCatAssumptions},
	{Class: "DRUID", Name: "feral_bear", EngineClass: "ClassDruid", EngineSpec: "SpecFeralBearDruid", PlayerField: "feralBearDruid", Trees: []int{1}, Chunk: "25",
		Verified: true, Template: fixtures.DruidFeralBear, BuildOptions: feralBearOptions, Tank: true,
		Presets:         []preset{{Name: "feral_bear-reference-v1", Consumables: true}, {Name: "unbuffed-v1"}},
		ValidateOptions: validateFeralBearOptions, Assumptions: feralBearAssumptions},
	{Class: "DRUID", Name: "restoration", EngineClass: "ClassDruid", EngineSpec: "SpecRestorationDruid", PlayerField: "restorationDruid", Trees: []int{2}, Chunk: "25"},
	{Class: "HUNTER", Name: "default", EngineClass: "ClassHunter", EngineSpec: "SpecHunter", PlayerField: "hunter", Trees: []int{0, 1, 2}, Chunk: "23",
		Verified: true, Template: func() string { return fixtures.Hunter("default") }, BuildOptions: hunterOptions,
		Presets:         []preset{{Name: "default-reference-v1", Consumables: true}, {Name: "unbuffed-v1"}},
		ValidateOptions: validateHunterOptions, CheckCharacter: checkHunterCharacter, Assumptions: hunterAssumptions},
	{Class: "HUNTER", Name: "normal_weave", EngineClass: "ClassHunter", EngineSpec: "SpecHunter", PlayerField: "hunter", Trees: []int{0, 1, 2}, Chunk: "23",
		Verified: true, Template: func() string { return fixtures.Hunter("normal_weave") }, BuildOptions: hunterOptions,
		Presets:         []preset{{Name: "normal_weave-reference-v1", Consumables: true}, {Name: "unbuffed-v1"}},
		ValidateOptions: validateHunterOptions, CheckCharacter: checkHunterCharacter, Assumptions: hunterAssumptions},
	{Class: "HUNTER", Name: "clean_weave", EngineClass: "ClassHunter", EngineSpec: "SpecHunter", PlayerField: "hunter", Trees: []int{0, 1, 2}, Chunk: "23",
		Verified: true, Template: func() string { return fixtures.Hunter("clean_weave") }, BuildOptions: hunterOptions,
		Presets:         []preset{{Name: "clean_weave-reference-v1", Consumables: true}, {Name: "unbuffed-v1"}},
		ValidateOptions: validateHunterOptions, CheckCharacter: checkHunterCharacter, Assumptions: hunterAssumptions},
	{Class: "HUNTER", Name: "melee", EngineClass: "ClassHunter", EngineSpec: "SpecHunter", PlayerField: "hunter", Trees: []int{0, 1, 2}, Chunk: "23",
		Verified: true, Template: func() string { return fixtures.Hunter("melee") }, BuildOptions: hunterOptions,
		Presets:         []preset{{Name: "melee-reference-v1", Consumables: true}, {Name: "unbuffed-v1"}},
		ValidateOptions: validateHunterOptions, CheckCharacter: checkHunterCharacter, Assumptions: hunterAssumptions},
	{Class: "HUNTER", Name: "turret", EngineClass: "ClassHunter", EngineSpec: "SpecHunter", PlayerField: "hunter", Trees: []int{0, 1, 2}, Chunk: "23",
		Verified: true, Template: func() string { return fixtures.Hunter("turret") }, BuildOptions: hunterOptions,
		Presets:         []preset{{Name: "turret-reference-v1", Consumables: true}, {Name: "unbuffed-v1"}},
		ValidateOptions: validateHunterOptions, CheckCharacter: checkHunterCharacter, Assumptions: hunterAssumptions},
	{Class: "HUNTER", Name: "turret_multi", EngineClass: "ClassHunter", EngineSpec: "SpecHunter", PlayerField: "hunter", Trees: []int{0, 1, 2}, Chunk: "23",
		Verified: true, Template: func() string { return fixtures.Hunter("turret_multi") }, BuildOptions: hunterOptions,
		Presets:         []preset{{Name: "turret_multi-reference-v1", Consumables: true}, {Name: "unbuffed-v1"}},
		ValidateOptions: validateHunterOptions, CheckCharacter: checkHunterCharacter, Assumptions: hunterAssumptions},
	{Class: "HUNTER", Name: "turret_hawk", EngineClass: "ClassHunter", EngineSpec: "SpecHunter", PlayerField: "hunter", Trees: []int{0, 1, 2}, Chunk: "23",
		Verified: true, Template: func() string { return fixtures.Hunter("turret_hawk") }, BuildOptions: hunterOptions,
		Presets:         []preset{{Name: "turret_hawk-reference-v1", Consumables: true}, {Name: "unbuffed-v1"}},
		ValidateOptions: validateHunterOptions, CheckCharacter: checkHunterCharacter, Assumptions: hunterAssumptions},
	{Class: "MAGE", Name: "arcane", EngineClass: "ClassMage", EngineSpec: "SpecMage", PlayerField: "mage", Trees: []int{0, 1, 2}, Chunk: "24",
		Verified: true, Template: func() string { return fixtures.Mage("arcane") }, BuildOptions: mageOptions,
		Presets:         []preset{{Name: "arcane-reference-v1", Consumables: true}, {Name: "unbuffed-v1"}},
		ValidateOptions: validateMageOptions, Assumptions: mageAssumptions},
	{Class: "MAGE", Name: "arcaneFireFill", EngineClass: "ClassMage", EngineSpec: "SpecMage", PlayerField: "mage", Trees: []int{0, 1, 2}, Chunk: "24",
		Verified: true, Template: func() string { return fixtures.Mage("arcaneFireFill") }, BuildOptions: mageOptions,
		Presets:         []preset{{Name: "arcaneFireFill-reference-v1", Consumables: true}, {Name: "unbuffed-v1"}},
		ValidateOptions: validateMageOptions, Assumptions: mageAssumptions},
	{Class: "MAGE", Name: "ffb", EngineClass: "ClassMage", EngineSpec: "SpecMage", PlayerField: "mage", Trees: []int{0, 1, 2}, Chunk: "24",
		Verified: true, Template: func() string { return fixtures.Mage("ffb") }, BuildOptions: mageOptions,
		Presets:         []preset{{Name: "ffb-reference-v1", Consumables: true}, {Name: "unbuffed-v1"}},
		ValidateOptions: validateMageOptions, Assumptions: mageAssumptions},
	{Class: "MAGE", Name: "deepFire", EngineClass: "ClassMage", EngineSpec: "SpecMage", PlayerField: "mage", Trees: []int{0, 1, 2}, Chunk: "24",
		Verified: true, Template: func() string { return fixtures.Mage("deepFire") }, BuildOptions: mageOptions,
		Presets:         []preset{{Name: "deepFire-reference-v1", Consumables: true}, {Name: "unbuffed-v1"}},
		ValidateOptions: validateMageOptions, Assumptions: mageAssumptions},
	{Class: "MAGE", Name: "frost", EngineClass: "ClassMage", EngineSpec: "SpecMage", PlayerField: "mage", Trees: []int{0, 1, 2}, Chunk: "24",
		Verified: true, Template: func() string { return fixtures.Mage("frost") }, BuildOptions: mageOptions,
		Presets:         []preset{{Name: "frost-reference-v1", Consumables: true}, {Name: "unbuffed-v1"}},
		ValidateOptions: validateMageOptions, Assumptions: mageAssumptions},
	{Class: "PALADIN", Name: "holy", EngineClass: "ClassPaladin", EngineSpec: "SpecHolyPaladin", PlayerField: "holyPaladin", Trees: []int{0}, Chunk: "25"},
	{Class: "PALADIN", Name: "protection_paladin", EngineClass: "ClassPaladin", EngineSpec: "SpecProtectionPaladin", PlayerField: "protectionPaladin", Trees: []int{1}, Chunk: "25",
		Verified: true, Template: fixtures.PaladinProtection, BuildOptions: protectionPaladinOptions, Tank: true,
		Presets:         []preset{{Name: "protection_paladin-reference-v1", Consumables: true}, {Name: "unbuffed-v1"}},
		ValidateOptions: validateProtectionPaladinOptions, Assumptions: tankAssumptions},
	{Class: "PALADIN", Name: "retribution", EngineClass: "ClassPaladin", EngineSpec: "SpecRetributionPaladin", PlayerField: "retributionPaladin", Trees: []int{2}, Chunk: "23",
		Verified: true, Template: func() string { return fixtures.Retribution("retribution") }, BuildOptions: retributionOptions,
		Presets:         []preset{{Name: "retribution-reference-v1", Consumables: true}, {Name: "unbuffed-v1"}},
		ValidateOptions: validateRetributionOptions, Assumptions: retributionAssumptions("retribution")},
	{Class: "PALADIN", Name: "uw_sor_sof", EngineClass: "ClassPaladin", EngineSpec: "SpecRetributionPaladin", PlayerField: "retributionPaladin", Trees: []int{2}, Chunk: "23",
		Verified: true, Template: func() string { return fixtures.Retribution("uw_sor_sof") }, BuildOptions: retributionOptions,
		Presets:         []preset{{Name: "uw_sor_sof-reference-v1", Consumables: true}, {Name: "unbuffed-v1"}},
		ValidateOptions: validateRetributionOptions, Assumptions: retributionAssumptions("uw_sor_sof")},
	{Class: "PALADIN", Name: "holy_shock", EngineClass: "ClassPaladin", EngineSpec: "SpecRetributionPaladin", PlayerField: "retributionPaladin", Trees: []int{2}, Chunk: "23",
		Verified: true, Template: func() string { return fixtures.Retribution("holy_shock") }, BuildOptions: retributionOptions,
		Presets:         []preset{{Name: "holy_shock-reference-v1", Consumables: true}, {Name: "unbuffed-v1"}},
		ValidateOptions: validateRetributionOptions, Assumptions: retributionAssumptions("holy_shock")},
	{Class: "PRIEST", Name: "shadow", EngineClass: "ClassPriest", EngineSpec: "SpecDpsPriest", PlayerField: "dpsPriest", Trees: []int{0, 1, 2}, Chunk: "24",
		Verified: true, Template: fixtures.PriestShadow, BuildOptions: priestOptions,
		Presets:         []preset{{Name: "shadow-reference-v1", Consumables: true}, {Name: "unbuffed-v1"}},
		ValidateOptions: validatePriestOptions, Assumptions: priestAssumptions},
	{Class: "PRIEST", Name: "holy_discipline", EngineClass: "ClassPriest", EngineSpec: "SpecHealerPriest", PlayerField: "healerPriest", Trees: []int{0, 1}, Chunk: "25"},
	{Class: "ROGUE", Name: "assassination", EngineClass: "ClassRogue", EngineSpec: "SpecRogue", PlayerField: "rogue", Trees: []int{0}, Chunk: "23",
		Verified: true, Template: fixtures.Rogue, BuildOptions: rogueOptions,
		// No unbuffed preset: the poisons are consumables and would be dropped silently.
		Presets:         []preset{{Name: "assassination-reference-v1", Consumables: true}},
		ValidateOptions: validateRogueOptions},
	{Class: "ROGUE", Name: "combat", EngineClass: "ClassRogue", EngineSpec: "SpecRogue", PlayerField: "rogue", Trees: []int{1}, Chunk: "23",
		Verified: true, Template: fixtures.Rogue, BuildOptions: rogueOptions,
		// No unbuffed preset: the poisons are consumables and would be dropped silently.
		Presets:         []preset{{Name: "combat-reference-v1", Consumables: true}},
		ValidateOptions: validateRogueOptions},
	{Class: "ROGUE", Name: "subtlety", EngineClass: "ClassRogue", EngineSpec: "SpecRogue", PlayerField: "rogue", Trees: []int{2}, Chunk: "23",
		Verified: true, Template: fixtures.Rogue, BuildOptions: rogueOptions,
		// No unbuffed preset: the poisons are consumables and would be dropped silently.
		Presets:         []preset{{Name: "subtlety-reference-v1", Consumables: true}},
		ValidateOptions: validateRogueOptions},
	{Class: "SHAMAN", Name: "elemental", EngineClass: "ClassShaman", EngineSpec: "SpecElementalShaman", PlayerField: "elementalShaman", Trees: []int{0}, Chunk: "24",
		Verified: true, Template: fixtures.ShamanElemental, BuildOptions: elementalShamanOptions,
		Presets:         []preset{{Name: "elemental-reference-v1", Consumables: true}, {Name: "unbuffed-v1"}},
		ValidateOptions: validateElementalShamanOptions, Assumptions: elementalShamanAssumptions},
	{Class: "SHAMAN", Name: "enhancement", EngineClass: "ClassShaman", EngineSpec: "SpecEnhancementShaman", PlayerField: "enhancementShaman", Trees: []int{1}, Chunk: "23",
		Verified: true, Template: fixtures.ShamanEnhancement, BuildOptions: enhancementShamanOptions,
		Presets:         []preset{{Name: "enhancement-reference-v1", Consumables: true}, {Name: "unbuffed-v1"}},
		ValidateOptions: validateEnhancementShamanOptions, Assumptions: enhancementShamanAssumptions},
	{Class: "SHAMAN", Name: "restoration", EngineClass: "ClassShaman", EngineSpec: "SpecRestorationShaman", PlayerField: "restorationShaman", Trees: []int{2}, Chunk: "25"},
	{Class: "WARLOCK", Name: "aff_wrack", EngineClass: "ClassWarlock", EngineSpec: "SpecWarlock", PlayerField: "warlock", Trees: []int{0, 1, 2}, Chunk: "24",
		Verified: true, Template: func() string { return fixtures.Warlock("aff_wrack") }, BuildOptions: warlockOptions("aff_wrack"),
		Presets:         []preset{{Name: "aff_wrack-reference-v1", Consumables: true}, {Name: "unbuffed-v1"}},
		ValidateOptions: validateWarlockOptions, Assumptions: warlockAssumptions("aff_wrack")},
	{Class: "WARLOCK", Name: "demo_fire_brand", EngineClass: "ClassWarlock", EngineSpec: "SpecWarlock", PlayerField: "warlock", Trees: []int{0, 1, 2}, Chunk: "24",
		Verified: true, Template: func() string { return fixtures.Warlock("demo_fire_brand") }, BuildOptions: warlockOptions("demo_fire_brand"),
		Presets:         []preset{{Name: "demo_fire_brand-reference-v1", Consumables: true}, {Name: "unbuffed-v1"}},
		ValidateOptions: validateWarlockOptions, Assumptions: warlockAssumptions("demo_fire_brand")},
	{Class: "WARLOCK", Name: "demo_shadow_brand", EngineClass: "ClassWarlock", EngineSpec: "SpecWarlock", PlayerField: "warlock", Trees: []int{0, 1, 2}, Chunk: "24",
		Verified: true, Template: func() string { return fixtures.Warlock("demo_shadow_brand") }, BuildOptions: warlockOptions("demo_shadow_brand"),
		Presets:         []preset{{Name: "demo_shadow_brand-reference-v1", Consumables: true}, {Name: "unbuffed-v1"}},
		ValidateOptions: validateWarlockOptions, Assumptions: warlockAssumptions("demo_shadow_brand")},
	{Class: "WARLOCK", Name: "destro", EngineClass: "ClassWarlock", EngineSpec: "SpecWarlock", PlayerField: "warlock", Trees: []int{0, 1, 2}, Chunk: "24",
		Verified: true, Template: func() string { return fixtures.Warlock("destro") }, BuildOptions: warlockOptions("destro"),
		Presets:         []preset{{Name: "destro-reference-v1", Consumables: true}, {Name: "unbuffed-v1"}},
		ValidateOptions: validateWarlockOptions, Assumptions: warlockAssumptions("destro")},
	{Class: "WARLOCK", Name: "sm_ruin", EngineClass: "ClassWarlock", EngineSpec: "SpecWarlock", PlayerField: "warlock", Trees: []int{0, 1, 2}, Chunk: "24",
		Verified: true, Template: func() string { return fixtures.Warlock("sm_ruin") }, BuildOptions: warlockOptions("sm_ruin"),
		Presets:         []preset{{Name: "sm_ruin-reference-v1", Consumables: true}, {Name: "unbuffed-v1"}},
		ValidateOptions: validateWarlockOptions, Assumptions: warlockAssumptions("sm_ruin")},
	{Class: "WARRIOR", Name: "arms", EngineClass: "ClassWarrior", EngineSpec: "SpecDpsWarrior", PlayerField: "dpsWarrior", Trees: []int{0}, Chunk: "23",
		Verified: true, Template: fixtures.WarriorArms, BuildOptions: warriorOptions,
		Presets:         []preset{{Name: "arms-reference-v1", Consumables: true}, {Name: "unbuffed-v1"}},
		ValidateOptions: validateWarriorOptions, CheckCharacter: checkWarriorCharacter},
	{Class: "WARRIOR", Name: "fury", EngineClass: "ClassWarrior", EngineSpec: "SpecDpsWarrior", PlayerField: "dpsWarrior", Trees: []int{1},
		Verified: true, Template: fixtures.WarriorFury, BuildOptions: warriorOptions,
		Presets:         []preset{{Name: "fury-reference-v1", Consumables: true}, {Name: "unbuffed-v1"}},
		ValidateOptions: validateWarriorOptions, CheckCharacter: checkWarriorCharacter},
	{Class: "WARRIOR", Name: "fury_2h", EngineClass: "ClassWarrior", EngineSpec: "SpecDpsWarrior", PlayerField: "dpsWarrior", Trees: []int{1}, Chunk: "23",
		Verified: true, Template: fixtures.WarriorFury2H, BuildOptions: warriorOptions,
		Presets:         []preset{{Name: "fury_2h-reference-v1", Consumables: true}, {Name: "unbuffed-v1"}},
		ValidateOptions: validateWarriorOptions, CheckCharacter: checkWarriorCharacter},
	{Class: "WARRIOR", Name: "protection", EngineClass: "ClassWarrior", EngineSpec: "SpecProtectionWarrior", PlayerField: "protectionWarrior", Trees: []int{2}, Chunk: "25",
		Verified: true, Template: fixtures.WarriorProtection, BuildOptions: protectionWarriorOptions, Tank: true,
		Presets:         []preset{{Name: "protection-reference-v1", Consumables: true}, {Name: "unbuffed-v1"}},
		ValidateOptions: validateProtectionWarriorOptions, CheckCharacter: checkWarriorCharacter, Assumptions: protectionWarriorAssumptions},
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
	for _, spec := range candidates {
		if spec.Name == rotation && spec.GearPlannerOnly() {
			return specDefinition{}, problem("unsupported_export_settings", fmt.Sprintf("%s %s has only a gear planner in WoWSims Forever: upstream says no simulation is planned for it, so there is nothing to simulate.", titleCase(class), spec.Name))
		}
	}
	verified := false
	chunks := map[string]bool{}
	for _, spec := range candidates {
		verified = verified || spec.Verified
		if spec.GearPlannerOnly() {
			continue
		}
		if spec.Chunk != "" {
			chunks[spec.Chunk] = true
		}
	}
	if !verified && len(chunks) == 0 {
		return specDefinition{}, problem("unsupported_character", fmt.Sprintf("%s has only a gear planner in WoWSims Forever: its own page says no simulation is planned for it, so there is nothing to simulate. Only level-60 %s can be simulated today.", titleCase(class), verifiedSummary()))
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

// specForNativePlayer finds the verified spec a native player describes. The
// native player records no rotation name, and specs that share a player field
// and engine spec (Arms and Fury; the three Rogue trees) are converted
// identically, so any of them describes the player. Mixed engine specs
// identify nothing.
func specForNativePlayer(class string, player map[string]json.RawMessage) (specDefinition, bool) {
	var found []specDefinition
	for _, spec := range specs {
		if !spec.Verified || spec.EngineClass != class {
			continue
		}
		if _, present := player[spec.PlayerField]; present {
			found = append(found, spec)
		}
	}
	if len(found) == 0 {
		return specDefinition{}, false
	}
	for _, other := range found[1:] {
		if other.EngineSpec != found[0].EngineSpec || other.PlayerField != found[0].PlayerField {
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
