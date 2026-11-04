package worker

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

const testRing = 900010

func placementRunner(t *testing.T) *Runner {
	t.Helper()
	runner := comparisonRunner(t)
	runner.catalog.items[testRing] = catalogItem{ID: testRing, Name: "Test Ring", Type: "ItemTypeFinger", HasScaling: true}
	runner.catalog.items[900011] = catalogItem{ID: 900011, Name: "Test Trinket", Type: "ItemTypeTrinket", HasScaling: true, HasEffects: true}
	return runner
}

func placementRequest(t *testing.T, candidate int, edit func(items []any)) *PlacementComparison {
	t.Helper()
	base := comparisonRequest(t)
	var input map[string]any
	_ = json.Unmarshal(base.Baseline.Input, &input)
	if edit != nil {
		edit(object(nativePlayer(map[string]any{"input": input}), "equipment")["items"].([]any))
	}
	base.Baseline.Input, _ = json.Marshal(input)
	return &PlacementComparison{ComparisonVersion: PlacementComparisonVersion, RequestID: base.RequestID,
		Baseline: base.Baseline, Candidate: PlacementCandidate{ItemID: candidate}}
}

func nativeItemIDs(t *testing.T, native []byte) []int {
	t.Helper()
	var request nativeRequest
	_ = json.Unmarshal(native, &request)
	var gear struct {
		Items []struct {
			ID int `json:"id"`
		} `json:"items"`
	}
	_ = json.Unmarshal(request.Raid.Parties[0].Players[0].Equipment, &gear)
	ids := make([]int, len(gear.Items))
	for i, item := range gear.Items {
		ids[i] = item.ID
	}
	return ids
}

func TestRingCandidateGetsOneVariantPerRingSlot(t *testing.T) {
	request := placementRequest(t, testRing, nil)
	before, _ := json.Marshal(request)
	prepared, err := placementRunner(t).preparePlacements(request)
	if err != nil {
		t.Fatal(err)
	}
	if len(prepared.variants) != 2 || prepared.variants[0].placement != "finger1" || prepared.variants[1].placement != "finger2" {
		t.Fatalf("wrong placements: %+v", prepared.variants)
	}
	baseline := nativeItemIDs(t, prepared.baseline.native)
	for n, variant := range prepared.variants {
		got := nativeItemIDs(t, variant.job.native)
		for i := range got {
			want := baseline[i]
			if i == 10+n {
				want = testRing
			}
			if got[i] != want {
				t.Fatalf("variant %d changed slot %d: %d, want %d", n, i, got[i], want)
			}
		}
		if len(variant.replaces) != 1 || variant.replaces[0].ItemID != baseline[10+n] {
			t.Fatalf("variant %d displaced the wrong item: %+v", n, variant.replaces)
		}
	}
	after, _ := json.Marshal(request)
	if !bytes.Equal(before, after) {
		t.Fatal("caller request mutated")
	}
}

func TestIdenticalRingsProduceOneVariant(t *testing.T) {
	request := placementRequest(t, testRing, func(items []any) { items[11] = map[string]any{"id": 18821} })
	prepared, err := placementRunner(t).preparePlacements(request)
	if err != nil || len(prepared.variants) != 1 {
		t.Fatalf("equivalent placements not merged: %+v %v", prepared, err)
	}
}

func TestEmptyTrinketSlotIsAPlacementThatDisplacesNothing(t *testing.T) {
	request := placementRequest(t, 900011, func(items []any) { items[13] = map[string]any{} })
	prepared, err := placementRunner(t).preparePlacements(request)
	if err != nil || len(prepared.variants) != 2 {
		t.Fatalf("want two variants, got %+v %v", prepared, err)
	}
	if len(prepared.variants[1].replaces) != 0 || prepared.variants[1].placement != "trinket2" {
		t.Fatalf("empty slot should displace nothing: %+v", prepared.variants[1])
	}
	if len(prepared.variants[0].replaces) != 1 {
		t.Fatalf("occupied slot should report the displaced trinket: %+v", prepared.variants[0])
	}
}

