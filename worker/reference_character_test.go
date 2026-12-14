package worker

import "testing"

func TestCharacterBuilderMetadataCoversAllVerifiedSpecs(t *testing.T) {
	meta, err := CharacterBuilderMetadata()
	if err != nil {
		t.Fatalf("CharacterBuilderMetadata failed: %v", err)
	}
	if len(meta.Classes) != 9 {
		t.Fatalf("expected 9 classes, got %d", len(meta.Classes))
	}
	if len(meta.Races) != 8 {
		t.Fatalf("expected 8 races, got %d", len(meta.Races))
	}
	if len(meta.Professions) == 0 || len(meta.Hunter.Arrows) == 0 || len(meta.Hunter.Quivers) == 0 || len(meta.Hunter.PetFamilies) == 0 {
		t.Fatalf("incomplete builder options: %+v", meta)
	}
	expected := 0
	for _, s := range specs {
		if s.Verified && !s.GearPlannerOnly() {
			expected++
		}
	}
	if len(meta.Specs) != expected {
		t.Fatalf("expected %d verified specs, got %d", expected, len(meta.Specs))
	}
	for _, s := range meta.Specs {
		if s.Class == "" || s.Rotation == "" || s.RaceID <= 0 || s.Talents == "" {
			t.Fatalf("incomplete spec summary: %+v", s)
		}
		res, buildErr := BuildCharacterExportOffline(&CharacterBuildRequest{
			Class:    s.Class,
			Rotation: s.Rotation,
		})
		if buildErr != nil {
			t.Fatalf("BuildCharacterExportOffline(%s/%s) failed: %v", s.Class, s.Rotation, buildErr)
		}
		if valErr := res.Export.Validate(); valErr != nil {
			t.Fatalf("offline export for %s/%s failed Validate: %v", s.Class, s.Rotation, valErr)
		}
		if res.Export.Character.Class != s.Class || res.Rotation != s.Rotation {
			t.Fatalf("unexpected identity for %s/%s: %+v", s.Class, s.Rotation, res)
		}
	}
}

func TestCharacterBuilderRejectsInvalidCombinations(t *testing.T) {
	if _, err := BuildCharacterExportOffline(&CharacterBuildRequest{
		Class: "DRUID", Rotation: "balance", RaceID: 1, // Human cannot be Druid
	}); err == nil {
		t.Fatal("expected error for Human Druid")
	}
	if _, err := BuildCharacterExportOffline(&CharacterBuildRequest{
		Class: "WARRIOR", Rotation: "fury", Professions: []int{202, 202},
	}); err == nil {
		t.Fatal("expected error for duplicate professions")
	}
	if _, err := BuildCharacterExportOffline(&CharacterBuildRequest{
		Class: "WARRIOR", Rotation: "fury", GearMode: "invalid",
	}); err == nil {
		t.Fatal("expected error for invalid gear_mode")
	}
	if _, err := BuildCharacterExportOffline(&CharacterBuildRequest{
		Class: "WARRIOR", Rotation: "fury", Talents: "999999999",
	}); err == nil {
		t.Fatal("expected error for invalid talent string")
	}
}

func TestCharacterBuilderAllReferenceSpecsConvertWithEngine(t *testing.T) {
	runner := realEngineRunner(t)
	meta, err := CharacterBuilderMetadata()
	if err != nil {
		t.Fatalf("CharacterBuilderMetadata failed: %v", err)
	}
	for _, s := range meta.Specs {
		t.Run(s.Class+"_"+s.Rotation, func(t *testing.T) {
			built, buildErr := runner.BuildCharacterExport(&CharacterBuildRequest{
				Class:    s.Class,
				Rotation: s.Rotation,
			})
			if buildErr != nil {
				t.Fatalf("BuildCharacterExport failed: %v", buildErr)
			}
			if len(built.Warnings) > 0 {
				t.Logf("warnings for %s/%s: %v", s.Class, s.Rotation, built.Warnings)
			}
			baseline, baseErr := runner.BaselineFromExport(built.Export, ExportSettings{
				Rotation: built.Rotation,
				Preset:   built.Preset,
			})
			if baseErr != nil {
				t.Fatalf("BaselineFromExport failed: %v", baseErr)
			}
			if baseline.Job == nil || baseline.Job.CharacterLevel != 60 {
				t.Fatalf("unexpected baseline job: %+v", baseline)
			}
			insp, inspErr := runner.InspectExport(built.Export)
			if inspErr != nil {
				t.Fatalf("InspectExport failed: %v", inspErr)
			}
			if insp.Class != s.Class {
				t.Fatalf("expected class %s, got %s", s.Class, insp.Class)
			}
		})
	}
}

