package worker

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"needsim/protocol"
	"needsim/worker/classes"
)

// The shape check needs no database: IDs must be positive, lists are sorted and unique, and their length is bounded.
func TestConsumablesChoiceShape(t *testing.T) {
	got, failure := (&ConsumablesChoice{FlaskID: 13512, ElixirIDs: []int{13454, 13447, 13454}}).normalize()
	if failure != nil || len(got.ElixirIDs) != 2 || got.ElixirIDs[0] != 13447 {
		t.Fatalf("%+v %+v", got, failure)
	}
	if _, failure := (&ConsumablesChoice{FoodID: -1}).normalize(); failure == nil {
		t.Fatal("a negative ID must be refused")
	}
	many := make([]int, maxListedConsumables+1)
	for i := range many {
		many[i] = i + 1
	}
	if _, failure := (&ConsumablesChoice{ExtraIDs: many}).normalize(); failure == nil {
		t.Fatal("an over-long list must be refused")
	}
	if options, failure := (&RunOptions{Consumables: &ConsumablesChoice{}}).Normalize(pinnedRevision(t)); failure != nil || options == nil || options.Consumables == nil {
		t.Fatalf("an empty choice (no consumables) must survive normalizing: %+v %+v", options, failure)
	}
}

func consumablesRunner(t *testing.T) (*Runner, *itemCatalog) {
	t.Helper()
	cache := os.Getenv("NEEDSIM_ENGINE_CACHE")
	if cache == "" {
		t.Skip("set NEEDSIM_ENGINE_CACHE to read the pinned consumables")
	}
	runner, failure := New(context.Background(), Config{CacheDir: cache})
	if failure != nil {
		t.Fatal(failure)
	}
	catalog, failure := runner.loadCatalog()
	if failure != nil {
		t.Fatal(failure)
	}
	return runner, catalog
}

// Every rotation's reference set passes the same checks a person's choice does, with the template's own class and
// professions: the slot rules agree with how upstream fills ConsumesSpec. And the chooser offers each of its items in
// the slot the set puts it in.
func TestEveryReferenceSetFitsTheConsumableSlots(t *testing.T) {
	runner, catalog := consumablesRunner(t)
	_, options, failure := runner.ConsumableChoices()
	if failure != nil {
		t.Fatal(failure)
	}
	offered := map[string]bool{}
	for _, option := range options {
		for _, slot := range option.Slots {
			offered[slot+":"+itoa(option.ID)] = true
		}
	}
	capabilities, err := classes.Load()
	if err != nil {
		t.Fatal(err)
	}
	professionIDs := map[string]int{}
	for id, name := range professions {
		professionIDs[name] = id
	}
	checked := 0
	for _, spec := range specs {
		if !spec.Verified || spec.GearPlannerOnly() {
			continue
		}
		player, err := templatePlayer(spec)
		if err != nil {
			t.Fatal(err)
		}
		native, _ := player["consumables"].(map[string]any)
		if len(native) == 0 {
			continue
		}
		class, known := capabilities.ByEngineName(spec.EngineClass)
		if !known {
			t.Fatalf("%s: unknown class %s", spec.Key(), spec.EngineClass)
		}
		var held []protocol.Profession
		for _, field := range []string{"profession1", "profession2"} {
			if name, ok := player[field].(string); ok && professionIDs[name] != 0 {
				held = append(held, protocol.Profession{ID: professionIDs[name], Rank: 300})
			}
		}
		choice := choiceFrom(native)
		if _, failure := choice.native(catalog, class.ID, held); failure != nil {
			if spec.ExplosiveNeedsNoEngineering && strings.Contains(failure.Message, "needs Engineering") {
				continue // upstream's Balance suite runs SAF-T dynamite without Engineering (docs/TODO_LATER.md)
			}
			t.Errorf("%s: its reference set is refused: %s", spec.Key(), failure.Message)
			continue
		}
		for field, ids := range choice.fields() {
			for _, id := range ids {
				if !offered[field+":"+itoa(id)] {
					t.Errorf("%s: %s %d is in the reference set but not offered in that slot", spec.Key(), field, id)
				}
			}
		}
		checked++
	}
	if checked < 20 {
		t.Fatalf("only %d reference sets checked", checked)
	}
	// Elemental Sharpening Stone (18262) is offered as a common choice in both weapon imbue slots.
	foundESS := false
	for _, option := range options {
		if option.ID != 18262 {
			continue
		}
		foundESS = true
		if strings.Join(option.Common, ",") != "mhImbueId,ohImbueId" {
			t.Fatalf("Elemental Sharpening Stone common slots = %v, want [mhImbueId ohImbueId]", option.Common)
		}
	}
	if !foundESS {
		t.Fatal("Elemental Sharpening Stone (18262) missing from ConsumableChoices")
	}
}

