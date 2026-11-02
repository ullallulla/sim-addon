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
	"testing"
	"time"

	"needsim/protocol"
	"needsim/worker/fixtures"
)

func rogueExportRequest(t *testing.T) *protocol.Request {
	t.Helper()
	data, err := os.ReadFile("../fixtures/rogue-export.v1.json")
	if err != nil {
		t.Fatal(err)
	}
	request, failure := protocol.ReadRequest(bytes.NewReader(data))
	if failure != nil {
		t.Fatal(failure)
	}
	return request
}

func TestRogueReferenceFixtureProvenanceAndShape(t *testing.T) {
	provenance := readProvenance(t, "rogue.v1.provenance.json")
	digest := sha256.Sum256([]byte(fixtures.Rogue()))
	if provenance.FixtureSHA256 != hex.EncodeToString(digest[:]) {
		t.Fatal("the Rogue fixture changed without its provenance")
	}
	var job Job
	if err := json.Unmarshal([]byte(fixtures.Rogue()), &job); err != nil {
		t.Fatal(err)
	}
	validated, failure := validateJob(&job)
	if failure != nil {
		t.Fatalf("the Rogue reference job is not a valid native job: %+v", failure)
	}
	spec, ok := specForNativePlayer("ClassRogue", nativePlayerFields(t, validated.native), "005323101012-32030320201515231", pinnedRevision(t))
	if !ok || spec.Class != "ROGUE" {
		t.Fatalf("the Rogue reference job was not recognized as a verified Rogue: %+v", spec)
	}
}

func nativePlayerFields(t *testing.T, native []byte) map[string]json.RawMessage {
	t.Helper()
	var raw struct {
		Raid struct {
			Parties []struct {
				Players []map[string]json.RawMessage `json:"players"`
			} `json:"parties"`
		} `json:"raid"`
	}
	if err := json.Unmarshal(native, &raw); err != nil {
		t.Fatal(err)
	}
	return raw.Raid.Parties[0].Players[0]
}

// The fixture was built from these exact upstream files; a changed copy must be noticed.
func TestRogueReferenceSourcesMatchThePinnedSource(t *testing.T) {
	cache := os.Getenv("NEEDSIM_ENGINE_CACHE")
	if cache == "" {
		t.Skip("set NEEDSIM_ENGINE_CACHE to check the Rogue fixture sources")
	}
	runner, failure := New(context.Background(), Config{CacheDir: cache})
	if failure != nil {
		t.Fatal(failure)
	}
	provenance := readProvenance(t, "rogue.v1.provenance.json")
	if provenance.Revision != runner.manifest.Revision {
		t.Fatal("Rogue fixture was built for another engine revision")
	}
	for path, want := range provenance.SourceFiles {
		data, err := os.ReadFile(filepath.Join(runner.manifest.SourcePath, filepath.FromSlash(path)))
		if err != nil {
			t.Fatal(err)
		}
		digest := sha256.Sum256(data)
		if hex.EncodeToString(digest[:]) != want {
			t.Fatalf("%s changed since the Rogue fixture was built", path)
		}
	}
}

