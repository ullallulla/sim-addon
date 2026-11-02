package worker

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"needsim/protocol"
	"needsim/worker/fixtures"
)

func TestProtectionPaladinReferenceProvenanceAndShape(t *testing.T) {
	provenance := readProvenance(t, "paladin-protection.v1.provenance.json")
	digest := sha256.Sum256([]byte(fixtures.PaladinProtection()))
	if provenance.FixtureSHA256 != hex.EncodeToString(digest[:]) {
		t.Fatal("the Protection Paladin fixture changed without its provenance")
	}
	var job Job
	if err := json.Unmarshal([]byte(fixtures.PaladinProtection()), &job); err != nil {
		t.Fatal(err)
	}
	validated, failure := validateJob(&job)
	if failure != nil {
		t.Fatalf("not a valid native job: %+v", failure)
	}
	if spec, ok := specForNativePlayer("ClassPaladin", nativePlayerFields(t, validated.native)); !ok || spec.Name != "protection_paladin" || !validated.tank {
		t.Fatalf("not recognized as a verified tank Protection Paladin: %+v", spec)
	}
}

func TestProtectionPaladinReferenceSourcesMatchThePinnedSource(t *testing.T) {
	cache := os.Getenv("NEEDSIM_ENGINE_CACHE")
	if cache == "" {
		t.Skip("set NEEDSIM_ENGINE_CACHE to check the Protection Paladin fixture sources")
	}
	runner, failure := New(context.Background(), Config{CacheDir: cache})
	if failure != nil {
		t.Fatal(failure)
	}
	provenance := readProvenance(t, "paladin-protection.v1.provenance.json")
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

// runEngineUnnamed runs a native job through the engine with the player's name removed, which our worker
// refuses to do. Upstream's test player is unnamed, and for the Protection Paladin the name changes the
// engine's random streams, so the recorded lines can only be reproduced bit for bit this way.
func runEngineUnnamed(t *testing.T, runner *Runner, native []byte) (dps, tps, dtps float64) {
	t.Helper()
	var input map[string]any
	if err := json.Unmarshal(native, &input); err != nil {
		t.Fatal(err)
	}
	delete(input["raid"].(map[string]any)["parties"].([]any)[0].(map[string]any)["players"].([]any)[0].(map[string]any), "name")
	directory := t.TempDir()
	in, out := filepath.Join(directory, "in.json"), filepath.Join(directory, "out.json")
	data, _ := json.Marshal(input)
	if err := os.WriteFile(in, data, 0600); err != nil {
		t.Fatal(err)
	}
	command := exec.Command(runner.manifest.BinaryPath, "sim", "--infile", in, "--outfile", out)
	command.Env = workerEnvironment()
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("engine: %v\n%s", err, output)
	}
	raw, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	var result struct {
		Metrics struct {
			Parties []struct {
				Players []struct {
					DPS    struct{ Avg float64 } `json:"dps"`
					Threat struct{ Avg float64 } `json:"threat"`
					DTPS   struct{ Avg float64 } `json:"dtps"`
				} `json:"players"`
			} `json:"parties"`
		} `json:"raidMetrics"`
	}
	if err := json.Unmarshal(raw, &result); err != nil || len(result.Metrics.Parties) == 0 {
		t.Fatalf("unreadable engine result: %v", err)
	}
	p := result.Metrics.Parties[0].Players[0]
	return p.DPS.Avg, p.Threat.Avg, p.DTPS.Avg
}

