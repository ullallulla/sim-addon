package worker

import (
	"fmt"
	"slices"
	"sort"

	"needsim/protocol"
	"needsim/worker/schema"
)

// RunOptions are the simulation assumptions a person chooses for a comparison, on top
// of the saved reference setup: how long the fight is, how many iterations, and which
// raid buffs and debuffs are up. Everything else (target, seed, consumables) stays as the
// preset fixes it. An unset option leaves the preset's value alone.
type RunOptions struct {
	DurationSeconds int      `json:"duration_seconds,omitempty"`
	Iterations      int      `json:"iterations,omitempty"`
	RaidBuffs       []string `json:"raid_buffs,omitempty"`
	PartyBuffs      []string `json:"party_buffs,omitempty"`
	IndividualBuffs []string `json:"individual_buffs,omitempty"`
	Debuffs         []string `json:"debuffs,omitempty"`
	// Ammo overrides a Hunter's ammunition with one of the engine's arrows (a gun's shot has
	// no table, and the engine gives guns arrow damage). Empty keeps what the game reported.
	Ammo string `json:"ammo,omitempty"`
	// Imbue sets an Enhancement Shaman's main-hand weapon imbue (an engine ShamanImbue name); empty keeps Windfury Weapon.
	Imbue string `json:"imbue,omitempty"`
	// InFrontOfTarget puts the player in front of the boss, which changes what it can parry and block.
	InFrontOfTarget bool `json:"in_front_of_target,omitempty"`
	// AssumeBleedActive treats the target as bleeding whatever bleeds are on it, for the Feral druids.
	AssumeBleedActive bool `json:"assume_bleed_active,omitempty"`
	// PrepullClearcasting starts a Feral Cat's fight with Clearcasting up; CannotShredTarget stops it using Shred
	// (a target it cannot get behind). Both are the cat's engine options of the same names.
	PrepullClearcasting bool `json:"prepull_clearcasting,omitempty"`
	CannotShredTarget   bool `json:"cannot_shred_target,omitempty"`
	// Encounter changes the fight beyond its length: targets, execute windows, length variation, area types.
	Encounter *EncounterOptions `json:"encounter,omitempty"`
}

// buffGroups ties each list to the native message that defines its names and to the
// place in the native request it fills.
var buffGroups = []struct {
	Group   string // the key the options use
	Message string // the native message that lists the names
}{
	{"raid_buffs", "RaidBuffs"}, {"party_buffs", "PartyBuffs"}, {"individual_buffs", "IndividualBuffs"}, {"debuffs", "Debuffs"},
}

func (o *RunOptions) lists() map[string]*[]string {
	return map[string]*[]string{"raid_buffs": &o.RaidBuffs, "party_buffs": &o.PartyBuffs, "individual_buffs": &o.IndividualBuffs, "debuffs": &o.Debuffs}
}

// IsZero reports whether the options change nothing.
func (o *RunOptions) IsZero() bool {
	return o == nil || (o.DurationSeconds == 0 && o.Iterations == 0 && o.Ammo == "" && o.Imbue == "" && !o.InFrontOfTarget && !o.AssumeBleedActive && !o.PrepullClearcasting && !o.CannotShredTarget && o.Encounter.isZero() && len(o.RaidBuffs)+len(o.PartyBuffs)+len(o.IndividualBuffs)+len(o.Debuffs) == 0)
}