// Upstream records its own DPS for this exact setup in sim/rogue/TestRogue.results
// (Orc, p1_muti, NoBuffs, ShortSingleTarget, 20 iterations, seed 101). The
// reference job, stripped of consumables, must reproduce those lines for each of the
// upstream talent sets: one APL serves all three trees.
func TestRogueReferenceReproducesUpstreamRecordedDPS(t *testing.T) {
	cache := os.Getenv("NEEDSIM_ENGINE_CACHE")
	if cache == "" {
		t.Skip("set NEEDSIM_ENGINE_CACHE to compare with upstream's recorded Rogue results")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	runner, failure := New(ctx, Config{CacheDir: cache})
	if failure != nil {
		t.Fatal(failure)
	}
	for _, tt := range []struct {
		name, talents string
		dps           float64
	}{
		{"combat (DefaultTalents)", "005323101012-32030320201515231", 267.40712},
		{"assassination (Asn Muti)", "00532310151501031-302303202014", 192.20553},
		{"subtlety (Subtlety BS)", "0053031-3203-4320203300013211051", 264.8065},
	} {
		var job Job
		if err := json.Unmarshal([]byte(fixtures.Rogue()), &job); err != nil {
			t.Fatal(err)
		}
		var input map[string]any
		_ = json.Unmarshal(job.Input, &input)
		player := input["raid"].(map[string]any)["parties"].([]any)[0].(map[string]any)["players"].([]any)[0].(map[string]any)
		delete(player, "consumables")
		player["talentsString"] = tt.talents
		input["simOptions"].(map[string]any)["iterations"] = 20
		job.Input, _ = json.Marshal(input)
		result, failure := runner.Run(ctx, &job)
		if failure != nil {
			t.Fatalf("%s: %+v", tt.name, failure)
		}
		if math.Abs(result.DPS-tt.dps) > 0.00001 {
			t.Fatalf("%s: DPS %.5f, upstream recorded %.5f", tt.name, result.DPS, tt.dps)
		}
	}
}

// rogueRunner is a runner whose fake catalog describes the Rogue export's gear.
func rogueRunner(t *testing.T) (*Runner, *protocol.Request) {
	t.Helper()
	runner := helperRunner(t)
	runner.catalogOnce.Do(func() {})
	runner.catalog = &itemCatalog{items: map[int]catalogItem{}, enchants: map[int][]catalogEnchant{}}
	request := rogueExportRequest(t)
	for index, slot := range exportSlots {
		entry := request.Character.Equipment[slot]
		if entry.Status != "equipped" {
			continue
		}
		row := catalogItem{ID: entry.Item.ID, Type: "ItemType" + exportTypes[index], HasScaling: true, ArmorType: "ArmorTypeLeather"}
		if slot == protocol.MainHand || slot == protocol.OffHand {
			row.HandType, row.WeaponType = "HandTypeOneHand", "WeaponTypeDagger"
		}
		if slot == protocol.Ranged {
			row.RangedType = "RangedWeaponTypeThrown"
		}
		runner.catalog.items[entry.Item.ID] = row
		if entry.Item.EnchantID != nil && *entry.Item.EnchantID != 0 {
			id := *entry.Item.EnchantID
			if runner.catalog.enchants[id] == nil {
				runner.catalog.enchants[id] = []catalogEnchant{{Types: map[string]bool{}, Supported: true}}
			}
			runner.catalog.enchants[id][0].Types[row.Type] = true
		}
	}
	return runner, request
}

var rogueSettings = ExportSettings{Rotation: "combat", Preset: "combat-reference-v1"}

func TestRogueExportConvertsToTheUpstreamTalentsAndRotation(t *testing.T) {
	runner, request := rogueRunner(t)
	job, failure := runner.ConvertExport(request, rogueSettings)
	if failure != nil {
		t.Fatalf("%v %+v", failure, failure.Issues)
	}
	var template Job
	_ = json.Unmarshal([]byte(fixtures.Rogue()), &template)
	reference, failure := validateJob(&template)
	if failure != nil {
		t.Fatal(failure)
	}
	got, want := nativePlayerFields(t, job.Input), nativePlayerFields(t, reference.native)
	var talents string
	_ = json.Unmarshal(got["talentsString"], &talents)
	if talents != "005323101012-32030320201515231" {
		t.Fatalf("talents %q differ from upstream's DefaultTalents", talents)
	}
	for _, field := range []string{"rotation", "consumables", "reactionTimeMs", "rogue"} {
		var a, b bytes.Buffer
		_ = json.Compact(&a, got[field])
		_ = json.Compact(&b, want[field])
		if a.String() != b.String() {
			t.Fatalf("%s differs from the pinned Rogue reference:\n%s\n%s", field, a.String(), b.String())
		}
	}
}

func TestRogueHasNoUnbuffedPresetBecausePoisonsAreConsumables(t *testing.T) {
	runner, request := rogueRunner(t)
	if _, failure := runner.ConvertExport(request, ExportSettings{Rotation: "combat", Preset: "unbuffed-v1"}); failure == nil || failure.Code != "unsupported_export_settings" {
		t.Fatalf("Rogue must not simulate without its poisons: %+v", failure)
	}
}

func TestRogueNeedsNoWarriorChoices(t *testing.T) {
	runner, request := rogueRunner(t)
	if request.Character.Warrior != nil {
		t.Fatal("a Rogue export carries no Warrior options")
	}
	if _, failure := runner.ConvertExport(request, rogueSettings); failure != nil {
		t.Fatalf("%v %+v", failure, failure.Issues)
	}
}

func TestRogueLoadoutRules(t *testing.T) {
	for name, change := range map[string]func(*protocol.Request, *Runner){
		"no off hand": func(r *protocol.Request, _ *Runner) {
			r.Character.Equipment[protocol.OffHand] = protocol.EquipmentEntry{Status: "empty"}
		},
		"two-handed main hand": func(_ *protocol.Request, w *Runner) {
			row := w.catalog.items[w.catalog.mainHandID(t)]
			row.HandType = "HandTypeTwoHand"
			w.catalog.items[row.ID] = row
		},
		"a weapon type rogues cannot wield": func(_ *protocol.Request, w *Runner) {
			row := w.catalog.items[w.catalog.mainHandID(t)]
			row.WeaponType = "WeaponTypeStaff"
			w.catalog.items[row.ID] = row
		},
		"plate armor": func(_ *protocol.Request, w *Runner) {
			row := w.catalog.items[22005]
			row.ArmorType = "ArmorTypePlate"
			w.catalog.items[22005] = row
		},
	} {
		runner, request := rogueRunner(t)
		change(request, runner)
		if _, failure := runner.ConvertExport(request, rogueSettings); failure == nil {
			t.Fatalf("%s was accepted", name)
		}
	}
}

func (c *itemCatalog) mainHandID(t *testing.T) int {
	t.Helper()
	for _, row := range c.items {
		if row.Type == "ItemTypeWeapon" {
			return row.ID
		}
	}
	t.Fatal("no weapon in the fake catalog")
	return 0
}

// Rogue exports are locked like Warrior's: a changed conversion must be deliberate.
func TestRogueExportNativeInputIsUnchanged(t *testing.T) {
	runner, request := rogueRunner(t)
	job, failure := runner.ConvertExport(request, rogueSettings)
	if failure != nil {
		t.Fatalf("%v %+v", failure, failure.Issues)
	}
	path := filepath.Join("fixtures", "golden", "rogue-combat-reference-v1.baseline.json")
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

// Converting the Rogue export (the real catalog, the real item database) must give
// the engine the same configuration as the upstream-derived reference job: same
// DPS and standard deviation at the same seed.
func TestRealRogueExportMatchesTheReferenceJob(t *testing.T) {
	cache := os.Getenv("NEEDSIM_ENGINE_CACHE")
	if cache == "" {
		t.Skip("set NEEDSIM_ENGINE_CACHE to run the pinned native Rogue parity check")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	runner, failure := New(ctx, Config{CacheDir: cache})
	if failure != nil {
		t.Fatal(failure)
	}
	job, failure := runner.ConvertExport(rogueExportRequest(t), rogueSettings)
	if failure != nil {
		t.Fatalf("%v %+v", failure, failure.Issues)
	}
	var reference Job
	_ = json.Unmarshal([]byte(fixtures.Rogue()), &reference)
	want, failure := runner.Run(ctx, &reference)
	if failure != nil {
		t.Fatal(failure)
	}
	got, failure := runner.Run(ctx, job)
	if failure != nil {
		t.Fatal(failure)
	}
	if got.DPS != want.DPS || got.DPSStdev != want.DPSStdev || got.DPS <= 0 {
		t.Fatalf("Rogue parity failed: converted %+v, reference %+v", got, want)
	}
	t.Logf("Rogue parity: %d iterations, DPS %.3f, stdev %.3f", got.Iterations, got.DPS, got.DPSStdev)
}
