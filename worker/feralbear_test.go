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

func TestFeralBearReferenceProvenanceAndShape(t *testing.T) {
	provenance := readProvenance(t, "druid-feralbear.v1.provenance.json")
	digest := sha256.Sum256([]byte(fixtures.DruidFeralBear()))
	if provenance.FixtureSHA256 != hex.EncodeToString(digest[:]) {
		t.Fatal("the Feral Bear fixture changed without its provenance")
	}
	var job Job
	if err := json.Unmarshal([]byte(fixtures.DruidFeralBear()), &job); err != nil {
		t.Fatal(err)
	}
	validated, failure := validateJob(&job)
	if failure != nil {
		t.Fatalf("not a valid native job: %+v", failure)
	}
	if spec, ok := specForNativePlayer("ClassDruid", nativePlayerFields(t, validated.native)); !ok || spec.Name != "feral_bear" || !validated.tank {
		t.Fatalf("not recognized as a verified tank Feral Bear: %+v", spec)
	}
}

func TestFeralBearReferenceSourcesMatchThePinnedSource(t *testing.T) {
	cache := os.Getenv("NEEDSIM_ENGINE_CACHE")
	if cache == "" {
		t.Skip("set NEEDSIM_ENGINE_CACHE to check the Feral Bear fixture sources")
	}
	runner, failure := New(context.Background(), Config{CacheDir: cache})
	if failure != nil {
		t.Fatal(failure)
	}
	provenance := readProvenance(t, "druid-feralbear.v1.provenance.json")
	if provenance.Revision != runner.manifest.Revision {
		t.Fatal("the fixture was built for another engine revision")
	}
	for path, want := range provenance.SourceFiles {
		data, err := os.ReadFile(filepath.Join(runner.manifest.SourcePath, filepath.FromSlash(path)))
		if err != nil {
			t.Fatal(err)
		}
		digest := sha256.Sum256(data)
		if hex.EncodeToString(digest[:]) != want {
			t.Fatalf("%s changed since the fixture was built", path)
		}
	}
}

