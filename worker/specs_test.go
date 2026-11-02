package worker

import (
	"encoding/json"
	"strings"
	"testing"

	"needsim/protocol"
)

func TestEveryClassHasSpecsAndOnlyChunk23SpecsAreVerified(t *testing.T) {
	classes := map[string]int{}
	verified := 0
	verifiedKeys := map[string]bool{"warrior/fury": true, "warrior/arms": true, "rogue/assassination": true, "rogue/combat": true, "rogue/subtlety": true, "hunter/default": true, "hunter/clean_weave": true, "hunter/melee": true, "hunter/turret": true, "hunter/turret_hawk": true, "mage/arcaneFrostFill": true, "mage/arcaneFireFill": true, "mage/ffb": true, "mage/deepFire": true, "mage/frost": true, "druid/balance": true, "warrior/protection": true, "priest/shadow_testing": true, "priest/smite_testing": true, "paladin/protection_paladin": true, "druid/feral_bear": true, "warlock/aff_wrack": true, "warlock/demo_fire_brand": true, "warlock/demo_shadow_brand": true, "warlock/destro": true, "warlock/sm_ruin": true}
	for _, spec := range specs {
		classes[spec.Class]++
		if spec.Verified {
			verified++
			if verifiedKeys[spec.Key()] == false {
				t.Fatalf("%s is verified without its own chunk", spec.Key())
			}
			if spec.Template == nil || spec.BuildOptions == nil || len(spec.Presets) == 0 {
				t.Fatalf("%s is verified but incomplete", spec.Key())
			}
		} else if spec.Chunk == "" {
			t.Fatalf("%s is unverified with no chunk planned", spec.Key())
		}
	}
	if len(classes) != 9 || verified != 26 {
		t.Fatalf("classes %v, verified %d", classes, verified)
	}
}

func TestResolveSpecNeverChoosesSilently(t *testing.T) {
	for _, key := range []string{"warrior/fury", "warrior/arms", "rogue/assassination", "rogue/combat", "rogue/subtlety", "hunter/default", "hunter/turret_hawk", "mage/ffb", "mage/deepFire"} {
		parts := strings.Split(key, "/")
		if spec, err := resolveSpec(strings.ToUpper(parts[0]), parts[1]); err != nil || spec.Key() != key {
			t.Fatalf("%s: %+v %v", key, spec, err)
		}
	}
	for _, tt := range []struct{ class, rotation, code, contains string }{
		{"SHAMAN", "elemental", "unsupported_character", "Shaman is recognized but not verified yet (planned in chunk 23, 24)"},
		{"PRIEST", "holy_discipline", "unsupported_export_settings", "only a gear planner in WoWSims Forever"},
		{"PALADIN", "holy", "unsupported_export_settings", "no simulation is planned"},
		{"DRUID", "restoration", "unsupported_export_settings", "only a gear planner"},
		{"SHAMAN", "restoration", "unsupported_export_settings", "only a gear planner"},
		{"MAGE", "fire", "unsupported_export_settings", "Verified for this class: arcaneFrostFill, arcaneFireFill, ffb, deepFire, frost"},
		{"WARRIOR", "", "unsupported_export_settings", "Verified for this class: arms, fury, protection"},
		{"ROGUE", "", "unsupported_export_settings", "Verified for this class: assassination, combat, subtlety"},
		{"SHAMAN", "fury", "unsupported_character", "Only level-60 Druid balance, feral_bear; Hunter clean_weave, default, melee, turret, turret_hawk; Mage arcaneFireFill, arcaneFrostFill, deepFire, ffb, frost; Paladin protection_paladin; Priest shadow_testing, smite_testing; Rogue assassination, combat, subtlety; Warlock aff_wrack, demo_fire_brand, demo_shadow_brand, destro, sm_ruin; Warrior arms, fury, protection"},
		{"DEATHKNIGHT", "unholy", "unsupported_character", "not one the engine"},
	} {
		_, err := resolveSpec(tt.class, tt.rotation)
		if err == nil || err.Code != tt.code || !strings.Contains(err.Message, tt.contains) {
			t.Fatalf("%s/%s: %+v", tt.class, tt.rotation, err)
		}
	}
}

func TestSpecsByTalentsReturnsCandidatesNotAnAnswer(t *testing.T) {
	names := func(class string, points ...int) string {
		var found []string
		for _, spec := range specsByTalents(class, points) {
			found = append(found, spec.Name)
		}
		return strings.Join(found, ",")
	}
	for _, tt := range []struct {
		class  string
		points []int
		want   string
	}{
		{"WARRIOR", []int{5, 31, 15}, "fury"},
		{"WARRIOR", []int{31, 5, 15}, "arms"},
		{"DRUID", []int{0, 31, 20}, "feral_cat,feral_bear"}, // cat and bear share the tree: explicit choice needed
		{"PRIEST", []int{31, 20, 0}, "shadow_testing,smite_testing,holy_discipline"},
		{"PRIEST", []int{0, 20, 31}, "shadow_testing,smite_testing"},
		{"WARRIOR", []int{20, 20, 11}, ""}, // a tie identifies nothing
		{"WARRIOR", []int{0, 0, 0}, ""},
	} {
		if got := names(tt.class, tt.points...); got != tt.want {
			t.Errorf("%s %v: %q, want %q", tt.class, tt.points, got, tt.want)
		}
	}
}

func TestNativeJobsOfUnverifiedSpecsAreRefused(t *testing.T) {
	request := comparisonRequest(t)
	for _, replace := range [][2]string{
		{`"ClassWarrior"`, `"ClassMage"`},
		{`"dpsWarrior"`, `"retributionPaladin"`},
	} {
		data := strings.Replace(string(request.Baseline.Input), replace[0], replace[1], 1)
		if data == string(request.Baseline.Input) {
			t.Fatalf("fixture lacks %s", replace[0])
		}
		job := *request.Baseline
		job.Input = []byte(data)
		if _, err := validateJob(&job); err == nil {
			t.Fatalf("native job with %s accepted", replace[1])
		}
	}
}

func TestJewelcraftingIsAcceptedButNotPassedToTheEngine(t *testing.T) {
	runner, request := importRunner(t)
	request.Character.Professions = []protocol.Profession{{ID: 755, Rank: 300}, {ID: 202, Rank: 300}}
	job, failure := runner.ConvertExport(request, furySettings)
	if failure != nil {
		t.Fatalf("a Jewelcrafter must be simulable: %+v", failure)
	}
	var native struct {
		Raid struct {
			Parties []struct {
				Players []map[string]any `json:"players"`
			} `json:"parties"`
		} `json:"raid"`
	}
	if err := json.Unmarshal(job.Input, &native); err != nil {
		t.Fatal(err)
	}
	player := native.Raid.Parties[0].Players[0]
	if player["profession1"] != "Engineering" || player["prof1Rank"] != float64(300) || player["profession2"] != nil || player["prof2Rank"] != nil {
		t.Fatalf("the native professions must stay contiguous without Jewelcrafting: %+v", player)
	}
	request.Character.Professions = []protocol.Profession{{ID: 755, Rank: 0}}
	if _, failure := runner.ConvertExport(request, furySettings); failure == nil {
		t.Fatal("an invalid Jewelcrafting rank was accepted")
	}
}