// sim/paladin/protection records dps, tps and dtps for these setups (Undead, default gear, 5 yards,
// ShortSingleTarget, 20 iterations, seed 101, the tank buff set).
func TestProtectionPaladinReferenceReproducesUpstreamRecordedTankMetrics(t *testing.T) {
	cache := os.Getenv("NEEDSIM_ENGINE_CACHE")
	if cache == "" {
		t.Skip("set NEEDSIM_ENGINE_CACHE to compare with upstream's recorded Protection Paladin results")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	runner, failure := New(ctx, Config{CacheDir: cache})
	if failure != nil {
		t.Fatal(failure)
	}
	for name, tt := range map[string]struct {
		buffs         bool
		dps, tps, dtp float64
	}{
		"no buffs":   {false, 250.67022, 434.22178, 534.80277},
		"full buffs": {true, 419.87796, 692.94833, 316.38213},
	} {
		var job Job
		_ = json.Unmarshal([]byte(fixtures.PaladinProtection()), &job)
		var input map[string]any
		_ = json.Unmarshal(job.Input, &input)
		input["simOptions"].(map[string]any)["iterations"] = 20
		player := input["raid"].(map[string]any)["parties"].([]any)[0].(map[string]any)["players"].([]any)[0].(map[string]any)
		if tt.buffs {
			upstreamFullBuffsInput(input)
			delete(player["buffs"].(map[string]any), "greaterBlessingOfSalvation")
		} else {
			delete(player, "consumables")
		}
		native, _ := json.Marshal(input)
		dps, tps, dtps := runEngineUnnamed(t, runner, native)
		for what, pair := range map[string][2]float64{"dps": {dps, tt.dps}, "tps": {tps, tt.tps}, "dtps": {dtps, tt.dtp}} {
			if math.Abs(pair[0]-pair[1]) > 0.00001 {
				t.Errorf("%s %s: %.5f, upstream recorded %.5f", name, what, pair[0], pair[1])
			}
		}
	}
}

func paladinExportRequest(t *testing.T) *protocol.Request {
	t.Helper()
	data, err := os.ReadFile("../fixtures/paladin-protection-export.v1.json")
	if err != nil {
		t.Fatal(err)
	}
	request, failure := protocol.ReadRequest(bytes.NewReader(data))
	if failure != nil {
		t.Fatal(failure)
	}
	return request
}

func paladinRunner(t *testing.T) (*Runner, *protocol.Request) {
	t.Helper()
	runner := helperRunner(t)
	runner.catalogOnce.Do(func() {})
	runner.catalog = &itemCatalog{items: map[int]catalogItem{}, enchants: map[int][]catalogEnchant{}}
	request := paladinExportRequest(t)
	for index, slot := range exportSlots {
		entry := request.Character.Equipment[slot]
		if entry.Status != "equipped" {
			continue
		}
		row := catalogItem{ID: entry.Item.ID, Type: "ItemType" + exportTypes[index], HasScaling: true, ArmorType: "ArmorTypePlate"}
		switch slot {
		case protocol.MainHand:
			row.HandType, row.WeaponType = "HandTypeOneHand", "WeaponTypeMace"
		case protocol.OffHand:
			row.HandType, row.WeaponType = "HandTypeOffHand", "WeaponTypeShield"
		case protocol.Ranged:
			row.RangedType = "RangedWeaponTypeLibram"
		}
		runner.catalog.items[entry.Item.ID] = row
	}
	return runner, request
}

var paladinSettings = ExportSettings{Rotation: "protection_paladin", Preset: "protection_paladin-reference-v1"}

func TestProtectionPaladinExportKeepsTheTankSetup(t *testing.T) {
	runner, request := paladinRunner(t)
	job, failure := runner.ConvertExport(request, paladinSettings)
	if failure != nil {
		t.Fatalf("%v %+v", failure, failure.Issues)
	}
	var native struct {
		Raid struct {
			Tanks []map[string]any `json:"tanks"`
		} `json:"raid"`
	}
	_ = json.Unmarshal(job.Input, &native)
	if len(native.Raid.Tanks) != 1 {
		t.Fatalf("the converted raid lost its tank: %s", job.Input)
	}
	got := nativePlayerFields(t, job.Input)
	var template Job
	_ = json.Unmarshal([]byte(fixtures.PaladinProtection()), &template)
	reference, failure := validateJob(&template)
	if failure != nil {
		t.Fatal(failure)
	}
	want := nativePlayerFields(t, reference.native)
	for _, field := range []string{"rotation", "consumables", "reactionTimeMs", "channelClipDelayMs", "distanceFromTarget", "protectionPaladin"} {
		var a, b bytes.Buffer
		_ = json.Compact(&a, got[field])
		_ = json.Compact(&b, want[field])
		if a.String() != b.String() {
			t.Fatalf("%s differs from the pinned reference:\n%s\n%s", field, a.String(), b.String())
		}
	}
	// A libram is a relic: worn in the ranged slot with no skill, and a Warrior is refused one.
	runner.catalog.items[900140] = catalogItem{ID: 900140, Name: "Test Libram", Type: "ItemTypeRanged", RangedType: "RangedWeaponTypeLibram", HasScaling: true}
	request.Candidate = protocol.Candidate{Item: protocol.Item{ID: 900140, Link: "item:900140:0:0:0:0:0:0:0:60"}, EquipLocation: "INVTYPE_RELIC"}
	comparison, failure := runner.ComparisonFromExport(request, paladinSettings)
	if failure != nil {
		t.Fatalf("a libram must be compared: %v %+v", failure, failure.Issues)
	}
	if text := strings.Join(comparison.Assumptions, " "); !strings.Contains(text, "standard target") || strings.Contains(text, "Defensive Stance") {
		t.Fatalf("a Paladin's assumptions are the tank's, not the Warrior's: %q", text)
	}
}

func TestProtectionPaladinExportNativeInputIsUnchanged(t *testing.T) {
	runner, request := paladinRunner(t)
	job, failure := runner.ConvertExport(request, paladinSettings)
	if failure != nil {
		t.Fatalf("%v %+v", failure, failure.Issues)
	}
	path := filepath.Join("fixtures", "golden", "paladin-protection-reference-v1.baseline.json")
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

func TestRealProtectionPaladinExportAndTankComparison(t *testing.T) {
	cache := os.Getenv("NEEDSIM_ENGINE_CACHE")
	if cache == "" {
		t.Skip("set NEEDSIM_ENGINE_CACHE to run the pinned native Protection Paladin checks")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	runner, failure := New(ctx, Config{CacheDir: cache})
	if failure != nil {
		t.Fatal(failure)
	}
	catalog, _ := runner.loadCatalog()
	request := paladinExportRequest(t)
	withRolledSuffixes(request, catalog)
	job, failure := runner.ConvertExport(request, paladinSettings)
	if failure != nil {
		t.Fatalf("%v %+v", failure, failure.Issues)
	}
	var reference Job
	_ = json.Unmarshal([]byte(fixtures.PaladinProtection()), &reference)
	var input map[string]any
	_ = json.Unmarshal(reference.Input, &input)
	player := input["raid"].(map[string]any)["parties"].([]any)[0].(map[string]any)["players"].([]any)[0].(map[string]any)
	converted := nativePlayerFields(t, job.Input)
	for _, field := range []string{"equipment", "talentsString", "profession1", "profession2", "name"} { // the name changes this spec's random streams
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
	t.Logf("Protection Paladin: DPS %.1f, TPS %.1f, DTPS %.1f", got.DPS, got.Tank.TPS, got.Tank.DTPS)
	libram := 0
	for id, item := range catalog.items {
		if item.Type == "ItemTypeRanged" && item.RangedType == "RangedWeaponTypeLibram" && item.HasScaling && !item.HasRandomSuffix && allowsClass(item.Classes, 2) && id != 23203 {
			if libram == 0 || id < libram {
				libram = id
			}
		}
	}
	if libram == 0 {
		t.Fatal("no libram in the database")
	}
	request.Candidate = protocol.Candidate{Item: protocol.Item{ID: libram, Link: "item:" + itoa(libram) + ":0:0:0:0:0:0:0:60"}, EquipLocation: "INVTYPE_RELIC"}
	comparison, failure := runner.ComparisonFromExport(request, paladinSettings)
	if failure != nil {
		t.Fatalf("%v %+v", failure, failure.Issues)
	}
	result, failure := runner.ComparePlacements(ctx, comparison)
	if failure != nil {
		t.Fatalf("%+v", failure)
	}
	variant := result.Variants[0]
	if variant.Tank == nil || variant.Placement != "ranged" {
		t.Fatalf("%+v", variant)
	}
	t.Logf("%s: %s overall; threat %+.1f (%s), damage taken %+.1f (%s), DPS %+.1f (%s)", result.Candidate.Name, variant.Tank.Overall,
		variant.Tank.TPS.Absolute, variant.Tank.TPS.Outcome, variant.Tank.DTPS.Absolute, variant.Tank.DTPS.Outcome, variant.Tank.DPS.Absolute, variant.Tank.DPS.Outcome)
}