func TestUniqueAndLimitRulesAreEquipRulesBetweenSlots(t *testing.T) {
	runner := placementRunner(t)
	// The worn ring 15855 is unique; offering it again is only legal where it replaces itself.
	row := runner.catalog.items[15855]
	row.Unique = true
	runner.catalog.items[15855] = row
	if _, err := runner.preparePlacements(placementRequest(t, 15855, nil)); err == nil || err.Code != "no_legal_placement" {
		t.Fatalf("duplicate unique ring accepted: %v", err)
	}
	// A second ring from the same limit category cannot replace the other slot's ring.
	runner.catalog.items[18821] = catalogItem{ID: 18821, Name: "A", Type: "ItemTypeFinger", HasScaling: true, LimitCategory: 7}
	runner.catalog.items[testRing] = catalogItem{ID: testRing, Name: "Test Ring", Type: "ItemTypeFinger", HasScaling: true, LimitCategory: 7}
	prepared, err := runner.preparePlacements(placementRequest(t, testRing, nil))
	if err != nil || len(prepared.variants) != 1 || prepared.variants[0].placement != "finger1" {
		t.Fatalf("only the slot holding the same-category ring is legal: %+v %v", prepared, err)
	}
}

func TestPlacementRejectsUnusableCandidates(t *testing.T) {
	runner := placementRunner(t)
	runner.catalog.items[900020] = catalogItem{ID: 900020, Type: "ItemTypeFinger", HasScaling: true, Faction: 1}
	runner.catalog.items[900021] = catalogItem{ID: 900021, Type: "ItemTypeFinger", HasScaling: true, HasRandomSuffix: true}
	runner.catalog.items[900022] = catalogItem{ID: 900022, Type: "ItemTypeFinger", HasScaling: true, Classes: []int{2}}
	runner.catalog.items[900023] = catalogItem{ID: 900023, Type: "ItemTypeNeck", HasScaling: true}
	for id, code := range map[int]string{900020: "candidate_not_equippable", 900021: "unsupported_candidate", 900022: "invalid_candidate", 900023: "unsupported_candidate", 999999: "invalid_candidate"} {
		if _, err := runner.preparePlacements(placementRequest(t, id, nil)); err == nil || err.Code != code {
			t.Fatalf("item %d: want %s, got %v", id, code, err)
		}
	}
	faction := placementRequest(t, 900020, nil)
	faction.Faction = "alliance"
	if _, err := runner.preparePlacements(faction); err != nil {
		t.Fatalf("satisfied faction rejected: %v", err)
	}
}

func TestPlacementEffectNotesDowngradeConfidence(t *testing.T) {
	t.Setenv("NEEDSIM_TEST_ENGINE", "comparison")
	runner := placementRunner(t)
	runner.catalog.modeledItems = map[int]bool{}
	result, err := runner.ComparePlacements(context.Background(), placementRequest(t, testRing, nil))
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Variants) != 2 || result.Baseline.DPS != 500 {
		t.Fatalf("unexpected result: %+v", result)
	}
	for _, variant := range result.Variants {
		if variant.Result.DPS != 560 || variant.Difference.Outcome != "upgrade" || len(variant.EffectNotes) != 0 {
			t.Fatalf("plain ring should be a confident upgrade: %+v", variant)
		}
	}
	trinket, err := runner.ComparePlacements(context.Background(), placementRequest(t, 900011, nil))
	if err != nil {
		t.Fatal(err)
	}
	for _, variant := range trinket.Variants {
		if variant.Difference.Outcome != "unverified" || len(variant.EffectNotes) == 0 || variant.EffectNotes[0].Status != EffectNotSimulated {
			t.Fatalf("unmodeled effect must not yield a verdict: %+v", variant)
		}
	}
}

