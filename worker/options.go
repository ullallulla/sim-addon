package worker

import (
	"fmt"
	"slices"
	"sort"
	"strings"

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
	// Talents overrides the exported character's talents with a positional engine talent string
	// (e.g. "30303213002-050530045122100231"). Empty keeps the talents from the game export.
	Talents string `json:"talents,omitempty"`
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
	// Consumables, when set, replaces the preset's consumables with the ones chosen on the dashboard (empty: none).
	Consumables *ConsumablesChoice `json:"consumables,omitempty"`
}

// buffGroups ties each list to the native message that defines its names and to the
// place in the native request it fills.
var buffGroups = []struct {
	Group   string // the key the options use
	Message string // the native message that lists the names
}{
	{"raid_buffs", "RaidBuffs"}, {"party_buffs", "PartyBuffs"}, {"individual_buffs", "IndividualBuffs"}, {"debuffs", "Debuffs"},
}

// rankBuffs are the buffs whose native field is a rank number rather than a switch (since engine 2990867): 1 is the
// trainer's top rank, which is what upstream's FullBuffs sets, and 2 the book rank. Each is offered as a switch that sets
// rank 1. A test keeps them int32 fields of the pinned schema, so a bump that changes them is noticed.
var rankBuffs = map[string]map[string]bool{
	"RaidBuffs":       {"strengthOfEarthTotem": true, "graceOfAirTotem": true},
	"IndividualBuffs": {"greaterBlessingOfMight": true, "greaterBlessingOfWisdom": true},
}

// tristateBuffs are the buffs whose native field is a TristateEffect (none, regular, improved) rather than a switch
// (Judgement of the Crusader since engine f6ef2e6). Each is offered as a switch that sets the regular effect, which is
// what upstream's FullDebuffs sets. A test keeps them TristateEffect fields of the pinned schema.
var tristateBuffs = map[string]map[string]bool{
	"Debuffs": {"judgementOfTheCrusader": true},
}

// buffSwitches lists a buff message's switches in the pinned schema, in its field order (the dashboard shows them so):
// its bool fields, its rank buffs and its tristate buffs.
func buffSwitches(engineRevision, message string) ([]string, error) {
	return schema.SwitchFields(engineRevision, message, rankBuffs[message], tristateBuffs[message])
}

func (o *RunOptions) lists() map[string]*[]string {
	return map[string]*[]string{"raid_buffs": &o.RaidBuffs, "party_buffs": &o.PartyBuffs, "individual_buffs": &o.IndividualBuffs, "debuffs": &o.Debuffs}
}

// IsZero reports whether the options change nothing.
func (o *RunOptions) IsZero() bool {
	return o == nil || (o.DurationSeconds == 0 && o.Iterations == 0 && o.Talents == "" && o.Ammo == "" && o.Imbue == "" && !o.InFrontOfTarget && !o.AssumeBleedActive && !o.PrepullClearcasting && !o.CannotShredTarget && o.Encounter.isZero() && o.Consumables == nil && len(o.RaidBuffs)+len(o.PartyBuffs)+len(o.IndividualBuffs)+len(o.Debuffs) == 0)
}

