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
	verifiedKeys := map[string]bool{"warrior/fury": true, "warrior/arms": true, "rogue/assassination": true, "rogue/combat": true, "rogue/subtlety": true}
	for _, spec := range specs {
		classes[spec.Class]++
		if spec.Verified {
			verified++
			if verifiedKeys[spec.Key()] == false {
				t.Fatalf("%s is verified without its own chunk", spec.Key())
			}
			if spec.Template == nil || spec.BuildOptions == nil || len(spec.Presets) == 0 || (spec.Requires == nil && spec.Class != "ROGUE") || spec.Loadout == "" {
				t.Fatalf("%s is verified but incomplete", spec.Key())
			}
		} else if spec.Chunk == "" {
			t.Fatalf("%s is unverified with no chunk planned", spec.Key())
		}
	}
	if len(classes) != 9 || verified != 5 {
		t.Fatalf("classes %v, verified %d", classes, verified)
	}
}

func TestResolveSpecNeverChoosesSilently(t *testing.T) {
	for _, key := range []string{"warrior/fury", "warrior/arms", "rogue/assassination", "rogue/combat", "rogue/subtlety"} {
		parts := strings.Split(key, "/")
		if spec, err := resolveSpec(strings.ToUpper(parts[0]), parts[1]); err != nil || spec.Key() != key {
			t.Fatalf("%s: %+v %v", key, spec, err)
		}
	}
	for _, tt := range []struct{ class, rotation, code, contains string }{
		{"WARRIOR", "protection", "unsupported_export_settings", "not verified yet (planned in chunk 25)"},
		{"MAGE", "fire", "unsupported_character", "Mage is recognized but not verified yet (planned in chunk 24)"},
		{"PRIEST", "holy_discipline", "unsupported_character", "chunk 24, 25"},
		{"WARRIOR", "", "unsupported_export_settings", "Verified for this class: arms, fury"},
		{"ROGUE", "", "unsupported_export_settings", "Verified for this class: assassination, combat, subtlety"},
		{"MAGE", "fury", "unsupported_character", "Only level-60 Rogue assassination, combat, subtlety; Warrior arms, fury"},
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
		{"PRIEST", []int{31, 20, 0}, "holy_discipline"},
		{"PRIEST", []int{0, 20, 31}, "shadow"},
		{"HUNTER", []int{10, 10, 31}, "survival"},
		{"WARRIOR", []int{20, 20, 11}, ""}, // a tie identifies nothing
		{"WARRIOR", []int{0, 0, 0}, ""},
	} {
		if got := names(tt.class, tt.points...); got != tt.want {
			t.Errorf("%s %v: %q, want %q", tt.class, tt.points, got, tt.want)
		}
	}
}

func TestTalentsOfAnotherSpecAreNamedInTheRefusal(t *testing.T) {
	runner, request := importRunner(t)
	// Move the build out of the Fury tree: the Bloodthirst requirement must fail
	// and the message must say what the talents look like.
	for i := range request.Character.Talents {
		if request.Character.Talents[i].SpellID == bloodthirstSpellID {
			request.Character.Talents = append(request.Character.Talents[:i], request.Character.Talents[i+1:]...)
			break
		}
	}
	_, err := runner.ConvertExport(request, furySettings)
	if err == nil || err.Code != "unsupported_export" || !strings.Contains(err.Issues[0].Message, "requires Bloodthirst") {
		t.Fatalf("a Fury build without Bloodthirst must be refused with a reason: %+v", err)
	}
}

func TestNativeJobsOfUnverifiedSpecsAreRefused(t *testing.T) {
	request := comparisonRequest(t)
	for _, replace := range [][2]string{
		{`"ClassWarrior"`, `"ClassMage"`},
		{`"dpsWarrior"`, `"protectionWarrior"`},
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

func TestARotationMixUpSaysWhichRotationToSelect(t *testing.T) {
	// A Fury build under the Arms rotation, and an Arms build under Fury: both are
	// settings mistakes with a plain remedy, not unsupported characters.
	runner, request := importRunner(t)
	_, err := runner.ConvertExport(request, ExportSettings{Rotation: "arms", Preset: "unbuffed-v1"})
	if err == nil || err.Code != "unsupported_export_settings" || !strings.Contains(err.Message, "look like Fury, not Arms; select the Fury rotation") {
		t.Fatalf("a Fury build under Arms must say to select Fury: %+v", err)
	}
	armsRunner, armsRequest := armsRunner(t)
	_, err = armsRunner.ConvertExport(armsRequest, ExportSettings{Rotation: "fury", Preset: "unbuffed-v1"})
	if err == nil || err.Code != "unsupported_export_settings" || !strings.Contains(err.Message, "look like Arms, not Fury; select the Arms rotation") {
		t.Fatalf("an Arms build under Fury must say to select Arms: %+v", err)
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