func TestPlacementRequestValidation(t *testing.T) {
	for _, change := range []func(*PlacementComparison){
		func(r *PlacementComparison) { r.ComparisonVersion = 1 },
		func(r *PlacementComparison) { r.RequestID = "../x" },
		func(r *PlacementComparison) { r.Candidate.ItemID = 0 },
		func(r *PlacementComparison) { r.Faction = "neutral" },
	} {
		request := placementRequest(t, testRing, nil)
		change(request)
		if _, err := validatePlacementComparison(request); err == nil {
			t.Fatal("invalid request accepted")
		}
	}
	data, _ := json.Marshal(placementRequest(t, testRing, nil))
	if _, err := ReadPlacementComparison(strings.NewReader(strings.Replace(string(data), `"candidate"`, `"candidates"`, 1))); err == nil {
		t.Fatal("unknown field accepted")
	}
}

// The native loader fills rings and trinkets by order, not list index. Two
// layouts holding the same items must therefore simulate identically.
func TestRealEngineIgnoresRingAndTrinketListOrder(t *testing.T) {
	cache := os.Getenv("NEEDSIM_ENGINE_CACHE")
	if cache == "" {
		t.Skip("set NEEDSIM_ENGINE_CACHE to run the pinned native placement check")
	}
	runner, failure := New(context.Background(), Config{CacheDir: cache})
	if failure != nil {
		t.Fatal(failure)
	}
	for _, tt := range []struct {
		name         string
		a, b         int // native positions of the two slots
		first, other int
		candidate    int
	}{
		{"rings", 10, 11, 18821, 15855, 1116},
		{"trinkets", 12, 13, 10659, 10779, 11811},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dps := map[string]float64{}
			for name, swapped := range map[string]bool{"original": false, "swapped": true} {
				request := placementRequest(t, tt.candidate, func(items []any) {
					if swapped {
						items[tt.a], items[tt.b] = map[string]any{"id": tt.other}, map[string]any{"id": tt.first}
					}
				})
				result, failure := runner.ComparePlacements(context.Background(), request)
				if failure != nil {
					t.Fatal(failure)
				}
				// Whichever variant displaces `first` leaves {candidate, other}.
				for _, variant := range result.Variants {
					if len(variant.Replaces) == 1 && variant.Replaces[0].ItemID == tt.first {
						dps[name] = variant.Result.DPS
					}
				}
			}
			if dps["original"] == 0 || dps["original"] != dps["swapped"] {
				t.Fatalf("slot order changed the result: %+v", dps)
			}
		})
	}
}

func weaponRequest(t *testing.T, candidate int, skills ...string) *PlacementComparison {
	t.Helper()
	request := placementRequest(t, candidate, nil)
	var input map[string]any
	_ = json.Unmarshal(request.Baseline.Input, &input)
	list := []any{}
	for _, skill := range skills {
		list = append(list, map[string]any{"skill": "WeaponSkill" + skill, "value": 300})
	}
	nativePlayer(map[string]any{"input": input})["weaponSkills"] = list
	request.Baseline.Input, _ = json.Marshal(input)
	return request
}

func weaponRunner(t *testing.T) *Runner {
	runner := placementRunner(t)
	for id, hand := range map[int]string{900030: "HandTypeOneHand", 900031: "HandTypeMainHand", 900032: "HandTypeOffHand", 900033: "HandTypeTwoHand"} {
		runner.catalog.items[id] = catalogItem{ID: id, Name: "Test weapon", Type: "ItemTypeWeapon", HandType: hand, WeaponType: "WeaponTypeSword", HasScaling: true}
	}
	runner.catalog.items[900034] = catalogItem{ID: 900034, Name: "Shield", Type: "ItemTypeWeapon", HandType: "HandTypeOffHand", WeaponType: "WeaponTypeShield", HasScaling: true}
	runner.catalog.items[900035] = catalogItem{ID: 900035, Name: "Dagger", Type: "ItemTypeWeapon", HandType: "HandTypeOneHand", WeaponType: "WeaponTypeDagger", HasScaling: true}
	return runner
}

