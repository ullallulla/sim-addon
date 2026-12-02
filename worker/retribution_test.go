package worker

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"needsim/protocol"
	"needsim/worker/fixtures"
	"needsim/worker/refgen"
)

var retributionRotations = []string{"retribution", "uw_sor_sof", "holy_shock"}

func TestRetributionReferencesProvenanceAndShape(t *testing.T) {
	for _, rotation := range retributionRotations {
		provenance := readProvenance(t, "paladin-"+rotation+".v1.provenance.json")
		digest := sha256.Sum256([]byte(fixtures.Retribution(rotation)))
		if provenance.FixtureSHA256 != hex.EncodeToString(digest[:]) {
			t.Fatalf("the %s fixture changed without its provenance", rotation)
		}
		var job Job
		if err := json.Unmarshal([]byte(fixtures.Retribution(rotation)), &job); err != nil {
			t.Fatal(err)
		}
		validated, failure := validateJob(&job)
		if failure != nil {
			t.Fatalf("%s: not a valid native job: %+v", rotation, failure)
		}
		spec, ok := specForNativePlayer("ClassPaladin", nativePlayerFields(t, validated.native))
		if !ok || spec.EngineSpec != "SpecRetributionPaladin" || validated.tank {
			t.Fatalf("%s: not recognized as a verified Retribution Paladin: %+v", rotation, spec)
		}
		if _, hasSwap := nativePlayerFields(t, validated.native)["itemSwap"]; hasSwap {
			t.Fatalf("%s must carry no swap set", rotation)
		}
		if bytes.Contains(validated.native, []byte(`"enableItemSwap"`)) || bytes.Contains(validated.native, []byte(`"swapMhImbueId"`)) {
			t.Fatalf("%s: an export cannot carry a swap set, so the reference has none", rotation)
		}
	}
}

func TestRetributionReferenceSourcesMatchThePinnedSource(t *testing.T) {
	cache := os.Getenv("NEEDSIM_ENGINE_CACHE")
	if cache == "" {
		t.Skip("set NEEDSIM_ENGINE_CACHE to check the Retribution fixture sources")
	}
	runner, failure := New(context.Background(), Config{CacheDir: cache})
	if failure != nil {
		t.Fatal(failure)
	}
	for _, rotation := range retributionRotations {
		provenance := readProvenance(t, "paladin-"+rotation+".v1.provenance.json")
		if provenance.Revision != runner.manifest.Revision {
			t.Fatalf("%s was built for another engine revision", rotation)
		}
		for path, want := range provenance.SourceFiles {
			data, err := os.ReadFile(filepath.Join(runner.manifest.SourcePath, filepath.FromSlash(path)))
			if err != nil {
				t.Fatal(err)
			}
			digest := sha256.Sum256(data)
			if hex.EncodeToString(digest[:]) != want {
				t.Fatalf("%s changed since the %s fixture was built", path, rotation)
			}
		}
	}
}

