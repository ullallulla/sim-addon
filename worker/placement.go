package worker

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
	"time"

	"needsim/protocol"
)

// PlacementComparisonVersion identifies comparisons with one baseline and one
// result per legal placement of the candidate. Version 1 compares a chest only.
const PlacementComparisonVersion = 2

// PlacementCandidate names the item to evaluate. Where it can go follows from
// the item itself, so the request never names a slot.
type PlacementCandidate struct {
	ItemID int `json:"item_id"`
	// RandomSuffix is the suffix the dropped item rolled, as the engine's ID; 0 for none.
	RandomSuffix int `json:"random_suffix,omitempty"`
}

// PlacementComparison is the version 2 request. Faction and Professions carry
// the character facts that decide whether an item may be equipped at all; the
// native baseline job does not contain them.
type PlacementComparison struct {
	ComparisonVersion int                `json:"comparison_version"`
	RequestID         string             `json:"request_id"`
	Baseline          *Job               `json:"baseline"`
	Candidate         PlacementCandidate `json:"candidate"`
	Faction           string             `json:"faction,omitempty"`
	Professions       []int              `json:"professions,omitempty"`
	// Assumptions are what the run takes for granted about the character; they are carried to the result.
	Assumptions []string `json:"assumptions,omitempty"`
}

// PlacementVariant is one result: the candidate in one position.
type PlacementVariant struct {
	Placement  string         `json:"placement"`
	Replaces   []ComparedItem `json:"replaces"`
	Result     *Result        `json:"result"`
	Difference DPSDifference  `json:"difference"`
	// Tank carries threat and damage taken differences for a tank; absent for every other spec.
	Tank        *TankDifferences `json:"tank,omitempty"`
	EffectNotes []EffectNote     `json:"effect_notes"`
}

type PlacementResult struct {
	Status            string       `json:"status"`
	ComparisonVersion int          `json:"comparison_version"`
	RequestID         string       `json:"request_id"`
	ComparisonID      string       `json:"comparison_id"`
	EngineRevision    string       `json:"engine_revision"`
	EngineSHA256      string       `json:"engine_sha256"`
	CandidatePolicy   string       `json:"candidate_policy"`
	Assumptions       []string     `json:"assumptions,omitempty"`
	Candidate         ComparedItem `json:"candidate"`
	Baseline          *Result      `json:"baseline"`
	// BaselineCached is true when an identical baseline run was reused: same
	// character, settings, engine binary and adapter version.
	BaselineCached bool                `json:"baseline_cached"`
	Variants       []PlacementVariant  `json:"variants"`
	ElapsedMS      int64               `json:"elapsed_ms"`
	Artifacts      ComparisonArtifacts `json:"artifacts"`
}

const (
	mainHandIndex = 14
	offHandIndex  = 15
	rangedIndex   = 16
)

// placementIndexes maps a catalog item type to the native positions it can
// fill. Weapons depend on their hand type and are decided separately.
var placementIndexes = map[string][]int{
	"ItemTypeChest":   {chestIndex},
	"ItemTypeFinger":  {10, 11},
	"ItemTypeTrinket": {12, 13},
	"ItemTypeRanged":  {rangedIndex},
}

