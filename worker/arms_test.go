package worker

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"needsim/protocol"
	"needsim/worker/fixtures"
)

type fixtureProvenance struct {
	FixtureSHA256 string            `json:"fixture_sha256"`
	Revision      string            `json:"engine_revision"`
	SourceFiles   map[string]string `json:"source_files"`
}

func readProvenance(t *testing.T, name string) fixtureProvenance {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("fixtures", name))
	if err != nil {
		t.Fatal(err)
	}
	var provenance fixtureProvenance
	if err := json.Unmarshal(data, &provenance); err != nil {
		t.Fatal(err)
	}
	return provenance
}

func TestArmsReferenceFixtureProvenanceAndShape(t *testing.T) {
	provenance := readProvenance(t, "warrior-arms.v1.provenance.json")
	digest := sha256.Sum256([]byte(fixtures.WarriorArms()))
	if provenance.FixtureSHA256 != hex.EncodeToString(digest[:]) {
		t.Fatal("the Arms fixture changed without its provenance")
	}
	var job Job
	if err := json.Unmarshal([]byte(fixtures.WarriorArms()), &job); err != nil {
		t.Fatal(err)
	}
	validated, failure := validateJob(&job)
	if failure != nil {
		t.Fatalf("the Arms reference job is not a valid native job: %+v", failure)
	}
	var native struct {
		Raid struct {
			Parties []struct {
				Players []struct {
					TalentsString string `json:"talentsString"`
					Equipment     struct {
						Items []map[string]any `json:"items"`
					} `json:"equipment"`
				} `json:"players"`
			} `json:"parties"`
		} `json:"raid"`
	}
	if err := json.Unmarshal(validated.native, &native); err != nil {
		t.Fatal(err)
	}
	player := native.Raid.Parties[0].Players[0]
	if player.TalentsString != "30325213132515201-0505-2" || len(player.Equipment.Items) != 17 || len(player.Equipment.Items[offHandIndex]) != 0 || player.Equipment.Items[mainHandIndex]["id"] != float64(12784) {
		t.Fatalf("the Arms reference is not a two-hander with an empty off hand: %+v", player)
	}
}

// The fixture was built from these exact upstream files; a changed copy must be noticed.
func TestArmsReferenceSourcesMatchThePinnedSource(t *testing.T) {
	cache := os.Getenv("NEEDSIM_ENGINE_CACHE")
	if cache == "" {
		t.Skip("set NEEDSIM_ENGINE_CACHE to check the Arms fixture sources")
	}
	runner, failure := New(context.Background(), Config{CacheDir: cache})
	if failure != nil {
		t.Fatal(failure)
	}
	provenance := readProvenance(t, "warrior-arms.v1.provenance.json")
	if provenance.Revision != runner.manifest.Revision {
		t.Fatal("Arms fixture was built for another engine revision")
	}
	for path, want := range provenance.SourceFiles {
		data, err := os.ReadFile(filepath.Join(runner.manifest.SourcePath, filepath.FromSlash(path)))
		if err != nil {
			t.Fatal(err)
		}
		digest := sha256.Sum256(data)
		if hex.EncodeToString(digest[:]) != want {
			t.Fatalf("%s changed since the Arms fixture was built", path)
		}
	}
}

func armsExportRequest(t *testing.T) *protocol.Request {
	t.Helper()
	data, err := os.ReadFile("../fixtures/warrior-arms-export.v1.json")
	if err != nil {
		t.Fatal(err)
	}
	request, failure := protocol.ReadRequest(bytes.NewReader(data))
	if failure != nil {
		t.Fatal(failure)
	}
	return request
}

