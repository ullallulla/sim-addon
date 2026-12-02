package worker

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"needsim/protocol"
	"needsim/worker/classes"
	"needsim/worker/talents"
)

func exportRequest(t *testing.T) *protocol.Request {
	t.Helper()
	data, err := os.ReadFile("../fixtures/warrior-export.v1.json")
	if err != nil {
		t.Fatal(err)
	}
	request, failure := protocol.ReadRequest(bytes.NewReader(data))
	if failure != nil {
		t.Fatal(failure)
	}
	return request
}

func exportRunner(t *testing.T) *Runner {
	t.Helper()
	runner := helperRunner(t)
	runner.catalogOnce.Do(func() {})
	runner.catalog = &itemCatalog{items: map[int]catalogItem{}, enchants: map[int][]catalogEnchant{1891: {{Supported: true, Types: map[string]bool{"ItemTypeChest": true}}}}}
	request := exportRequest(t)
	for index, slot := range exportSlots {
		id := request.Character.Equipment[slot].Item.ID
		row := catalogItem{ID: id, Type: "ItemType" + exportTypes[index], HasScaling: true}
		if slot == protocol.MainHand || slot == protocol.OffHand {
			row.HandType, row.WeaponType = "HandTypeOneHand", "WeaponTypeAxe"
		}
		if slot == protocol.Ranged {
			row.RangedType = "RangedWeaponTypeBow"
		}
		runner.catalog.items[id] = row
	}
	runner.catalog.items[12618] = catalogItem{ID: 12618, Type: "ItemTypeChest", ArmorType: "ArmorTypePlate", HasScaling: true}
	return runner
}

func expectedExportJob(t *testing.T) *Job {
	t.Helper()
	data, err := os.ReadFile("fixtures/warrior-export-baseline.v1.json")
	if err != nil {
		t.Fatal(err)
	}
	job, failure := ReadJob(bytes.NewReader(data))
	if failure != nil {
		t.Fatal(failure)
	}
	return job
}

func TestExportMatchesManuallyConfiguredNativeReference(t *testing.T) {
	runner, request := exportRunner(t), exportRequest(t)
	before, _ := json.Marshal(request)
	job, err := runner.ConvertExport(request, ExportSettings{Rotation: "fury", Preset: "fury-reference-v1"})
	if err != nil {
		t.Fatal(err)
	}
	actual, failure := validateJob(job)
	if failure != nil {
		t.Fatal(failure)
	}
	expected, failure := validateJob(expectedExportJob(t))
	if failure != nil {
		t.Fatal(failure)
	}
	if !bytes.Equal(actual.native, expected.native) {
		t.Fatalf("converted request differs from native reference:\ngot %s\nwant %s", actual.native, expected.native)
	}
	after, _ := json.Marshal(request)
	if !bytes.Equal(before, after) {
		t.Fatal("conversion mutated the captured export")
	}
}

func TestExportChangesArePreservedAndSnapshotsAreIndependent(t *testing.T) {
	runner, request := exportRunner(t), exportRequest(t)
	settings := ExportSettings{Rotation: "fury", Preset: "unbuffed-v1"}
	first, err := runner.ConvertExport(request, settings)
	if err != nil {
		t.Fatal(err)
	}
	// Reduce a talent whose tier contribution does not invalidate this build: a deep one, with points to spare below it.
	request.Character.Talents[17].Rank--
	request.Character.WeaponSkills[1].Rank = 237
	request.Character.Professions[0].Rank = 280
	*request.Character.Warrior.HasBattleShoutRank7 = true
	entry := request.Character.Equipment[protocol.Chest]
	entry.Item.ID, entry.Item.Link = 12618, "item:12618:1891:0:0:0:0:0:0:60"
	enchant := 1891
	entry.Item.EnchantID = &enchant
	second, err := runner.ConvertExport(request, settings)
	if err != nil {
		t.Fatalf("%v %+v", err, err.Issues)
	}
	var firstInput, secondInput map[string]any
	_ = json.Unmarshal(first.Input, &firstInput)
	_ = json.Unmarshal(second.Input, &secondInput)
	player := func(input map[string]any) map[string]any {
		return input["raid"].(map[string]any)["parties"].([]any)[0].(map[string]any)["players"].([]any)[0].(map[string]any)
	}
	p1, p2 := player(firstInput), player(secondInput)
	if p1["talentsString"] == p2["talentsString"] || p2["prof1Rank"] != float64(280) {
		t.Fatal("talents or profession rank did not change")
	}
	items := p2["equipment"].(map[string]any)["items"].([]any)
	if items[4].(map[string]any)["id"] != float64(12618) || items[4].(map[string]any)["enchant"] != float64(1891) {
		t.Fatal("gear/enchant lost during conversion")
	}
	if p2["weaponSkills"].([]any)[1].(map[string]any)["value"] != float64(300) {
		t.Fatalf("weapon skill did not default to 300: got %v", p2["weaponSkills"].([]any)[1])
	}
	if _, exists := p2["consumables"]; exists {
		t.Fatal("unbuffed preset enabled reference consumables")
	}
	if !bytes.Contains(second.Input, []byte(`"hasBattleShoutRank7":true`)) {
		t.Fatal("learned Warrior option lost")
	}
	if bytes.Equal(first.Input, second.Input) || !bytes.Contains(first.Input, []byte(`"id":11604`)) {
		t.Fatal("previous generated input was mutated")
	}
}

