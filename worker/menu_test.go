package worker

import "testing"

// The dashboard's menu offers every verified spec that can be simulated exactly
// once, nothing else, and each with the registry's own presets.
func TestRotationMenuMatchesTheRegistry(t *testing.T) {
	groups, failure := RotationMenu()
	if failure != nil {
		t.Fatal(failure)
	}
	seen := map[string]int{}
	for _, group := range groups {
		if group.Label == "" || len(group.Rotations) == 0 {
			t.Fatalf("an empty or unnamed group: %+v", group)
		}
		for _, rotation := range group.Rotations {
			seen[rotation.Name]++
			spec, found := menuSpec(rotation.Name)
			if !found || rotation.Label == "" || rotation.Class != spec.Class || rotation.Tank != spec.Tank {
				t.Fatalf("%s does not match the registry: %+v", rotation.Name, rotation)
			}
			if len(rotation.Presets) != len(spec.Presets) {
				t.Fatalf("%s: presets %+v, registry %+v", rotation.Name, rotation.Presets, spec.Presets)
			}
			for i, preset := range rotation.Presets {
				if preset.Name != spec.Presets[i].Name || preset.Consumables != spec.Presets[i].Consumables || preset.Label == "" ||
					(preset.NeedsEngineering && !preset.Consumables) {
					t.Fatalf("%s preset %d: %+v", rotation.Name, i, preset)
				}
			}
		}
	}
	// Every menu entry was checked above to be a verified, simulatable spec; each such
	// spec must also be offered, exactly once.
	for _, spec := range specs {
		if spec.Verified && !spec.GearPlannerOnly() && seen[spec.Name] != 1 {
			t.Fatalf("%s appears %d times in the menu, want once", spec.Key(), seen[spec.Name])
		}
	}
}

// The labels say what conversion enforces: a Rogue's reference has its poisons and no
// unbuffed preset, and the references with Engineering consumables need Engineering 300 (Enhancement's
// regained its explosive when it moved to defaults.siml at engine 16b2294).
func TestRotationMenuPresetFacts(t *testing.T) {
	groups, failure := RotationMenu()
	if failure != nil {
		t.Fatal(failure)
	}
	byName := map[string]MenuRotation{}
	for _, group := range groups {
		for _, rotation := range group.Rotations {
			byName[rotation.Name] = rotation
		}
	}
	if presets := byName["combat"].Presets; len(presets) != 1 || presets[0].Label != "Reference consumables and poisons" {
		t.Fatalf("combat: %+v", presets)
	}
	for name, engineering := range map[string]bool{"fury": true, "protection": true, "enhancement": true, "balance": false, "retribution": false} {
		if got := byName[name].Presets[0]; got.NeedsEngineering != engineering {
			t.Fatalf("%s reference needs Engineering = %v, want %v (%+v)", name, got.NeedsEngineering, engineering, got)
		}
	}
	for _, tank := range []string{"protection", "protection_paladin", "feral_bear"} {
		if !byName[tank].Tank {
			t.Fatalf("%s must be a tank", tank)
		}
	}
}
