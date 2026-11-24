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
	"sort"
	"strings"
	"testing"
	"time"

	"needsim/protocol"
	"needsim/worker/fixtures"
)

var mageRotations = []string{"arcane", "arcaneFireFill", "ffb", "deepFire", "frost"}

func TestMageReferenceFixturesProvenanceAndShape(t *testing.T) {
	for _, apl := range mageRotations {
		provenance := readProvenance(t, "mage-"+apl+".v1.provenance.json")
		digest := sha256.Sum256([]byte(fixtures.Mage(apl)))
		if provenance.FixtureSHA256 != hex.EncodeToString(digest[:]) {
			t.Fatalf("the %s Mage fixture changed without its provenance", apl)
		}
		var job Job
		if err := json.Unmarshal([]byte(fixtures.Mage(apl)), &job); err != nil {
			t.Fatal(err)
		}
		validated, failure := validateJob(&job)
		if failure != nil {
			t.Fatalf("%s: not a valid native job: %+v", apl, failure)
		}
		if spec, ok := specForNativePlayer("ClassMage", nativePlayerFields(t, validated.native)); !ok || spec.Class != "MAGE" {
			t.Fatalf("%s: not recognized as a verified Mage: %+v", apl, spec)
		}
		if _, failure := resolveSpec("MAGE", apl); failure != nil {
			t.Fatalf("%s: %+v", apl, failure)
		}
	}
}

func TestMageReferenceSourcesMatchThePinnedSource(t *testing.T) {
	cache := os.Getenv("NEEDSIM_ENGINE_CACHE")
	if cache == "" {
		t.Skip("set NEEDSIM_ENGINE_CACHE to check the Mage fixture sources")
	}
	runner, failure := New(context.Background(), Config{CacheDir: cache})
	if failure != nil {
		t.Fatal(failure)
	}
	for _, apl := range mageRotations {
		provenance := readProvenance(t, "mage-"+apl+".v1.provenance.json")
		if provenance.Revision != runner.manifest.Revision {
			t.Fatalf("%s fixture was built for another engine revision", apl)
		}
		for path, want := range provenance.SourceFiles {
			data, err := os.ReadFile(filepath.Join(runner.manifest.SourcePath, filepath.FromSlash(path)))
			if err != nil {
				t.Fatal(err)
			}
			digest := sha256.Sum256(data)
			if hex.EncodeToString(digest[:]) != want {
				t.Fatalf("%s changed since the %s Mage fixture was built", path, apl)
			}
		}
	}
}

// sim/mage's four suites record these lines (Gnome, p1Arcane, Default options, NoBuffs, ShortSingleTarget,
// 20 iterations, seed 101); the arcaneFireFill APL has no suite. The 30-yard start of Frost and the
// 50 ms channel clip delay both matter: without the delay the channelling builds miss by a few DPS.
func TestMageReferencesReproduceUpstreamRecordedDPS(t *testing.T) {
	cache := os.Getenv("NEEDSIM_ENGINE_CACHE")
	if cache == "" {
		t.Skip("set NEEDSIM_ENGINE_CACHE to compare with upstream's recorded Mage results")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	runner, failure := New(ctx, Config{CacheDir: cache})
	if failure != nil {
		t.Fatal(failure)
	}
	for apl, want := range map[string]float64{"arcane": 648.52596, "ffb": 570.77004, "deepFire": 693.00566, "frost": 595.94271} {
		var job Job
		_ = json.Unmarshal([]byte(fixtures.Mage(apl)), &job)
		var input map[string]any
		_ = json.Unmarshal(job.Input, &input)
		player := input["raid"].(map[string]any)["parties"].([]any)[0].(map[string]any)["players"].([]any)[0].(map[string]any)
		delete(player, "consumables")
		input["simOptions"].(map[string]any)["iterations"] = 20
		job.Input, _ = json.Marshal(input)
		result, failure := runner.Run(ctx, &job)
		if failure != nil {
			t.Fatalf("%s: %+v", apl, failure)
		}
		if math.Abs(result.DPS-want) > 0.00001 {
			t.Fatalf("%s: DPS %.5f, upstream recorded %.5f", apl, result.DPS, want)
		}
	}
}

func mageExportRequest(t *testing.T) *protocol.Request {
	t.Helper()
	data, err := os.ReadFile("../fixtures/mage-export.v1.json")
	if err != nil {
		t.Fatal(err)
	}
	request, failure := protocol.ReadRequest(bytes.NewReader(data))
	if failure != nil {
		t.Fatal(failure)
	}
	return request
}

// mageRunner is a runner whose fake catalog describes the Mage export's gear.
func mageRunner(t *testing.T) (*Runner, *protocol.Request) {
	t.Helper()
	runner := helperRunner(t)
	runner.catalogOnce.Do(func() {})
	runner.catalog = &itemCatalog{items: map[int]catalogItem{}, enchants: map[int][]catalogEnchant{}}
	request := mageExportRequest(t)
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
		runner.catalog.items[entry.Item.ID] = row
		if enchant := entry.Item.EnchantID; enchant != nil && *enchant != 0 {
			// The reference gear's enchants, each fitting the slot it is on.
			runner.catalog.enchants[*enchant] = append(runner.catalog.enchants[*enchant],
				catalogEnchant{Types: map[string]bool{row.Type: true}, Kind: "EnchantTypeNormal", Supported: true})
		}
	}
	return runner, request
}