func TestUnsupportedExportsNeverBecomeDefaultBuilds(t *testing.T) {
	cases := []struct {
		name   string
		change func(*protocol.Request, *Runner)
		code   string
	}{
		{"incomplete", func(r *protocol.Request, _ *Runner) { r.Snapshot.Complete = false }, "incomplete_snapshot"},
		{"level", func(r *protocol.Request, _ *Runner) { r.Character.Level = 59 }, "unsupported_character"},
		{"rotation of another class", func(r *protocol.Request, _ *Runner) { r.Character.Class = "MAGE" }, "unsupported_export_settings"},
		{"client", func(r *protocol.Request, _ *Runner) { r.Client.Interface = 120001 }, "unsupported_client"},
		{"race", func(r *protocol.Request, _ *Runner) { r.Character.RaceID = 10 }, "unsupported_export"},
		{"faction", func(r *protocol.Request, _ *Runner) { r.Character.Faction = "alliance" }, "unsupported_export"},
		{"Warrior options", func(r *protocol.Request, _ *Runner) { r.Character.Warrior = nil }, "unsupported_export"},
		{"duplicate definition", func(r *protocol.Request, _ *Runner) {
			v := r.Character.Talents[0]
			v.NodeID++
			r.Character.Talents = append(r.Character.Talents, v)
		}, "unsupported_export"},
		{"skill bonus included", func(r *protocol.Request, _ *Runner) { r.Character.WeaponSkills[0].Rank = 305 }, "unsupported_export"},
		{"unknown skill", func(r *protocol.Request, _ *Runner) { r.Character.WeaponSkills[0].ID = 99999 }, "unsupported_export"},
		{"unknown profession", func(r *protocol.Request, _ *Runner) { r.Character.Professions[0].ID = 99999 }, "unsupported_export"},
		{"profession rank", func(r *protocol.Request, _ *Runner) { r.Character.Professions[0].Rank = 301 }, "unsupported_export"},
		{"missing reference profession", func(r *protocol.Request, _ *Runner) { r.Character.Professions = []protocol.Profession{} }, "unsupported_export"},
		{"missing item", func(_ *protocol.Request, w *Runner) { delete(w.catalog.items, 11604) }, "unsupported_export"},
		{"wrong slot", func(r *protocol.Request, _ *Runner) {
			r.Character.Equipment[protocol.Head], r.Character.Equipment[protocol.Chest] = r.Character.Equipment[protocol.Chest], r.Character.Equipment[protocol.Head]
		}, "unsupported_export"},
		{"random suffix item", func(r *protocol.Request, w *Runner) {
			entry := r.Character.Equipment[protocol.Chest]
			entry.Item.ID = 900001
			entry.Item.Link = "item:900001:0:0:0:0:0:0"
			w.catalog.items[900001] = catalogItem{ID: 900001, Type: "ItemTypeChest", HasScaling: true, HasRandomSuffix: true}
		}, "unsupported_export"},
		{"unknown bonus ID on plain item", func(r *protocol.Request, _ *Runner) {
			entry := r.Character.Equipment[protocol.Chest]
			entry.Item.RandomSuffixID = nil
			entry.Item.Link = "|cnIQ3:|Hitem:11604::::::::60:1491::1:1:99999:1:28:5245:::::|h[Chest]|h|r"
		}, "unsupported_export"},
		{"two handed main hand with an off hand", func(_ *protocol.Request, w *Runner) {
			row := w.catalog.items[12774]
			row.HandType = "HandTypeTwoHand"
			w.catalog.items[12774] = row
		}, "unsupported_export"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			runner, request := exportRunner(t), exportRequest(t)
			tc.change(request, runner)
			job, err := runner.ConvertExport(request, ExportSettings{Rotation: "fury", Preset: "fury-reference-v1"})
			if job != nil || err == nil || err.Code != tc.code {
				t.Fatalf("want %s, got job %+v, error %+v", tc.code, job, err)
			}
		})
	}
	for _, settings := range []ExportSettings{{}, {Rotation: "fury"}, {Preset: "unbuffed-v1"}, {Rotation: "fury", Preset: "unknown"}} {
		if _, err := exportRunner(t).ConvertExport(exportRequest(t), settings); err == nil || err.Code != "unsupported_export_settings" {
			t.Fatalf("settings silently defaulted: %+v %v", settings, err)
		}
	}
}

func TestEquippedShirtAndTabardAreIgnored(t *testing.T) {
	runner := exportRunner(t)
	plain, err := runner.ConvertExport(exportRequest(t), ExportSettings{Rotation: "fury", Preset: "fury-reference-v1"})
	if err != nil {
		t.Fatal(err)
	}
	dressed := exportRequest(t)
	dressed.Character.Equipment[protocol.Shirt] = protocol.EquipmentEntry{
		Status: "equipped",
		Item:   &protocol.Item{ID: 38, Link: "|cnIQ1:|Hitem:38::::::::60:1491::75:::::::|h[Recruit's Shirt]|h|r"},
	}
	dressed.Character.Equipment[protocol.Tabard] = protocol.EquipmentEntry{
		Status: "equipped",
		Item:   &protocol.Item{ID: 275042, Link: "|cnIQ1:|Hitem:275042::::::::60:1491::11:::::::|h[Farholde Keep Tabard]|h|r"},
	}
	converted, err := runner.ConvertExport(dressed, ExportSettings{Rotation: "fury", Preset: "fury-reference-v1"})
	if err != nil {
		t.Fatalf("equipped shirt/tabard refused: %+v", err)
	}
	if !bytes.Equal(plain.Input, converted.Input) {
		t.Fatal("equipped shirt/tabard altered native input")
	}
}

