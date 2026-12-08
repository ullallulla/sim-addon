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

var hunterRotations = []string{"default", "normal_weave", "clean_weave", "melee", "turret", "turret_multi", "turret_hawk"}

func hunterProvenanceName(apl string) string { return "hunter-" + apl + ".v1.provenance.json" }

func TestHunterReferenceFixturesProvenanceAndShape(t *testing.T) {
	for _, apl := range hunterRotations {
		provenance := readProvenance(t, hunterProvenanceName(apl))
		digest := sha256.Sum256([]byte(fixtures.Hunter(apl)))
		if provenance.FixtureSHA256 != hex.EncodeToString(digest[:]) {
			t.Fatalf("the %s Hunter fixture changed without its provenance", apl)
		}
		var job Job
		if err := json.Unmarshal([]byte(fixtures.Hunter(apl)), &job); err != nil {
			t.Fatal(err)
		}
		validated, failure := validateJob(&job)
		if failure != nil {
			t.Fatalf("%s: not a valid native job: %+v", apl, failure)
		}
		spec, ok := specForNativePlayer("ClassHunter", nativePlayerFields(t, validated.native))
		if !ok || spec.Class != "HUNTER" {
			t.Fatalf("%s: not recognized as a verified Hunter: %+v", apl, spec)
		}
		if _, failure := resolveSpec("HUNTER", apl); failure != nil {
			t.Fatalf("%s: %+v", apl, failure)
		}
	}
}

func TestHunterReferenceSourcesMatchThePinnedSource(t *testing.T) {
	cache := os.Getenv("NEEDSIM_ENGINE_CACHE")
	if cache == "" {
		t.Skip("set NEEDSIM_ENGINE_CACHE to check the Hunter fixture sources")
	}
	runner, failure := New(context.Background(), Config{CacheDir: cache})
	if failure != nil {
		t.Fatal(failure)
	}
	for _, apl := range hunterRotations {
		provenance := readProvenance(t, hunterProvenanceName(apl))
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
				t.Fatalf("%s changed since the %s Hunter fixture was built", path, apl)
			}
		}
	}
}

