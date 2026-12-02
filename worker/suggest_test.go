package worker

import (
	"os"
	"slices"
	"testing"

	"needsim/protocol"
)

func readExportFixture(t *testing.T, name string) *protocol.Request {
	t.Helper()
	file, err := os.Open("../fixtures/" + name)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	request, failure := protocol.ReadRequest(file)
	if failure != nil {
		t.Fatalf("%s: %+v", name, failure)
	}
	return request
}

// Every committed export is suggested the rotation it was made for, first when its
// talent tree belongs to one spec.
func TestEachExportIsSuggestedItsRotation(t *testing.T) {
	for file, want := range map[string]struct {
		rotation string
		first    bool
	}{
		"warrior-export.v1.json":            {"fury", true},
		"warrior-arms-export.v1.json":       {"arms", true},
		"protection-export.v1.json":         {"protection", true},
		"rogue-export.v1.json":              {"subtlety", true}, // upstream's DefaultTalents are 12/8/31 since engine f6ef2e6
		"balance-export.v1.json":            {"balance", true},
		"feralcat-export.v1.json":           {"feral_cat", true},
		"feralbear-export.v1.json":          {"feral_bear", false}, // the feral tree holds both forms
		"paladin-protection-export.v1.json": {"protection_paladin", true},
		"retribution-export.v1.json":        {"retribution", true},
		"elemental-export.v1.json":          {"elemental", true},
		"enhancement-export.v1.json":        {"enhancement", true},
		"priest-export.v1.json":             {"shadow", true},
		"hunter-export.v1.json":             {"default", true},
		"mage-export.v1.json":               {"arcane", false}, // every tree runs every Mage rotation
		"warlock-export.v1.json":            {"destro", false},
	} {
		suggestion, failure := SuggestRotations(readExportFixture(t, file))
		if failure != nil {
			t.Fatalf("%s: %+v", file, failure)
		}
		if !suggestion.ByTalents || len(suggestion.TreePoints) != 3 || !slices.Contains(suggestion.Rotations, want.rotation) ||
			(want.first && suggestion.Rotations[0] != want.rotation) {
			t.Fatalf("%s: want %s (first=%v), got %+v", file, want.rotation, want.first, suggestion)
		}
		for _, name := range suggestion.Rotations {
			spec, failure := resolveSpec(suggestion.Class, name)
			if failure != nil || !spec.Verified {
				t.Fatalf("%s: suggested %s, which cannot be run: %+v", file, name, failure)
			}
		}
	}
}

func TestSuggestionWithoutADominantTreeOrAClass(t *testing.T) {
	request := readExportFixture(t, "warrior-export.v1.json")
	request.Character.Talents = nil
	suggestion, failure := SuggestRotations(request)
	if failure != nil || suggestion.ByTalents || !slices.Equal(suggestion.Rotations, []string{"arms", "fury", "fury_2h", "protection"}) {
		t.Fatalf("no talents must list the whole class: %+v %+v", suggestion, failure)
	}
	request.Character.Class = "MONK"
	if suggestion, failure = SuggestRotations(request); failure != nil || len(suggestion.Rotations) != 0 || suggestion.Rotations == nil {
		t.Fatalf("an unknown class suggests nothing (as an empty list): %+v %+v", suggestion, failure)
	}
	if _, failure := SuggestRotations(nil); failure == nil {
		t.Fatal("a missing export must be refused")
	}
}