func TestItemLinkVariantsAndMetadataCannotBeDiscarded(t *testing.T) {
	for _, link := range []string{"item:1", "item:1:::::", "item:1:0:0:0:0:0:-12",
		"item:1::::::::60:1491::::::::Player-0000-0000000A:5", "item:1::::::::60:1491::::::::Somebody:",
		"item:1::::::::60:1491:::::::Player-0000-0000000A::", "item:1::::::::60:1491::-1:", "item:1:0:1:0:0:0:0", "item:1:0:0:0:0:0:0:0:59", "item:1:0:0:0:0:0:0:0:60:0:0:2:7:9", "item:1:0:0:0:0:0:0:0:60:72:1", "item:2:0:0:0:0:0:0", "item:1:0:0:0:0:0:0junk",
		// Unknown modifier types, zero/negative ContentTuningID, multiple bonus IDs, conflicting legacy+bonus suffix, truncated tails, relics.
		"|cnIQ3:|Hitem:1::::::::60:1491::1::1:9:60:::::|h[Drop Level Mod]|h|r",
		"|cnIQ3:|Hitem:1::::::::60:1491::1::1:28:0:::::|h[Zero ContentTuning]|h|r",
		"|cnIQ3:|Hitem:1::::::::60:1491::1:2:13179:13015::::::|h[Two Bonuses]|h|r",
		"|cnIQ3:|Hitem:1::::::13015::60:1491::1:1:13179::::::|h[Both Suffixes]|h|r",
		"|cnIQ3:|Hitem:1::::::::60:1491::1::1:28|h[Truncated Mod]|h|r",
		"|cnIQ3:|Hitem:1::::::::60:1491::1:::1::::|h[Relic]|h|r",
	} {
		if _, err := convertItem(protocol.Item{ID: 1, Link: link}, "test"); err == nil {
			t.Fatalf("lossy link accepted: %s", link)
		}
	}
	value := 7
	if _, err := convertItem(protocol.Item{ID: 1, Link: "item:1:0:0:0:0:0:0", EnchantID: &value}, "test"); err == nil {
		t.Fatal("conflicting metadata accepted")
	}
	zero := 0
	if _, err := convertItem(protocol.Item{ID: 1, Link: "|cnIQ3:|Hitem:1::::::::60:1491::1:1:13179:1:28:5239:::::|h[Suffixed]|h|r", RandomSuffixID: &zero}, "test"); err == nil {
		t.Fatal("conflicting random_suffix_id metadata accepted")
	}
	for _, link := range []string{"item:1:0:0:0:0:0:0", "|cffa335ee|Hitem:1:0:0:0:0:0:0:12345:60|h[Localized item]|h|r", "item:1:0:0:0:0:0:0:0:60:72",
		"item:1::0:0:0:0:0",
		// Shapes captured from the live Forever client (1.60.1, builds 70790 and 71139) at level 60.
		"|cnIQ2:|Hitem:1::::::::60:1491:::::::::|h[Lithe Boots]|h|r",
		"|cnIQ1:|Hitem:1::::::::60:1491::75:::::::|h[Recruit's Shirt]|h|r",
		"|cnIQ3:|Hitem:1::::::::60:1491::::::::Player-0000-0000000A:|h[Gemmed Copper Boots]|h|r",
		"|cnIQ3:|Hitem:1::::::::60:1491::1::1:28:6061:::::|h[Sentimental Locket]|h|r",
		"|cnIQ3:|Hitem:1::::::::60:1491::1::1:28:5245::::Player-0000-0000000A:|h[Dungeon Crafted]|h|r"} {
		spec, err := convertItem(protocol.Item{ID: 1, Link: link}, "test")
		if err != nil {
			t.Fatal(link, err)
		}
		if spec["enchant"] != 0 || spec["randomSuffix"] != 0 {
			t.Fatalf("%s: empty enchant and suffix must mean none: %v", link, spec)
		}
	}
	// Forever 1.60.1 carries random suffixes as a single ItemBonusListID alongside ContentTuningID (28).
	for _, tc := range []struct {
		link   string
		suffix int
	}{
		{"|cnIQ3:|Hitem:1::::::::60:1491::1:1:13179:1:28:5239:::::|h[Slaghide Gauntlets of Frost Protection]|h|r", 13179},
		{"|cnIQ3:|Hitem:1::::::::60:1491::1:1:13015:1:28:5255:::::|h[Vice Grips of the Bear]|h|r", 13015},
		{"|cnIQ3:|Hitem:1::::::::60:1491::1:1:13015:::::Player-0000-0000000A:|h[Crafted of the Bear]|h|r", 13015},
	} {
		spec, err := convertItem(protocol.Item{ID: 1, Link: tc.link}, "test")
		if err != nil {
			t.Fatalf("%s refused: %+v", tc.link, err)
		}
		if spec["enchant"] != 0 || spec["randomSuffix"] != tc.suffix {
			t.Fatalf("%s: want suffix %d, got %v", tc.link, tc.suffix, spec)
		}
	}
}