func mageSettings(apl string) ExportSettings {
	return ExportSettings{Rotation: apl, Preset: apl + "-reference-v1"}
}

func TestMageExportConvertsToEachUpstreamRotation(t *testing.T) {
	for _, apl := range mageRotations {
		runner, request := mageRunner(t)
		job, failure := runner.ConvertExport(request, mageSettings(apl))
		if failure != nil {
			t.Fatalf("%s: %v %+v", apl, failure, failure.Issues)
		}
		var template Job
		_ = json.Unmarshal([]byte(fixtures.Mage(apl)), &template)
		reference, failure := validateJob(&template)
		if failure != nil {
			t.Fatal(failure)
		}
		got, want := nativePlayerFields(t, job.Input), nativePlayerFields(t, reference.native)
		for _, field := range []string{"rotation", "consumables", "reactionTimeMs", "channelClipDelayMs", "distanceFromTarget", "mage"} {
			var a, b bytes.Buffer
			_ = json.Compact(&a, got[field])
			_ = json.Compact(&b, want[field])
			if a.String() != b.String() {
				t.Fatalf("%s: %s differs from the pinned reference:\n%s\n%s", apl, field, a.String(), b.String())
			}
		}
	}
	runner, request := mageRunner(t)
	job, _ := runner.ConvertExport(request, ExportSettings{Rotation: "frost", Preset: "unbuffed-v1"})
	if job == nil {
		t.Fatal("Mage has an unbuffed preset: its consumables are ordinary ones")
	}
	if _, present := nativePlayerFields(t, job.Input)["consumables"]; present {
		t.Fatal("the unbuffed preset must not carry consumables")
	}
}

// A Mage holds a one-handed weapon and an off-hand holdable and wears a wand: the holdable has no weapon
// skill, and the wand skill cannot be asked for yet. Both are said in the result, not refused.
func TestMageHoldableAndWandAreAcceptedAndSaid(t *testing.T) {
	runner, request := mageRunner(t)
	if request.Character.Equipment[protocol.OffHand].Status != "equipped" {
		t.Fatal("the fixture holds an off-hand holdable")
	}
	runner.catalog.items[900100] = catalogItem{ID: 900100, Name: "Test Wand", Type: "ItemTypeRanged", RangedType: "RangedWeaponTypeWand", HasScaling: true}
	runner.catalog.items[900101] = catalogItem{ID: 900101, Name: "Test Orb", Type: "ItemTypeWeapon", WeaponType: "WeaponTypeOffHand", HandType: "HandTypeOffHand", HasScaling: true}
	for name, tt := range map[string]struct {
		id       int
		location string
		slot     string
	}{
		"a dropped wand":     {900100, "INVTYPE_RANGEDRIGHT", "ranged"},
		"a dropped holdable": {900101, "INVTYPE_HOLDABLE", "off_hand"},
	} {
		request.Candidate = protocol.Candidate{Item: protocol.Item{ID: tt.id, Link: "item:" + itoa(tt.id) + ":0:0:0:0:0:0:0:60"}, EquipLocation: tt.location}
		comparison, failure := runner.ComparisonFromExport(request, mageSettings("frost"))
		if failure != nil {
			t.Fatalf("%s: %v %+v", name, failure, failure.Issues)
		}
		prepared, failure := runner.preparePlacements(comparison)
		if failure != nil || len(prepared.variants) != 1 || prepared.variants[0].placement != tt.slot {
			t.Fatalf("%s: %+v %v", name, prepared, failure)
		}
		text := strings.Join(comparison.Assumptions, " ")
		if !strings.Contains(text, "Mage Armor") || !strings.Contains(text, "wand skill is not read") {
			t.Fatalf("%s: the assumptions must name the armor and the wand: %q", name, text)
		}
	}
}