// armsRunner is a runner whose fake catalog describes the Arms export's gear.
func armsRunner(t *testing.T) (*Runner, *protocol.Request) {
	t.Helper()
	runner := helperRunner(t)
	runner.catalogOnce.Do(func() {})
	runner.catalog = &itemCatalog{items: map[int]catalogItem{}, enchants: map[int][]catalogEnchant{}}
	request := armsExportRequest(t)
	for index, slot := range exportSlots {
		entry := request.Character.Equipment[slot]
		if entry.Status != "equipped" {
			continue
		}
		row := catalogItem{ID: entry.Item.ID, Type: "ItemType" + exportTypes[index], HasScaling: true}
		if slot == protocol.MainHand {
			row.HandType, row.WeaponType = "HandTypeTwoHand", "WeaponTypeAxe"
		}
		if slot == protocol.Ranged {
			row.RangedType = "RangedWeaponTypeBow"
		}
		runner.catalog.items[entry.Item.ID] = row
	}
	runner.catalog.items[1194] = catalogItem{ID: 1194, Name: "Bastard Sword", Type: "ItemTypeWeapon", HandType: "HandTypeTwoHand", WeaponType: "WeaponTypeSword", HasScaling: true}
	return runner, request
}

var armsSettings = ExportSettings{Rotation: "arms", Preset: "unbuffed-v1"}

func TestArmsExportConvertsToTheUpstreamTalentsAndRotation(t *testing.T) {
	runner, request := armsRunner(t)
	job, failure := runner.ConvertExport(request, armsSettings)
	if failure != nil {
		t.Fatalf("%+v", failure)
	}
	var native struct {
		Raid struct {
			Parties []struct {
				Players []struct {
					TalentsString string          `json:"talentsString"`
					Rotation      json.RawMessage `json:"rotation"`
				} `json:"players"`
			} `json:"parties"`
		} `json:"raid"`
	}
	if err := json.Unmarshal(job.Input, &native); err != nil {
		t.Fatal(err)
	}
	player := native.Raid.Parties[0].Players[0]
	if player.TalentsString != "30325213132515201-0505-2" {
		t.Fatalf("talents %q differ from upstream's DefaultArmsTalents", player.TalentsString)
	}
	var template Job
	_ = json.Unmarshal([]byte(fixtures.WarriorArms()), &template)
	// Both sides are compared after the schema normalizes them.
	validated, failure := validateJob(&template)
	if failure != nil {
		t.Fatal(failure)
	}
	var reference map[string]any
	_ = json.Unmarshal(validated.native, &reference)
	want, _ := json.Marshal(nativePlayer(map[string]any{"input": reference})["rotation"])
	var compact, expected bytes.Buffer
	_ = json.Compact(&compact, player.Rotation)
	_ = json.Compact(&expected, want)
	if compact.String() != expected.String() {
		t.Fatal("the Arms rotation is not the pinned arms.apl.json")
	}
}

func TestArmsLoadoutRules(t *testing.T) {
	for name, change := range map[string]func(*protocol.Request, *Runner){
		"off hand equipped": func(r *protocol.Request, w *Runner) {
			r.Character.Equipment[protocol.OffHand] = r.Character.Equipment[protocol.MainHand]
		},
		"one-handed main hand": func(_ *protocol.Request, w *Runner) {
			row := w.catalog.items[12784]
			row.HandType = "HandTypeOneHand"
			w.catalog.items[12784] = row
		},
		"two-hand skill not reported": func(r *protocol.Request, _ *Runner) {
			kept := r.Character.WeaponSkills[:0]
			for _, skill := range r.Character.WeaponSkills {
				if skill.ID != 172 {
					kept = append(kept, skill)
				}
			}
			r.Character.WeaponSkills = kept
		},
		"class cannot wield it in two hands": func(_ *protocol.Request, w *Runner) {
			row := w.catalog.items[12784]
			row.WeaponType = "WeaponTypeWand"
			w.catalog.items[12784] = row
		},
	} {
		runner, request := armsRunner(t)
		change(request, runner)
		if _, failure := runner.ConvertExport(request, armsSettings); failure == nil {
			t.Fatalf("%s was accepted", name)
		}
	}
}

