package addon_test

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"

	"needsim/protocol"
	"needsim/worker"
)

// Exercise the actual TOC modules and JSON encoder across the Lua/Go boundary.
// Lua is optional for Go-only service builds; addon development requires it.
func TestLuaExportContract(t *testing.T) {
	// Reads in the Go process make the test cache track the source files that
	// Lua executes in the child process (which cannot report cache inputs).
	for _, pattern := range []string{"NeedSim/*.lua", "NeedSim/*.toc", "tests/*.lua"} {
		paths, err := filepath.Glob(pattern)
		if err != nil || len(paths) == 0 {
			t.Fatalf("addon sources %s: %v", pattern, err)
		}
		for _, path := range paths {
			if _, err := os.ReadFile(path); err != nil {
				t.Fatal(err)
			}
		}
	}
	var lua string
	for _, name := range []string{"lua5.1", "luajit", "lua"} {
		if path, err := exec.LookPath(name); err == nil {
			lua = path
			break
		}
	}
	if lua == "" {
		t.Skip("Lua not installed; run lua5.1 addon/tests/run.lua to verify the addon")
	}
	if output, err := exec.Command(lua, "tests/run.lua").CombinedOutput(); err != nil {
		t.Fatalf("Lua fixtures: %v\n%s", err, output)
	}
	cmd := exec.Command(lua, "tests/run.lua", "--export")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	data, err := cmd.Output()
	if err != nil {
		t.Fatalf("Lua export: %v\n%s", err, stderr.String())
	}
	var request protocol.Request
	if err := protocol.DecodeObject(bytes.NewReader(data), &request); err != nil {
		t.Fatal(err)
	}
	if !request.Snapshot.Complete || len(request.Snapshot.MissingFields) != 0 {
		t.Fatalf("Warrior inputs were not collected: %+v", request.Snapshot)
	}
	if _, err := protocol.ReadRequest(bytes.NewReader(data)); err != nil {
		t.Fatalf("complete export failed contract validation: %v", err)
	}
	head := request.Character.Equipment[protocol.Head].Item
	wantLink := "|cffa335ee|Hitem:12640:1508:0:0:0:0:-12:123456:60:0:0:2:7:9|h[Helm \"Élite\" \\ test]|h|r"
	if head == nil || head.Link != wantLink || head.EnchantID == nil || *head.EnchantID != 1508 ||
		head.RandomSuffixID == nil || *head.RandomSuffixID != -12 {
		t.Fatalf("item metadata did not survive JSON: %+v", head)
	}
	if request.Trigger.RollID == nil || *request.Trigger.RollID != 0 || request.Trigger.Type != "sim" {
		t.Fatalf("manual test trigger: %+v", request.Trigger)
	}
	if len(request.Character.Talents) == 0 || len(request.Character.Professions) == 0 || len(request.Character.WeaponSkills) == 0 || request.Character.Warrior == nil {
		t.Fatal("missing collected Warrior inputs")
	}
	if err := request.Validate(); err != nil {
		t.Fatalf("unexpected contract error beyond deferred inputs: %v", err)
	}
	t.Run("explicit Sim button", func(t *testing.T) {
		cmd := exec.Command(lua, "tests/run.lua", "--sim")
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		data, err := cmd.Output()
		if err != nil {
			t.Fatalf("Lua Sim request: %v\n%s", err, stderr.String())
		}
		request, validationError := protocol.ReadRequest(bytes.NewReader(data))
		if validationError != nil {
			t.Fatalf("Sim request failed contract validation: %v", validationError)
		}
		if request.Trigger.RollID == nil || *request.Trigger.RollID != 42 || request.Trigger.Type != "sim" {
			t.Fatalf("Sim button trigger: %+v", request.Trigger)
		}
		want := "|cff0070dd|Hitem:14624:0:0:0:0:0:0:0:60|h[Deathbone Chestplate]|h|r"
		if request.Candidate.Item.ID != 14624 || request.Candidate.Item.Link != want || request.Candidate.EquipLocation != "INVTYPE_CHEST" {
			t.Fatalf("Sim button candidate: %+v", request.Candidate)
		}
		if request.Character.Equipment[protocol.Chest].Item.ID != 11726 {
			t.Fatal("the roll candidate replaced the character's actual equipment")
		}
	})
	t.Run("bag export validates through protocol", func(t *testing.T) {
		cmd := exec.Command(lua, "tests/run.lua", "--bags")
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		data, err := cmd.Output()
		if err != nil {
			t.Fatalf("Lua bag export: %v\n%s", err, stderr.String())
		}
		request, failure := protocol.ReadRequest(bytes.NewReader(data))
		if failure != nil {
			t.Fatalf("bag export failed contract validation: %+v", failure)
		}
		if request.Trigger.Type != "bags" || !request.Snapshot.Complete {
			t.Fatalf("unexpected bag export: trigger=%+v snapshot=%+v", request.Trigger, request.Snapshot)
		}
		if len(request.Character.BagItems) != 2 || request.Character.BagItems[0].ID != 12618 ||
			request.Character.BagItems[0].EnchantID == nil || *request.Character.BagItems[0].EnchantID != 1891 ||
			request.Character.BagItems[1].ID != 18821 {
			t.Fatalf("unexpected bag items: %+v", request.Character.BagItems)
		}
	})
	for _, test := range []struct {
		mode, product, flag, code string
	}{
		{"--retail-sim", "wow_retail", "retail_ui_test_only", "invalid_request"},
		{"--testroll", "wow_forever", "loot_ui_test_only", "incomplete_snapshot"},
	} {
		t.Run(test.mode+" cannot become a simulation", func(t *testing.T) {
			data, err := exec.Command(lua, "tests/run.lua", test.mode).Output()
			if err != nil {
				t.Fatalf("Lua UI test request: %v", err)
			}
			var request protocol.Request
			if failure := protocol.DecodeObject(bytes.NewReader(data), &request); failure != nil {
				t.Fatal(failure)
			}
			if request.Client.Product != test.product || request.Snapshot.Complete {
				t.Fatalf("test request claimed supported input: %+v, %+v", request.Client, request.Snapshot)
			}
			found := false
			for _, flag := range request.Snapshot.UnsupportedFeatures {
				found = found || flag == test.flag
			}
			if !found {
				t.Fatalf("missing UI test marker %q: %+v", test.flag, request.Snapshot)
			}
			if _, failure := protocol.ReadRequest(bytes.NewReader(data)); failure == nil || failure.Code != test.code {
				t.Fatalf("UI test request accepted or wrong error: %v", failure)
			}
		})
	}
}