func TestWeaponsFollowHandTypeAndNeverMergeHands(t *testing.T) {
	runner := weaponRunner(t)
	for id, want := range map[int][]string{900030: {"main_hand", "off_hand"}, 900031: {"main_hand"}, 900032: {"off_hand"}} {
		prepared, err := runner.preparePlacements(weaponRequest(t, id, "Swords"))
		if err != nil {
			t.Fatalf("item %d: %v", id, err)
		}
		var got []string
		for _, variant := range prepared.variants {
			got = append(got, variant.placement)
		}
		if strings.Join(got, ",") != strings.Join(want, ",") {
			t.Fatalf("item %d: placements %v, want %v", id, got, want)
		}
	}
	// Identical weapons in both hands are still two different placements.
	request := weaponRequest(t, 900030, "Swords")
	var input map[string]any
	_ = json.Unmarshal(request.Baseline.Input, &input)
	object(nativePlayer(map[string]any{"input": input}), "equipment")["items"].([]any)[offHandIndex] = map[string]any{"id": 12774}
	request.Baseline.Input, _ = json.Marshal(input)
	if prepared, err := runner.preparePlacements(request); err != nil || len(prepared.variants) != 2 {
		t.Fatalf("hands must not be merged: %+v %v", prepared, err)
	}
}

func TestWeaponCandidatesAreRefusedUnlessTheRotationAndSkillsAreValidated(t *testing.T) {
	runner := weaponRunner(t)
	for _, tt := range []struct {
		name   string
		id     int
		skills []string
		code   string
	}{
		{"two-handed, skill not reported", 900033, []string{"Swords"}, "candidate_not_equippable"},
		{"skill not reported", 900035, []string{"Swords"}, "candidate_not_equippable"},
		{"no skills at all", 900030, nil, "candidate_not_equippable"},
	} {
		if _, err := runner.preparePlacements(weaponRequest(t, tt.id, tt.skills...)); err == nil || err.Code != tt.code {
			t.Fatalf("%s: want %s, got %v", tt.name, tt.code, err)
		}
	}
	if _, err := runner.preparePlacements(weaponRequest(t, 900035, "Swords", "Daggers")); err != nil {
		t.Fatalf("a reported skill must be accepted: %v", err)
	}
}

// A shield is worn in the off hand and needs no weapon skill.
func TestShieldsGoInTheOffHandWithoutASkill(t *testing.T) {
	runner := weaponRunner(t)
	prepared, err := runner.preparePlacements(weaponRequest(t, 900034))
	if err != nil {
		t.Fatalf("a shield must be compared: %v", err)
	}
	if len(prepared.variants) != 1 || prepared.variants[0].placement != "off_hand" {
		t.Fatalf("a shield goes in the off hand only: %+v", prepared.variants)
	}
}

func TestUniqueWeaponCannotBeEquippedInBothHands(t *testing.T) {
	runner := weaponRunner(t)
	row := runner.catalog.items[900030]
	row.Unique = true
	runner.catalog.items[900030] = row
	request := weaponRequest(t, 900030, "Swords")
	var input map[string]any
	_ = json.Unmarshal(request.Baseline.Input, &input)
	object(nativePlayer(map[string]any{"input": input}), "equipment")["items"].([]any)[mainHandIndex] = map[string]any{"id": 900030}
	request.Baseline.Input, _ = json.Marshal(input)
	runner.catalog.items[900030] = row
	if _, err := runner.preparePlacements(request); err == nil || err.Code != "no_legal_placement" {
		t.Fatalf("duplicate unique weapon accepted: %v", err)
	}
}