func TestArmsComparesTwoHandersInTheMainHandOnly(t *testing.T) {
	runner, request := armsRunner(t)
	comparison, failure := runner.ComparisonFromExport(request, armsSettings)
	if failure != nil {
		t.Fatalf("%+v", failure)
	}
	prepared, failure := runner.preparePlacements(comparison)
	if failure != nil || len(prepared.variants) != 1 || prepared.variants[0].placement != "main_hand" ||
		len(prepared.variants[0].replaces) != 1 || prepared.variants[0].replaces[0].ItemID != 12784 {
		t.Fatalf("a two-hander replaces the main hand only: %+v %v", prepared, failure)
	}
	ids := nativeItemIDs(t, prepared.variants[0].job.native)
	if ids[mainHandIndex] != 1194 || ids[offHandIndex] != 0 {
		t.Fatalf("variant weapons %v: the off hand must stay empty", ids[mainHandIndex:offHandIndex+1])
	}
	// A one-hander is for dual-wield builds, and a two-hander is for Arms builds.
	runner.catalog.items[900050] = catalogItem{ID: 900050, Type: "ItemTypeWeapon", HandType: "HandTypeOneHand", WeaponType: "WeaponTypeSword", HasScaling: true}
	request.Candidate = protocol.Candidate{Item: protocol.Item{ID: 900050, Link: "item:900050:0:0:0:0:0:0:0:60"}, EquipLocation: "INVTYPE_WEAPON"}
	if _, failure := runner.ComparisonFromExport(request, armsSettings); failure == nil || failure.Code != "unsupported_candidate" {
		t.Fatalf("a one-hander on an Arms build must be refused: %+v", failure)
	}
	furyRunner, furyRequest := importRunner(t)
	furyRunner.catalog.items[1194] = catalogItem{ID: 1194, Type: "ItemTypeWeapon", HandType: "HandTypeTwoHand", WeaponType: "WeaponTypeSword", HasScaling: true}
	furyRequest.Candidate = protocol.Candidate{Item: protocol.Item{ID: 1194, Link: "item:1194:0:0:0:0:0:0:0:60"}, EquipLocation: "INVTYPE_2HWEAPON"}
	if _, failure := furyRunner.ComparisonFromExport(furyRequest, furySettings); failure == nil || failure.Code != "unsupported_candidate" || !strings.Contains(failure.Message, "Arms") {
		t.Fatalf("a two-hander on a Fury build must be refused, pointing at Arms: %+v", failure)
	}
}

func TestTheTalentStringDecidesBetweenArmsAndFury(t *testing.T) {
	for _, tt := range []struct {
		name, talents string
		want          string
	}{
		{"arms", "30325213132515201-0505-2", "arms"},
		{"fury", "30305213002-15053105102210501", "fury"},
		{"neither", "5-5", ""},
		{"empty", "", ""},
	} {
		spec, ok := specForNativePlayer("ClassWarrior", map[string]json.RawMessage{"dpsWarrior": nil}, tt.talents, pinnedRevision(t))
		if (tt.want == "") == ok || (ok && spec.Name != tt.want) {
			t.Errorf("%s: %q %v", tt.name, spec.Name, ok)
		}
	}
}

func pinnedRevision(t *testing.T) string {
	t.Helper()
	return helperRunner(t).manifest.Revision
}

// Arms reference exports are locked like Fury's: a changed conversion must be deliberate.
func TestArmsExportNativeInputIsUnchanged(t *testing.T) {
	for _, preset := range []string{"unbuffed-v1", "arms-reference-v1"} {
		runner, request := armsRunner(t)
		settings := ExportSettings{Rotation: "arms", Preset: preset}
		job, failure := runner.ConvertExport(request, settings)
		if failure != nil {
			t.Fatal(failure)
		}
		comparison, failure := runner.ComparisonFromExport(request, settings)
		if failure != nil {
			t.Fatal(failure)
		}
		prepared, failure := runner.preparePlacements(comparison)
		if failure != nil {
			t.Fatal(failure)
		}
		for name, native := range map[string][]byte{"baseline": job.Input, "two-hand-candidate": prepared.variants[0].job.native} {
			path := filepath.Join("fixtures", "golden", "arms-"+preset+"."+name+".json")
			if os.Getenv("UPDATE_GOLDEN") != "" {
				if err := os.WriteFile(path, native, 0644); err != nil {
					t.Fatal(err)
				}
				continue
			}
			want, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(want, native) {
				t.Fatalf("%s changed; rerun with UPDATE_GOLDEN=1 and review the diff (%v)", path, err)
			}
		}
	}
}