func TestMageExportNativeInputIsUnchanged(t *testing.T) {
	runner, request := mageRunner(t)
	job, failure := runner.ConvertExport(request, mageSettings("arcane"))
	if failure != nil {
		t.Fatalf("%v %+v", failure, failure.Issues)
	}
	path := filepath.Join("fixtures", "golden", "mage-arcane-reference-v1.baseline.json")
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

// With the real catalog every Mage APL runs the converted export to the same result as its reference job
// once the export's own gear and talents are laid over it.
func TestRealMageExportMatchesEachReferenceJob(t *testing.T) {
	cache := os.Getenv("NEEDSIM_ENGINE_CACHE")
	if cache == "" {
		t.Skip("set NEEDSIM_ENGINE_CACHE to run the pinned native Mage parity check")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	runner, failure := New(ctx, Config{CacheDir: cache})
	if failure != nil {
		t.Fatal(failure)
	}
	for _, apl := range mageRotations {
		job, failure := runner.ConvertExport(mageExportRequest(t), mageSettings(apl))
		if failure != nil {
			t.Fatalf("%s: %v %+v", apl, failure, failure.Issues)
		}
		var reference Job
		_ = json.Unmarshal([]byte(fixtures.Mage(apl)), &reference)
		var input map[string]any
		_ = json.Unmarshal(reference.Input, &input)
		player := input["raid"].(map[string]any)["parties"].([]any)[0].(map[string]any)["players"].([]any)[0].(map[string]any)
		converted := nativePlayerFields(t, job.Input)
		for _, field := range []string{"equipment", "talentsString"} {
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
			t.Fatalf("%s parity failed: converted %+v, reference %+v", apl, got, want)
		}
		t.Logf("%s: DPS %.3f, stdev %.3f", apl, got.DPS, got.DPSStdev)
	}
}

// Real items through the whole path: a ring, a wand and a holdable from the pinned database.
func TestRealMageComparisonsRun(t *testing.T) {
	cache := os.Getenv("NEEDSIM_ENGINE_CACHE")
	if cache == "" {
		t.Skip("set NEEDSIM_ENGINE_CACHE to simulate Mage comparisons")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	runner, failure := New(ctx, Config{CacheDir: cache})
	if failure != nil {
		t.Fatal(failure)
	}
	catalog, _ := runner.loadCatalog()
	// The first suitable wand and holdable by item ID, never one the export already wears (an identical item has no
	// legal placement). Walking the catalog map directly picked a random one, so the test failed now and then.
	equipped := map[int]bool{}
	for _, entry := range mageExportRequest(t).Character.Equipment {
		if entry.Item != nil {
			equipped[entry.Item.ID] = true
		}
	}
	ids := make([]int, 0, len(catalog.items))
	for id := range catalog.items {
		if !equipped[id] {
			ids = append(ids, id)
		}
	}
	sort.Ints(ids)
	var wand, holdable int
	for _, id := range ids {
		item := catalog.items[id]
		if wand == 0 && item.Type == "ItemTypeRanged" && item.RangedType == "RangedWeaponTypeWand" && item.HasScaling && !item.HasRandomSuffix && len(item.Classes) == 0 && !item.HasSet {
			wand = id
		}
		if holdable == 0 && item.Type == "ItemTypeWeapon" && item.WeaponType == "WeaponTypeOffHand" && item.HasScaling && !item.HasRandomSuffix && len(item.Classes) == 0 && !item.HasSet && item.Faction == 0 {
			holdable = id
		}
	}
	if wand == 0 || holdable == 0 {
		t.Fatalf("no wand (%d) or holdable (%d) in the database", wand, holdable)
	}
	for name, tt := range map[string]struct {
		id       int
		location string
		slot     string
	}{
		"ring":     {21189, "INVTYPE_FINGER", "finger"},
		"wand":     {wand, "INVTYPE_RANGEDRIGHT", "ranged"},
		"holdable": {holdable, "INVTYPE_HOLDABLE", "off_hand"},
	} {
		request := mageExportRequest(t)
		request.Candidate = protocol.Candidate{Item: protocol.Item{ID: tt.id, Link: "item:" + itoa(tt.id) + ":0:0:0:0:0:0:0:60"}, EquipLocation: tt.location}
		comparison, failure := runner.ComparisonFromExport(request, mageSettings("deepFire"))
		if failure != nil {
			t.Fatalf("%s: %v %+v", name, failure, failure.Issues)
		}
		result, failure := runner.ComparePlacements(ctx, comparison)
		if failure != nil {
			t.Fatalf("%s: %+v", name, failure)
		}
		if len(result.Variants) == 0 || !strings.HasPrefix(result.Variants[0].Placement, tt.slot) || result.Baseline.DPS <= 0 || len(result.Variants[0].Result.Abilities) == 0 {
			t.Fatalf("%s: %+v", name, result.Variants)
		}
		t.Logf("%s (%s) in %s: %.1f vs baseline %.1f (%s)", name, result.Candidate.Name, result.Variants[0].Placement, result.Variants[0].Result.DPS, result.Baseline.DPS, result.Variants[0].Difference.Outcome)
	}
}