// A choice is refused, with the item named, when the item is unknown, in the wrong slot, for another class, or needs a
// profession the character lacks.
func TestConsumableChoicesAreCheckedAgainstTheCharacter(t *testing.T) {
	_, catalog := consumablesRunner(t)
	const warrior, rogue = 1, 4
	engineering := []protocol.Profession{{ID: 202, Rank: 300}}
	poison := 0
	for id, item := range catalog.consumables {
		if item.Type == consumableWeaponImbue && len(item.Classes) == 1 && item.Classes[0] == rogue {
			poison = id
			break
		}
	}
	if poison == 0 {
		t.Fatal("no Rogue-only weapon imbue (poison) in the database")
	}
	sapper := 10646 // Goblin Sapper Charge: an extra that needs Engineering
	if item, ok := catalog.consumables[sapper]; !ok || item.Profession != "Engineering" {
		t.Fatalf("Goblin Sapper Charge: %+v", catalog.consumables[sapper])
	}
	for name, tt := range map[string]struct {
		choice ConsumablesChoice
		held   []protocol.Profession
		class  int
		refuse string
	}{
		"unknown":          {ConsumablesChoice{FlaskID: 999999}, nil, warrior, "does not know consumable"},
		"wrong slot":       {ConsumablesChoice{FlaskID: 13444}, nil, warrior, "does not go in the Flask slot"},
		"other class":      {ConsumablesChoice{MHWeaponImbueID: poison}, nil, warrior, "cannot be used by this class"},
		"needs profession": {ConsumablesChoice{ExtraIDs: []int{sapper}}, nil, warrior, "needs Engineering"},
		"fine":             {ConsumablesChoice{FlaskID: 13512, ResourcePotID: 13444, ExtraIDs: []int{sapper}}, engineering, warrior, ""},
		"rogue poison":     {ConsumablesChoice{MHWeaponImbueID: poison}, nil, rogue, ""},
	} {
		native, failure := tt.choice.native(catalog, tt.class, tt.held)
		switch {
		case tt.refuse == "" && failure != nil:
			t.Errorf("%s: refused: %s", name, failure.Message)
		case tt.refuse != "" && (failure == nil || !strings.Contains(failure.Message, tt.refuse)):
			t.Errorf("%s: want a refusal saying %q, got %+v", name, tt.refuse, failure)
		case tt.refuse == "" && name == "fine" && (native["flaskId"] != 13512 || len(native["extraIds"].([]any)) != 1):
			t.Errorf("%s: native %v", name, native)
		}
	}
}

// Chosen consumables replace the preset's in the converted job, and the comparison says they were chosen.
func TestChosenConsumablesReachTheJob(t *testing.T) {
	runner, _ := consumablesRunner(t)
	request := exportRequest(t)
	settings := ExportSettings{Rotation: "fury", Preset: "fury-reference-v1", Options: &RunOptions{Consumables: &ConsumablesChoice{FlaskID: 13512, ElixirIDs: []int{13452}}}}
	comparison, failure := runner.ComparisonFromExport(request, settings)
	if failure != nil {
		t.Fatalf("%+v %+v", failure, failure.Issues)
	}
	var input struct {
		Raid struct {
			Parties []struct {
				Players []struct {
					Consumables map[string]any `json:"consumables"`
				} `json:"players"`
			} `json:"parties"`
		} `json:"raid"`
	}
	if err := json.Unmarshal(comparison.Baseline.Input, &input); err != nil {
		t.Fatal(err)
	}
	got := input.Raid.Parties[0].Players[0].Consumables
	if len(got) != 2 || got["flaskId"] != float64(13512) {
		t.Fatalf("the preset's consumables were not replaced: %v", got)
	}
	if !strings.Contains(strings.Join(comparison.Assumptions, " "), "chosen on the dashboard (2)") {
		t.Fatalf("assumptions do not say the consumables were chosen: %v", comparison.Assumptions)
	}
	// None at all is a choice too: an empty set removes the preset's consumables.
	settings.Options.Consumables = &ConsumablesChoice{}
	comparison, failure = runner.ComparisonFromExport(request, settings)
	if failure != nil {
		t.Fatal(failure)
	}
	var emptied struct {
		Raid struct {
			Parties []struct {
				Players []struct {
					Consumables map[string]any `json:"consumables"`
				} `json:"players"`
			} `json:"parties"`
		} `json:"raid"`
	}
	_ = json.Unmarshal(comparison.Baseline.Input, &emptied)
	if left := emptied.Raid.Parties[0].Players[0].Consumables; len(left) != 0 {
		t.Fatalf("an empty choice kept consumables: %v", left)
	}
	// Replacing the reference preset's consumables must not require Engineering 300
	// when the character's chosen consumables (or none) don't need Engineering.
	noEng := exportRequest(t)
	noEng.Character.Professions = []protocol.Profession{{ID: 164, Rank: 300}, {ID: 186, Rank: 300}}
	for _, choice := range []*ConsumablesChoice{{}, {FlaskID: 13512}} {
		custom := ExportSettings{Rotation: "fury", Preset: "fury-reference-v1", Options: &RunOptions{Consumables: choice}}
		if _, failure := runner.ComparisonFromExport(noEng, custom); failure != nil {
			t.Fatalf("non-engineer rejected when overriding reference consumables with %+v: %+v", choice, failure)
		}
	}
}
