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

func TestFeralCatReferenceProvenanceAndShape(t *testing.T) {
	provenance := readProvenance(t, "druid-feralcat.v1.provenance.json")
	digest := sha256.Sum256([]byte(fixtures.DruidFeralCat()))
	if provenance.FixtureSHA256 != hex.EncodeToString(digest[:]) {
		t.Fatal("the Feral Cat fixture changed without its provenance")
	}
	var job Job
	if err := json.Unmarshal([]byte(fixtures.DruidFeralCat()), &job); err != nil {
		t.Fatal(err)
	}
	validated, failure := validateJob(&job)
	if failure != nil {
		t.Fatalf("not a valid native job: %+v", failure)
	}
	if spec, ok := specForNativePlayer("ClassDruid", nativePlayerFields(t, validated.native)); !ok || spec.Name != "feral_cat" || validated.tank {
		t.Fatalf("not recognized as a verified Feral Cat: %+v", spec)
	}
}

func TestFeralCatReferenceSourcesMatchThePinnedSource(t *testing.T) {
	cache := os.Getenv("NEEDSIM_ENGINE_CACHE")
	if cache == "" {
		t.Skip("set NEEDSIM_ENGINE_CACHE to check the Feral Cat fixture sources")
	}
	runner, failure := New(context.Background(), Config{CacheDir: cache})
	if failure != nil {
		t.Fatal(failure)
	}
	provenance := readProvenance(t, "druid-feralcat.v1.provenance.json")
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

// sim/druid/feralcat records twelve lines (Night Elf, both talent sets, three option sets, with and without upstream's
// full buffs; 0 yards, ShortSingleTarget, 20 iterations, seed 101). The suite runs the cat with no consumables, so
// even the full-buffs lines carry none: the template's consumables are removed for them.
func TestFeralCatReferenceReproducesUpstreamRecordedDPS(t *testing.T) {
	cache := os.Getenv("NEEDSIM_ENGINE_CACHE")
	if cache == "" {
		t.Skip("set NEEDSIM_ENGINE_CACHE to compare with upstream's recorded Feral Cat results")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	runner, failure := New(ctx, Config{CacheDir: cache})
	if failure != nil {
		t.Fatal(failure)
	}
	const hybrid = "050012-50230302123110125011-055"
	for _, tt := range []struct {
		talents string
		options RunOptions
		buffs   bool
		dps     float64
	}{
		{"", RunOptions{}, false, 525.94942}, {"", RunOptions{}, true, 897.56364},
		{"", RunOptions{AssumeBleedActive: true}, false, 529.00714}, {"", RunOptions{AssumeBleedActive: true}, true, 906.40744},
		{"", RunOptions{PrepullClearcasting: true}, false, 527.65718}, {"", RunOptions{PrepullClearcasting: true}, true, 914.07626},
		{hybrid, RunOptions{}, false, 478.17963}, {hybrid, RunOptions{}, true, 840.56647},
		{hybrid, RunOptions{AssumeBleedActive: true}, false, 481.87271}, {hybrid, RunOptions{AssumeBleedActive: true}, true, 847.55184},
		{hybrid, RunOptions{PrepullClearcasting: true}, false, 483.58262}, {hybrid, RunOptions{PrepullClearcasting: true}, true, 856.85759},
	} {
		var job Job
		_ = json.Unmarshal([]byte(fixtures.DruidFeralCat()), &job)
		var input map[string]any
		_ = json.Unmarshal(job.Input, &input)
		input["simOptions"].(map[string]any)["iterations"] = 20
		player := input["raid"].(map[string]any)["parties"].([]any)[0].(map[string]any)["players"].([]any)[0].(map[string]any)
		if tt.talents != "" {
			player["talentsString"] = tt.talents
		}
		delete(player, "consumables")
		normalized, failure := (&tt.options).Normalize(pinnedRevision(t))
		if failure != nil {
			t.Fatal(failure)
		}
		normalized.apply(input)
		if tt.buffs {
			upstreamFullBuffsInput(input)
			delete(player, "consumables")
		}
		job.Input, _ = json.Marshal(input)
		result, failure := runner.Run(ctx, &job)
		if failure != nil {
			t.Fatalf("%+v", failure)
		}
		if math.Abs(result.DPS-tt.dps) > 0.00001 {
			t.Errorf("%q %+v buffs=%v: DPS %.5f, upstream recorded %.5f", tt.talents, tt.options, tt.buffs, result.DPS, tt.dps)
		}
	}
}

func feralCatExportRequest(t *testing.T) *protocol.Request {
	t.Helper()
	data, err := os.ReadFile("../fixtures/feralcat-export.v1.json")
	if err != nil {
		t.Fatal(err)
	}
	request, failure := protocol.ReadRequest(bytes.NewReader(data))
	if failure != nil {
		t.Fatal(failure)
	}
	return request
}

func feralCatRunner(t *testing.T) (*Runner, *protocol.Request) {
	t.Helper()
	runner := helperRunner(t)
	runner.catalogOnce.Do(func() {})
	runner.catalog = &itemCatalog{items: map[int]catalogItem{}, enchants: map[int][]catalogEnchant{}}
	request := feralCatExportRequest(t)
	for index, slot := range exportSlots {
		entry := request.Character.Equipment[slot]
		if entry.Status != "equipped" {
			continue
		}
		row := catalogItem{ID: entry.Item.ID, Type: "ItemType" + exportTypes[index], HasScaling: true, ArmorType: "ArmorTypeLeather"}
		switch slot {
		case protocol.MainHand:
			row.HandType, row.WeaponType = "HandTypeTwoHand", "WeaponTypeStaff"
		case protocol.Ranged:
			row.RangedType = "RangedWeaponTypeIdol"
		}
		runner.catalog.items[entry.Item.ID] = row
	}
	return runner, request
}

var feralCatSettings = ExportSettings{Rotation: "feral_cat", Preset: "feral_cat-reference-v1"}

func TestFeralCatExportKeepsTheOptionsAndSaysThem(t *testing.T) {
	runner, request := feralCatRunner(t)
	job, failure := runner.ConvertExport(request, feralCatSettings)
	if failure != nil {
		t.Fatalf("%v %+v", failure, failure.Issues)
	}
	var template Job
	_ = json.Unmarshal([]byte(fixtures.DruidFeralCat()), &template)
	reference, failure := validateJob(&template)
	if failure != nil {
		t.Fatal(failure)
	}
	got, want := nativePlayerFields(t, job.Input), nativePlayerFields(t, reference.native)
	for _, field := range []string{"rotation", "consumables", "reactionTimeMs", "channelClipDelayMs", "distanceFromTarget", "feralCatDruid"} {
		var a, b bytes.Buffer
		_ = json.Compact(&a, got[field])
		_ = json.Compact(&b, want[field])
		if a.String() != b.String() {
			t.Fatalf("%s differs from the pinned reference:\n%s\n%s", field, a.String(), b.String())
		}
	}
	// The cat's three engine switches are run options, each reaching the cat's block and said in the result.
	settings := feralCatSettings
	settings.Options = &RunOptions{AssumeBleedActive: true, PrepullClearcasting: true, CannotShredTarget: true}
	job, failure = runner.ConvertExport(request, settings)
	if failure != nil {
		t.Fatal(failure)
	}
	block := string(nativePlayerFields(t, job.Input)["feralCatDruid"])
	for _, want := range []string{`"assumeBleedActive":true`, `"prepullClearcasting":true`, `"cannotShredTarget":true`} {
		if !strings.Contains(block, want) {
			t.Fatalf("%s missing from %s", want, block)
		}
	}
	runner.catalog.items[900190] = catalogItem{ID: 900190, Name: "Test Ring", Type: "ItemTypeFinger", HasScaling: true}
	request.Candidate = protocol.Candidate{Item: protocol.Item{ID: 900190, Link: "item:900190:0:0:0:0:0:0:0:60"}, EquipLocation: "INVTYPE_FINGER"}
	for options, want := range map[*RunOptions][]string{nil: {"bleeds only from what the cat itself"}, settings.Options: {"assumed to be bleeding", "Clearcasting is assumed", "unable to Shred"}} {
		s := feralCatSettings
		s.Options = options
		comparison, failure := runner.ComparisonFromExport(request, s)
		if failure != nil {
			t.Fatalf("%v %+v", failure, failure.Issues)
		}
		text := strings.Join(comparison.Assumptions, " ")
		for _, phrase := range want {
			if !strings.Contains(text, phrase) {
				t.Fatalf("assumptions %q lack %q", text, phrase)
			}
		}
	}
	// A bear ignores the cat-only switches and a cat ignores the bear's rage.
	bearSettings := feralBearSettings
	bearSettings.Options = &RunOptions{PrepullClearcasting: true, CannotShredTarget: true}
	bearRunner, bearRequest := feralBearRunner(t)
	bearJob, failure := bearRunner.ConvertExport(bearRequest, bearSettings)
	if failure != nil {
		t.Fatal(failure)
	}
	if strings.Contains(string(nativePlayerFields(t, bearJob.Input)["feralBearDruid"]), "prepullClearcasting") {
		t.Fatal("a bear has no prepull Clearcasting")
	}
}

func TestFeralCatExportNativeInputIsUnchanged(t *testing.T) {
	runner, request := feralCatRunner(t)
	job, failure := runner.ConvertExport(request, feralCatSettings)
	if failure != nil {
		t.Fatalf("%v %+v", failure, failure.Issues)
	}
	path := filepath.Join("fixtures", "golden", "druid-feralcat-reference-v1.baseline.json")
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

func TestRealFeralCatExportMatchesTheReferenceAndComparesRealItems(t *testing.T) {
	cache := os.Getenv("NEEDSIM_ENGINE_CACHE")
	if cache == "" {
		t.Skip("set NEEDSIM_ENGINE_CACHE to run the pinned native Feral Cat checks")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	runner, failure := New(ctx, Config{CacheDir: cache})
	if failure != nil {
		t.Fatal(failure)
	}
	catalog, _ := runner.loadCatalog()
	request := feralCatExportRequest(t)
	withRolledSuffixes(request, catalog)
	job, failure := runner.ConvertExport(request, feralCatSettings)
	if failure != nil {
		t.Fatalf("%v %+v", failure, failure.Issues)
	}
	var reference Job
	_ = json.Unmarshal([]byte(fixtures.DruidFeralCat()), &reference)
	var input map[string]any
	_ = json.Unmarshal(reference.Input, &input)
	player := input["raid"].(map[string]any)["parties"].([]any)[0].(map[string]any)["players"].([]any)[0].(map[string]any)
	converted := nativePlayerFields(t, job.Input)
	for _, field := range []string{"equipment", "talentsString", "profession1", "profession2", "race"} {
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
	t.Logf("Feral Cat: DPS %.1f, stdev %.1f", got.DPS, got.DPSStdev)
	request.Candidate = protocol.Candidate{Item: protocol.Item{ID: 21189, Link: "item:21189:0:0:0:0:0:0:0:60"}, EquipLocation: "INVTYPE_FINGER"}
	comparison, failure := runner.ComparisonFromExport(request, feralCatSettings)
	if failure != nil {
		t.Fatalf("%v %+v", failure, failure.Issues)
	}
	result, failure := runner.ComparePlacements(ctx, comparison)
	if failure != nil || len(result.Variants) == 0 || len(result.Variants[0].Result.Abilities) == 0 {
		t.Fatalf("%+v %+v", failure, result)
	}
	t.Logf("%s in %s: %.1f vs baseline %.1f (%s)", result.Candidate.Name, result.Variants[0].Placement, result.Variants[0].Result.DPS, result.Baseline.DPS, result.Variants[0].Difference.Outcome)
}