// candidateIndexes returns the native positions the candidate can occupy and
// whether those positions are interchangeable (two rings), so that placements
// producing the same set of items can be merged.
func candidateIndexes(gear *baselineGear, candidate catalogItem) (indexes []int, symmetric bool, failure *protocol.Error) {
	if candidate.Type == "ItemTypeRanged" {
		if !gear.class.CanUseRanged(candidate.RangedType) {
			return nil, false, problem("invalid_candidate", "This class cannot use this ranged weapon type.")
		}
		if gear.rules.RangedSkill(candidate.RangedType) == "" && !isRelic(candidate.RangedType) {
			return nil, false, problem("unsupported_candidate", "This ranged item has no weapon skill the engine models.")
		}
		return []int{rangedIndex}, false, nil
	}
	if candidate.Type != "ItemTypeWeapon" {
		indexes, supported := placementIndexes[candidate.Type]
		if !supported {
			return nil, false, problem("unsupported_candidate", "This item type cannot be compared yet; chest armor, rings, trinkets and weapons are supported.")
		}
		return indexes, candidate.Type == "ItemTypeFinger" || candidate.Type == "ItemTypeTrinket", nil
	}
	twoHanded := candidate.HandType == "HandTypeTwoHand"
	if !gear.class.CanWieldWeapon(candidate.WeaponType, twoHanded) {
		return nil, false, problem("invalid_candidate", "This class cannot wield this weapon type"+map[bool]string{true: " in two hands", false: ""}[twoHanded]+".")
	}
	if gear.rules.WeaponSkill(candidate.WeaponType, twoHanded) == "" && !wornNotWielded(candidate.WeaponType) {
		return nil, false, problem("unsupported_candidate", "This weapon type has no weapon skill the engine models for the validated rotation.")
	}
	// The rotation runs with whatever is held, so the candidate is placed by what
	// it is and what the character holds now. A two-hander takes the main hand and
	// empties the off hand; with a two-hander equipped, a one-hander takes the
	// main hand and the off hand stays empty.
	if twoHanded {
		return []int{mainHandIndex}, false, nil
	}
	holdsTwoHander := gear.catalog.items[jsonInt(gear.items[mainHandIndex].(map[string]any), "id")].HandType == "HandTypeTwoHand"
	canDualWield := gear.rules.SpecCanDualWield(gear.spec.EngineSpec) && !holdsTwoHander
	switch candidate.HandType {
	case "HandTypeOneHand":
		if !canDualWield {
			return []int{mainHandIndex}, false, nil
		}
		return []int{mainHandIndex, offHandIndex}, false, nil
	case "HandTypeMainHand", "HandTypeUnknown":
		return []int{mainHandIndex}, false, nil
	case "HandTypeOffHand":
		if holdsTwoHander {
			return nil, false, problem("no_legal_placement", "The character holds a two-handed weapon, which leaves no off hand to replace.")
		}
		return []int{offHandIndex}, false, nil
	}
	return nil, false, problem("unsupported_candidate", "This weapon's hand type is not supported.")
}

// baselineWeaponSkills lists the base skills the baseline job reports.
func baselineWeaponSkills(input map[string]any) map[string]bool {
	player := input["raid"].(map[string]any)["parties"].([]any)[0].(map[string]any)["players"].([]any)[0].(map[string]any)
	known := map[string]bool{}
	list, _ := player["weaponSkills"].([]any)
	for _, value := range list {
		if entry, ok := value.(map[string]any); ok {
			if name, ok := entry["skill"].(string); ok && jsonInt(entry, "value") > 0 {
				known[name] = true
			}
		}
	}
	return known
}

func ReadPlacementComparison(reader io.Reader) (*PlacementComparison, *protocol.Error) {
	var request PlacementComparison
	if err := protocol.DecodeObject(reader, &request); err != nil {
		return nil, err
	}
	if _, err := validatePlacementComparison(&request); err != nil {
		return nil, err
	}
	return &request, nil
}

func validatePlacementComparison(request *PlacementComparison) (*validatedJob, *protocol.Error) {
	if request == nil {
		return nil, problem("invalid_comparison_request", "A comparison request is required.")
	}
	if request.ComparisonVersion != PlacementComparisonVersion {
		return nil, problem("unsupported_comparison_version", "Expected comparison_version 2.")
	}
	if !requestIdentifier.MatchString(request.RequestID) {
		return nil, problem("invalid_comparison_request", "request_id must be a 1–128 character identifier.")
	}
	if request.Candidate.ItemID <= 0 || int64(request.Candidate.ItemID) > math.MaxInt32 {
		return nil, problem("invalid_candidate", "Specify a positive 32-bit candidate item_id.")
	}
	if request.Faction != "" && request.Faction != "alliance" && request.Faction != "horde" {
		return nil, problem("invalid_comparison_request", "faction must be alliance or horde when given.")
	}
	return validateJob(request.Baseline)
}

type preparedVariant struct {
	placement string
	replaces  []ComparedItem
	job       *validatedJob
	notes     []EffectNote
}

type preparedPlacements struct {
	request   PlacementComparison
	baseline  *validatedJob
	candidate ComparedItem
	variants  []preparedVariant
}