func TestRealExportParity(t *testing.T) {
	cache := os.Getenv("NEEDSIM_ENGINE_CACHE")
	if cache == "" {
		t.Skip("set NEEDSIM_ENGINE_CACHE to run the pinned native parity check")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	runner, err := New(ctx, Config{CacheDir: cache})
	if err != nil {
		t.Fatal(err)
	}
	// Verify the derived mapping against the exact upstream source, not names.
	mappingPointer, failure := loadTalentMapping("WARRIOR", runner.manifest.Revision)
	if failure != nil {
		t.Fatal(failure)
	}
	mapping := *mappingPointer
	source, fileErr := os.ReadFile(filepath.Join(runner.manifest.SourcePath, filepath.FromSlash(mapping.SourcePath)))
	if fileErr != nil {
		t.Fatal(fileErr)
	}
	digest := sha256.Sum256(source)
	if hex.EncodeToString(digest[:]) != mapping.SourceSHA256 {
		t.Fatal("talent mapping source checksum mismatch")
	}
	var sourceTrees []struct {
		Talents []struct {
			DefinitionID int `json:"definitionId"`
			SpellID      int `json:"spellId"`
			MaxRank      int `json:"maxPoints"`
			Location     struct {
				Row    int `json:"rowIdx"`
				Column int `json:"colIdx"`
			} `json:"location"`
			Prerequisite *struct {
				Row    int `json:"rowIdx"`
				Column int `json:"colIdx"`
			} `json:"prereqLocation"`
		} `json:"talents"`
	}
	if err := json.Unmarshal(source, &sourceTrees); err != nil {
		t.Fatal(err)
	}
	if len(sourceTrees) != len(mapping.Trees) {
		t.Fatal("mapped tree count differs from upstream")
	}
	for treeIndex, tree := range sourceTrees {
		if len(tree.Talents) != len(mapping.Trees[treeIndex]) {
			t.Fatal("mapped talent count differs from upstream")
		}
		for index, node := range tree.Talents {
			mapped := mapping.Trees[treeIndex][index]
			if mapped.DefinitionID != node.DefinitionID || mapped.SpellID != node.SpellID || mapped.MaxRank != node.MaxRank ||
				mapped.Row != node.Location.Row || mapped.Column != node.Location.Column || (mapped.Prerequisite == nil) != (node.Prerequisite == nil) ||
				(mapped.Prerequisite != nil && (mapped.Prerequisite.Row != node.Prerequisite.Row || mapped.Prerequisite.Column != node.Prerequisite.Column)) {
				t.Fatalf("mapped talent %d/%d differs from pinned upstream", treeIndex, index)
			}
		}
	}
	job, err := runner.ConvertExport(exportRequest(t), ExportSettings{Rotation: "fury", Preset: "fury-reference-v1"})
	if err != nil {
		t.Fatal(err)
	}
	// An independently saved native configuration goes straight to upstream.
	expected, failure := validateJob(expectedExportJob(t))
	if failure != nil {
		t.Fatal(failure)
	}
	directory := t.TempDir()
	inputPath, outputPath := filepath.Join(directory, "input.json"), filepath.Join(directory, "result.json")
	if err := os.WriteFile(inputPath, expected.native, 0600); err != nil {
		t.Fatal(err)
	}
	command := exec.CommandContext(ctx, runner.manifest.BinaryPath, "sim", "--infile", inputPath, "--outfile", outputPath)
	command.Env = workerEnvironment()
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("direct engine: %v\n%s", err, output)
	}
	data, fileErr := os.ReadFile(outputPath)
	if fileErr != nil {
		t.Fatal(fileErr)
	}
	direct, parseErr := readResult(data, expected)
	if parseErr != nil {
		t.Fatal(parseErr)
	}
	actual, err := runner.Run(ctx, job)
	if err != nil {
		t.Fatal(err)
	}
	if actual.DPS != direct.DPS || actual.DPSStdev != direct.DPSStdev || !reflect.DeepEqual(actual.Uncertainty, direct.Uncertainty) {
		t.Fatalf("native parity failed: actual %+v, direct %+v", actual, direct)
	}
	t.Logf("real parity: %d iterations, DPS %.9f, stdev %.9f, revision %s", actual.Iterations, actual.DPS, actual.DPSStdev, actual.EngineRevision)
	// Also send the actual Lua collector/encoder's reference output to the adapter.
	if lua, fileErr := exec.LookPath("lua5.1"); fileErr == nil {
		command := exec.Command(lua, "tests/run.lua", "--reference")
		command.Dir = "../addon"
		data, fileErr := command.Output()
		if fileErr != nil {
			t.Fatal(fileErr)
		}
		export, decodeErr := protocol.ReadRequest(bytes.NewReader(data))
		if decodeErr != nil {
			t.Fatal(decodeErr)
		}
		converted, conversionErr := runner.ConvertExport(export, ExportSettings{Rotation: "fury", Preset: "fury-reference-v1"})
		if conversionErr != nil {
			t.Fatal(conversionErr)
		}
		validated, validationErr := validateJob(converted)
		if validationErr != nil {
			t.Fatal(validationErr)
		}
		if !bytes.Equal(validated.native, expected.native) {
			t.Fatal("Lua collector output does not match the manual native configuration")
		}
	}
	// Check a supported real gear change through the same engine as well.
	request := exportRequest(t)
	request.Character.Equipment[protocol.Chest] = protocol.EquipmentEntry{Status: "equipped", Item: &protocol.Item{ID: 12618, Link: "item:12618:0:0:0:0:0:0:0:60"}}
	changed, err := runner.ConvertExport(request, ExportSettings{Rotation: "fury", Preset: "fury-reference-v1"})
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(changed.Input, job.Input) {
		t.Fatal("gear change did not change native input")
	}
	if _, err := runner.Run(ctx, changed); err != nil {
		t.Fatal(err)
	}
}

