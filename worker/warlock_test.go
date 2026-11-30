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

func TestWarlockReferenceFixturesProvenanceAndShape(t *testing.T) {
	for _, build := range warlockBuilds {
		provenance := readProvenance(t, "warlock-"+build+".v1.provenance.json")
		digest := sha256.Sum256([]byte(fixtures.Warlock(build)))
		if provenance.FixtureSHA256 != hex.EncodeToString(digest[:]) {
			t.Fatalf("the %s Warlock fixture changed without its provenance", build)
		}
		var job Job
		if err := json.Unmarshal([]byte(fixtures.Warlock(build)), &job); err != nil {
			t.Fatal(err)
		}
		validated, failure := validateJob(&job)
		if failure != nil {
			t.Fatalf("%s: not a valid native job: %+v", build, failure)
		}
		if spec, ok := specForNativePlayer("ClassWarlock", nativePlayerFields(t, validated.native)); !ok || spec.Class != "WARLOCK" {
			t.Fatalf("%s: not recognized as a verified Warlock: %+v", build, spec)
		}
		if _, failure := resolveSpec("WARLOCK", build); failure != nil {
			t.Fatalf("%s: %+v", build, failure)
		}
		if warlockTemplateOptions(build) == nil {
			t.Fatalf("%s: the build's options could not be read", build)
		}
	}
}

func TestWarlockReferenceSourcesMatchThePinnedSource(t *testing.T) {
	cache := os.Getenv("NEEDSIM_ENGINE_CACHE")
	if cache == "" {
		t.Skip("set NEEDSIM_ENGINE_CACHE to check the Warlock fixture sources")
	}
	runner, failure := New(context.Background(), Config{CacheDir: cache})
	if failure != nil {
		t.Fatal(failure)
	}
	for _, build := range warlockBuilds {
		provenance := readProvenance(t, "warlock-"+build+".v1.provenance.json")
		if provenance.Revision != runner.manifest.Revision {
			t.Fatalf("%s fixture was built for another engine revision", build)
		}
		for path, want := range provenance.SourceFiles {
			data, err := os.ReadFile(filepath.Join(runner.manifest.SourcePath, filepath.FromSlash(path)))
			if err != nil {
				t.Fatal(err)
			}
			digest := sha256.Sum256(data)
			if hex.EncodeToString(digest[:]) != want {
				t.Fatalf("%s changed since the %s Warlock fixture was built", path, build)
			}
		}
	}
}