// The --reference-roll mode feeds the real addon's Sim output into the dashboard
// workflow smoke test; keep it a valid, complete Sim request for the chest roll.
func TestReferenceRollProducesACompleteSimRequest(t *testing.T) {
	var lua string
	for _, name := range []string{"lua5.1", "luajit", "lua"} {
		if path, err := exec.LookPath(name); err == nil {
			lua = path
			break
		}
	}
	if lua == "" {
		t.Skip("Lua not installed")
	}
	data, err := exec.Command(lua, "tests/run.lua", "--reference-roll").Output()
	if err != nil {
		t.Fatalf("Lua reference roll: %v", err)
	}
	request, failure := protocol.ReadRequest(bytes.NewReader(data))
	if failure != nil {
		t.Fatalf("reference roll failed contract validation: %+v", failure)
	}
	if request.Trigger.Type != "sim" || request.Trigger.RollID == nil || *request.Trigger.RollID != 1 ||
		request.Candidate.Item.ID != 12618 || request.Candidate.EquipLocation != "INVTYPE_CHEST" || !request.Snapshot.Complete {
		t.Fatalf("unexpected reference roll: trigger %+v candidate %+v snapshot %+v", request.Trigger, request.Candidate, request.Snapshot)
	}
}

// The Warrior export is the contract the class-generalization refactor must not
// change: the Lua output is compared byte for byte with saved copies. Regenerate
// deliberately (lua5.1 tests/run.lua --reference > tests/golden/reference.json, and
// likewise --reference-roll and --export) and review the diff.
func TestLuaWarriorOutputIsUnchanged(t *testing.T) {
	var lua string
	for _, name := range []string{"lua5.1", "luajit", "lua"} {
		if path, err := exec.LookPath(name); err == nil {
			lua = path
			break
		}
	}
	if lua == "" {
		t.Skip("Lua not installed")
	}
	for flag, golden := range map[string]string{"--reference": "reference.json", "--reference-roll": "reference-roll.json", "--export": "export.json"} {
		got, err := exec.Command(lua, "tests/run.lua", flag).Output()
		if err != nil {
			t.Fatalf("%s: %v", flag, err)
		}
		want, err := os.ReadFile(filepath.Join("tests", "golden", golden))
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("%s output changed from tests/golden/%s", flag, golden)
		}
	}
}

func luaPath(t *testing.T) string {
	t.Helper()
	for _, name := range []string{"lua5.1", "luajit", "lua"} {
		if path, err := exec.LookPath(name); err == nil {
			return path
		}
	}
	t.Skip("Lua not installed")
	return ""
}