func TestEmptyWeaponSkillsDefaultTo300(t *testing.T) {
	runner, request := exportRunner(t), exportRequest(t)
	request.Character.WeaponSkills = []protocol.WeaponSkill{}
	job, failure := runner.ConvertExport(request, ExportSettings{Rotation: "fury", Preset: "unbuffed-v1"})
	if failure != nil {
		t.Fatalf("export with empty weapon skills should succeed and default to 300: %+v", failure)
	}
	var input map[string]any
	if err := json.Unmarshal(job.Input, &input); err != nil {
		t.Fatal(err)
	}
	player := input["raid"].(map[string]any)["parties"].([]any)[0].(map[string]any)["players"].([]any)[0].(map[string]any)
	if list, ok := player["weaponSkills"].([]any); ok && len(list) != 0 {
		t.Fatalf("expected empty weaponSkills (engine defaults omitted skills to 300), got %v", list)
	}
}

func TestRealWeaponSkillDefaultsTo300AndPreservesGearBonus(t *testing.T) {
	runner := realEngineRunner(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	settings := ExportSettings{Rotation: "fury", Preset: "unbuffed-v1", Options: &RunOptions{Iterations: 200}}

	// 1. Export with all skills at 300 vs under-leveled (200) vs empty (untrained):
	//    all three must produce identical DPS because base weapon skill defaults to 300.
	req300 := exportRequest(t)
	reqLow := exportRequest(t)
	for i := range reqLow.Character.WeaponSkills {
		reqLow.Character.WeaponSkills[i].Rank = 200
	}
	reqEmpty := exportRequest(t)
	reqEmpty.Character.WeaponSkills = []protocol.WeaponSkill{}

	job300, err := runner.ConvertExport(req300, settings)
	if err != nil {
		t.Fatalf("convert 300: %+v", err)
	}
	jobLow, err := runner.ConvertExport(reqLow, settings)
	if err != nil {
		t.Fatalf("convert low: %+v", err)
	}
	jobEmpty, err := runner.ConvertExport(reqEmpty, settings)
	if err != nil {
		t.Fatalf("convert empty: %+v", err)
	}
	res300, err := runner.Run(ctx, job300)
	if err != nil {
		t.Fatalf("run 300: %+v", err)
	}
	resLow, err := runner.Run(ctx, jobLow)
	if err != nil {
		t.Fatalf("run low: %+v", err)
	}
	resEmpty, err := runner.Run(ctx, jobEmpty)
	if err != nil {
		t.Fatalf("run empty: %+v", err)
	}
	if resLow.DPS != res300.DPS || resEmpty.DPS != res300.DPS {
		t.Fatalf("defaulted weapon skills must match 300 DPS: 300=%.6f low=%.6f empty=%.6f", res300.DPS, resLow.DPS, resEmpty.DPS)
	}

	// 2. Equip Edgemaster's Handguards (14551: +7 Axes/Daggers/Swords) on a character
	//    with low reported weapon skill (200) and verify it still increases weapon skill
	//    above 300 (to 307) and outperforms empty gloves.
	reqBareHands := exportRequest(t)
	for i := range reqBareHands.Character.WeaponSkills {
		reqBareHands.Character.WeaponSkills[i].Rank = 200
	}
	reqBareHands.Character.Equipment[protocol.Hands] = protocol.EquipmentEntry{Status: "empty"}
	jobBareHands, err := runner.ConvertExport(reqBareHands, settings)
	if err != nil {
		t.Fatalf("convert bare hands: %+v", err)
	}
	resBareHands, err := runner.Run(ctx, jobBareHands)
	if err != nil {
		t.Fatalf("run bare hands: %+v", err)
	}

	reqEdgemaster := exportRequest(t)
	for i := range reqEdgemaster.Character.WeaponSkills {
		reqEdgemaster.Character.WeaponSkills[i].Rank = 200
	}
	reqEdgemaster.Character.Equipment[protocol.Hands] = protocol.EquipmentEntry{
		Status: "equipped",
		Item:   &protocol.Item{ID: 14551, Link: "item:14551:0:0:0:0:0:0:0:60"},
	}
	jobEdgemaster, err := runner.ConvertExport(reqEdgemaster, settings)
	if err != nil {
		t.Fatalf("convert edgemaster: %+v", err)
	}
	resEdgemaster, err := runner.Run(ctx, jobEdgemaster)
	if err != nil {
		t.Fatalf("run edgemaster: %+v", err)
	}
	if resEdgemaster.DPS <= resBareHands.DPS {
		t.Fatalf("expected Edgemaster's Handguards (+7 weapon skill over 300) to beat empty hands: edgemaster=%.2f bare=%.2f", resEdgemaster.DPS, resBareHands.DPS)
	}
	t.Logf("weapon skill verification: base300=%.2f low200=%.2f empty=%.2f bareHands=%.2f edgemaster=%.2f (+%.2f DPS)",
		res300.DPS, resLow.DPS, resEmpty.DPS, resBareHands.DPS, resEdgemaster.DPS, resEdgemaster.DPS-resBareHands.DPS)
}

func FuzzExportItemLink(f *testing.F) {
	for _, link := range []string{"item:1:0:0:0:0:0:0", "item:1", "item:1:0:0:0:0:0:-12"} {
		f.Add(link)
	}
	f.Fuzz(func(t *testing.T, link string) {
		if len(link) > 2048 {
			return
		}
		spec, err := convertItem(protocol.Item{ID: 1, Link: link}, "test")
		if err == nil && (spec["id"] != 1 || spec["enchant"] < 0 || strings.TrimSpace(link) == "") {
			t.Fatal("invalid conversion")
		}
	})
}

// Checks the genuine reference export against the real pinned item catalog:
// every equipped item, the chest and the candidate must pass before queueing.
func TestRealComparisonFromExport(t *testing.T) {
	cache := os.Getenv("NEEDSIM_ENGINE_CACHE")
	if cache == "" {
		t.Skip("set NEEDSIM_ENGINE_CACHE to prepare the reference export against the pinned engine")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	runner, err := New(ctx, Config{CacheDir: cache})
	if err != nil {
		t.Fatal(err)
	}
	comparison, failure := runner.ComparisonFromExport(exportRequest(t), ExportSettings{Rotation: "fury", Preset: "fury-reference-v1"})
	if failure != nil {
		t.Fatalf("%+v", failure)
	}
	if comparison.Candidate.ItemID != 12618 || comparison.RequestID != "warrior-export-reference-001" {
		t.Fatalf("unexpected comparison: %+v", comparison)
	}
	t.Logf("prepared: baseline job for %s, candidate %d", comparison.Baseline.RequestID, comparison.Candidate.ItemID)
}

func importRunner(t *testing.T) (*Runner, *protocol.Request) {
	t.Helper()
	runner, request := exportRunner(t), exportRequest(t)
	chest := request.Character.Equipment[protocol.Chest].Item.ID
	row := runner.catalog.items[chest]
	row.ArmorType = "ArmorTypePlate"
	runner.catalog.items[chest] = row
	return runner, request
}

var furySettings = ExportSettings{Rotation: "fury", Preset: "fury-reference-v1"}

func TestComparisonFromExportBuildsTheExactRunnableComparison(t *testing.T) {
	runner, request := importRunner(t)
	comparison, err := runner.ComparisonFromExport(request, furySettings)
	if err != nil {
		t.Fatalf("%+v", err)
	}
	converted, convertErr := runner.ConvertExport(request, furySettings)
	if convertErr != nil {
		t.Fatal(convertErr)
	}
	// The baseline is the conversion itself, run at the comparison default instead of the template's 100.
	baseline, convertErr := withIterations(converted, DefaultComparisonIterations)
	if convertErr != nil {
		t.Fatal(convertErr)
	}
	if comparison.ComparisonVersion != PlacementComparisonVersion || comparison.RequestID != request.RequestID ||
		comparison.Candidate != (PlacementCandidate{ItemID: 12618}) || !bytes.Equal(comparison.Baseline.Input, baseline.Input) {
		t.Fatalf("unexpected comparison: %+v", comparison)
	}
	iterations := func(job *Job) int {
		var input struct {
			SimOptions struct {
				Iterations int `json:"iterations"`
			} `json:"simOptions"`
		}
		_ = json.Unmarshal(job.Input, &input)
		return input.SimOptions.Iterations
	}
	if iterations(converted) != 100 || iterations(comparison.Baseline) != DefaultComparisonIterations {
		t.Fatalf("conversion keeps the template's 100, an import runs %d: got %d and %d", DefaultComparisonIterations, iterations(converted), iterations(comparison.Baseline))
	}
	chosen := furySettings
	chosen.Options = &RunOptions{Iterations: 300}
	if explicit, err := runner.ComparisonFromExport(request, chosen); err != nil || iterations(explicit.Baseline) != 300 {
		t.Fatalf("an iteration count the person chose must be kept: %v", err)
	}
	prepared, err := runner.preparePlacements(comparison)
	if err != nil || len(prepared.variants) != 1 || prepared.variants[0].placement != "chest" {
		t.Fatalf("returned comparison is not runnable: %+v %+v", prepared, err)
	}
}

func TestComparisonFromExportRejectsUnsupportedInputBeforeQueueing(t *testing.T) {
	cases := []struct {
		name   string
		change func(*protocol.Request, *Runner)
		code   string
	}{
		{"not a supported slot", func(r *protocol.Request, _ *Runner) { r.Candidate.EquipLocation = "INVTYPE_NECK" }, "unsupported_candidate"},
		{"candidate with enchant", func(r *protocol.Request, _ *Runner) {
			r.Candidate.Item.Link = "item:12618:2661:0:0:0:0:0:0:60"
		}, "unsupported_export"},
		{"candidate with random suffix", func(r *protocol.Request, _ *Runner) {
			r.Candidate.Item.Link = "item:12618:0:0:0:0:0:-12:0:60"
		}, "unsupported_export"},
		{"candidate with random suffix row", func(_ *protocol.Request, w *Runner) {
			row := w.catalog.items[12618]
			row.HasRandomSuffix = true
			w.catalog.items[12618] = row
		}, "unsupported_candidate"},
		{"unknown candidate", func(r *protocol.Request, _ *Runner) {
			r.Candidate.Item = protocol.Item{ID: 999999, Link: "item:999999:0:0:0:0:0:0:0:60"}
		}, "invalid_candidate"},
		{"incomplete snapshot", func(r *protocol.Request, _ *Runner) { r.Snapshot.Complete = false }, "incomplete_snapshot"},
		{"wrong level", func(r *protocol.Request, _ *Runner) { r.Character.Level = 59 }, "unsupported_character"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			runner, request := importRunner(t)
			tc.change(request, runner)
			comparison, err := runner.ComparisonFromExport(request, furySettings)
			if comparison != nil || err == nil || err.Code != tc.code {
				t.Fatalf("want %s, got comparison %+v, error %+v", tc.code, comparison, err)
			}
		})
	}
	for _, settings := range []ExportSettings{{}, {Rotation: "fury"}, {Preset: "unbuffed-v1"}} {
		runner, request := importRunner(t)
		if comparison, err := runner.ComparisonFromExport(request, settings); comparison != nil || err == nil || err.Code != "unsupported_export_settings" {
			t.Fatalf("settings %+v silently defaulted: %+v %+v", settings, comparison, err)
		}
	}
	if comparison, err := (&Runner{}).ComparisonFromExport(nil, furySettings); comparison != nil || err == nil {
		t.Fatal("a nil export must be rejected")
	}
}

func TestComparisonFromExportAcceptsRobeLocationButCatalogDecides(t *testing.T) {
	runner, request := importRunner(t)
	request.Candidate.EquipLocation = "INVTYPE_ROBE"
	if _, err := runner.ComparisonFromExport(request, furySettings); err != nil {
		t.Fatalf("a plate robe candidate is decided by the catalog, not the location: %+v", err)
	}
}

func TestComparisonFromExportAcceptsRingTrinketAndEmptyChest(t *testing.T) {
	runner, request := importRunner(t)
	runner.catalog.items[900010] = catalogItem{ID: 900010, Name: "Test Ring", Type: "ItemTypeFinger", HasScaling: true, HasEffects: true}
	request.Candidate.Item = protocol.Item{ID: 900010, Link: "item:900010:0:0:0:0:0:0:0:60"}
	request.Candidate.EquipLocation = "INVTYPE_FINGER"
	comparison, err := runner.ComparisonFromExport(request, furySettings)
	if err != nil || comparison.Candidate.ItemID != 900010 {
		t.Fatalf("ring export rejected: %+v", err)
	}
	prepared, err := runner.preparePlacements(comparison)
	if err != nil || len(prepared.variants) != 2 || len(prepared.variants[0].notes) == 0 {
		t.Fatalf("ring should have two placements and an effect note: %+v %v", prepared, err)
	}
	runner, request = importRunner(t)
	request.Character.Equipment[protocol.Chest] = protocol.EquipmentEntry{Status: "empty"}
	comparison, err = runner.ComparisonFromExport(request, furySettings)
	if err != nil {
		t.Fatalf("an empty chest slot is a legal placement: %+v", err)
	}
	if prepared, _ := runner.preparePlacements(comparison); prepared == nil || len(prepared.variants[0].replaces) != 0 {
		t.Fatal("empty chest should displace nothing")
	}
}

// A real one-handed weapon from the pinned database, imported through the whole
// export path and simulated in both hands by the pinned engine.
func TestRealWeaponImportRunsBothHands(t *testing.T) {
	cache := os.Getenv("NEEDSIM_ENGINE_CACHE")
	if cache == "" {
		t.Skip("set NEEDSIM_ENGINE_CACHE to simulate a weapon against the pinned engine")
	}
	runner, failure := New(context.Background(), Config{CacheDir: cache})
	if failure != nil {
		t.Fatal(failure)
	}
	catalog, _ := runner.loadCatalog()
	id := 0
	for candidate, item := range catalog.items {
		if item.Type == "ItemTypeWeapon" && item.HandType == "HandTypeOneHand" && item.WeaponType == "WeaponTypeSword" && !item.HasEffects && !item.HasSet &&
			!item.HasRandomSuffix && !item.Unique && item.LimitCategory == 0 && item.HasScaling && allowsWarrior(item.Classes) && item.Faction == 0 &&
			(item.RequiredProfession == "" || item.RequiredProfession == "ProfessionUnknown") && (id == 0 || candidate < id) {
			id = candidate
		}
	}
	request := exportRequest(t)
	request.RequestID = "real-weapon-1"
	request.Candidate = protocol.Candidate{Item: protocol.Item{ID: id, Link: fmt.Sprintf("item:%d:0:0:0:0:0:0:0:60", id)}, EquipLocation: "INVTYPE_WEAPON"}
	comparison, failure := runner.ComparisonFromExport(request, ExportSettings{Rotation: "fury", Preset: "unbuffed-v1"})
	if failure != nil {
		t.Fatalf("%+v", failure)
	}
	result, failure := runner.ComparePlacements(context.Background(), comparison)
	if failure != nil {
		t.Fatalf("%+v", failure)
	}
	if len(result.Variants) != 2 || result.Variants[0].Placement != "main_hand" || result.Variants[1].Placement != "off_hand" {
		t.Fatalf("unexpected placements: %+v", result.Variants)
	}
	for _, variant := range result.Variants {
		t.Logf("%s replaces %v: %.1f vs baseline %.1f (%s)", variant.Placement, variant.Replaces, variant.Result.DPS, result.Baseline.DPS, variant.Difference.Outcome)
	}
	if result.Variants[0].Result.DPS == result.Variants[1].Result.DPS {
		t.Fatal("main hand and off hand placements simulated identically; the candidate probably landed in one slot twice")
	}
}

// Every embedded class mapping must be exactly what the generator produces from
// the pinned source, so a hand edit or a stale file cannot pass.
func TestEmbeddedTalentMappingsMatchTheGenerator(t *testing.T) {
	cache := os.Getenv("NEEDSIM_ENGINE_CACHE")
	if cache == "" {
		t.Skip("set NEEDSIM_ENGINE_CACHE to regenerate the mappings from the pinned source")
	}
	runner, failure := New(context.Background(), Config{CacheDir: cache})
	if failure != nil {
		t.Fatal(failure)
	}
	for _, class := range talents.Classes {
		generated, err := talents.Generate(runner.manifest.SourcePath, runner.manifest.Revision, class)
		if err != nil {
			t.Fatal(err)
		}
		embedded, err := talentMappings.ReadFile("mapping/" + class + ".v1.json")
		if err != nil || !bytes.Equal(generated, embedded) {
			t.Fatalf("%s mapping differs from the generated one; run go run ./scripts/talent-mapping", class)
		}
	}
}

func TestChestCandidatesFollowTheClassArmorRule(t *testing.T) {
	// A Warrior can wear cloth, so a cloth chest is a legal candidate; the old
	// plate-only rule was a Warrior-specific policy of the version 1 comparison.
	runner, request := importRunner(t)
	row := runner.catalog.items[12618]
	row.ArmorType = "ArmorTypeCloth"
	runner.catalog.items[12618] = row
	if _, err := runner.ComparisonFromExport(request, furySettings); err != nil {
		t.Fatalf("a cloth chest is wearable by a Warrior: %+v", err)
	}
}

// The class rules file records the revision and checksum of the engine source it
// was generated from; a stale or hand-edited file must not pass.
func TestEmbeddedClassRulesMatchThePinnedSource(t *testing.T) {
	cache := os.Getenv("NEEDSIM_ENGINE_CACHE")
	if cache == "" {
		t.Skip("set NEEDSIM_ENGINE_CACHE to check the class rules against the pinned source")
	}
	runner, failure := New(context.Background(), Config{CacheDir: cache})
	if failure != nil {
		t.Fatal(failure)
	}
	rules, err := classes.Load()
	if err != nil {
		t.Fatal(err)
	}
	source, err := os.ReadFile(filepath.Join(runner.manifest.SourcePath, filepath.FromSlash(rules.SourcePath)))
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(source)
	if rules.Revision != runner.manifest.Revision || rules.SourceSHA256 != hex.EncodeToString(digest[:]) {
		t.Fatal("class rules were generated from a different engine source; run go run ./scripts/class-capabilities")
	}
}

// The engine reads a talent string positionally: digit i of tree t becomes field
// number (sizes of earlier trees + i + 1) of the class's Talents proto message,
// and each field names its talent's spell. This checks every generated mapping
// against that, independently of the UI tree files the mapping was built from.
func TestTalentMappingsMatchTheEnginesPositionalProtoFields(t *testing.T) {
	cache := os.Getenv("NEEDSIM_ENGINE_CACHE")
	if cache == "" {
		t.Skip("set NEEDSIM_ENGINE_CACHE to compare the mappings with the engine's talent protos")
	}
	runner, failure := New(context.Background(), Config{CacheDir: cache})
	if failure != nil {
		t.Fatal(failure)
	}
	source := runner.manifest.SourcePath
	// Since engine f6ef2e6 a field may carry its maximum rank after the spell: [(talent_spell_id) = 16814, (talent_max_rank) = 5].
	field := regexp.MustCompile(`(?m)^\s*(?:int32|bool)\s+\w+\s*=\s*(\d+)\s*\[\(talent_spell_id\)\s*=\s*(\d+)(?:\s*,\s*\(talent_max_rank\)\s*=\s*\d+)?\]`)
	for _, class := range talents.Classes {
		proto, err := os.ReadFile(filepath.Join(source, "proto", class+".proto"))
		if err != nil {
			t.Fatal(err)
		}
		message := string(proto)
		start := strings.Index(message, "message "+strings.ToUpper(class[:1])+class[1:]+"Talents {")
		if start < 0 {
			t.Fatalf("%s: no Talents message in the proto", class)
		}
		end := strings.Index(message[start:], "\n}")
		spellByNumber := map[int]int{}
		for _, match := range field.FindAllStringSubmatch(message[start:start+end], -1) {
			number, _ := strconv.Atoi(match[1])
			spell, _ := strconv.Atoi(match[2])
			spellByNumber[number] = spell
		}
		mapping, failure := loadTalentMapping(strings.ToUpper(class), runner.manifest.Revision)
		if failure != nil {
			t.Fatal(failure)
		}
		position, positions := 0, 0
		for _, tree := range mapping.Trees {
			positions += len(tree)
		}
		if len(spellByNumber) != positions {
			t.Fatalf("%s: the proto has %d talent fields, the mapping %d positions", class, len(spellByNumber), positions)
		}
		for treeIndex, tree := range mapping.Trees {
			for index, node := range tree {
				position++
				if spellByNumber[position] != node.SpellID {
					t.Fatalf("%s tree %d talent %d: the engine reads position %d as spell %d, the mapping says %d",
						class, treeIndex, index, position, spellByNumber[position], node.SpellID)
				}
			}
		}
		// The engine's own tree sizes decide where one tree ends and the next begins.
		// Only the first two sizes are used as offsets; the third bounds nothing
		// (Priest declares 18 for a tree whose proto and UI both hold 17).
		sizes := regexp.MustCompile(`TalentTreeSizes\s*=\s*\[3\]int\{(\d+),\s*(\d+),\s*(\d+)\}`)
		files, _ := filepath.Glob(filepath.Join(source, "sim", class, "*.go"))
		found := false
		for _, file := range files {
			if data, err := os.ReadFile(file); err == nil {
				if match := sizes.FindSubmatch(data); match != nil {
					found = true
					for i := 0; i < 3; i++ {
						size, _ := strconv.Atoi(string(match[i+1]))
						if size != len(mapping.Trees[i]) {
							if i < 2 {
								t.Fatalf("%s tree %d: the engine's size is %d, the mapping has %d", class, i, size, len(mapping.Trees[i]))
							}
							t.Logf("%s: the engine declares %d talents for the last tree, the proto and mapping hold %d (unused as an offset)", class, size, len(mapping.Trees[i]))
						}
					}
				}
			}
		}
		if !found {
			t.Logf("%s: no TalentTreeSizes declaration found in sim/%s", class, class)
		}
	}
}