// Normalize validates the options against the pinned engine schema and returns them
// with each list sorted and free of duplicates, so equal choices fingerprint equally.
// Every name must be a switch the engine defines; nothing unknown is passed through.
func (o *RunOptions) Normalize(engineRevision string) (*RunOptions, *protocol.Error) {
	if o.IsZero() {
		return nil, nil
	}
	bad := func(message string) *protocol.Error {
		return &protocol.Error{Code: "unsupported_export_settings", Message: message}
	}
	if o.DurationSeconds != 0 && (o.DurationSeconds < 1 || o.DurationSeconds > MaxEncounterSeconds) {
		return nil, bad(fmt.Sprintf("The fight length must be 1–%d seconds.", MaxEncounterSeconds))
	}
	if o.Iterations != 0 && (o.Iterations < 3 || o.Iterations > MaxIterations) {
		return nil, bad(fmt.Sprintf("Iterations must be 3–%d.", MaxIterations))
	}
	if o.Ammo != "" && !slices.Contains(arrowNames, o.Ammo) {
		return nil, bad(fmt.Sprintf("%q is not an arrow the engine has.", o.Ammo))
	}
	if o.Imbue != "" && !slices.Contains(shamanImbues, o.Imbue) {
		return nil, bad(fmt.Sprintf("%q is not a weapon imbue the engine has.", o.Imbue))
	}
	encounter, failure := o.Encounter.normalize(engineRevision)
	if failure != nil {
		return nil, failure
	}
	cleaned := &RunOptions{Encounter: encounter, Imbue: o.Imbue, DurationSeconds: o.DurationSeconds, Iterations: o.Iterations, Ammo: o.Ammo, InFrontOfTarget: o.InFrontOfTarget, AssumeBleedActive: o.AssumeBleedActive, PrepullClearcasting: o.PrepullClearcasting, CannotShredTarget: o.CannotShredTarget}
	targets := cleaned.lists()
	for _, group := range buffGroups {
		known, err := schema.BoolFields(engineRevision, group.Message)
		if err != nil {
			return nil, problem("worker_unavailable", "The engine schema is unavailable: "+err.Error())
		}
		allowed := map[string]bool{}
		for _, name := range known {
			allowed[name] = true
		}
		seen := map[string]bool{}
		for _, name := range *o.lists()[group.Group] {
			if !allowed[name] {
				return nil, bad(fmt.Sprintf("%q is not a %s switch the engine has.", name, group.Group))
			}
			if !seen[name] {
				seen[name] = true
				*targets[group.Group] = append(*targets[group.Group], name)
			}
		}
		sort.Strings(*targets[group.Group])
	}
	return cleaned, nil
}

// apply writes the options into a native request. Only what was chosen is set.
func (o *RunOptions) apply(input map[string]any) {
	if o == nil {
		return
	}
	if o.DurationSeconds != 0 {
		input["encounter"].(map[string]any)["duration"] = o.DurationSeconds
	}
	o.Encounter.apply(input["encounter"].(map[string]any))
	if o.Iterations != 0 {
		input["simOptions"].(map[string]any)["iterations"] = o.Iterations
	}
	raid := input["raid"].(map[string]any)
	// The Feral druids' own switches; for anyone else the choices are ignored.
	feral := func(field, option string) {
		if player := raid["parties"].([]any)[0].(map[string]any)["players"].([]any)[0].(map[string]any); player[field] != nil {
			player[field].(map[string]any)["options"].(map[string]any)[option] = true
		}
	}
	if o.AssumeBleedActive {
		feral("feralBearDruid", "assumeBleedActive")
		feral("feralCatDruid", "assumeBleedActive")
	}
	if o.PrepullClearcasting {
		feral("feralCatDruid", "prepullClearcasting")
	}
	if o.CannotShredTarget {
		feral("feralCatDruid", "cannotShredTarget")
	}
	if o.InFrontOfTarget {
		raid["parties"].([]any)[0].(map[string]any)["players"].([]any)[0].(map[string]any)["inFrontOfTarget"] = true
	}
	if o.Imbue != "" {
		// Only an Enhancement Shaman has the choice; for anyone else it is ignored.
		if player := raid["parties"].([]any)[0].(map[string]any)["players"].([]any)[0].(map[string]any); player["enhancementShaman"] != nil {
			player["enhancementShaman"].(map[string]any)["options"].(map[string]any)["classOptions"].(map[string]any)["imbueMh"] = o.Imbue
		}
	}
	if o.Ammo != "" {
		// Only a Hunter has ammunition; for anyone else the choice is ignored.
		if player := raid["parties"].([]any)[0].(map[string]any)["players"].([]any)[0].(map[string]any); player["hunter"] != nil {
			player["hunter"].(map[string]any)["options"].(map[string]any)["classOptions"].(map[string]any)["ammo"] = o.Ammo
		}
	}
	party := raid["parties"].([]any)[0].(map[string]any)
	player := party["players"].([]any)[0].(map[string]any)
	place := map[string]map[string]any{"raid_buffs": nestedObject(raid, "buffs"), "party_buffs": nestedObject(party, "buffs"),
		"individual_buffs": nestedObject(player, "buffs"), "debuffs": nestedObject(raid, "debuffs")}
	for group, names := range o.lists() {
		for _, name := range *names {
			place[group][name] = true
		}
	}
}

func nestedObject(parent map[string]any, key string) map[string]any {
	if existing, ok := parent[key].(map[string]any); ok {
		return existing
	}
	created := map[string]any{}
	parent[key] = created
	return created
}