func (r *Runner) preparePlacements(request *PlacementComparison) (*preparedPlacements, *protocol.Error) {
	baseline, err := validatePlacementComparison(request)
	if err != nil {
		return nil, err
	}
	gear, err := r.loadBaselineGear(request.Baseline, baseline, -1)
	if err != nil {
		return nil, err
	}
	catalog := gear.catalog
	candidate, exists := catalog.items[request.Candidate.ItemID]
	if !exists {
		return nil, problem("invalid_candidate", fmt.Sprintf("The simulator does not know item %d, so it cannot be compared (it may be new in this game version).", request.Candidate.ItemID))
	}
	indexes, symmetric, failure := candidateIndexes(gear, candidate)
	if failure != nil {
		return nil, failure
	}
	if !allowsClass(candidate.Classes, gear.class.ID) || !candidate.HasScaling {
		return nil, problem("invalid_candidate", "The item is not usable by this class or has no level-60 scaling data.")
	}
	if candidate.Type == "ItemTypeChest" && !gear.class.CanWearArmor(candidate.ArmorType) {
		return nil, problem("invalid_candidate", "This class cannot wear that armor type.")
	}
	if failure := checkSuffix(candidate, request.Candidate.RandomSuffix, "candidate.item"); failure != nil {
		failure.Code = "unsupported_candidate"
		return nil, failure
	}
	if (candidate.Faction == 1 && request.Faction != "alliance") || (candidate.Faction == 2 && request.Faction != "horde") {
		return nil, problem("candidate_not_equippable", "The item's faction restriction is not satisfied by the character's faction.")
	}
	if candidate.RequiredProfession != "" && candidate.RequiredProfession != "ProfessionUnknown" {
		met := false
		for _, id := range request.Professions {
			met = met || professions[id] == candidate.RequiredProfession
		}
		if !met {
			return nil, problem("candidate_not_equippable", "The item requires a profession the character does not have.")
		}
	}

	skill := ""
	switch candidate.Type {
	case "ItemTypeWeapon":
		skill = gear.rules.WeaponSkill(candidate.WeaponType, candidate.HandType == "HandTypeTwoHand")
	case "ItemTypeRanged":
		skill = gear.rules.RangedSkill(candidate.RangedType)
	}
	// Wands are the one skill that cannot be asked for: the client's skill line ID is not known yet.
	if skill != "" && skill != "Wands" && !baselineWeaponSkills(gear.input)["WeaponSkill"+skill] {
		return nil, problem("candidate_not_equippable", "The character reports no base skill for "+skill+"; the export must include every weapon skill compared, and a missing one is never assumed to be 300.")
	}
	// A candidate identical to what is already worn changes nothing, and two
	// placements that produce the same set of items are one comparison.
	seen := map[string]bool{}
	var variants []preparedVariant
	skipped := ""
	for _, index := range indexes {
		old := gear.items[index].(map[string]any)
		oldID := jsonInt(old, "id")
		if oldID == candidate.ID && jsonInt(old, "randomSuffix") == request.Candidate.RandomSuffix {
			skipped = "an identical item is already equipped there"
			continue
		}
		if reason := equipRule(gear, candidate, index); reason != "" {
			skipped = reason
			continue
		}
		if symmetric {
			signature := layoutSignature(gear.items, indexes, index, candidate.ID)
			if seen[signature] {
				continue
			}
			seen[signature] = true
		}
		replaced := cloneEquipment(gear.items)
		replaced[index] = map[string]any{"id": candidate.ID}
		if request.Candidate.RandomSuffix != 0 {
			replaced[index].(map[string]any)["randomSuffix"] = request.Candidate.RandomSuffix
		}
		var emptied map[string]any
		if emptiesOffHand(candidate) {
			if held := gear.items[offHandIndex].(map[string]any); jsonInt(held, "id") != 0 {
				emptied = held
			}
			replaced[offHandIndex] = map[string]any{}
		}
		input := cloneInput(gear.input, replaced)
		job := baseline.job
		job.RequestID = request.RequestID
		job.Input, _ = json.Marshal(input)
		validated, err := validateJob(&job)
		if err != nil {
			return nil, err
		}
		variant := preparedVariant{placement: string(exportSlots[index]), job: validated, replaces: []ComparedItem{}}
		if oldID != 0 {
			row := catalog.items[oldID]
			variant.replaces = append(variant.replaces, ComparedItem{ItemID: oldID, Name: row.Name, Enchant: jsonInt(old, "enchant"), Quality: row.Quality})
			if note := catalog.effectNote(row, "displaced"); note != nil {
				variant.notes = append(variant.notes, *note)
			}
			// The candidate is dropped bare, so the displaced item's enchant effect
			// disappears from the candidate run but not from the baseline.
			if note := catalog.enchantNote(row, jsonInt(old, "enchant"), "displaced"); note != nil {
				variant.notes = append(variant.notes, *note)
			}
			if note := catalog.suffixNote(row, jsonInt(old, "randomSuffix"), "displaced"); note != nil {
				variant.notes = append(variant.notes, *note)
			}
		}
		if emptied != nil {
			row := catalog.items[jsonInt(emptied, "id")]
			variant.replaces = append(variant.replaces, ComparedItem{ItemID: row.ID, Name: row.Name, Enchant: jsonInt(emptied, "enchant"), Quality: row.Quality})
			if note := catalog.effectNote(row, "displaced"); note != nil {
				variant.notes = append(variant.notes, *note)
			}
			if note := catalog.enchantNote(row, jsonInt(emptied, "enchant"), "displaced"); note != nil {
				variant.notes = append(variant.notes, *note)
			}
			if note := catalog.suffixNote(row, jsonInt(emptied, "randomSuffix"), "displaced"); note != nil {
				variant.notes = append(variant.notes, *note)
			}
		}
		if note := catalog.effectNote(candidate, "candidate"); note != nil {
			variant.notes = append(variant.notes, *note)
		}
		if note := ammoNote(gear, candidate, old); note != nil {
			variant.notes = append(variant.notes, *note)
		}
		if note := catalog.suffixNote(candidate, request.Candidate.RandomSuffix, "candidate"); note != nil {
			variant.notes = append(variant.notes, *note)
		}
		variants = append(variants, variant)
	}
	if len(variants) == 0 {
		message := "The candidate has no legal placement."
		if skipped != "" {
			message += " " + skipped + "."
		}
		return nil, problem("no_legal_placement", message)
	}
	snapshot := *request
	snapshot.Baseline = &baseline.job
	return &preparedPlacements{request: snapshot, baseline: baseline, variants: variants,
		candidate: ComparedItem{ItemID: candidate.ID, Name: candidate.Name, Quality: candidate.Quality}}, nil
}