// The engine's own ammunition and quiver tables are where the item IDs come from.
func TestHunterAmmoAndQuiverTablesMatchTheEngine(t *testing.T) {
	cache := os.Getenv("NEEDSIM_ENGINE_CACHE")
	if cache == "" {
		t.Skip("set NEEDSIM_ENGINE_CACHE to check the Hunter ammunition tables")
	}
	runner, failure := New(context.Background(), Config{CacheDir: cache})
	if failure != nil {
		t.Fatal(failure)
	}
	data, err := os.ReadFile(filepath.Join(runner.manifest.SourcePath, "sim/hunter/ammo_auto_gen.go"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	for id, name := range arrowsByItemID {
		if !strings.Contains(text, `"`+name+`": `) || !strings.Contains(text, "ItemID: "+itoa(id)+",") {
			t.Errorf("arrow %s (%d) is not in the engine table", name, id)
		}
	}
	for _, quiver := range quiversByItemID {
		if !strings.Contains(text, `"`+quiver.Name+`": `) || !strings.Contains(text, "ItemID: "+itoa(quiver.ID)+",") {
			t.Errorf("quiver %s (%d) is not in the engine table", quiver.Name, quiver.ID)
		}
	}
}

// Upstream records its own DPS in sim/hunter/TestHunter.results for the default and
// clean_weave APLs (Orc, p1, DefaultTalents, NoBuffs, 12 yards, ShortSingleTarget,
// 20 iterations, seed 101). The reference jobs, stripped of consumables, reproduce them.
func TestHunterReferenceReproducesUpstreamRecordedDPS(t *testing.T) {
	cache := os.Getenv("NEEDSIM_ENGINE_CACHE")
	if cache == "" {
		t.Skip("set NEEDSIM_ENGINE_CACHE to compare with upstream's recorded Hunter results")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	runner, failure := New(ctx, Config{CacheDir: cache})
	if failure != nil {
		t.Fatal(failure)
	}
	for apl, want := range map[string]float64{"default": 382.31036, "clean_weave": 384.77838} {
		var job Job
		_ = json.Unmarshal([]byte(fixtures.Hunter(apl)), &job)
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
		if math.Abs(result.DPS-want) > 0.0001 {
			t.Fatalf("%s: DPS %.5f, upstream recorded %.5f", apl, result.DPS, want)
		}
	}
}

func hunterExportRequest(t *testing.T) *protocol.Request {
	t.Helper()
	data, err := os.ReadFile("../fixtures/hunter-export.v1.json")
	if err != nil {
		t.Fatal(err)
	}
	request, failure := protocol.ReadRequest(bytes.NewReader(data))
	if failure != nil {
		t.Fatal(failure)
	}
	return request
}

// hunterRunner is a runner whose fake catalog describes the Hunter export's gear.
func hunterRunner(t *testing.T) (*Runner, *protocol.Request) {
	t.Helper()
	runner := helperRunner(t)
	runner.catalogOnce.Do(func() {})
	runner.catalog = &itemCatalog{items: map[int]catalogItem{}, enchants: map[int][]catalogEnchant{}}
	request := hunterExportRequest(t)
	for index, slot := range exportSlots {
		entry := request.Character.Equipment[slot]
		if entry.Status != "equipped" {
			continue
		}
		row := catalogItem{ID: entry.Item.ID, Type: "ItemType" + exportTypes[index], HasScaling: true, ArmorType: "ArmorTypeMail"}
		if slot == protocol.MainHand {
			row.HandType, row.WeaponType = "HandTypeTwoHand", "WeaponTypeStaff"
		}
		if slot == protocol.Ranged {
			row.RangedType = "RangedWeaponTypeBow"
		}
		if entry.Item.RandomSuffixID != nil && *entry.Item.RandomSuffixID != 0 {
			row.HasRandomSuffix, row.RandomSuffixOptions = true, []int{*entry.Item.RandomSuffixID, *entry.Item.RandomSuffixID + 1}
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

func hunterSettings(apl string) ExportSettings {
	return ExportSettings{Rotation: apl, Preset: apl + "-reference-v1"}
}

func TestHunterExportConvertsToEachUpstreamRotation(t *testing.T) {
	for _, apl := range hunterRotations {
		runner, request := hunterRunner(t)
		job, failure := runner.ConvertExport(request, hunterSettings(apl))
		if failure != nil {
			t.Fatalf("%s: %v %+v", apl, failure, failure.Issues)
		}
		var template Job
		_ = json.Unmarshal([]byte(fixtures.Hunter(apl)), &template)
		reference, failure := validateJob(&template)
		if failure != nil {
			t.Fatal(failure)
		}
		got, want := nativePlayerFields(t, job.Input), nativePlayerFields(t, reference.native)
		var talents string
		_ = json.Unmarshal(got["talentsString"], &talents)
		if talents != "-3053552511523051-5" {
			t.Fatalf("%s: talents %q differ from the export's (upstream's DefaultMMTalents)", apl, talents)
		}
		// What the template owns: the APL, the consumables and the start. Gear, talents and
		// the ammunition, quiver and pet come from the export.
		for _, field := range []string{"rotation", "consumables", "reactionTimeMs", "distanceFromTarget"} {
			var a, b bytes.Buffer
			_ = json.Compact(&a, got[field])
			_ = json.Compact(&b, want[field])
			if a.String() != b.String() {
				t.Fatalf("%s: %s differs from the pinned reference:\n%s\n%s", apl, field, a.String(), b.String())
			}
		}
	}
}

func TestHunterOffersAnUnbuffedPresetToo(t *testing.T) {
	runner, request := hunterRunner(t)
	job, failure := runner.ConvertExport(request, ExportSettings{Rotation: "turret", Preset: "unbuffed-v1"})
	if failure != nil {
		t.Fatalf("%+v", failure)
	}
	if _, present := nativePlayerFields(t, job.Input)["consumables"]; present {
		t.Fatal("the unbuffed preset must not carry consumables")
	}
}

func TestHunterAmmunitionQuiverAndPetAreConvertedOrRefusedOutright(t *testing.T) {
	text := func(s string) *string { return &s }
	num := func(n int) *int { return &n }
	for name, tt := range map[string]struct {
		change  func(*protocol.HunterOptions)
		want    map[string]any
		refused string
	}{
		"no ammunition and no quiver": {func(h *protocol.HunterOptions) { h.AmmoItemID, h.BagItemIDs = num(0), []int{0, 0, 0, 0} },
			map[string]any{"ammo": "AmmoNone", "quiverBonus": "QuiverNone", "petType": "PetNone"}, ""},
		"the fastest quiver of two applies": {func(h *protocol.HunterOptions) { h.BagItemIDs = []int{3573, 0, 8217, 0} },
			map[string]any{"ammo": "ThoriumHeadedArrow", "quiverBonus": "QuickdrawQuiver", "petType": "PetNone"}, ""},
		"a pet is out for the whole fight": {func(h *protocol.HunterOptions) { h.PetFamily = text("Wind Serpent") },
			map[string]any{"ammo": "ThoriumHeadedArrow", "quiverBonus": "AncientSinewWrappedLamina", "petType": "WindSerpent", "petUptime": 1}, ""},
		"a gun's shot is simulated as the engine's usual arrow": {func(h *protocol.HunterOptions) { h.AmmoItemID = num(2516) }, // Light Shot
			map[string]any{"ammo": "ThoriumHeadedArrow", "quiverBonus": "AncientSinewWrappedLamina", "petType": "PetNone"}, ""},
		"a localized pet family": {func(h *protocol.HunterOptions) { h.PetFamily = text("Wolf (de)") }, nil, "character.hunter.pet_family"},
	} {
		request := hunterExportRequest(t)
		tt.change(request.Character.Hunter)
		options, failure := hunterClassOptions(request.Character)
		if tt.refused != "" {
			if failure == nil || len(failure.Issues) != 1 || failure.Issues[0].Path != tt.refused {
				t.Fatalf("%s: expected a refusal at %s: %+v", name, tt.refused, failure)
			}
			continue
		}
		if failure != nil || len(options) != len(tt.want) {
			t.Fatalf("%s: %+v %+v", name, options, failure)
		}
		for key, want := range tt.want {
			if options[key] != want {
				t.Fatalf("%s: %s = %v, want %v", name, key, options[key], want)
			}
		}
	}
	runner, request := hunterRunner(t)
	request.Character.Hunter = nil
	if _, failure := runner.ConvertExport(request, hunterSettings("default")); failure == nil || failure.Issues[0].Path != "character.hunter" {
		t.Fatalf("a Hunter export without the ammunition block must be refused: %+v", failure)
	}
}

// Hunters hold a two-hander and no off hand, or one-handers; the rotation is only the APL.
func TestHunterWeaponsFollowTheGameRulesOnly(t *testing.T) {
	for name, tt := range map[string]struct {
		change         func(*protocol.Request, *Runner)
		path, contains string
	}{
		"a melee weapon the class cannot wield": {func(r *protocol.Request, w *Runner) {
			row := w.catalog.items[r.Character.Equipment[protocol.MainHand].Item.ID]
			row.WeaponType = "WeaponTypeWand"
			w.catalog.items[row.ID] = row
		}, "character.equipment.main_hand", "cannot wield"},
		"a wand the class cannot use as a ranged weapon": {func(r *protocol.Request, w *Runner) {
			// Unenchanted, so the refusal is the class rule and not the scope's fit.
			ranged := r.Character.Equipment[protocol.Ranged].Item
			zero := 0
			ranged.EnchantID, ranged.Link = &zero, "item:"+itoa(ranged.ID)+":0:0:0:0:0:0:0:60"
			row := w.catalog.items[ranged.ID]
			row.RangedType = "RangedWeaponTypeWand"
			w.catalog.items[row.ID] = row
		}, "character.equipment.ranged", "cannot use"},
	} {
		runner, request := hunterRunner(t)
		tt.change(request, runner)
		_, failure := runner.ConvertExport(request, hunterSettings("default"))
		if failure == nil || len(failure.Issues) != 1 || failure.Issues[0].Path != tt.path || !strings.Contains(failure.Issues[0].Message, tt.contains) {
			t.Fatalf("%s: expected %q at %s, got %+v", name, tt.contains, tt.path, failure)
		}
	}
}

func TestHunterExportNativeInputIsUnchanged(t *testing.T) {
	runner, request := hunterRunner(t)
	job, failure := runner.ConvertExport(request, hunterSettings("default"))
	if failure != nil {
		t.Fatalf("%v %+v", failure, failure.Issues)
	}
	path := filepath.Join("fixtures", "golden", "hunter-default-reference-v1.baseline.json")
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

// With the real catalog, every upstream APL runs the converted export to the same result
// as its reference job once the export's own gear, talents and hunter options are laid over it
// (the p1 ring carries a random suffix and its main-hand an enchant that an export cannot).
func TestRealHunterExportMatchesEachReferenceJob(t *testing.T) {
	cache := os.Getenv("NEEDSIM_ENGINE_CACHE")
	if cache == "" {
		t.Skip("set NEEDSIM_ENGINE_CACHE to run the pinned native Hunter parity check")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	runner, failure := New(ctx, Config{CacheDir: cache})
	if failure != nil {
		t.Fatal(failure)
	}
	for _, apl := range hunterRotations {
		job, failure := runner.ConvertExport(hunterExportRequest(t), hunterSettings(apl))
		if failure != nil {
			t.Fatalf("%s: %v %+v", apl, failure, failure.Issues)
		}
		var reference Job
		_ = json.Unmarshal([]byte(fixtures.Hunter(apl)), &reference)
		var input map[string]any
		_ = json.Unmarshal(reference.Input, &input)
		player := input["raid"].(map[string]any)["parties"].([]any)[0].(map[string]any)["players"].([]any)[0].(map[string]any)
		// Gear, talents and hunter options belong to the export; the reference keeps the rest
		// (APL, consumables, race, professions, start, reaction time).
		converted := nativePlayerFields(t, job.Input)
		for _, field := range []string{"equipment", "talentsString", "hunter", "weaponSkills"} {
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

// A real ring is compared in both finger slots through the whole path, and a pet and
// better ammunition change the result.
func TestRealHunterRingComparisonRunsAndPetChangesTheResult(t *testing.T) {
	cache := os.Getenv("NEEDSIM_ENGINE_CACHE")
	if cache == "" {
		t.Skip("set NEEDSIM_ENGINE_CACHE to simulate a Hunter comparison")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	runner, failure := New(ctx, Config{CacheDir: cache})
	if failure != nil {
		t.Fatal(failure)
	}
	comparison, failure := runner.ComparisonFromExport(hunterExportRequest(t), hunterSettings("default"))
	if failure != nil {
		t.Fatalf("%v %+v", failure, failure.Issues)
	}
	result, failure := runner.ComparePlacements(ctx, comparison)
	if failure != nil {
		t.Fatalf("%+v", failure)
	}
	if len(result.Variants) == 0 || result.Baseline.DPS <= 0 {
		t.Fatalf("no ring placements: %+v", result.Variants)
	}
	for _, variant := range result.Variants {
		t.Logf("ring in %s: %.1f vs baseline %.1f (%s)", variant.Placement, variant.Result.DPS, result.Baseline.DPS, variant.Difference.Outcome)
	}
	withPet := hunterExportRequest(t)
	family := "Cat"
	withPet.Character.Hunter.PetFamily = &family
	job, failure := runner.ConvertExport(withPet, hunterSettings("default"))
	if failure != nil {
		t.Fatalf("%+v", failure)
	}
	petResult, failure := runner.Run(ctx, job)
	if failure != nil {
		t.Fatal(failure)
	}
	if petResult.DPS == result.Baseline.DPS {
		t.Fatalf("a pet changed nothing (%.3f both ways): check the option names", petResult.DPS)
	}
	t.Logf("no pet %.3f, with a Cat %.3f", result.Baseline.DPS, petResult.DPS)
}

// A dropped bow, gun or crossbow goes to the ranged slot; the class, the skill and the ammunition
// are what limit it.
func TestRangedCandidatesGoToTheRangedSlotAndAreChecked(t *testing.T) {
	add := func(w *Runner, id int, rangedType string) {
		w.catalog.items[id] = catalogItem{ID: id, Name: "Test " + rangedType, Type: "ItemTypeRanged", RangedType: rangedType, HasScaling: true}
	}
	for name, tt := range map[string]struct {
		rangedType string
		location   string
		failure    string
		ammoNote   bool
	}{
		"the same type as the worn bow":    {"RangedWeaponTypeBow", "INVTYPE_RANGED", "", false},
		"a gun in place of the bow":        {"RangedWeaponTypeGun", "INVTYPE_RANGEDRIGHT", "", true},
		"a crossbow in place of the bow":   {"RangedWeaponTypeCrossbow", "INVTYPE_RANGEDRIGHT", "", false}, // both take arrows
		"a thrown weapon (not a Hunter's)": {"RangedWeaponTypeThrown", "INVTYPE_THROWN", "invalid_candidate", false},
		"a wand (not a Hunter's)":          {"RangedWeaponTypeWand", "INVTYPE_RANGEDRIGHT", "invalid_candidate", false},
	} {
		runner, request := hunterRunner(t)
		add(runner, 900080, tt.rangedType)
		request.Candidate = protocol.Candidate{Item: protocol.Item{ID: 900080, Link: "item:900080:0:0:0:0:0:0:0:60"}, EquipLocation: tt.location}
		comparison, failure := runner.ComparisonFromExport(request, hunterSettings("default"))
		if tt.failure != "" {
			if failure == nil || failure.Code != tt.failure {
				t.Fatalf("%s: expected %s, got %+v", name, tt.failure, failure)
			}
			continue
		}
		if failure != nil {
			t.Fatalf("%s: %v %+v", name, failure, failure.Issues)
		}
		prepared, failure := runner.preparePlacements(comparison)
		if failure != nil || len(prepared.variants) != 1 || prepared.variants[0].placement != "ranged" {
			t.Fatalf("%s: %+v %v", name, prepared, failure)
		}
		labelled := false
		for _, note := range prepared.variants[0].notes {
			labelled = labelled || note.Status == AmmoUnverified
		}
		if labelled != tt.ammoNote {
			t.Fatalf("%s: ammunition note %v, want %v", name, labelled, tt.ammoNote)
		}
		if ids := nativeItemIDs(t, prepared.variants[0].job.native); ids[rangedIndex] != 900080 {
			t.Fatalf("%s: the ranged slot holds %d", name, ids[rangedIndex])
		}
	}
	// A class-usable ranged weapon whose skill was not reported defaults to 300.
	runner, request := hunterRunner(t)
	add(runner, 900081, "RangedWeaponTypeGun")
	kept := request.Character.WeaponSkills[:0]
	for _, skill := range request.Character.WeaponSkills {
		if skill.ID != 46 {
			kept = append(kept, skill)
		}
	}
	request.Character.WeaponSkills = kept
	request.Candidate = protocol.Candidate{Item: protocol.Item{ID: 900081, Link: "item:900081:0:0:0:0:0:0:0:60"}, EquipLocation: "INVTYPE_RANGEDRIGHT"}
	if _, failure := runner.ComparisonFromExport(request, hunterSettings("default")); failure != nil {
		t.Fatalf("a gun without an exported Guns skill should default to 300: %+v", failure)
	}
}

// Real ranged weapons from the pinned database, through the whole path and the engine.
func TestRealRangedCandidatesRunInTheRangedSlot(t *testing.T) {
	cache := os.Getenv("NEEDSIM_ENGINE_CACHE")
	if cache == "" {
		t.Skip("set NEEDSIM_ENGINE_CACHE to simulate ranged weapon comparisons")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	runner, failure := New(ctx, Config{CacheDir: cache})
	if failure != nil {
		t.Fatal(failure)
	}
	for _, tt := range []struct {
		id       int
		location string
		ammoNote bool
	}{
		{15809, "INVTYPE_RANGEDRIGHT", false}, // Heavy Crossbow, like the worn crossbow
		{2506, "INVTYPE_RANGED", false},       // Hornwood Recurve Bow: bows take arrows like crossbows
		{2509, "INVTYPE_RANGEDRIGHT", true},   // Ornate Blunderbuss
	} {
		request := hunterExportRequest(t)
		request.Candidate = protocol.Candidate{Item: protocol.Item{ID: tt.id, Link: "item:" + itoa(tt.id) + ":0:0:0:0:0:0:0:60"}, EquipLocation: tt.location}
		comparison, failure := runner.ComparisonFromExport(request, hunterSettings("default"))
		if failure != nil {
			t.Fatalf("%d: %v %+v", tt.id, failure, failure.Issues)
		}
		result, failure := runner.ComparePlacements(ctx, comparison)
		if failure != nil {
			t.Fatalf("%d: %+v", tt.id, failure)
		}
		if len(result.Variants) != 1 || result.Variants[0].Placement != "ranged" || result.Variants[0].Result.DPS <= 0 || len(result.Variants[0].Result.Abilities) == 0 {
			t.Fatalf("%d: %+v", tt.id, result.Variants)
		}
		labelled := false
		for _, note := range result.Variants[0].EffectNotes {
			labelled = labelled || note.Status == AmmoUnverified
		}
		if labelled != tt.ammoNote {
			t.Fatalf("%d: ammunition note %v, want %v", tt.id, labelled, tt.ammoNote)
		}
		t.Logf("%s: %.1f vs baseline %.1f (%s)", result.Candidate.Name, result.Variants[0].Result.DPS, result.Baseline.DPS, result.Variants[0].Difference.Outcome)
	}
}

// What a Hunter's run takes for granted is said with every result, not left silent.
func TestHunterAssumptionsAreShownWithTheResult(t *testing.T) {
	runner, request := hunterRunner(t)
	shot, family := 2516, "Cat"
	request.Character.Hunter.AmmoItemID, request.Character.Hunter.PetFamily = &shot, &family
	runner.catalog.items[900090] = catalogItem{ID: 900090, Name: "Test Ring", Type: "ItemTypeFinger", HasScaling: true}
	request.Candidate = protocol.Candidate{Item: protocol.Item{ID: 900090, Link: "item:900090:0:0:0:0:0:0:0:60"}, EquipLocation: "INVTYPE_FINGER"}
	comparison, failure := runner.ComparisonFromExport(request, hunterSettings("default"))
	if failure != nil {
		t.Fatalf("shot must be accepted: %v %+v", failure, failure.Issues)
	}
	text := strings.Join(comparison.Assumptions, "\n")
	if !strings.Contains(text, "item 2516") || !strings.Contains(text, "Thorium Headed Arrow") || !strings.Contains(text, "out for the whole fight") {
		t.Fatalf("the shot and the pet must both be said: %q", text)
	}
	// Arrows and no pet leave nothing to say.
	runner, request = hunterRunner(t)
	runner.catalog.items[900090] = catalogItem{ID: 900090, Name: "Test Ring", Type: "ItemTypeFinger", HasScaling: true}
	request.Candidate = protocol.Candidate{Item: protocol.Item{ID: 900090, Link: "item:900090:0:0:0:0:0:0:0:60"}, EquipLocation: "INVTYPE_FINGER"}
	if comparison, failure := runner.ComparisonFromExport(request, hunterSettings("default")); failure != nil || len(withoutStatus(comparison.Assumptions)) != 0 {
		t.Fatalf("nothing to assume: %+v %+v", comparison, failure)
	}
}

// A gun's shot is simulated as an arrow, as the engine gives guns arrow damage; the person can pick the
// equivalent tier, and the result says which.
func TestRealShotIsSimulatedAsAnArrowAndCanBeChosen(t *testing.T) {
	cache := os.Getenv("NEEDSIM_ENGINE_CACHE")
	if cache == "" {
		t.Skip("set NEEDSIM_ENGINE_CACHE to run the shot check")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	runner, failure := New(ctx, Config{CacheDir: cache})
	if failure != nil {
		t.Fatal(failure)
	}
	run := func(shot bool, ammo string) *PlacementResult {
		request := hunterExportRequest(t)
		request.Candidate = protocol.Candidate{Item: protocol.Item{ID: 19325, Link: "item:19325:0:0:0:0:0:0:0:60"}, EquipLocation: "INVTYPE_FINGER"}
		if shot {
			id := 2516
			request.Character.Hunter.AmmoItemID = &id
		}
		settings := hunterSettings("default")
		if ammo != "" {
			settings.Options = &RunOptions{Ammo: ammo}
		}
		comparison, failure := runner.ComparisonFromExport(request, settings)
		if failure != nil {
			t.Fatalf("%v %+v", failure, failure.Issues)
		}
		result, failure := runner.ComparePlacements(ctx, comparison)
		if failure != nil {
			t.Fatal(failure)
		}
		return result
	}
	arrows, shot, rough := run(false, ""), run(true, ""), run(true, "RoughArrow")
	if shot.Baseline.DPS != arrows.Baseline.DPS {
		t.Fatalf("shot is the engine's usual arrow, so %.3f should equal %.3f", shot.Baseline.DPS, arrows.Baseline.DPS)
	}
	arrowsSaid, shotSaid, roughSaid := withoutStatus(arrows.Assumptions), withoutStatus(shot.Assumptions), withoutStatus(rough.Assumptions)
	if rough.Baseline.DPS >= shot.Baseline.DPS || len(arrowsSaid) != 0 || len(shotSaid) != 1 || len(roughSaid) != 1 ||
		!strings.Contains(shotSaid[0], "Thorium Headed Arrow") || !strings.Contains(roughSaid[0], "Rough Arrow") {
		t.Fatalf("arrows %.1f %v; shot %.1f %v; chosen Rough Arrow %.1f %v", arrows.Baseline.DPS, arrows.Assumptions, shot.Baseline.DPS, shot.Assumptions, rough.Baseline.DPS, rough.Assumptions)
	}
	t.Logf("arrows %.1f; shot as the usual arrow %.1f; shot set to Rough Arrow %.1f", arrows.Baseline.DPS, shot.Baseline.DPS, rough.Baseline.DPS)
}

// What Beast Training taught the pet goes to the engine; an untrained or unreported pet stays untrained and says so.
func TestPetTrainingIsConvertedAndSaidInTheResult(t *testing.T) {
	cat := "Cat"
	yes, no := true, false
	three, zero, passive, unknown := 3, 0, 1263100, 77
	for name, tt := range map[string]struct {
		training *protocol.PetTraining
		want     map[string]any
		refused  bool
		said     string
	}{
		"not reported":       {nil, map[string]any{"petType": "Cat"}, false, "untrained"},
		"trained":            {&protocol.PetTraining{CobraReflexes: &yes, PetAggression: &three, AttackSpeedSpellID: &passive}, map[string]any{"cobraReflexes": true, "petAttackSpeed": "FasterAttackII"}, false, "Pet Aggression rank 3 is not simulated"},
		"taught nothing":     {&protocol.PetTraining{CobraReflexes: &no, PetAggression: &zero, AttackSpeedSpellID: &zero}, map[string]any{"cobraReflexes": false}, false, "no attack-speed passive"},
		"an unknown passive": {&protocol.PetTraining{CobraReflexes: &no, PetAggression: &zero, AttackSpeedSpellID: &unknown}, nil, true, ""},
	} {
		request := hunterExportRequest(t)
		request.Character.Hunter.PetFamily = &cat
		request.Character.Hunter.PetTraining = tt.training
		options, failure := hunterClassOptions(request.Character)
		if tt.refused {
			if failure == nil || failure.Issues[0].Path != "character.hunter.pet_training.attack_speed_spell_id" {
				t.Fatalf("%s: %+v", name, failure)
			}
			continue
		}
		if failure != nil {
			t.Fatalf("%s: %+v", name, failure)
		}
		for key, want := range tt.want {
			if options[key] != want {
				t.Fatalf("%s: %s = %v, want %v", name, key, options[key], want)
			}
		}
		if _, present := options["petAggression"]; present {
			t.Fatalf("%s: the engine has no Pet Aggression option since 2990867", name)
		}
		if _, present := options["petAttackSpeed"]; tt.training != nil && *tt.training.AttackSpeedSpellID == 0 && present {
			t.Fatalf("%s: no passive must send no attack speed", name)
		}
		said := strings.Join(hunterAssumptions(request.Character, nil, nil), " ")
		if !strings.Contains(said, tt.said) {
			t.Fatalf("%s: assumptions %q lack %q", name, said, tt.said)
		}
	}
	// A pet-less Hunter ignores any training.
	request := hunterExportRequest(t)
	request.Character.Hunter.PetTraining = &protocol.PetTraining{CobraReflexes: &yes, PetAggression: &three, AttackSpeedSpellID: &zero}
	options, _ := hunterClassOptions(request.Character)
	if _, present := options["cobraReflexes"]; present || options["petType"] != "PetNone" {
		t.Fatalf("no pet, no training: %+v", options)
	}
}

// Trained pets deal different damage in the engine.
func TestRealPetTrainingChangesTheSimulation(t *testing.T) {
	cache := os.Getenv("NEEDSIM_ENGINE_CACHE")
	if cache == "" {
		t.Skip("set NEEDSIM_ENGINE_CACHE to run pet training through the engine")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	runner, failure := New(ctx, Config{CacheDir: cache})
	if failure != nil {
		t.Fatal(failure)
	}
	yes, five, passive := true, 5, 1263100
	run := func(training *protocol.PetTraining) float64 {
		request := hunterExportRequest(t)
		family := "Raptor"
		request.Character.Hunter.PetFamily = &family
		request.Character.Hunter.PetTraining = training
		job, failure := runner.ConvertExport(request, hunterSettings("default"))
		if failure != nil {
			t.Fatalf("%v %+v", failure, failure.Issues)
		}
		result, failure := runner.Run(ctx, job)
		if failure != nil {
			t.Fatal(failure)
		}
		return result.DPS
	}
	untrained := run(nil)
	trained := run(&protocol.PetTraining{CobraReflexes: &yes, PetAggression: &five, AttackSpeedSpellID: &passive})
	if trained == untrained {
		t.Fatalf("training changed nothing (%.3f both ways): check the option names", trained)
	}
	t.Logf("untrained Raptor %.1f DPS; Cobra Reflexes and Faster Attack II %.1f", untrained, trained)
}

// withoutStatus drops the upstream-status line every verified spec's result carries, leaving what is particular to the character.
func withoutStatus(assumptions []string) []string {
	var kept []string
	for _, line := range assumptions {
		if !strings.HasPrefix(line, "WoWSims Forever marks this spec") {
			kept = append(kept, line)
		}
	}
	return kept
}