// Every class's manual export decodes and validates. Only the worker decides what
// it can simulate, and for a class it recognizes but has not verified it says so
// instead of the addon marking the snapshot unsupported.
func TestEveryClassExportsAndTheWorkerNamesWhatIsNotVerifiedYet(t *testing.T) {
	lua := luaPath(t)
	runner := &worker.Runner{}
	for class, want := range map[string]string{
		"WARRIOR": "", "PALADIN": "", "HUNTER": "", "ROGUE": "",
		"PRIEST": "", "SHAMAN": "", "MAGE": "", "WARLOCK": "", "DRUID": "",
	} {
		data, err := exec.Command(lua, "tests/run.lua", "--export-class", class).Output()
		if err != nil {
			t.Fatalf("%s export: %v", class, err)
		}
		request, failure := protocol.ReadRequest(bytes.NewReader(data))
		if failure != nil {
			t.Fatalf("%s export failed contract validation: %+v", class, failure)
		}
		if !request.Snapshot.Complete || request.Character.Class != class || (request.Character.Warrior != nil) != (class == "WARRIOR") || (request.Character.Hunter != nil) != (class == "HUNTER") {
			t.Fatalf("%s: unexpected snapshot %+v", class, request.Snapshot)
		}
		if class == "WARRIOR" {
			continue
		}
		if listed := map[string]string{"ROGUE": "assassination, combat, subtlety", "HUNTER": "default, normal_weave, clean_weave, melee, turret, turret_multi, turret_hawk", "MAGE": "arcane, arcaneFireFill, ffb, deepFire, frost", "DRUID": "balance, feral_cat, feral_bear", "WARLOCK": "aff_wrack, demo_fire_brand, demo_shadow_brand, destro, sm_ruin", "PALADIN": "protection_paladin", "PRIEST": "shadow", "SHAMAN": "elemental, enhancement"}[class]; listed != "" {
			// Verified: an unknown rotation is refused with the rotations to pick from.
			_, failure = runner.ConvertExport(request, worker.ExportSettings{Rotation: "fire", Preset: "unbuffed-v1"})
			if failure == nil || failure.Code != "unsupported_export_settings" || !strings.Contains(failure.Message, listed) {
				t.Fatalf("%s: the worker must list the rotations to choose from: %+v", class, failure)
			}
			continue
		}
		_, failure = runner.ConvertExport(request, worker.ExportSettings{Rotation: "fire", Preset: "unbuffed-v1"})
		if failure == nil || failure.Code != "unsupported_character" || !strings.Contains(failure.Message, "recognized but not verified yet") || !strings.Contains(failure.Message, want) {
			t.Fatalf("%s: the worker must name what is not verified: %+v", class, failure)
		}
	}
}

// The addon reads a pet's training from the same spell IDs the worker maps to the engine's options.
func TestAddonAndWorkerAgreeOnPetTrainingSpellIDs(t *testing.T) {
	source, err := os.ReadFile("NeedSim/Character.lua")
	if err != nil {
		t.Fatal(err)
	}
	var addon []int
	for _, name := range []string{"PET_COBRA_REFLEXES", "PET_AGGRESSION_SPELLS", "PET_ATTACK_SPEED_SPELLS"} {
		match := regexp.MustCompile(`NS\.` + name + `\s*=\s*\{?([^}\n]*)\}?`).FindSubmatch(source)
		if match == nil {
			t.Fatalf("the addon's %s was not found", name)
		}
		for _, field := range strings.Split(string(match[1]), ",") {
			if field = strings.TrimSpace(field); field != "" {
				id, err := strconv.Atoi(field)
				if err != nil {
					t.Fatalf("%s: %v", name, err)
				}
				addon = append(addon, id)
			}
		}
	}
	sort.Ints(addon)
	if !reflect.DeepEqual(addon, worker.PetTrainingSpellIDs()) {
		t.Fatalf("addon pet spells %v differ from the worker's %v", addon, worker.PetTrainingSpellIDs())
	}
}

// The addon and the worker keep separate lists of client weapon SkillLine IDs; a
// skill the addon cannot read would be refused as missing, and one the worker does
// not know would be refused as unknown.
func TestAddonAndWorkerAgreeOnWeaponSkillLineIDs(t *testing.T) {
	source, err := os.ReadFile("NeedSim/Character.lua")
	if err != nil {
		t.Fatal(err)
	}
	match := regexp.MustCompile(`NS\.WEAPON_SKILL_IDS\s*=\s*\{([^}]*)\}`).FindSubmatch(source)
	if match == nil {
		t.Fatal("the addon's weapon skill list was not found")
	}
	var addon []int
	for _, field := range strings.Split(string(match[1]), ",") {
		if field = strings.TrimSpace(field); field != "" {
			id, err := strconv.Atoi(field)
			if err != nil {
				t.Fatal(err)
			}
			addon = append(addon, id)
		}
	}
	sort.Ints(addon)
	if !reflect.DeepEqual(addon, worker.WeaponSkillLineIDs()) {
		t.Fatalf("addon skill lines %v differ from the worker's %v", addon, worker.WeaponSkillLineIDs())
	}
}
