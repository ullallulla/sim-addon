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

func TestProtectionWarriorReferenceProvenanceAndShape(t *testing.T) {
	provenance := readProvenance(t, "warrior-protection.v1.provenance.json")
	digest := sha256.Sum256([]byte(fixtures.WarriorProtection()))
	if provenance.FixtureSHA256 != hex.EncodeToString(digest[:]) {
		t.Fatal("the Protection fixture changed without its provenance")
	}
	var job Job
	if err := json.Unmarshal([]byte(fixtures.WarriorProtection()), &job); err != nil {
		t.Fatal(err)
	}
	validated, failure := validateJob(&job)
	if failure != nil {
		t.Fatalf("not a valid native job: %+v", failure)
	}
	if !validated.tank {
		t.Fatal("a Protection Warrior is a tank: its results carry threat and damage taken")
	}
	var raid struct {
		Raid struct {
			Tanks []struct{ Type string } `json:"tanks"`
		} `json:"raid"`
	}
	_ = json.Unmarshal(validated.native, &raid)
	if len(raid.Raid.Tanks) != 1 {
		t.Fatalf("the reference raid must name its tank: %s", validated.native)
	}
}

func TestProtectionWarriorReferenceSourcesMatchThePinnedSource(t *testing.T) {
	cache := os.Getenv("NEEDSIM_ENGINE_CACHE")
	if cache == "" {
		t.Skip("set NEEDSIM_ENGINE_CACHE to check the Protection fixture sources")
	}
	runner, failure := New(context.Background(), Config{CacheDir: cache})
	if failure != nil {
		t.Fatal(failure)
	}
	provenance := readProvenance(t, "warrior-protection.v1.provenance.json")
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

// sim/warrior/protection records dps, tps and dtps for these setups. All three must match, not only DPS: a tank
// is judged on the other two. Orc prebis, ShortSingleTarget, 20 iterations, with the tank buff set (no Salvation).
func TestProtectionWarriorReferenceReproducesUpstreamRecordedTankMetrics(t *testing.T) {
	cache := os.Getenv("NEEDSIM_ENGINE_CACHE")
	if cache == "" {
		t.Skip("set NEEDSIM_ENGINE_CACHE to compare with upstream's recorded Protection results")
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
		"no buffs":   {false, 246.81213, 591.81949, 373.33748},
		"full buffs": {true, 499.64438, 1102.27703, 248.76784},
	} {
		var job Job
		_ = json.Unmarshal([]byte(fixtures.WarriorProtection()), &job)
		var input map[string]any
		_ = json.Unmarshal(job.Input, &input)
		input["simOptions"].(map[string]any)["iterations"] = 20
		if tt.buffs {
			upstreamFullBuffsInput(input)
			// The tank suite uses its own individual buffs: Salvation, which cuts threat, is left out.
			player := input["raid"].(map[string]any)["parties"].([]any)[0].(map[string]any)["players"].([]any)[0].(map[string]any)
			delete(player["buffs"].(map[string]any), "greaterBlessingOfSalvation")
		} else {
			delete(input["raid"].(map[string]any)["parties"].([]any)[0].(map[string]any)["players"].([]any)[0].(map[string]any), "consumables")
		}
		job.Input, _ = json.Marshal(input)
		result, failure := runner.Run(ctx, &job)
		if failure != nil {
			t.Fatalf("%s: %+v", name, failure)
		}
		if result.Tank == nil {
			t.Fatalf("%s: a tank result carries threat and damage taken", name)
		}
		for what, pair := range map[string][2]float64{"dps": {result.DPS, tt.dps}, "tps": {result.Tank.TPS, tt.tps}, "dtps": {result.Tank.DTPS, tt.dtp}} {
			if math.Abs(pair[0]-pair[1]) > 0.00001 {
				t.Errorf("%s %s: %.5f, upstream recorded %.5f", name, what, pair[0], pair[1])
			}
		}
	}
}

func protectionExportRequest(t *testing.T) *protocol.Request {
	t.Helper()
	data, err := os.ReadFile("../fixtures/protection-export.v1.json")
	if err != nil {
		t.Fatal(err)
	}
	request, failure := protocol.ReadRequest(bytes.NewReader(data))
	if failure != nil {
		t.Fatal(failure)
	}
	return request
}

func protectionRunner(t *testing.T) (*Runner, *protocol.Request) {
	t.Helper()
	runner := helperRunner(t)
	runner.catalogOnce.Do(func() {})
	runner.catalog = &itemCatalog{items: map[int]catalogItem{}, enchants: map[int][]catalogEnchant{}}
	request := protectionExportRequest(t)
	for index, slot := range exportSlots {
		entry := request.Character.Equipment[slot]
		if entry.Status != "equipped" {
			continue
		}
		row := catalogItem{ID: entry.Item.ID, Type: "ItemType" + exportTypes[index], HasScaling: true, ArmorType: "ArmorTypePlate"}
		switch slot {
		case protocol.MainHand:
			row.HandType, row.WeaponType = "HandTypeOneHand", "WeaponTypeSword"
		case protocol.OffHand:
			row.HandType, row.WeaponType = "HandTypeOffHand", "WeaponTypeShield"
		case protocol.Ranged:
			row.RangedType = "RangedWeaponTypeGun"
		}
		if entry.Item.RandomSuffixID != nil && *entry.Item.RandomSuffixID != 0 {
			row.HasRandomSuffix, row.RandomSuffixOptions = true, []int{*entry.Item.RandomSuffixID}
		}
		runner.catalog.items[entry.Item.ID] = row
		if entry.Item.EnchantID != nil && *entry.Item.EnchantID != 0 {
			id := *entry.Item.EnchantID
			if runner.catalog.enchants[id] == nil {
				runner.catalog.enchants[id] = []catalogEnchant{{Types: map[string]bool{}, Primary: row.Type, Supported: true}}
				if slot == protocol.OffHand {
					runner.catalog.enchants[id][0].Kind = "EnchantTypeShield"
				}
			}
			runner.catalog.enchants[id][0].Types[row.Type] = true
		}
	}
	return runner, request
}

var protectionSettings = ExportSettings{Rotation: "protection", Preset: "protection-reference-v1"}

func TestProtectionWarriorExportKeepsTheTankSetup(t *testing.T) {
	runner, request := protectionRunner(t)
	job, failure := runner.ConvertExport(request, protectionSettings)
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
	var options struct {
		Options struct {
			ClassOptions map[string]any `json:"classOptions"`
		} `json:"options"`
	}
	_ = json.Unmarshal(got["protectionWarrior"], &options)
	classOptions := options.Options.ClassOptions
	if classOptions["defaultStance"] != "WarriorStanceDefensive" || classOptions["hasBsT2"] == true || classOptions["queueDelay"] != float64(250) {
		t.Fatalf("Protection options: %v", classOptions)
	}
	// The learned Battle Shout rank comes from the export (false is the protobuf default and is left out).
	request.Character.Warrior.HasBattleShoutRank7 = func() *bool { v := true; return &v }()
	job, failure = runner.ConvertExport(request, protectionSettings)
	if failure != nil {
		t.Fatal(failure)
	}
	_ = json.Unmarshal(nativePlayerFields(t, job.Input)["protectionWarrior"], &options)
	if options.Options.ClassOptions["hasBattleShoutRank7"] != true {
		t.Fatalf("the learned Battle Shout rank must come from the export: %v", options.Options.ClassOptions)
	}
	var in bool
	_ = json.Unmarshal(got["inFrontOfTarget"], &in)
	if in {
		t.Fatal("the reference leaves the tank out of the front, as upstream's tests do")
	}
	// The player can be put in front of the boss on request.
	settings := protectionSettings
	settings.Options = &RunOptions{InFrontOfTarget: true}
	job, failure = runner.ConvertExport(request, settings)
	if failure != nil {
		t.Fatal(failure)
	}
	_ = json.Unmarshal(nativePlayerFields(t, job.Input)["inFrontOfTarget"], &in)
	if !in {
		t.Fatal("the in-front option did not reach the player")
	}
}

// Shields are worn in the off hand: no weapon skill is asked for, a shield enchant fits only a shield, and the
// off hand is replaced.
func TestShieldCandidatesAndEnchants(t *testing.T) {
	runner, request := protectionRunner(t)
	runner.catalog.items[900130] = catalogItem{ID: 900130, Name: "Test Shield", Type: "ItemTypeWeapon", WeaponType: "WeaponTypeShield", HandType: "HandTypeOffHand", HasScaling: true}
	request.Candidate = protocol.Candidate{Item: protocol.Item{ID: 900130, Link: "item:900130:0:0:0:0:0:0:0:60"}, EquipLocation: "INVTYPE_SHIELD"}
	comparison, failure := runner.ComparisonFromExport(request, protectionSettings)
	if failure != nil {
		t.Fatalf("%v %+v", failure, failure.Issues)
	}
	prepared, failure := runner.preparePlacements(comparison)
	if failure != nil || len(prepared.variants) != 1 || prepared.variants[0].placement != "off_hand" {
		t.Fatalf("a shield replaces the off hand: %+v %v", prepared, failure)
	}
	if text := strings.Join(comparison.Assumptions, " "); !strings.Contains(text, "Defensive Stance") || !strings.Contains(text, "in front of the boss") {
		t.Fatalf("assumptions %q", text)
	}
	// A plain (non-shield) enchant does not fit the shield.
	runner, request = protectionRunner(t)
	runner.catalog.enchants[1886][0].Kind = "EnchantTypeNormal"
	if _, failure := runner.ConvertExport(request, protectionSettings); failure == nil || failure.Issues[0].Path != "character.equipment.off_hand" {
		t.Fatalf("a plain enchant on a shield must be refused: %+v", failure)
	}
}

// "upgrade" means better for that metric: less damage taken is an upgrade, so its number is negative.
func TestTankDifferencesJudgeEachMetricInItsOwnDirection(t *testing.T) {
	result := func(tps, dtps, dps float64) *Result {
		return &Result{Status: "complete", Iterations: 100, DPS: dps, DPSStdev: 1, Tank: &TankMetrics{TPS: tps, TPSStdev: 1, DTPS: dtps, DTPSStdev: 1}}
	}
	base := result(1000, 300, 400)
	dpsDiff := func(candidate *Result) DPSDifference {
		d, _ := compareMetric(base.DPS, base.DPSStdev, candidate.DPS, candidate.DPSStdev, 100, false)
		return *d
	}
	for name, tt := range map[string]struct {
		candidate                 *Result
		tps, dtps, dps, overall   string
		damageTakenNumberNegative bool
	}{
		"more threat, less damage taken":    {result(1100, 250, 400), "upgrade", "upgrade", "inconclusive", "better", true},
		"less threat, more damage taken":    {result(900, 350, 400), "downgrade", "downgrade", "inconclusive", "worse", false},
		"more threat but more damage taken": {result(1100, 350, 400), "upgrade", "downgrade", "inconclusive", "trade-off", false},
		"noise only":                        {result(1000.05, 300.05, 400.05), "inconclusive", "inconclusive", "inconclusive", "inconclusive", false},
		"damage taken alone improves":       {result(1000, 250, 400), "inconclusive", "upgrade", "inconclusive", "better", true},
	} {
		got, failure := compareTank(base, tt.candidate, dpsDiff(tt.candidate))
		if failure != nil || got == nil {
			t.Fatalf("%s: %+v", name, failure)
		}
		if got.TPS.Outcome != tt.tps || got.DTPS.Outcome != tt.dtps || got.DPS.Outcome != tt.dps || got.Overall != tt.overall {
			t.Errorf("%s: tps %s dtps %s dps %s overall %s; want %s %s %s %s", name, got.TPS.Outcome, got.DTPS.Outcome, got.DPS.Outcome, got.Overall, tt.tps, tt.dtps, tt.dps, tt.overall)
		}
		if tt.damageTakenNumberNegative && got.DTPS.Absolute >= 0 {
			t.Errorf("%s: less damage taken must show as a negative difference, got %v", name, got.DTPS.Absolute)
		}
	}
	if none, _ := compareTank(&Result{}, base, DPSDifference{}); none != nil {
		t.Fatal("a non-tank result has no tank differences")
	}
}

func TestProtectionWarriorExportNativeInputIsUnchanged(t *testing.T) {
	runner, request := protectionRunner(t)
	job, failure := runner.ConvertExport(request, protectionSettings)
	if failure != nil {
		t.Fatalf("%v %+v", failure, failure.Issues)
	}
	path := filepath.Join("fixtures", "golden", "warrior-protection-reference-v1.baseline.json")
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

// With the real catalog, the converted export matches the reference once its gear and talents are laid over it,
// and a real shield and ring are compared with all three metrics.
func TestRealProtectionWarriorExportAndTankComparison(t *testing.T) {
	cache := os.Getenv("NEEDSIM_ENGINE_CACHE")
	if cache == "" {
		t.Skip("set NEEDSIM_ENGINE_CACHE to run the pinned native Protection checks")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	runner, failure := New(ctx, Config{CacheDir: cache})
	if failure != nil {
		t.Fatal(failure)
	}
	job, failure := runner.ConvertExport(protectionExportRequest(t), protectionSettings)
	if failure != nil {
		t.Fatalf("%v %+v", failure, failure.Issues)
	}
	var reference Job
	_ = json.Unmarshal([]byte(fixtures.WarriorProtection()), &reference)
	var input map[string]any
	_ = json.Unmarshal(reference.Input, &input)
	player := input["raid"].(map[string]any)["parties"].([]any)[0].(map[string]any)["players"].([]any)[0].(map[string]any)
	converted := nativePlayerFields(t, job.Input)
	for _, field := range []string{"equipment", "talentsString", "protectionWarrior"} {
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
	t.Logf("Protection: DPS %.1f, TPS %.1f, DTPS %.1f", got.DPS, got.Tank.TPS, got.Tank.DTPS)
	catalog, _ := runner.loadCatalog()
	shield := 0
	for id, item := range catalog.items {
		if item.Type == "ItemTypeWeapon" && item.WeaponType == "WeaponTypeShield" && item.HasScaling && !item.HasRandomSuffix && allowsClass(item.Classes, 1) && item.Faction != 1 && (item.RequiredProfession == "" || item.RequiredProfession == "ProfessionUnknown") {
			if shield == 0 || id < shield {
				shield = id
			}
		}
	}
	if shield == 0 {
		t.Fatal("no usable shield in the database")
	}
	request := protectionExportRequest(t)
	request.Candidate = protocol.Candidate{Item: protocol.Item{ID: shield, Link: "item:" + itoa(shield) + ":0:0:0:0:0:0:0:60"}, EquipLocation: "INVTYPE_SHIELD"}
	comparison, failure := runner.ComparisonFromExport(request, protectionSettings)
	if failure != nil {
		t.Fatalf("%v %+v", failure, failure.Issues)
	}
	result, failure := runner.ComparePlacements(ctx, comparison)
	if failure != nil {
		t.Fatalf("%+v", failure)
	}
	variant := result.Variants[0]
	if variant.Tank == nil || variant.Placement != "off_hand" || variant.Result.Tank == nil || result.Baseline.Tank == nil {
		t.Fatalf("a tank comparison carries all three metrics: %+v", variant)
	}
	t.Logf("%s: %s overall; threat %+.1f (%s), damage taken %+.1f (%s), DPS %+.1f (%s)", result.Candidate.Name, variant.Tank.Overall,
		variant.Tank.TPS.Absolute, variant.Tank.TPS.Outcome, variant.Tank.DTPS.Absolute, variant.Tank.DTPS.Outcome, variant.Tank.DPS.Absolute, variant.Tank.DPS.Outcome)
}