// sim/paladin/retribution records these lines (25 yards, ShortSingleTarget, 20 iterations, seed 101). The default
// APL has no swap set, so the shipped reference reproduces its lines as it is. The player's name is removed for
// these runs, as for the Protection Paladin: it shifts a Paladin's random streams. The Holy Shock suite swaps weapons from
// a set (and a swap Wizard Oil) that an export cannot carry: the reference reproduces its lines once the test adds
// that set, and without it the same job is about 6% lower (7% with buffs), which every Holy Shock result says.
func TestRetributionReferencesReproduceUpstreamRecordedDPS(t *testing.T) {
	cache := os.Getenv("NEEDSIM_ENGINE_CACHE")
	if cache == "" {
		t.Skip("set NEEDSIM_ENGINE_CACHE to compare with upstream's recorded Retribution results")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	runner, failure := New(ctx, Config{CacheDir: cache})
	if failure != nil {
		t.Fatal(failure)
	}
	swapGear, _, err := refgen.ReadSIML(runner.manifest.BinaryPath, runner.manifest.SourcePath, "ui/specs/paladin/retribution/gear_sets/holy_shock_item_swap.gear.siml")
	if err != nil {
		t.Fatal(err)
	}
	var swap map[string]any
	_ = json.Unmarshal(swapGear, &swap)
	run := func(rotation, race, talents string, buffs, withSwap bool) float64 {
		var job Job
		_ = json.Unmarshal([]byte(fixtures.Retribution(rotation)), &job)
		var input map[string]any
		_ = json.Unmarshal(job.Input, &input)
		input["simOptions"].(map[string]any)["iterations"] = 20
		player := input["raid"].(map[string]any)["parties"].([]any)[0].(map[string]any)["players"].([]any)[0].(map[string]any)
		player["race"] = race
		if talents != "" {
			player["talentsString"] = talents
		}
		if buffs {
			upstreamFullBuffsInput(input)
		} else {
			delete(player, "consumables")
		}
		if withSwap {
			player["enableItemSwap"], player["itemSwap"] = true, swap
			if consumables, ok := player["consumables"].(map[string]any); ok {
				consumables["swapMhImbueId"] = 3829 // Frost Oil, as upstream's Holy Shock suite sets it
			}
		}
		// Upstream's test player has no name, and for a Paladin the name changes the random streams.
		native, _ := json.Marshal(input)
		dps, _, _ := runEngineUnnamed(t, runner, native)
		return dps
	}
	for _, tt := range []struct {
		rotation, race, talents string
		buffs, swap             bool
		dps                     float64
	}{
		{"retribution", "RaceUndead", "", false, false, 418.45511}, {"retribution", "RaceUndead", "", true, false, 943.36498},
		{"retribution", "RaceHuman", "", false, false, 416.69443}, {"retribution", "RaceHuman", "", true, false, 943.02693},
		{"uw_sor_sof", "RaceUndead", "", false, false, 394.19716}, {"uw_sor_sof", "RaceUndead", "", true, false, 838.19446},
		{"uw_sor_sof", "RaceHuman", "", false, false, 393.29664}, {"uw_sor_sof", "RaceHuman", "", true, false, 835.68223},
		{"holy_shock", "RaceUndead", "", false, true, 457.90282}, {"holy_shock", "RaceUndead", "", true, true, 982.51076},
		{"holy_shock", "RaceHuman", "", false, true, 453.69532}, {"holy_shock", "RaceHuman", "", true, true, 981.04955},
	} {
		if got := run(tt.rotation, tt.race, tt.talents, tt.buffs, tt.swap); math.Abs(got-tt.dps) > 0.00001 {
			t.Errorf("%s %s %q buffs=%v: DPS %.5f, upstream recorded %.5f", tt.rotation, tt.race, tt.talents, tt.buffs, got, tt.dps)
		}
	}
	// Without the swap set the Holy Shock reference is lower, which is what the result says.
	// The Holy Shock result states the size of the gap; these bounds keep that sentence true.
	for _, tt := range []struct {
		buffs     bool
		with      float64
		low, high float64 // percent
	}{{false, 457.90282, 4, 10}, {true, 982.51076, 4, 10}} {
		without := run("holy_shock", "RaceUndead", "", tt.buffs, false)
		gap := 100 * (tt.with - without) / tt.with
		if gap < tt.low || gap > tt.high {
			t.Errorf("buffs=%v: without the swap set %.3f against upstream's %.3f is %.1f%% lower, outside the %v-%v%% the result states", tt.buffs, without, tt.with, gap, tt.low, tt.high)
		}
		t.Logf("Holy Shock without its swap set, buffs=%v: %.3f against upstream's %.3f (%.1f%% lower)", tt.buffs, without, tt.with, gap)
	}
}

func retributionExportRequest(t *testing.T) *protocol.Request {
	t.Helper()
	data, err := os.ReadFile("../fixtures/retribution-export.v1.json")
	if err != nil {
		t.Fatal(err)
	}
	request, failure := protocol.ReadRequest(bytes.NewReader(data))
	if failure != nil {
		t.Fatal(failure)
	}
	return request
}

func retributionRunner(t *testing.T) (*Runner, *protocol.Request) {
	t.Helper()
	runner := helperRunner(t)
	runner.catalogOnce.Do(func() {})
	runner.catalog = &itemCatalog{items: map[int]catalogItem{}, enchants: map[int][]catalogEnchant{}}
	request := retributionExportRequest(t)
	for index, slot := range exportSlots {
		entry := request.Character.Equipment[slot]
		if entry.Status != "equipped" {
			continue
		}
		row := catalogItem{ID: entry.Item.ID, Type: "ItemType" + exportTypes[index], HasScaling: true, ArmorType: "ArmorTypePlate"}
		switch slot {
		case protocol.MainHand:
			row.HandType, row.WeaponType = "HandTypeTwoHand", "WeaponTypeAxe"
		case protocol.Ranged:
			row.RangedType = "RangedWeaponTypeLibram"
		}
		runner.catalog.items[entry.Item.ID] = row
		if entry.Item.EnchantID != nil && *entry.Item.EnchantID != 0 {
			id := *entry.Item.EnchantID
			if runner.catalog.enchants[id] == nil {
				runner.catalog.enchants[id] = []catalogEnchant{{Types: map[string]bool{}, Primary: row.Type, Supported: true}}
			}
			runner.catalog.enchants[id][0].Types[row.Type] = true
		}
	}
	return runner, request
}

func retributionSettings(rotation string) ExportSettings {
	return ExportSettings{Rotation: rotation, Preset: rotation + "-reference-v1"}
}

func TestRetributionExportConvertsToEachUpstreamRotation(t *testing.T) {
	for _, rotation := range retributionRotations {
		runner, request := retributionRunner(t)
		job, failure := runner.ConvertExport(request, retributionSettings(rotation))
		if failure != nil {
			t.Fatalf("%s: %v %+v", rotation, failure, failure.Issues)
		}
		var template Job
		_ = json.Unmarshal([]byte(fixtures.Retribution(rotation)), &template)
		reference, failure := validateJob(&template)
		if failure != nil {
			t.Fatal(failure)
		}
		got, want := nativePlayerFields(t, job.Input), nativePlayerFields(t, reference.native)
		for _, field := range []string{"rotation", "consumables", "reactionTimeMs", "channelClipDelayMs", "distanceFromTarget", "retributionPaladin"} {
			var a, b bytes.Buffer
			_ = json.Compact(&a, got[field])
			_ = json.Compact(&b, want[field])
			if a.String() != b.String() {
				t.Fatalf("%s: %s differs from the pinned reference:\n%s\n%s", rotation, field, a.String(), b.String())
			}
		}
		runner.catalog.items[900180] = catalogItem{ID: 900180, Name: "Test Ring", Type: "ItemTypeFinger", HasScaling: true}
		request.Candidate = protocol.Candidate{Item: protocol.Item{ID: 900180, Link: "item:900180:0:0:0:0:0:0:0:60"}, EquipLocation: "INVTYPE_FINGER"}
		comparison, failure := runner.ComparisonFromExport(request, retributionSettings(rotation))
		if failure != nil {
			t.Fatalf("%v %+v", failure, failure.Issues)
		}
		text := strings.Join(comparison.Assumptions, " ")
		if strings.Contains(text, "item-swap set") != (rotation == "holy_shock") || !strings.Contains(text, "ALPHA") {
			t.Fatalf("%s: assumptions %q", rotation, text)
		}
	}
}

func TestRetributionExportNativeInputIsUnchanged(t *testing.T) {
	runner, request := retributionRunner(t)
	job, failure := runner.ConvertExport(request, retributionSettings("retribution"))
	if failure != nil {
		t.Fatalf("%v %+v", failure, failure.Issues)
	}
	path := filepath.Join("fixtures", "golden", "paladin-retribution-reference-v1.baseline.json")
	if os.Getenv("UPDATE_GOLDEN") != "" {
		if err := os.WriteFile(path, job.Input, 0644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(want, job.Input) {
		t.Fatalf("%s changed; rerun with UPDATE_GOLDEN=1 and review the diff (%v)", path, err)
	}
}

func TestRealRetributionExportMatchesEachReferenceJob(t *testing.T) {
	cache := os.Getenv("NEEDSIM_ENGINE_CACHE")
	if cache == "" {
		t.Skip("set NEEDSIM_ENGINE_CACHE to run the pinned native Retribution parity check")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	runner, failure := New(ctx, Config{CacheDir: cache})
	if failure != nil {
		t.Fatal(failure)
	}
	catalog, _ := runner.loadCatalog()
	for _, rotation := range retributionRotations {
		request := retributionExportRequest(t)
		withRolledSuffixes(request, catalog)
		job, failure := runner.ConvertExport(request, retributionSettings(rotation))
		if failure != nil {
			t.Fatalf("%s: %v %+v", rotation, failure, failure.Issues)
		}
		var reference Job
		_ = json.Unmarshal([]byte(fixtures.Retribution(rotation)), &reference)
		var input map[string]any
		_ = json.Unmarshal(reference.Input, &input)
		player := input["raid"].(map[string]any)["parties"].([]any)[0].(map[string]any)["players"].([]any)[0].(map[string]any)
		converted := nativePlayerFields(t, job.Input)
		for _, field := range []string{"equipment", "talentsString", "profession1", "profession2", "name"} {
			var value any
			_ = json.Unmarshal(converted[field], &value)
			player[field] = value
		}
		reference.Input, _ = json.Marshal(input)
		want, failure := runner.Run(ctx, &reference)
		if failure != nil {
			t.Fatal(failure)
		}
		got, failure := runner.Run(ctx, job)
		if failure != nil {
			t.Fatal(failure)
		}
		if got.DPS != want.DPS || got.DPSStdev != want.DPSStdev || got.DPS <= 0 {
			t.Fatalf("%s parity failed: converted %+v, reference %+v", rotation, got, want)
		}
		t.Logf("%s: DPS %.1f, stdev %.1f", rotation, got.DPS, got.DPSStdev)
	}
	request := retributionExportRequest(t)
	withRolledSuffixes(request, catalog)
	request.Candidate = protocol.Candidate{Item: protocol.Item{ID: 21189, Link: "item:21189:0:0:0:0:0:0:0:60"}, EquipLocation: "INVTYPE_FINGER"}
	comparison, failure := runner.ComparisonFromExport(request, retributionSettings("retribution"))
	if failure != nil {
		t.Fatalf("%v %+v", failure, failure.Issues)
	}
	result, failure := runner.ComparePlacements(ctx, comparison)
	if failure != nil || len(result.Variants) == 0 || len(result.Variants[0].Result.Abilities) == 0 {
		t.Fatalf("%+v %+v", failure, result)
	}
	t.Logf("%s in %s: %.1f vs baseline %.1f (%s)", result.Candidate.Name, result.Variants[0].Placement, result.Variants[0].Result.DPS, result.Baseline.DPS, result.Variants[0].Difference.Outcome)
}