func expectedArmsExportJob(t *testing.T) *validatedJob {
	t.Helper()
	data, err := os.ReadFile("fixtures/warrior-arms-export-baseline.v1.json")
	if err != nil {
		t.Fatal(err)
	}
	job, failure := ReadJob(bytes.NewReader(data))
	if failure != nil {
		t.Fatal(failure)
	}
	validated, failure := validateJob(job)
	if failure != nil {
		t.Fatal(failure)
	}
	return validated
}

// Converting the Arms export must give the engine exactly the configuration
// saved independently from upstream's files: same results at the same seed.
func TestRealArmsExportMatchesTheIndependentConfiguration(t *testing.T) {
	cache := os.Getenv("NEEDSIM_ENGINE_CACHE")
	if cache == "" {
		t.Skip("set NEEDSIM_ENGINE_CACHE to run the pinned native Arms parity check")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	runner, failure := New(ctx, Config{CacheDir: cache})
	if failure != nil {
		t.Fatal(failure)
	}
	job, failure := runner.ConvertExport(armsExportRequest(t), ExportSettings{Rotation: "arms", Preset: "arms-reference-v1"})
	if failure != nil {
		t.Fatalf("%+v", failure)
	}
	expected := expectedArmsExportJob(t)
	directory := t.TempDir()
	input, output := filepath.Join(directory, "input.json"), filepath.Join(directory, "result.json")
	if err := os.WriteFile(input, expected.native, 0600); err != nil {
		t.Fatal(err)
	}
	command := exec.CommandContext(ctx, runner.manifest.BinaryPath, "sim", "--infile", input, "--outfile", output)
	command.Env = workerEnvironment()
	if out, err := command.CombinedOutput(); err != nil {
		t.Fatalf("direct engine: %v\n%s", err, out)
	}
	data, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	direct, parseErr := readResult(data, expected)
	if parseErr != nil {
		t.Fatal(parseErr)
	}
	actual, failure := runner.Run(ctx, job)
	if failure != nil {
		t.Fatal(failure)
	}
	if actual.DPS != direct.DPS || actual.DPSStdev != direct.DPSStdev || actual.DPS <= 0 {
		t.Fatalf("Arms parity failed: converted %+v, direct %+v", actual, direct)
	}
	t.Logf("Arms parity: %d iterations, DPS %.3f, stdev %.3f", actual.Iterations, actual.DPS, actual.DPSStdev)
}

// A real two-hander from the pinned database, imported through the whole path and
// simulated in the main hand by the pinned engine.
func TestRealArmsTwoHandedImportRuns(t *testing.T) {
	cache := os.Getenv("NEEDSIM_ENGINE_CACHE")
	if cache == "" {
		t.Skip("set NEEDSIM_ENGINE_CACHE to simulate an Arms weapon comparison")
	}
	runner, failure := New(context.Background(), Config{CacheDir: cache})
	if failure != nil {
		t.Fatal(failure)
	}
	comparison, failure := runner.ComparisonFromExport(armsExportRequest(t), ExportSettings{Rotation: "arms", Preset: "arms-reference-v1"})
	if failure != nil {
		t.Fatalf("%+v", failure)
	}
	result, failure := runner.ComparePlacements(context.Background(), comparison)
	if failure != nil {
		t.Fatalf("%+v", failure)
	}
	if len(result.Variants) != 1 || result.Variants[0].Placement != "main_hand" || result.Variants[0].Replaces[0].ItemID != 12784 {
		t.Fatalf("unexpected placements: %+v", result.Variants)
	}
	variant := result.Variants[0]
	if variant.Result.DPS <= 0 || result.Baseline.DPS <= 0 || variant.Result.DPS == result.Baseline.DPS {
		t.Fatalf("a different weapon must change the result: baseline %.1f, candidate %.1f", result.Baseline.DPS, variant.Result.DPS)
	}
	t.Logf("%s replaces %s: %.1f vs baseline %.1f (%s)", result.Candidate.Name, variant.Replaces[0].Name, variant.Result.DPS, result.Baseline.DPS, variant.Difference.Outcome)
}
