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

func TestBalanceDruidReferenceProvenanceAndShape(t *testing.T) {
	provenance := readProvenance(t, "druid-balance.v1.provenance.json")
	digest := sha256.Sum256([]byte(fixtures.DruidBalance()))
	if provenance.FixtureSHA256 != hex.EncodeToString(digest[:]) {
		t.Fatal("the Balance Druid fixture changed without its provenance")
	}
	var job Job
	if err := json.Unmarshal([]byte(fixtures.DruidBalance()), &job); err != nil {
		t.Fatal(err)
	}
	validated, failure := validateJob(&job)
	if failure != nil {
		t.Fatalf("not a valid native job: %+v", failure)
	}
	if spec, ok := specForNativePlayer("ClassDruid", nativePlayerFields(t, validated.native)); !ok || spec.Name != "balance" {
		t.Fatalf("not recognized as a verified Balance Druid: %+v", spec)
	}
}

func TestBalanceDruidReferenceSourcesMatchThePinnedSource(t *testing.T) {
	cache := os.Getenv("NEEDSIM_ENGINE_CACHE")
	if cache == "" {
		t.Skip("set NEEDSIM_ENGINE_CACHE to check the Balance Druid fixture sources")
	}
	runner, failure := New(context.Background(), Config{CacheDir: cache})
	if failure != nil {
		t.Fatal(failure)
	}
	provenance := readProvenance(t, "druid-balance.v1.provenance.json")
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

// sim/druid/balance records this line (Night Elf, p1, Standard options, NoBuffs, 20 yards,
// ShortSingleTarget, 20 iterations, seed 101).
func TestBalanceDruidReferenceReproducesUpstreamRecordedDPS(t *testing.T) {
	cache := os.Getenv("NEEDSIM_ENGINE_CACHE")
	if cache == "" {
		t.Skip("set NEEDSIM_ENGINE_CACHE to compare with upstream's recorded Balance results")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	runner, failure := New(ctx, Config{CacheDir: cache})
	if failure != nil {
		t.Fatal(failure)
	}
	var job Job
	_ = json.Unmarshal([]byte(fixtures.DruidBalance()), &job)
	var input map[string]any
	_ = json.Unmarshal(job.Input, &input)
	delete(input["raid"].(map[string]any)["parties"].([]any)[0].(map[string]any)["players"].([]any)[0].(map[string]any), "consumables")
	input["simOptions"].(map[string]any)["iterations"] = 20
	job.Input, _ = json.Marshal(input)
	result, failure := runner.Run(ctx, &job)
	if failure != nil {
		t.Fatal(failure)
	}
	if math.Abs(result.DPS-619.93605) > 0.00001 {
		t.Fatalf("DPS %.5f, upstream recorded 619.93605", result.DPS)
	}
}

func balanceExportRequest(t *testing.T) *protocol.Request {
	t.Helper()
	data, err := os.ReadFile("../fixtures/balance-export.v1.json")
	if err != nil {
		t.Fatal(err)
	}
	request, failure := protocol.ReadRequest(bytes.NewReader(data))
	if failure != nil {
		t.Fatal(failure)
	}
	return request
}

func balanceRunner(t *testing.T) (*Runner, *protocol.Request) {
	t.Helper()
	runner := helperRunner(t)
	runner.catalogOnce.Do(func() {})
	runner.catalog = &itemCatalog{items: map[int]catalogItem{}, enchants: map[int][]catalogEnchant{}}
	request := balanceExportRequest(t)
	for index, slot := range exportSlots {
		entry := request.Character.Equipment[slot]
		if entry.Status != "equipped" {
			continue
		}
		row := catalogItem{ID: entry.Item.ID, Type: "ItemType" + exportTypes[index], HasScaling: true, ArmorType: "ArmorTypeLeather"}
		switch slot {
		case protocol.MainHand:
			row.HandType, row.WeaponType = "HandTypeMainHand", "WeaponTypeMace"
		case protocol.OffHand:
			row.HandType, row.WeaponType = "HandTypeOffHand", "WeaponTypeOffHand"
		case protocol.Ranged:
			row.RangedType = "RangedWeaponTypeIdol"
		}
		runner.catalog.items[entry.Item.ID] = row
	}
	return runner, request
}

var balanceSettings = ExportSettings{Rotation: "balance", Preset: "balance-reference-v1"}

func TestBalanceDruidExportConvertsToTheUpstreamRotation(t *testing.T) {
	runner, request := balanceRunner(t)
	job, failure := runner.ConvertExport(request, balanceSettings)
	if failure != nil {
		t.Fatalf("%v %+v", failure, failure.Issues)
	}
	var template Job
	_ = json.Unmarshal([]byte(fixtures.DruidBalance()), &template)
	reference, failure := validateJob(&template)
	if failure != nil {
		t.Fatal(failure)
	}
	got, want := nativePlayerFields(t, job.Input), nativePlayerFields(t, reference.native)
	for _, field := range []string{"rotation", "consumables", "reactionTimeMs", "channelClipDelayMs", "distanceFromTarget", "balanceDruid"} {
		var a, b bytes.Buffer
		_ = json.Compact(&a, got[field])
		_ = json.Compact(&b, want[field])
		if a.String() != b.String() {
			t.Fatalf("%s differs from the pinned reference:\n%s\n%s", field, a.String(), b.String())
		}
	}
	var talents string
	_ = json.Unmarshal(got["talentsString"], &talents)
	if talents != "5532220115001321--5553" {
		t.Fatalf("talents %q differ from upstream's DefaultTalents", talents)
	}
}

// An idol is worn in the ranged slot and has no weapon skill; a class that cannot wear one is refused.
func TestRelicsAreAcceptedForTheirClassAndSaidNotToBeSkills(t *testing.T) {
	runner, request := balanceRunner(t)
	runner.catalog.items[900110] = catalogItem{ID: 900110, Name: "Test Idol", Type: "ItemTypeRanged", RangedType: "RangedWeaponTypeIdol", HasScaling: true}
	runner.catalog.items[900111] = catalogItem{ID: 900111, Name: "Test Totem", Type: "ItemTypeRanged", RangedType: "RangedWeaponTypeTotem", HasScaling: true}
	request.Candidate = protocol.Candidate{Item: protocol.Item{ID: 900110, Link: "item:900110:0:0:0:0:0:0:0:60"}, EquipLocation: "INVTYPE_RELIC"}
	comparison, failure := runner.ComparisonFromExport(request, balanceSettings)
	if failure != nil {
		t.Fatalf("an idol must be compared: %v %+v", failure, failure.Issues)
	}
	prepared, failure := runner.preparePlacements(comparison)
	if failure != nil || len(prepared.variants) != 1 || prepared.variants[0].placement != "ranged" {
		t.Fatalf("%+v %v", prepared, failure)
	}
	if text := strings.Join(comparison.Assumptions, " "); !strings.Contains(text, "Innervate") {
		t.Fatalf("assumptions %q", text)
	}
	request.Candidate = protocol.Candidate{Item: protocol.Item{ID: 900111, Link: "item:900111:0:0:0:0:0:0:0:60"}, EquipLocation: "INVTYPE_RELIC"}
	if _, failure := runner.ComparisonFromExport(request, balanceSettings); failure == nil || failure.Code != "invalid_candidate" {
		t.Fatalf("a druid cannot use a totem: %+v", failure)
	}
}

func TestBalanceDruidExportNativeInputIsUnchanged(t *testing.T) {
	runner, request := balanceRunner(t)
	job, failure := runner.ConvertExport(request, balanceSettings)
	if failure != nil {
		t.Fatalf("%v %+v", failure, failure.Issues)
	}
	path := filepath.Join("fixtures", "golden", "druid-balance-reference-v1.baseline.json")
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

func TestRealBalanceDruidExportMatchesTheReferenceAndComparesRealItems(t *testing.T) {
	cache := os.Getenv("NEEDSIM_ENGINE_CACHE")
	if cache == "" {
		t.Skip("set NEEDSIM_ENGINE_CACHE to run the pinned native Balance Druid checks")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	runner, failure := New(ctx, Config{CacheDir: cache})
	if failure != nil {
		t.Fatal(failure)
	}
	job, failure := runner.ConvertExport(balanceExportRequest(t), balanceSettings)
	if failure != nil {
		t.Fatalf("%v %+v", failure, failure.Issues)
	}
	var reference Job
	_ = json.Unmarshal([]byte(fixtures.DruidBalance()), &reference)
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
		t.Fatalf("parity failed: converted %+v, reference %+v", got, want)
	}
	t.Logf("Balance Druid: DPS %.3f, stdev %.3f", got.DPS, got.DPSStdev)
	// A real idol from the database, through the whole path.
	catalog, _ := runner.loadCatalog()
	idol := 0
	for id, item := range catalog.items {
		if item.Type == "ItemTypeRanged" && item.RangedType == "RangedWeaponTypeIdol" && item.HasScaling && !item.HasRandomSuffix && len(item.Classes) == 0 && id != 23197 {
			if idol == 0 || id < idol {
				idol = id
			}
		}
	}
	if idol == 0 {
		t.Fatal("no idol in the database")
	}
	request := balanceExportRequest(t)
	request.Candidate = protocol.Candidate{Item: protocol.Item{ID: idol, Link: "item:" + itoa(idol) + ":0:0:0:0:0:0:0:60"}, EquipLocation: "INVTYPE_RELIC"}
	comparison, failure := runner.ComparisonFromExport(request, balanceSettings)
	if failure != nil {
		t.Fatalf("%v %+v", failure, failure.Issues)
	}
	result, failure := runner.ComparePlacements(ctx, comparison)
	if failure != nil {
		t.Fatalf("%+v", failure)
	}
	if len(result.Variants) != 1 || result.Variants[0].Placement != "ranged" || result.Baseline.DPS <= 0 {
		t.Fatalf("%+v", result.Variants)
	}
	t.Logf("%s in the ranged slot: %.1f vs baseline %.1f (%s)", result.Candidate.Name, result.Variants[0].Result.DPS, result.Baseline.DPS, result.Variants[0].Difference.Outcome)
}