// emptiesOffHand reports whether placing the candidate leaves the off hand empty: a two-hander does.
func emptiesOffHand(candidate catalogItem) bool {
	return candidate.Type == "ItemTypeWeapon" && candidate.HandType == "HandTypeTwoHand"
}

// equipRule applies the game's unique and limit-category rules against
// everything that stays equipped once the position is replaced. The off hand a
// two-hander empties does not stay equipped, so it cannot conflict.
func equipRule(gear *baselineGear, candidate catalogItem, replacedIndex int) string {
	for index, value := range gear.items {
		if index == replacedIndex || (index == offHandIndex && emptiesOffHand(candidate)) {
			continue
		}
		other := gear.catalog.items[jsonInt(value.(map[string]any), "id")]
		if other.ID == 0 {
			continue
		}
		if candidate.Unique && other.ID == candidate.ID {
			return "the item is unique and is already equipped in another slot"
		}
		if candidate.LimitCategory != 0 && other.LimitCategory == candidate.LimitCategory {
			return "another equipped item shares its limit category"
		}
	}
	return ""
}

// layoutSignature identifies the resulting set of items among the positions
// the candidate competes for, ignoring which of two equivalent slots holds what.
func layoutSignature(items []any, indexes []int, replaced, candidateID int) string {
	var parts []string
	for _, index := range indexes {
		id, enchant, suffix := candidateID, 0, 0
		if index != replaced {
			entry := items[index].(map[string]any)
			id, enchant, suffix = jsonInt(entry, "id"), jsonInt(entry, "enchant"), jsonInt(entry, "randomSuffix")
		}
		parts = append(parts, fmt.Sprintf("%d:%d:%d", id, enchant, suffix))
	}
	sort.Strings(parts)
	return fmt.Sprint(parts)
}

func cloneEquipment(items []any) []any {
	copied := make([]any, len(items))
	for i, value := range items {
		entry := map[string]any{}
		for key, field := range value.(map[string]any) {
			entry[key] = field
		}
		copied[i] = entry
	}
	return copied
}

// cloneInput shares the unmodified native input but swaps in new equipment.
func cloneInput(input map[string]any, items []any) map[string]any {
	encoded, _ := json.Marshal(input)
	decoder := json.NewDecoder(bytes.NewReader(encoded))
	decoder.UseNumber()
	var copied map[string]any
	_ = decoder.Decode(&copied)
	player := copied["raid"].(map[string]any)["parties"].([]any)[0].(map[string]any)["players"].([]any)[0].(map[string]any)
	player["equipment"].(map[string]any)["items"] = items
	return copied
}