// canonicalizeTalentString checks the syntax of a positional talent string (up to three
// dash-separated digit runs) and trims trailing zeros and dashes so equivalent builds
// fingerprint identically.
func canonicalizeTalentString(raw string) (string, error) {
	if len(raw) > 128 {
		return "", fmt.Errorf("Custom talent string is too long.")
	}
	parts := strings.Split(raw, "-")
	if len(parts) > 3 {
		return "", fmt.Errorf("Custom talent string may have at most three trees.")
	}
	total := 0
	for i, part := range parts {
		for j := 0; j < len(part); j++ {
			ch := part[j]
			if ch < '0' || ch > '9' {
				return "", fmt.Errorf("Custom talent string must contain only digits and dashes.")
			}
			total += int(ch - '0')
		}
		parts[i] = strings.TrimRight(part, "0")
	}
	if total == 0 {
		return "", fmt.Errorf("Custom talents must spend at least one talent point; clear the override to use your exported talents.")
	}
	if total > 51 {
		return "", fmt.Errorf("Custom talent point total (%d) exceeds the level-60 budget of 51.", total)
	}
	return strings.TrimRight(strings.Join(parts, "-"), "-"), nil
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
	canonicalTalents := ""
	if o.Talents != "" {
		var err error
		canonicalTalents, err = canonicalizeTalentString(o.Talents)
		if err != nil {
			return nil, bad(err.Error())
		}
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
	consumables, failure := o.Consumables.normalize()
	if failure != nil {
		return nil, failure
	}
	cleaned := &RunOptions{Encounter: encounter, Consumables: consumables, Talents: canonicalTalents, Imbue: o.Imbue, DurationSeconds: o.DurationSeconds, Iterations: o.Iterations, Ammo: o.Ammo, InFrontOfTarget: o.InFrontOfTarget, AssumeBleedActive: o.AssumeBleedActive, PrepullClearcasting: o.PrepullClearcasting, CannotShredTarget: o.CannotShredTarget}
	targets := cleaned.lists()
	for _, group := range buffGroups {
		known, err := buffSwitches(engineRevision, group.Message)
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
	for _, group := range buffGroups {
		for _, name := range *o.lists()[group.Group] {
			if rankBuffs[group.Message][name] {
				place[group.Group][name] = 1
			} else if tristateBuffs[group.Message][name] {
				place[group.Group][name] = "TristateEffectRegular"
			} else {
				place[group.Group][name] = true
			}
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

// MaxOptionsBytes bounds the options JSON an import may carry. The dashboard sends it in the query string, so it must
// hold the largest encounter the editor can build: maxTargets copies of the engine's biggest preset target (Custom Boss,
// about 1.9 KB each) with every buff and consumable chosen, with room to spare.
const MaxOptionsBytes = 64 * 1024

// OptionChoices lists what the dashboard can offer: the switches of the pinned engine,
// and one-click packages of them.
type OptionChoices struct {
	MaxDurationSeconds int `json:"max_duration_seconds"`
	MaxIterations      int `json:"max_iterations"`
	// MaxOptionsBytes is how large the chosen options may be as JSON, so the page can say so before sending them.
	MaxOptionsBytes int `json:"max_options_bytes"`
	// DefaultIterations is what an import runs when no iteration count is chosen.
	DefaultIterations int                   `json:"default_iterations"`
	Groups            map[string][]string   `json:"groups"`
	BuffActions       map[string]BuffAction `json:"buff_actions"`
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
	// ConsumableSlots and Consumables are the engine's consumables by slot, for the dashboard's chooser; the service
	// fills them from the pinned database.
	ConsumableSlots []ConsumableSlot   `json:"consumable_slots,omitempty"`
	Consumables     []ConsumableOption `json:"consumables,omitempty"`
}

// OptionPackage is a named set of switches.
type OptionPackage struct {
	Name        string      `json:"name"`
	Description string      `json:"description"`
	Options     *RunOptions `json:"options"`
}

// upstreamFullBuffs is the buff set the engine's own test suite calls "FullBuffs"
// (sim/core/test_utils.go), without its valued entries other than the rank buffs (Battle Shout rank, Atiesh, Mana
// Spring and Mana Tide are left out). The totems and the blessings of Might and Wisdom are at rank 1, as upstream sets them.
var upstreamFullBuffs = &RunOptions{
	RaidBuffs: []string{"arcaneIntellect", "powerWordFortitude", "prayerOfSpirit", "markOfTheWild", "shadowProtection",
		"graceOfAirTotem", "strengthOfEarthTotem", "windfuryTotem", "trueshotAura", "leaderOfThePack", "moonkinAura"},
	PartyBuffs:      []string{"bloodPact", "devotionAura", "retributionAura", "concentrationAura"},
	IndividualBuffs: []string{"greaterBlessingOfKings", "greaterBlessingOfWisdom", "greaterBlessingOfMight", "thorns"},
	Debuffs: []string{"judgementOfWisdom", "judgementOfLight", "judgementOfTheCrusader", "curseOfElements", "giftOfArthas",
		"exposeArmor", "faerieFire", "sunderArmor", "curseOfRecklessness", "huntersMark", "demoralizingRoar", "thunderClap",
		"insectSwarm", "scorpidSting"},
}

// upstreamFullTankBuffs is the set upstream's tank suites use (FullTankIndividualBuffs). Since engine 2990867 its
// blessings are the same as FullBuffs' (neither has Salvation or Light any more), so the two packages are equal; the
// tank package is kept so the dashboard's choice of it still means what upstream's tank suites run.
var upstreamFullTankBuffs = &RunOptions{
	RaidBuffs:       upstreamFullBuffs.RaidBuffs,
	PartyBuffs:      upstreamFullBuffs.PartyBuffs,
	IndividualBuffs: upstreamFullBuffs.IndividualBuffs,
	Debuffs:         upstreamFullBuffs.Debuffs,
}

// RunOptionChoices describes the available switches for the dashboard.
func RunOptionChoices(engineRevision string) (*OptionChoices, *protocol.Error) {
	choices := &OptionChoices{MaxDurationSeconds: MaxEncounterSeconds, MaxIterations: MaxIterations, MaxOptionsBytes: MaxOptionsBytes, DefaultIterations: DefaultComparisonIterations, Groups: map[string][]string{}, Arrows: append([]string(nil), arrowNames...)}
	choices.BuffActions = buffActions()
	for _, group := range buffGroups {
		names, err := buffSwitches(engineRevision, group.Message)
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
		{Name: "Engine test suite buffs", Description: "The buffs and debuffs the WoWSims test suite calls FullBuffs, the totems and blessings at rank 1 as it sets them (other valued ones such as Battle Shout rank are left out).", Options: full},
		{Name: "Engine test suite buffs for a tank", Description: "The buffs its tank suites use, which are now the same as FullBuffs: no Blessing of Salvation, which cuts a tank's threat.", Options: fullTank},
	}
	return choices, nil
}
