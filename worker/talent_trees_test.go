package worker

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"needsim/protocol"
	"needsim/worker/talents"
)

func TestClassTalentsForCoversEveryClassWithMetadataAndValidPresets(t *testing.T) {
	revision := pinnedRevision(t)
	for _, class := range talents.Classes {
		ct, failure := ClassTalentsFor(class)
		if failure != nil {
			t.Fatalf("%s: ClassTalentsFor failed: %+v", class, failure)
		}
		if ct.Class != strings.ToUpper(class) || ct.MaxPoints != 51 || len(ct.Trees) != 3 {
			t.Fatalf("%s: unexpected header: %+v", class, ct)
		}
		for treeIdx, tree := range ct.Trees {
			if tree.Name == "" || len(tree.Talents) == 0 {
				t.Fatalf("%s tree %d lacks name or talents", class, treeIdx)
			}
			for _, node := range tree.Talents {
				if node.Name == "" || node.Icon == "" || !strings.HasPrefix(node.IconURL, "/api/v1/spells/") || node.DefinitionID <= 0 || node.SpellID <= 0 || node.MaxRank <= 0 {
					t.Fatalf("%s tree %d has incomplete node: %+v", class, treeIdx, node)
				}
			}
		}
		if len(ct.Presets) == 0 {
			t.Fatalf("%s: expected at least one reference talent preset", class)
		}
		for _, preset := range ct.Presets {
			spec, specFailure := resolveSpec(ct.Class, preset.Rotation)
			if specFailure != nil {
				t.Fatalf("%s preset %s: resolveSpec failed: %+v", class, preset.Rotation, specFailure)
			}
			canonical, err := convertTalentString(preset.Talents, revision, spec)
			if err != nil {
				t.Fatalf("%s preset %s (%q) failed validation: %+v", class, preset.Rotation, preset.Talents, err)
			}
			if canonical != preset.Talents {
				t.Fatalf("%s preset %s not canonical: got %q, want %q", class, preset.Rotation, canonical, preset.Talents)
			}
		}
	}
	if _, failure := ClassTalentsFor("DEATHKNIGHT"); failure == nil || failure.Code != "unsupported_character" {
		t.Fatalf("unknown class must be rejected: %+v", failure)
	}
}

func TestTalentSpellInfoResolvesEmbeddedSpells(t *testing.T) {
	meta, ok := TalentSpellInfo(1310222) // Spearing Strike (Forever custom Warrior talent)
	if !ok || meta.Name != "Spearing Strike" || meta.Icon != "inv_spear_01" || meta.MaxRank != 1 {
		t.Fatalf("unexpected Spearing Strike metadata: ok=%v meta=%+v", ok, meta)
	}
	if _, ok := TalentSpellInfo(999999999); ok {
		t.Fatal("unknown spell should not be found")
	}
}

func TestRunOptionsTalentsNormalizationAndValidation(t *testing.T) {
	revision := pinnedRevision(t)
	normalized, failure := (&RunOptions{Talents: "3030321300200-0505300451221002310-000"}).Normalize(revision)
	if failure != nil {
		t.Fatalf("valid talents rejected: %+v", failure)
	}
	if normalized.Talents != "30303213002-050530045122100231" {
		t.Fatalf("unexpected canonical talents: %q", normalized.Talents)
	}
	for name, raw := range map[string]string{
		"letters":        "303a-05",
		"four trees":     "1-1-1-1",
		"zero points":    "000-00-0",
		"only dashes":    "--",
		"over 51 points": "999999",
		"too long":       strings.Repeat("1", 129),
	} {
		if _, failure := (&RunOptions{Talents: raw}).Normalize(revision); failure == nil {
			t.Errorf("%s (%q) should be rejected", name, raw)
		}
	}
}

func TestConvertExportAppliesCustomTalentsOverride(t *testing.T) {
	runner, request := importRunner(t)
	armsTalents := "30303213132215201-55050000002-2"
	// Even if the character's in-game export has 0 spent talents, a valid custom override succeeds.
	request.Character.Talents = []protocol.Talent{}

	settings := ExportSettings{
		Rotation: "fury",
		Preset:   "unbuffed-v1",
		Options:  &RunOptions{Talents: armsTalents},
	}
	job, failure := runner.ConvertExport(request, settings)
	if failure != nil {
		t.Fatalf("ConvertExport with custom talents failed: %+v", failure)
	}
	var native struct {
		Raid struct {
			Parties []struct {
				Players []struct {
					TalentsString string `json:"talentsString"`
				} `json:"players"`
			} `json:"parties"`
		} `json:"raid"`
	}
	if err := json.Unmarshal(job.Input, &native); err != nil {
		t.Fatal(err)
	}
	got := native.Raid.Parties[0].Players[0].TalentsString
	if got != armsTalents {
		t.Fatalf("native talentsString = %q, want %q", got, armsTalents)
	}

	comparison, compFailure := runner.ComparisonFromExport(request, settings)
	if compFailure != nil {
		t.Fatalf("ComparisonFromExport failed: %+v", compFailure)
	}
	wantNote := "Using custom talents (32/17/2) selected on the dashboard instead of the exported character's talents."
	if !slices.Contains(comparison.Assumptions, wantNote) {
		t.Fatalf("expected custom talents note %q in assumptions %v", wantNote, comparison.Assumptions)
	}

	for name, bad := range map[string]string{
		"exceeds max rank":       "4", // Improved Heroic Strike max is 3
		"broken tier":            "00000000000000001", // Mortal Strike without 30 points above
		"missing prerequisite":   "3530001", // Anger Management requires 3/3 Improved Tactical Mastery
		"too many tree entries":  strings.Repeat("0", 30) + "1",
	} {
		badSettings := ExportSettings{Rotation: "fury", Preset: "unbuffed-v1", Options: &RunOptions{Talents: bad}}
		if _, err := runner.ConvertExport(request, badSettings); err == nil || err.Code != "unsupported_export_settings" {
			t.Errorf("%s (%q): expected unsupported_export_settings, got %+v", name, bad, err)
		}
	}
}