// OptionChoices lists what the dashboard can offer: the switches of the pinned engine,
// and one-click packages of them.
type OptionChoices struct {
	MaxDurationSeconds int `json:"max_duration_seconds"`
	MaxIterations      int `json:"max_iterations"`
	// DefaultIterations is what an import runs when no iteration count is chosen.
	DefaultIterations int                 `json:"default_iterations"`
	Groups            map[string][]string `json:"groups"`
	// Arrows are the engine's arrows, best first, for the Hunter ammunition choice.
	Arrows   []string        `json:"arrows"`
	Packages []OptionPackage `json:"packages"`
	// Encounters are the engine's saved encounters, for the encounter editor; MobTypes, SpellSchools and AreaTypes
	// are its enums.
	Encounters   []EncounterPreset `json:"encounters"`
	MobTypes     []string          `json:"mob_types"`
	SpellSchools []string          `json:"spell_schools"`
	AreaTypes    []string          `json:"area_types"`
	MaxTargets   int               `json:"max_targets"`
}

// OptionPackage is a named set of switches.
type OptionPackage struct {
	Name        string      `json:"name"`
	Description string      `json:"description"`
	Options     *RunOptions `json:"options"`
}

// upstreamFullBuffs is the buff set the engine's own test suite calls "FullBuffs"
// (sim/core/test_utils.go), without its valued entries (Battle Shout rank, totem ranks).
var upstreamFullBuffs = &RunOptions{
	RaidBuffs: []string{"arcaneBrilliance", "prayerOfFortitude", "prayerOfSpirit", "giftOfTheWild", "prayerOfShadowProtection",
		"graceOfAirTotem", "strengthOfEarthTotem", "windfuryTotem", "trueshotAura", "leaderOfThePack", "moonkinAura"},
	PartyBuffs: []string{"bloodPact", "devotionAura", "retributionAura", "concentrationAura"},
	IndividualBuffs: []string{"greaterBlessingOfKings", "greaterBlessingOfSalvation", "greaterBlessingOfWisdom",
		"greaterBlessingOfMight", "greaterBlessingOfLight", "thorns"},
	Debuffs: []string{"judgementOfWisdom", "judgementOfLight", "judgementOfTheCrusader", "curseOfElements", "giftOfArthas",
		"exposeArmor", "faerieFire", "sunderArmor", "curseOfRecklessness", "huntersMark", "demoralizingRoar", "thunderClap",
		"insectSwarm", "scorpidSting"},
}

// upstreamFullTankBuffs is the same set with the individual blessings upstream's tank suites use
// (FullTankIndividualBuffs): Salvation is left out, because it cuts a tank's threat.
var upstreamFullTankBuffs = &RunOptions{
	RaidBuffs:       upstreamFullBuffs.RaidBuffs,
	PartyBuffs:      upstreamFullBuffs.PartyBuffs,
	IndividualBuffs: []string{"greaterBlessingOfKings", "greaterBlessingOfWisdom", "greaterBlessingOfMight", "greaterBlessingOfLight", "thorns"},
	Debuffs:         upstreamFullBuffs.Debuffs,
}

// RunOptionChoices describes the available switches for the dashboard.
func RunOptionChoices(engineRevision string) (*OptionChoices, *protocol.Error) {
	choices := &OptionChoices{MaxDurationSeconds: MaxEncounterSeconds, MaxIterations: MaxIterations, DefaultIterations: DefaultComparisonIterations, Groups: map[string][]string{}, Arrows: append([]string(nil), arrowNames...)}
	for _, group := range buffGroups {
		names, err := schema.BoolFields(engineRevision, group.Message)
		if err != nil {
			return nil, problem("worker_unavailable", "The engine schema is unavailable: "+err.Error())
		}
		choices.Groups[group.Group] = names
	}
	choices.Encounters, choices.MaxTargets = encounterPresets(), maxTargets
	for enum, into := range map[string]*[]string{"MobType": &choices.MobTypes, "SpellSchool": &choices.SpellSchools, "AreaType": &choices.AreaTypes} {
		names, err := schema.EnumNames(engineRevision, enum)
		if err != nil {
			return nil, problem("worker_unavailable", "The engine schema is unavailable: "+err.Error())
		}
		*into = names
	}
	full, failure := upstreamFullBuffs.Normalize(engineRevision)
	if failure != nil {
		return nil, failure
	}
	fullTank, failure := upstreamFullTankBuffs.Normalize(engineRevision)
	if failure != nil {
		return nil, failure
	}
	choices.Packages = []OptionPackage{
		{Name: "Engine test suite buffs", Description: "The buffs and debuffs the WoWSims test suite calls FullBuffs (valued ones such as Battle Shout rank are left out).", Options: full},
		{Name: "Engine test suite buffs for a tank", Description: "The same, with the blessings its tank suites use: no Blessing of Salvation, which cuts a tank's threat.", Options: fullTank},
	}
	return choices, nil
}