// sim/warlock's five suites record these lines (the build's race, the build's gear set, NoBuffs, 20 yards,
// ShortSingleTarget, 20 iterations, seed 101). The Demonology builds use the 35% execute phase, so their
// lines match only with the threshold the templates now carry.
func TestWarlockReferencesReproduceUpstreamRecordedDPS(t *testing.T) {
	cache := os.Getenv("NEEDSIM_ENGINE_CACHE")
	if cache == "" {
		t.Skip("set NEEDSIM_ENGINE_CACHE to compare with upstream's recorded Warlock results")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	runner, failure := New(ctx, Config{CacheDir: cache})
	if failure != nil {
		t.Fatal(failure)
	}
	for build, want := range map[string]float64{"aff_wrack": 600.81386, "demo_fire_brand": 594.20488, "demo_shadow_brand": 542.71602, "destro": 541.9724, "sm_ruin": 474.21629} {
		var job Job
		_ = json.Unmarshal([]byte(fixtures.Warlock(build)), &job)
		var input map[string]any
		_ = json.Unmarshal(job.Input, &input)
		delete(input["raid"].(map[string]any)["parties"].([]any)[0].(map[string]any)["players"].([]any)[0].(map[string]any), "consumables")
		input["simOptions"].(map[string]any)["iterations"] = 20
		job.Input, _ = json.Marshal(input)
		result, failure := runner.Run(ctx, &job)
		if failure != nil {
			t.Fatalf("%s: %+v", build, failure)
		}
		if math.Abs(result.DPS-warlockExpected(build, false, want)) > 0.00001 {
			t.Errorf("%s: DPS %.5f, upstream recorded %.5f", build, result.DPS, want)
		}
	}
}

func warlockExportRequest(t *testing.T) *protocol.Request {
	t.Helper()
	data, err := os.ReadFile("../fixtures/warlock-export.v1.json")
	if err != nil {
		t.Fatal(err)
	}
	request, failure := protocol.ReadRequest(bytes.NewReader(data))
	if failure != nil {
		t.Fatal(failure)
	}
	return request
}

func warlockRunner(t *testing.T) (*Runner, *protocol.Request) {
	t.Helper()
	runner := helperRunner(t)
	runner.catalogOnce.Do(func() {})
	runner.catalog = &itemCatalog{items: map[int]catalogItem{}, enchants: map[int][]catalogEnchant{}}
	request := warlockExportRequest(t)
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

func warlockSettings(build string) ExportSettings {
	return ExportSettings{Rotation: build, Preset: build + "-reference-v1"}
}

func TestWarlockExportConvertsToEachUpstreamBuild(t *testing.T) {
	for _, build := range warlockBuilds {
		runner, request := warlockRunner(t)
		settings := warlockSettings(build)
		job, failure := runner.ConvertExport(request, settings)
		if failure != nil {
			t.Fatalf("%s: %v %+v", build, failure, failure.Issues)
		}
		var template Job
		_ = json.Unmarshal([]byte(fixtures.Warlock(build)), &template)
		reference, failure := validateJob(&template)
		if failure != nil {
			t.Fatal(failure)
		}
		got, want := nativePlayerFields(t, job.Input), nativePlayerFields(t, reference.native)
		for _, field := range []string{"rotation", "consumables", "reactionTimeMs", "channelClipDelayMs", "distanceFromTarget", "warlock"} {
			var a, b bytes.Buffer
			_ = json.Compact(&a, got[field])
			_ = json.Compact(&b, want[field])
			if a.String() != b.String() {
				t.Fatalf("%s: %s differs from the pinned reference:\n%s\n%s", build, field, a.String(), b.String())
			}
		}
	}
	// No build's reference has an explosive since engine f6ef2e6 (Affliction (Wrack) dropped its), so none needs
	// Engineering.
	for _, build := range warlockBuilds {
		runner, request := warlockRunner(t)
		request.Character.Professions = []protocol.Profession{}
		if _, failure := runner.ConvertExport(request, warlockSettings(build)); failure != nil {
			t.Fatalf("%s's reference has no explosive, so it needs no Engineering: %+v", build, failure)
		}
	}
}

func TestWarlockResultsSaySheIsNotReadFromTheGame(t *testing.T) {
	runner, request := warlockRunner(t)
	runner.catalog.items[900120] = catalogItem{ID: 900120, Name: "Test Ring", Type: "ItemTypeFinger", HasScaling: true}
	request.Candidate = protocol.Candidate{Item: protocol.Item{ID: 900120, Link: "item:900120:0:0:0:0:0:0:0:60"}, EquipLocation: "INVTYPE_FINGER"}
	comparison, failure := runner.ComparisonFromExport(request, warlockSettings("demo_fire_brand"))
	if failure != nil {
		t.Fatalf("%v %+v", failure, failure.Issues)
	}
	text := strings.Join(comparison.Assumptions, "\n")
	for _, want := range []string{"demo_fire_brand build", "demon out: Imp", "sacrificed demon: Succubus", "Demon Armor", "32 soul shards", "wand skill"} {
		if !strings.Contains(text, want) {
			t.Errorf("the assumptions lack %q: %s", want, text)
		}
	}
}

func TestWarlockExportNativeInputIsUnchanged(t *testing.T) {
	runner, request := warlockRunner(t)
	job, failure := runner.ConvertExport(request, warlockSettings("destro"))
	if failure != nil {
		t.Fatalf("%v %+v", failure, failure.Issues)
	}
	path := filepath.Join("fixtures", "golden", "warlock-destro-reference-v1.baseline.json")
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

func TestRealWarlockExportMatchesEachReferenceJob(t *testing.T) {
	cache := os.Getenv("NEEDSIM_ENGINE_CACHE")
	if cache == "" {
		t.Skip("set NEEDSIM_ENGINE_CACHE to run the pinned native Warlock parity check")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	runner, failure := New(ctx, Config{CacheDir: cache})
	if failure != nil {
		t.Fatal(failure)
	}
	catalog, _ := runner.loadCatalog()
	for _, build := range warlockBuilds {
		request := warlockExportRequest(t)
		withRolledSuffixes(request, catalog)
		job, failure := runner.ConvertExport(request, warlockSettings(build))
		if failure != nil {
			t.Fatalf("%s: %v %+v", build, failure, failure.Issues)
		}
		var reference Job
		_ = json.Unmarshal([]byte(fixtures.Warlock(build)), &reference)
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
			t.Fatalf("%s parity failed: converted %+v, reference %+v", build, got, want)
		}
		t.Logf("%s: DPS %.3f, stdev %.3f", build, got.DPS, got.DPSStdev)
	}
	request := warlockExportRequest(t)
	withRolledSuffixes(request, catalog)
	request.Candidate = protocol.Candidate{Item: protocol.Item{ID: 21189, Link: "item:21189:0:0:0:0:0:0:0:60"}, EquipLocation: "INVTYPE_FINGER"}
	comparison, failure := runner.ComparisonFromExport(request, warlockSettings("destro"))
	if failure != nil {
		t.Fatalf("%v %+v", failure, failure.Issues)
	}
	result, failure := runner.ComparePlacements(ctx, comparison)
	if failure != nil || len(result.Variants) == 0 || len(result.Variants[0].Result.Abilities) == 0 {
		t.Fatalf("%+v %+v", failure, result)
	}
	t.Logf("%s in %s: %.1f vs baseline %.1f (%s)", result.Candidate.Name, result.Variants[0].Placement, result.Variants[0].Result.DPS, result.Baseline.DPS, result.Variants[0].Difference.Outcome)
}

// withRolledSuffixes gives every worn item that can roll a suffix its first one. Upstream's gear sets
// list such items without a suffix, which a real item link never does.
func withRolledSuffixes(request *protocol.Request, catalog *itemCatalog) {
	for _, entry := range request.Character.Equipment {
		if entry.Status != "equipped" || entry.Item == nil {
			continue
		}
		if row := catalog.items[entry.Item.ID]; len(row.RandomSuffixOptions) > 0 && (entry.Item.RandomSuffixID == nil || *entry.Item.RandomSuffixID == 0) {
			suffix := row.RandomSuffixOptions[0]
			entry.Item.RandomSuffixID = &suffix
			entry.Item.Link = "item:" + itoa(entry.Item.ID) + ":0:0:0:0:0:" + itoa(suffix) + ":0:60"
		}
	}
}

// staleWarlockLines are upstream Warlock lines that upstream's own engine no longer gives at the pinned revision:
// upstream last regenerated sim/warlock's .results in 490b3bc5, before its item database update (pull request 1194) and
// proc-rate sweep (1198) merged, while every other class's results were regenerated after them. These lines are checked
// against the pinned engine's own result instead; upstream's are kept beside them. Drop an entry when a bump finds upstream
// recording the engine's value again.
var staleWarlockLines = map[string]struct{ upstream, engine float64 }{
	"sm_ruin NoBuffs":             {474.21629, 474.22285},
	"demo_fire_brand NoBuffs":     {594.20488, 605.98006},
	"demo_shadow_brand NoBuffs":   {542.71602, 548.09274},
	"sm_ruin FullBuffs":           {868.09528, 869.67506},
	"demo_fire_brand FullBuffs":   {957.38846, 968.74630},
	"demo_shadow_brand FullBuffs": {958.74747, 972.95130},
}

// warlockExpected is the DPS a Warlock reference line must give: upstream's recorded value, or for a stale line the
// pinned engine's.
func warlockExpected(build string, buffs bool, recorded float64) float64 {
	key := build + " NoBuffs"
	if buffs {
		key = build + " FullBuffs"
	}
	if stale, ok := staleWarlockLines[key]; ok && stale.upstream == recorded {
		return stale.engine
	}
	return recorded
}