func TestDisplacedItemsUnsimulatedEnchantIsLabeled(t *testing.T) {
	runner := placementRunner(t)
	runner.catalog.modeledItems, runner.catalog.modeledEnchants = map[int]bool{}, map[int]bool{}
	runner.catalog.enchants = map[int][]catalogEnchant{777: {{Types: map[string]bool{"ItemTypeFinger": true}, Supported: true, HasEffects: true}}}
	request := placementRequest(t, testRing, func(items []any) { items[10] = map[string]any{"id": 18821, "enchant": 777} })
	prepared, err := runner.preparePlacements(request)
	if err != nil {
		t.Fatal(err)
	}
	first, second := prepared.variants[0], prepared.variants[1]
	if len(first.notes) != 1 || first.notes[0].EnchantID != 777 || first.notes[0].Role != "displaced" || first.notes[0].Status != EffectNotSimulated {
		t.Fatalf("replacing the enchanted ring must flag its enchant: %+v", first.notes)
	}
	if len(second.notes) != 0 {
		t.Fatalf("the untouched enchanted ring must not be flagged on the other placement: %+v", second.notes)
	}
}

func TestWeaponTypesTheClassCannotWieldAreInvalidCandidates(t *testing.T) {
	runner := weaponRunner(t)
	runner.catalog.items[900040] = catalogItem{ID: 900040, Type: "ItemTypeWeapon", HandType: "HandTypeOneHand", WeaponType: "WeaponTypeWand", HasScaling: true}
	if _, err := runner.preparePlacements(weaponRequest(t, 900040, "Swords")); err == nil || err.Code != "invalid_candidate" {
		t.Fatalf("a weapon type outside the class table must be invalid: %v", err)
	}
}

// twoHanderOverOffHand is a two-hand sword candidate against a baseline whose off hand holds offHand.
func twoHanderOverOffHand(t *testing.T, runner *Runner, offHand map[string]any) *PlacementComparison {
	t.Helper()
	runner.catalog.items[900036] = catalogItem{ID: 900036, Name: "Off-hand sword", Type: "ItemTypeWeapon", HandType: "HandTypeOneHand", WeaponType: "WeaponTypeSword", HasScaling: true}
	request := weaponRequest(t, 900033, "Swords", "TwoHandedSwords")
	var input map[string]any
	_ = json.Unmarshal(request.Baseline.Input, &input)
	object(nativePlayer(map[string]any{"input": input}), "equipment")["items"].([]any)[offHandIndex] = offHand
	request.Baseline.Input, _ = json.Marshal(input)
	return request
}

// The off hand a two-hander empties is not worn alongside it, so it cannot break a limit-category rule.
func TestTwoHanderIsNotBlockedByTheOffHandItEmpties(t *testing.T) {
	runner := weaponRunner(t)
	request := twoHanderOverOffHand(t, runner, map[string]any{"id": 900036})
	for _, id := range []int{900033, 900036} {
		row := runner.catalog.items[id]
		row.LimitCategory = 5
		runner.catalog.items[id] = row
	}
	prepared, err := runner.preparePlacements(request)
	if err != nil {
		t.Fatalf("the emptied off hand must not block the two-hander: %v", err)
	}
	if len(prepared.variants) != 1 || len(prepared.variants[0].replaces) != 2 || prepared.variants[0].replaces[1].ItemID != 900036 {
		t.Fatalf("the two-hander must replace the main hand and empty the off hand: %+v", prepared.variants)
	}
}

// The emptied off hand loses its random suffix in the candidate run, which is labeled as for the item replaced directly.
func TestTwoHanderLabelsTheEmptiedOffHandsRandomSuffix(t *testing.T) {
	runner := weaponRunner(t)
	request := twoHanderOverOffHand(t, runner, map[string]any{"id": 900036, "randomSuffix": 123})
	prepared, err := runner.preparePlacements(request)
	if err != nil {
		t.Fatal(err)
	}
	for _, note := range prepared.variants[0].notes {
		if note.ItemID == 900036 && note.RandomSuffixID == 123 && note.Role == "displaced" && note.Status == SuffixUnverified {
			return
		}
	}
	t.Fatalf("the emptied off hand's suffix must be labeled: %+v", prepared.variants[0].notes)
}