// ComparePlacements runs the baseline once and then each legal placement, all
// under the worker's single reservation and one shared deadline.
func (r *Runner) ComparePlacements(ctx context.Context, request *PlacementComparison) (*PlacementResult, *protocol.Error) {
	if err := ctx.Err(); err != nil {
		return nil, contextError(err)
	}
	prepared, err := r.preparePlacements(request)
	if err != nil {
		return nil, err
	}
	if err := r.acquire(ctx); err != nil {
		return nil, err
	}
	defer func() { <-r.active }()
	r.pruneArtifacts()
	started := time.Now()
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()
	base := filepath.Join(r.artifactRoot(), "comparisons")
	if err := os.MkdirAll(base, 0700); err != nil {
		return nil, problem("worker_io_error", err.Error())
	}
	directory, fileErr := os.MkdirTemp(base, "comparison-")
	if fileErr != nil {
		return nil, problem("worker_io_error", fileErr.Error())
	}
	artifacts := ComparisonArtifacts{Request: filepath.Join(directory, "comparison.json"), Summary: filepath.Join(directory, "summary.json")}
	if err := writeJSONFile(artifacts.Request, &prepared.request); err != nil {
		return nil, problem("worker_io_error", err.Error())
	}
	key := r.baselineKey(prepared.baseline)
	baseline, cached := r.baselines.get(key)
	if !cached {
		var err *protocol.Error
		if baseline, err = r.execute(ctx, prepared.baseline, true); err != nil {
			return nil, variantError("Baseline", err)
		}
		r.baselines.put(key, baseline)
	}
	result := &PlacementResult{BaselineCached: cached, Status: "complete", ComparisonVersion: PlacementComparisonVersion, RequestID: prepared.request.RequestID,
		ComparisonID: filepath.Base(directory), EngineRevision: r.manifest.Revision, EngineSHA256: r.manifest.BinarySHA256,
		CandidatePolicy: "as_dropped_unenchanted", Assumptions: prepared.request.Assumptions, Candidate: prepared.candidate, Baseline: baseline, Artifacts: artifacts,
		Variants: make([]PlacementVariant, 0, len(prepared.variants))}
	for _, variant := range prepared.variants {
		run, err := r.execute(ctx, variant.job, true)
		if err != nil {
			return nil, variantError("Candidate in "+variant.placement, err)
		}
		difference, err := compareResults(baseline, run)
		if err != nil {
			return nil, err
		}
		notes := variant.notes
		if notes == nil {
			notes = []EffectNote{}
		}
		tank, err := compareTank(baseline, run, *difference)
		if err != nil {
			return nil, err
		}
		if len(notes) > 0 {
			// A missing effect makes either direction unsupported.
			difference.Outcome = "unverified"
			if tank != nil {
				tank.Overall = "unverified"
			}
		}
		result.Variants = append(result.Variants, PlacementVariant{Placement: variant.placement, Replaces: variant.replaces,
			Result: run, Difference: *difference, Tank: tank, EffectNotes: notes})
	}
	if err := ctx.Err(); err != nil {
		return nil, contextError(err)
	}
	result.ElapsedMS = time.Since(started).Milliseconds()
	if err := writeJSONFile(artifacts.Summary, result); err != nil {
		return nil, problem("worker_io_error", err.Error())
	}
	return result, nil
}

// usesArrows reports whether a ranged weapon type fires the arrows the engine models. Bows and
// crossbows both do (the user confirmed crossbows take arrows in Forever); what a gun takes is
// not known, so it is treated as a different kind of ammunition.
func usesArrows(rangedType string) bool {
	return rangedType == "RangedWeaponTypeBow" || rangedType == "RangedWeaponTypeCrossbow"
}

// ammoNote labels a Hunter's ranged weapon changing to or from a kind that does not share its
// ammunition. The engine adds the reported ammunition's damage to any ranged weapon, so a gun
// compared on a bow user's arrows would be credited with arrows. Nothing is changed in the run;
// the result says so. Bow to crossbow shares arrows and carries no note.
func ammoNote(gear *baselineGear, candidate catalogItem, replaced map[string]any) *EffectNote {
	if candidate.Type != "ItemTypeRanged" || gear.spec.PlayerField != "hunter" {
		return nil
	}
	current := gear.catalog.items[jsonInt(replaced, "id")]
	if current.RangedType == candidate.RangedType || (usesArrows(current.RangedType) && usesArrows(candidate.RangedType)) {
		return nil
	}
	return &EffectNote{ItemID: candidate.ID, Name: candidate.Name, Role: "candidate", Status: AmmoUnverified}
}

// isRelic reports whether a ranged-slot item is a relic (an idol, libram or totem): worn, with no
// weapon skill to ask for.
func isRelic(rangedType string) bool {
	return rangedType == "RangedWeaponTypeIdol" || rangedType == "RangedWeaponTypeLibram" || rangedType == "RangedWeaponTypeTotem"
}

// wornNotWielded reports whether an off-hand item is worn rather than swung: a holdable (an orb, a tome)
// or a shield. It has no weapon skill to ask for.
func wornNotWielded(weaponType string) bool {
	return weaponType == "WeaponTypeOffHand" || weaponType == "WeaponTypeShield"
}
