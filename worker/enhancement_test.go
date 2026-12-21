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

func TestEnhancementShamanReferenceProvenanceAndShape(t *testing.T) {
	provenance := readProvenance(t, "shaman-enhancement_default.v1.provenance.json")
	digest := sha256.Sum256([]byte(fixtures.ShamanEnhancement()))
	if provenance.FixtureSHA256 != hex.EncodeToString(digest[:]) {
		t.Fatal("the Enhancement Shaman fixture changed without its provenance")
	}
	var job Job
	if err := json.Unmarshal([]byte(fixtures.ShamanEnhancement()), &job); err != nil {
		t.Fatal(err)
	}
	validated, failure := validateJob(&job)
	if failure != nil {
		t.Fatalf("not a valid native job: %+v", failure)
	}
	if spec, ok := specForNativePlayer("ClassShaman", nativePlayerFields(t, validated.native)); !ok || spec.Name != "enhancement" {
		t.Fatalf("not recognized as a verified Enhancement Shaman: %+v", spec)
	}
}

func TestEnhancementShamanReferenceSourcesMatchThePinnedSource(t *testing.T) {
	cache := os.Getenv("NEEDSIM_ENGINE_CACHE")
	if cache == "" {
		t.Skip("set NEEDSIM_ENGINE_CACHE to check the Enhancement Shaman fixture sources")
	}
	runner, failure := New(context.Background(), Config{CacheDir: cache})
	if failure != nil {
		t.Fatal(failure)
	}
	provenance := readProvenance(t, "shaman-enhancement_default.v1.provenance.json")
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

// sim/shaman/enhancement records these lines for the default build (0 yards, ShortSingleTarget, 20 iterations,
// seed 101): Orc and Troll, four weapon imbues, with and without buffs. The build's consumables stand in for the
// full-buffs lines.
func TestEnhancementShamanReferenceReproducesUpstreamRecordedDPS(t *testing.T) {
	cache := os.Getenv("NEEDSIM_ENGINE_CACHE")
	if cache == "" {
		t.Skip("set NEEDSIM_ENGINE_CACHE to compare with upstream's recorded Enhancement Shaman results")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	runner, failure := New(ctx, Config{CacheDir: cache})
	if failure != nil {
		t.Fatal(failure)
	}
	imbues := map[string]string{"Windfury": "WindfuryWeapon", "Flametongue": "FlametongueWeapon", "Frostbrand": "FrostbrandWeapon", "Rockbiter": "RockbiterWeapon"}
	for _, tt := range []struct {
		race, imbue string
		buffs       bool
		dps         float64
	}{
		{"RaceOrc", "Windfury", false, 624.22394}, {"RaceOrc", "Windfury", true, 1266.56330},
		{"RaceOrc", "Flametongue", false, 563.91748}, {"RaceOrc", "Flametongue", true, 1120.05580},
		{"RaceOrc", "Frostbrand", false, 550.32059}, {"RaceOrc", "Frostbrand", true, 1089.33383},
		{"RaceOrc", "Rockbiter", false, 549.86875}, {"RaceOrc", "Rockbiter", true, 1116.38108},
		{"RaceTroll", "Windfury", false, 623.98304}, {"RaceTroll", "Windfury", true, 1273.82090},
		{"RaceTroll", "Flametongue", false, 566.84880}, {"RaceTroll", "Flametongue", true, 1131.55703},
		{"RaceTroll", "Frostbrand", false, 556.35576}, {"RaceTroll", "Frostbrand", true, 1089.52523},
		{"RaceTroll", "Rockbiter", false, 556.82632}, {"RaceTroll", "Rockbiter", true, 1112.73757},
	} {
		var job Job
		_ = json.Unmarshal([]byte(fixtures.ShamanEnhancement()), &job)
		var input map[string]any
		_ = json.Unmarshal(job.Input, &input)
		input["simOptions"].(map[string]any)["iterations"] = 20
		player := input["raid"].(map[string]any)["parties"].([]any)[0].(map[string]any)["players"].([]any)[0].(map[string]any)
		player["race"] = tt.race
		player["enhancementShaman"].(map[string]any)["options"].(map[string]any)["classOptions"].(map[string]any)["imbueMh"] = imbues[tt.imbue]
		if tt.buffs {
			upstreamFullBuffsInput(input)
		} else {
			delete(player, "consumables")
		}
		job.Input, _ = json.Marshal(input)
		result, failure := runner.Run(ctx, &job)
		if failure != nil {
			t.Fatalf("%s %s: %+v", tt.race, tt.imbue, failure)
		}
		if math.Abs(result.DPS-tt.dps) > 0.00001 {
			t.Errorf("%s %s buffs=%v: DPS %.5f, upstream recorded %.5f", tt.race, tt.imbue, tt.buffs, result.DPS, tt.dps)
		}
	}
}

func enhancementExportRequest(t *testing.T) *protocol.Request {
	t.Helper()
	data, err := os.ReadFile("../fixtures/enhancement-export.v1.json")
	if err != nil {
		t.Fatal(err)
	}
	request, failure := protocol.ReadRequest(bytes.NewReader(data))
	if failure != nil {
		t.Fatal(failure)
	}
	return request
}

func enhancementRunner(t *testing.T) (*Runner, *protocol.Request) {
	t.Helper()
	runner := helperRunner(t)
	runner.catalogOnce.Do(func() {})
	runner.catalog = &itemCatalog{items: map[int]catalogItem{}, enchants: map[int][]catalogEnchant{}}
	request := enhancementExportRequest(t)
	for index, slot := range exportSlots {
		entry := request.Character.Equipment[slot]
		if entry.Status != "equipped" {
			continue
		}
		row := catalogItem{ID: entry.Item.ID, Type: "ItemType" + exportTypes[index], HasScaling: true, ArmorType: "ArmorTypeMail"}
		switch slot {
		case protocol.MainHand:
			row.HandType, row.WeaponType = "HandTypeTwoHand", "WeaponTypeMace"
		case protocol.Ranged:
			row.RangedType = "RangedWeaponTypeTotem"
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

var enhancementSettings = ExportSettings{Rotation: "enhancement", Preset: "enhancement-reference-v1"}

func TestEnhancementShamanExportConvertsToTheUpstreamBuild(t *testing.T) {
	runner, request := enhancementRunner(t)
	job, failure := runner.ConvertExport(request, enhancementSettings)
	if failure != nil {
		t.Fatalf("%v %+v", failure, failure.Issues)
	}
	var template Job
	_ = json.Unmarshal([]byte(fixtures.ShamanEnhancement()), &template)
	reference, failure := validateJob(&template)
	if failure != nil {
		t.Fatal(failure)
	}
	got, want := nativePlayerFields(t, job.Input), nativePlayerFields(t, reference.native)
	for _, field := range []string{"rotation", "consumables", "reactionTimeMs", "channelClipDelayMs", "distanceFromTarget", "enhancementShaman"} {
		var a, b bytes.Buffer
		_ = json.Compact(&a, got[field])
		_ = json.Compact(&b, want[field])
		if a.String() != b.String() {
			t.Fatalf("%s differs from the pinned reference:\n%s\n%s", field, a.String(), b.String())
		}
	}
	// A totem is a relic for a Shaman, a Druid's idol is not.
	runner.catalog.items[900170] = catalogItem{ID: 900170, Name: "Test Totem", Type: "ItemTypeRanged", RangedType: "RangedWeaponTypeTotem", HasScaling: true}
	runner.catalog.items[900171] = catalogItem{ID: 900171, Name: "Test Idol", Type: "ItemTypeRanged", RangedType: "RangedWeaponTypeIdol", HasScaling: true}
	request.Candidate = protocol.Candidate{Item: protocol.Item{ID: 900170, Link: "item:900170:0:0:0:0:0:0:0:60"}, EquipLocation: "INVTYPE_RELIC"}
	comparison, failure := runner.ComparisonFromExport(request, enhancementSettings)
	if failure != nil {
		t.Fatalf("a totem must be compared: %v %+v", failure, failure.Issues)
	}
	if text := strings.Join(comparison.Assumptions, " "); !strings.Contains(text, "Windfury Weapon") || !strings.Contains(text, "ALPHA") {
		t.Fatalf("assumptions %q", text)
	}
	request.Candidate = protocol.Candidate{Item: protocol.Item{ID: 900171, Link: "item:900171:0:0:0:0:0:0:0:60"}, EquipLocation: "INVTYPE_RELIC"}
	if _, failure := runner.ComparisonFromExport(request, enhancementSettings); failure == nil || failure.Code != "invalid_candidate" {
		t.Fatalf("a shaman cannot use an idol: %+v", failure)
	}
}

func TestEnhancementShamanExportNativeInputIsUnchanged(t *testing.T) {
	runner, request := enhancementRunner(t)
	job, failure := runner.ConvertExport(request, enhancementSettings)
	if failure != nil {
		t.Fatalf("%v %+v", failure, failure.Issues)
	}
	path := filepath.Join("fixtures", "golden", "shaman-enhancement-reference-v1.baseline.json")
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

func TestRealEnhancementShamanExportAndComparison(t *testing.T) {
	cache := os.Getenv("NEEDSIM_ENGINE_CACHE")
	if cache == "" {
		t.Skip("set NEEDSIM_ENGINE_CACHE to run the pinned native Enhancement Shaman checks")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	runner, failure := New(ctx, Config{CacheDir: cache})
	if failure != nil {
		t.Fatal(failure)
	}
	catalog, _ := runner.loadCatalog()
	request := enhancementExportRequest(t)
	withRolledSuffixes(request, catalog)
	job, failure := runner.ConvertExport(request, enhancementSettings)
	if failure != nil {
		t.Fatalf("%v %+v", failure, failure.Issues)
	}
	var reference Job
	_ = json.Unmarshal([]byte(fixtures.ShamanEnhancement()), &reference)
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
	if got.DPS != want.DPS || got.DPSStdev != want.DPSStdev || got.DPS <= 0 {
		t.Fatalf("parity failed: converted %+v, reference %+v", got, want)
	}
	t.Logf("Enhancement Shaman: DPS %.1f, stdev %.1f", got.DPS, got.DPSStdev)
	totem := 0
	for id, item := range catalog.items {
		if item.Type == "ItemTypeRanged" && item.RangedType == "RangedWeaponTypeTotem" && item.HasScaling && !item.HasRandomSuffix && allowsClass(item.Classes, 7) && id != 23199 {
			if totem == 0 || id < totem {
				totem = id
			}
		}
	}
	if totem == 0 {
		t.Fatal("no totem in the database")
	}
	request.Candidate = protocol.Candidate{Item: protocol.Item{ID: totem, Link: "item:" + itoa(totem) + ":0:0:0:0:0:0:0:60"}, EquipLocation: "INVTYPE_RELIC"}
	comparison, failure := runner.ComparisonFromExport(request, enhancementSettings)
	if failure != nil {
		t.Fatalf("%v %+v", failure, failure.Issues)
	}
	result, failure := runner.ComparePlacements(ctx, comparison)
	if failure != nil || len(result.Variants) == 0 || result.Variants[0].Placement != "ranged" || len(result.Variants[0].Result.Abilities) == 0 {
		t.Fatalf("%+v %+v", failure, result)
	}
	t.Logf("%s in the ranged slot: %.1f vs baseline %.1f (%s)", result.Candidate.Name, result.Variants[0].Result.DPS, result.Baseline.DPS, result.Variants[0].Difference.Outcome)
}

func TestEnhancementImbueIsARunOption(t *testing.T) {
	runner, request := enhancementRunner(t)
	settings := enhancementSettings
	settings.Options = &RunOptions{Imbue: "FlametongueWeapon"}
	job, failure := runner.ConvertExport(request, settings)
	if failure != nil {
		t.Fatalf("%v %+v", failure, failure.Issues)
	}
	if block := string(nativePlayerFields(t, job.Input)["enhancementShaman"]); !strings.Contains(block, `"imbueMh":"FlametongueWeapon"`) {
		t.Fatalf("imbue missing: %s", block)
	}
	settings.Options = &RunOptions{Imbue: "Poison"}
	if _, failure := runner.ConvertExport(request, settings); failure == nil {
		t.Fatal("an unknown imbue must be refused")
	}
}