// sim/druid/feralbear records dps, tps and dtps. The reference (Night Elf, DefaultTalents, Standard options) and
// the suite's other talent set and option set, with and without upstream's full buffs (the tank set).
func TestFeralBearReferenceReproducesUpstreamRecordedTankMetrics(t *testing.T) {
	cache := os.Getenv("NEEDSIM_ENGINE_CACHE")
	if cache == "" {
		t.Skip("set NEEDSIM_ENGINE_CACHE to compare with upstream's recorded Feral Bear results")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	runner, failure := New(ctx, Config{CacheDir: cache})
	if failure != nil {
		t.Fatal(failure)
	}
	for name, tt := range map[string]struct {
		talents       string
		bleed, buffs  bool
		dps, tps, dtp float64
	}{
		"standard, no buffs":      {"", false, false, 242.19373, 0, 0},
		"standard, full buffs":    {"", false, true, 584.88501, 0, 0},
		"bleed assumed, no buffs": {"", true, false, 249.46947, 0, 0},
		"hybrid, no buffs":        {"050022-35230332121132212051-", false, false, 242.04423, 0, 0},
	} {
		var job Job
		_ = json.Unmarshal([]byte(fixtures.DruidFeralBear()), &job)
		var input map[string]any
		_ = json.Unmarshal(job.Input, &input)
		input["simOptions"].(map[string]any)["iterations"] = 20
		player := input["raid"].(map[string]any)["parties"].([]any)[0].(map[string]any)["players"].([]any)[0].(map[string]any)
		if tt.talents != "" {
			player["talentsString"] = tt.talents
		}
		if tt.bleed {
			player["feralBearDruid"].(map[string]any)["options"].(map[string]any)["assumeBleedActive"] = true
		}
		if tt.buffs {
			upstreamFullBuffsInput(input)
			delete(player["buffs"].(map[string]any), "greaterBlessingOfSalvation")
		} else {
			delete(player, "consumables")
		}
		job.Input, _ = json.Marshal(input)
		result, failure := runner.Run(ctx, &job)
		if failure != nil {
			t.Fatalf("%s: %+v", name, failure)
		}
		if result.Tank == nil || math.Abs(result.DPS-tt.dps) > 0.00001 {
			t.Errorf("%s: DPS %.5f, upstream recorded %.5f", name, result.DPS, tt.dps)
		}
	}
}

func feralBearExportRequest(t *testing.T) *protocol.Request {
	t.Helper()
	data, err := os.ReadFile("../fixtures/feralbear-export.v1.json")
	if err != nil {
		t.Fatal(err)
	}
	request, failure := protocol.ReadRequest(bytes.NewReader(data))
	if failure != nil {
		t.Fatal(failure)
	}
	return request
}

func feralBearRunner(t *testing.T) (*Runner, *protocol.Request) {
	t.Helper()
	runner := helperRunner(t)
	runner.catalogOnce.Do(func() {})
	runner.catalog = &itemCatalog{items: map[int]catalogItem{}, enchants: map[int][]catalogEnchant{}}
	request := feralBearExportRequest(t)
	for index, slot := range exportSlots {
		entry := request.Character.Equipment[slot]
		if entry.Status != "equipped" {
			continue
		}
		row := catalogItem{ID: entry.Item.ID, Type: "ItemType" + exportTypes[index], HasScaling: true, ArmorType: "ArmorTypeLeather"}
		if slot == protocol.MainHand {
			row.HandType, row.WeaponType = "HandTypeTwoHand", "WeaponTypeMace"
		}
		runner.catalog.items[entry.Item.ID] = row
	}
	return runner, request
}

var feralBearSettings = ExportSettings{Rotation: "feral_bear", Preset: "feral_bear-reference-v1"}

func TestFeralBearExportKeepsTheTankSetupAndTheBleedAssumption(t *testing.T) {
	runner, request := feralBearRunner(t)
	job, failure := runner.ConvertExport(request, feralBearSettings)
	if failure != nil {
		t.Fatalf("%v %+v", failure, failure.Issues)
	}
	var template Job
	_ = json.Unmarshal([]byte(fixtures.DruidFeralBear()), &template)
	reference, failure := validateJob(&template)
	if failure != nil {
		t.Fatal(failure)
	}
	got, want := nativePlayerFields(t, job.Input), nativePlayerFields(t, reference.native)
	for _, field := range []string{"rotation", "consumables", "reactionTimeMs", "distanceFromTarget", "feralBearDruid"} {
		var a, b bytes.Buffer
		_ = json.Compact(&a, got[field])
		_ = json.Compact(&b, want[field])
		if a.String() != b.String() {
			t.Fatalf("%s differs from the pinned reference:\n%s\n%s", field, a.String(), b.String())
		}
	}
	if !strings.Contains(string(got["feralBearDruid"]), `"startingRage":25`) || strings.Contains(string(got["feralBearDruid"]), "assumeBleedActive") {
		t.Fatalf("Feral Bear options: %s", got["feralBearDruid"])
	}
	// The bleed assumption is a run option, said in the result.
	settings := feralBearSettings
	settings.Options = &RunOptions{AssumeBleedActive: true}
	job, failure = runner.ConvertExport(request, settings)
	if failure != nil {
		t.Fatal(failure)
	}
	if !strings.Contains(string(nativePlayerFields(t, job.Input)["feralBearDruid"]), `"assumeBleedActive":true`) {
		t.Fatalf("the bleed assumption did not reach the bear: %s", nativePlayerFields(t, job.Input)["feralBearDruid"])
	}
	runner.catalog.items[900150] = catalogItem{ID: 900150, Name: "Test Ring", Type: "ItemTypeFinger", HasScaling: true}
	request.Candidate = protocol.Candidate{Item: protocol.Item{ID: 900150, Link: "item:900150:0:0:0:0:0:0:0:60"}, EquipLocation: "INVTYPE_FINGER"}
	for options, want := range map[*RunOptions]string{nil: "bleeds only from what the bear itself", {AssumeBleedActive: true}: "assumed to be bleeding"} {
		settings := feralBearSettings
		settings.Options = options
		comparison, failure := runner.ComparisonFromExport(request, settings)
		if failure != nil {
			t.Fatalf("%v %+v", failure, failure.Issues)
		}
		if text := strings.Join(comparison.Assumptions, " "); !strings.Contains(text, want) || !strings.Contains(text, "25 rage") {
			t.Fatalf("assumptions %q lack %q", text, want)
		}
	}
}

func TestFeralBearExportNativeInputIsUnchanged(t *testing.T) {
	runner, request := feralBearRunner(t)
	job, failure := runner.ConvertExport(request, feralBearSettings)
	if failure != nil {
		t.Fatalf("%v %+v", failure, failure.Issues)
	}
	path := filepath.Join("fixtures", "golden", "druid-feralbear-reference-v1.baseline.json")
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

func TestRealFeralBearExportAndTankComparison(t *testing.T) {
	cache := os.Getenv("NEEDSIM_ENGINE_CACHE")
	if cache == "" {
		t.Skip("set NEEDSIM_ENGINE_CACHE to run the pinned native Feral Bear checks")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	runner, failure := New(ctx, Config{CacheDir: cache})
	if failure != nil {
		t.Fatal(failure)
	}
	job, failure := runner.ConvertExport(feralBearExportRequest(t), feralBearSettings)
	if failure != nil {
		t.Fatalf("%v %+v", failure, failure.Issues)
	}
	var reference Job
	_ = json.Unmarshal([]byte(fixtures.DruidFeralBear()), &reference)
	var input map[string]any
	_ = json.Unmarshal(reference.Input, &input)
	player := input["raid"].(map[string]any)["parties"].([]any)[0].(map[string]any)["players"].([]any)[0].(map[string]any)
	converted := nativePlayerFields(t, job.Input)
	for _, field := range []string{"equipment", "talentsString", "profession1", "profession2"} {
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
	if got.DPS != want.DPS || got.Tank == nil || want.Tank == nil || got.Tank.TPS != want.Tank.TPS || got.Tank.DTPS != want.Tank.DTPS || got.DPS <= 0 {
		t.Fatalf("parity failed: converted %+v %+v, reference %+v %+v", got, got.Tank, want, want.Tank)
	}
	t.Logf("Feral Bear: DPS %.1f, TPS %.1f, DTPS %.1f", got.DPS, got.Tank.TPS, got.Tank.DTPS)
	request := feralBearExportRequest(t)
	request.Candidate = protocol.Candidate{Item: protocol.Item{ID: 21189, Link: "item:21189:0:0:0:0:0:0:0:60"}, EquipLocation: "INVTYPE_FINGER"}
	comparison, failure := runner.ComparisonFromExport(request, feralBearSettings)
	if failure != nil {
		t.Fatalf("%v %+v", failure, failure.Issues)
	}
	result, failure := runner.ComparePlacements(ctx, comparison)
	if failure != nil || len(result.Variants) == 0 || result.Variants[0].Tank == nil {
		t.Fatalf("%+v %+v", failure, result)
	}
	variant := result.Variants[0]
	t.Logf("%s in %s: %s overall; threat %+.1f (%s), damage taken %+.1f (%s), DPS %+.1f (%s)", result.Candidate.Name, variant.Placement, variant.Tank.Overall,
		variant.Tank.TPS.Absolute, variant.Tank.TPS.Outcome, variant.Tank.DTPS.Absolute, variant.Tank.DTPS.Outcome, variant.Tank.DPS.Absolute, variant.Tank.DPS.Outcome)
}
