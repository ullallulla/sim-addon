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
)

var priestRotations = []string{"shadow_testing", "smite_testing"}

func TestShadowPriestReferencesProvenanceAndShape(t *testing.T) {
	for _, rotation := range priestRotations {
		provenance := readProvenance(t, "priest-"+rotation+".v1.provenance.json")
		digest := sha256.Sum256([]byte(fixtures.Priest(rotation)))
		if provenance.FixtureSHA256 != hex.EncodeToString(digest[:]) {
			t.Fatalf("the %s fixture changed without its provenance", rotation)
		}
		var job Job
		if err := json.Unmarshal([]byte(fixtures.Priest(rotation)), &job); err != nil {
			t.Fatal(err)
		}
		validated, failure := validateJob(&job)
		if failure != nil {
			t.Fatalf("%s: not a valid native job: %+v", rotation, failure)
		}
		if spec, ok := specForNativePlayer("ClassPriest", nativePlayerFields(t, validated.native)); !ok || spec.Class != "PRIEST" {
			t.Fatalf("%s: not recognized as a verified Shadow Priest: %+v", rotation, spec)
		}
		if priestTemplateOptions(rotation) == nil {
			t.Fatalf("%s: options unreadable", rotation)
		}
	}
}

func TestShadowPriestReferenceSourcesMatchThePinnedSource(t *testing.T) {
	cache := os.Getenv("NEEDSIM_ENGINE_CACHE")
	if cache == "" {
		t.Skip("set NEEDSIM_ENGINE_CACHE to check the Shadow Priest fixture sources")
	}
	runner, failure := New(context.Background(), Config{CacheDir: cache})
	if failure != nil {
		t.Fatal(failure)
	}
	for _, rotation := range priestRotations {
		provenance := readProvenance(t, "priest-"+rotation+".v1.provenance.json")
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

// sim/priest records these lines for the testing build (Troll, Undead, Dwarf and Night Elf; 0 yards,
// ShortSingleTarget, 20 iterations, seed 101): the no-buffs lines check the rotation and gear, the full-buffs
// lines the consumables. The smite build has no recorded run.
func TestShadowPriestReferenceReproducesUpstreamRecordedDPS(t *testing.T) {
	cache := os.Getenv("NEEDSIM_ENGINE_CACHE")
	if cache == "" {
		t.Skip("set NEEDSIM_ENGINE_CACHE to compare with upstream's recorded Shadow Priest results")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	runner, failure := New(ctx, Config{CacheDir: cache})
	if failure != nil {
		t.Fatal(failure)
	}
	for _, tt := range []struct {
		race    string
		buffs   bool
		dps     float64
		comment string
	}{
		{"RaceTroll", false, 524.64073, ""}, {"RaceTroll", true, 751.40148, ""},
		{"RaceUndead", false, 532.45095, ""}, {"RaceUndead", true, 745.01558, ""},
		{"RaceDwarf", false, 533.50218, ""}, {"RaceDwarf", true, 752.77831, ""},
		{"RaceNightElf", false, 539.63883, ""}, {"RaceNightElf", true, 765.08384, ""},
	} {
		var job Job
		_ = json.Unmarshal([]byte(fixtures.Priest("shadow_testing")), &job)
		var input map[string]any
		_ = json.Unmarshal(job.Input, &input)
		input["simOptions"].(map[string]any)["iterations"] = 20
		player := input["raid"].(map[string]any)["parties"].([]any)[0].(map[string]any)["players"].([]any)[0].(map[string]any)
		player["race"] = tt.race
		if tt.buffs {
			upstreamFullBuffsInput(input)
		} else {
			delete(player, "consumables")
		}
		job.Input, _ = json.Marshal(input)
		result, failure := runner.Run(ctx, &job)
		if failure != nil {
			t.Fatalf("%s: %+v", tt.race, failure)
		}
		if math.Abs(result.DPS-tt.dps) > 0.00001 {
			t.Errorf("%s buffs=%v: DPS %.5f, upstream recorded %.5f", tt.race, tt.buffs, result.DPS, tt.dps)
		}
	}
}

func priestExportRequest(t *testing.T) *protocol.Request {
	t.Helper()
	data, err := os.ReadFile("../fixtures/priest-export.v1.json")
	if err != nil {
		t.Fatal(err)
	}
	request, failure := protocol.ReadRequest(bytes.NewReader(data))
	if failure != nil {
		t.Fatal(failure)
	}
	return request
}

func priestRunner(t *testing.T) (*Runner, *protocol.Request) {
	t.Helper()
	runner := helperRunner(t)
	runner.catalogOnce.Do(func() {})
	runner.catalog = &itemCatalog{items: map[int]catalogItem{}, enchants: map[int][]catalogEnchant{}}
	request := priestExportRequest(t)
	for index, slot := range exportSlots {
		entry := request.Character.Equipment[slot]
		if entry.Status != "equipped" {
			continue
		}
		row := catalogItem{ID: entry.Item.ID, Type: "ItemType" + exportTypes[index], HasScaling: true, ArmorType: "ArmorTypeCloth"}
		switch slot {
		case protocol.MainHand:
			row.HandType, row.WeaponType = "HandTypeMainHand", "WeaponTypeDagger"
		case protocol.OffHand:
			row.HandType, row.WeaponType = "HandTypeOffHand", "WeaponTypeOffHand"
		case protocol.Ranged:
			row.RangedType = "RangedWeaponTypeWand"
		}
		if entry.Item.RandomSuffixID != nil && *entry.Item.RandomSuffixID != 0 {
			row.HasRandomSuffix, row.RandomSuffixOptions = true, []int{*entry.Item.RandomSuffixID}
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

func priestSettings(rotation string) ExportSettings {
	return ExportSettings{Rotation: rotation, Preset: rotation + "-reference-v1"}
}

func TestShadowPriestExportConvertsToEachUpstreamBuild(t *testing.T) {
	for _, rotation := range priestRotations {
		runner, request := priestRunner(t)
		job, failure := runner.ConvertExport(request, priestSettings(rotation))
		if failure != nil {
			t.Fatalf("%s: %v %+v", rotation, failure, failure.Issues)
		}
		var template Job
		_ = json.Unmarshal([]byte(fixtures.Priest(rotation)), &template)
		reference, failure := validateJob(&template)
		if failure != nil {
			t.Fatal(failure)
		}
		got, want := nativePlayerFields(t, job.Input), nativePlayerFields(t, reference.native)
		for _, field := range []string{"rotation", "consumables", "reactionTimeMs", "channelClipDelayMs", "distanceFromTarget", "dpsPriest"} {
			var a, b bytes.Buffer
			_ = json.Compact(&a, got[field])
			_ = json.Compact(&b, want[field])
			if a.String() != b.String() {
				t.Fatalf("%s: %s differs from the pinned reference:\n%s\n%s", rotation, field, a.String(), b.String())
			}
		}
	}
	runner, request := priestRunner(t)
	runner.catalog.items[900160] = catalogItem{ID: 900160, Name: "Test Ring", Type: "ItemTypeFinger", HasScaling: true}
	request.Candidate = protocol.Candidate{Item: protocol.Item{ID: 900160, Link: "item:900160:0:0:0:0:0:0:0:60"}, EquipLocation: "INVTYPE_FINGER"}
	comparison, failure := runner.ComparisonFromExport(request, priestSettings("shadow_testing"))
	if failure != nil {
		t.Fatalf("%v %+v", failure, failure.Issues)
	}
	if text := strings.Join(comparison.Assumptions, " "); !strings.Contains(text, "Inner Fire") || !strings.Contains(text, "wand skill") || !strings.Contains(text, "ALPHA") {
		t.Fatalf("assumptions %q", text)
	}
}

func TestShadowPriestExportNativeInputIsUnchanged(t *testing.T) {
	runner, request := priestRunner(t)
	job, failure := runner.ConvertExport(request, priestSettings("shadow_testing"))
	if failure != nil {
		t.Fatalf("%v %+v", failure, failure.Issues)
	}
	path := filepath.Join("fixtures", "golden", "priest-shadow_testing-reference-v1.baseline.json")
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

func TestRealShadowPriestExportMatchesEachReferenceJob(t *testing.T) {
	cache := os.Getenv("NEEDSIM_ENGINE_CACHE")
	if cache == "" {
		t.Skip("set NEEDSIM_ENGINE_CACHE to run the pinned native Shadow Priest parity check")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	runner, failure := New(ctx, Config{CacheDir: cache})
	if failure != nil {
		t.Fatal(failure)
	}
	for _, rotation := range priestRotations {
		job, failure := runner.ConvertExport(priestExportRequest(t), priestSettings(rotation))
		if failure != nil {
			t.Fatalf("%s: %v %+v", rotation, failure, failure.Issues)
		}
		var reference Job
		_ = json.Unmarshal([]byte(fixtures.Priest(rotation)), &reference)
		var input map[string]any
		_ = json.Unmarshal(reference.Input, &input)
		player := input["raid"].(map[string]any)["parties"].([]any)[0].(map[string]any)["players"].([]any)[0].(map[string]any)
		converted := nativePlayerFields(t, job.Input)
		for _, field := range []string{"equipment", "talentsString", "race", "profession1", "profession2"} {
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
	request := priestExportRequest(t)
	request.Candidate = protocol.Candidate{Item: protocol.Item{ID: 21189, Link: "item:21189:0:0:0:0:0:0:0:60"}, EquipLocation: "INVTYPE_FINGER"}
	comparison, failure := runner.ComparisonFromExport(request, priestSettings("shadow_testing"))
	if failure != nil {
		t.Fatalf("%v %+v", failure, failure.Issues)
	}
	result, failure := runner.ComparePlacements(ctx, comparison)
	if failure != nil || len(result.Variants) == 0 || len(result.Variants[0].Result.Abilities) == 0 {
		t.Fatalf("%+v %+v", failure, result)
	}
	t.Logf("%s in %s: %.1f vs baseline %.1f (%s)", result.Candidate.Name, result.Variants[0].Placement, result.Variants[0].Result.DPS, result.Baseline.DPS, result.Variants[0].Difference.Outcome)
}