func TestCharacterBuilderOverridesAndCandidate(t *testing.T) {
	runner := realEngineRunner(t)

	// Custom Human Fury Warrior with Battle Shout Rank 7, empty professions (switches to unbuffed preset), custom talents, and a candidate chest drop.
	bs7 := true
	built, err := runner.BuildCharacterExport(&CharacterBuildRequest{
		Class:            "WARRIOR",
		Rotation:         "fury",
		RaceID:           1, // Human (Alliance)
		Professions:      []int{},
		ProfessionsSet:   true,
		Talents:          "30303213132215201-55050000002-2",
		BattleShoutRank7: &bs7,
		Candidate:        &BuilderCandidateInput{ItemID: 12618}, // Enchanted Thorium Breastplate
	})
	if err != nil {
		t.Fatalf("BuildCharacterExport failed: %v", err)
	}
	if built.Export.Character.RaceID != 1 || built.Export.Character.Faction != "alliance" {
		t.Fatalf("expected Human Alliance, got race=%d faction=%s", built.Export.Character.RaceID, built.Export.Character.Faction)
	}
	if built.Preset != "unbuffed-v1" {
		t.Fatalf("expected unbuffed-v1 preset without Engineering, got %q", built.Preset)
	}
	if built.Export.Character.Warrior == nil || built.Export.Character.Warrior.HasBattleShoutRank7 == nil || !*built.Export.Character.Warrior.HasBattleShoutRank7 {
		t.Fatalf("expected Battle Shout Rank 7 = true, got %+v", built.Export.Character.Warrior)
	}
	comp, compErr := runner.ComparisonFromExport(built.Export, ExportSettings{
		Rotation: built.Rotation,
		Preset:   built.Preset,
	})
	if compErr != nil {
		t.Fatalf("ComparisonFromExport failed: %v", compErr)
	}
	if comp.Candidate.ItemID != 12618 {
		t.Fatalf("unexpected candidate item ID: %d", comp.Candidate.ItemID)
	}

	// Empty gear mode converts cleanly for Gear Optimizer.
	emptyBuilt, emptyErr := runner.BuildCharacterExport(&CharacterBuildRequest{
		Class:    "MAGE",
		Rotation: "frost",
		RaceID:   5, // Undead
		GearMode: "empty",
	})
	if emptyErr != nil {
		t.Fatalf("empty gear BuildCharacterExport failed: %v", emptyErr)
	}
	if _, convErr := runner.ConvertExport(emptyBuilt.Export, ExportSettings{
		Rotation: emptyBuilt.Rotation,
		Preset:   emptyBuilt.Preset,
	}); convErr != nil {
		t.Fatalf("empty gear ConvertExport failed: %v", convErr)
	}

	// Hunter custom options (Cat pet + Cobra Reflexes + Faster Attack VII).
	ammo := 274387
	quiver := 8217
	pet := "cat"
	cobra := true
	speed := 1263110
	hunterBuilt, hunterErr := runner.BuildCharacterExport(&CharacterBuildRequest{
		Class:    "HUNTER",
		Rotation: "default",
		RaceID:   4, // Night Elf
		Hunter: &BuilderHunterInput{
			AmmoItemID:         &ammo,
			QuiverItemID:       &quiver,
			PetFamily:          &pet,
			CobraReflexes:      &cobra,
			AttackSpeedSpellID: &speed,
		},
	})
	if hunterErr != nil {
		t.Fatalf("hunter BuildCharacterExport failed: %v", hunterErr)
	}
	if _, convErr := runner.ConvertExport(hunterBuilt.Export, ExportSettings{
		Rotation: hunterBuilt.Rotation,
		Preset:   hunterBuilt.Preset,
	}); convErr != nil {
		t.Fatalf("hunter ConvertExport failed: %v", convErr)
	}

	// Comparable slot search returns chest/ring/trinket/weapon/ranged items.
	items, searchErr := runner.SearchItems(ItemSearchFilter{
		Class:    "WARRIOR",
		Rotation: "fury",
		Slot:     "comparable",
		Query:    "Thorium",
		Faction:  "alliance",
		Limit:    15,
	})
	if searchErr != nil {
		t.Fatalf("SearchItems comparable failed: %v", searchErr)
	}
	if len(items) == 0 {
		t.Fatal("expected comparable items matching Thorium")
	}
}

