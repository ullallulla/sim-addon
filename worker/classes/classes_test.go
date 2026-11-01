package classes

import "testing"

func TestEmbeddedCapabilitiesMatchTheEngineRules(t *testing.T) {
	capabilities, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(capabilities.Classes) != 9 || capabilities.Revision == "" || capabilities.SourceSHA256 == "" {
		t.Fatalf("unexpected capabilities: %d classes", len(capabilities.Classes))
	}
	warrior, _ := capabilities.ByEngineName("ClassWarrior")
	mage, _ := capabilities.ByEngineName("ClassMage")
	hunter, _ := capabilities.ByEngineName("ClassHunter")
	if warrior.ID != 1 || mage.ID != 8 {
		t.Fatalf("class IDs: warrior %d, mage %d", warrior.ID, mage.ID)
	}
	for _, tt := range []struct {
		name string
		got  bool
		want bool
	}{
		{"warrior wears plate", warrior.CanWearArmor("ArmorTypePlate"), true},
		{"warrior wears cloth", warrior.CanWearArmor("ArmorTypeCloth"), true},
		{"mage cannot wear mail", mage.CanWearArmor("ArmorTypeMail"), false},
		{"mage wears cloth", mage.CanWearArmor("ArmorTypeCloth"), true},
		{"hunter cannot wear plate", hunter.CanWearArmor("ArmorTypePlate"), false},
		{"rings have no armor type", mage.CanWearArmor("ArmorTypeUnknown"), true},
		{"warrior wields a two-hand axe", warrior.CanWieldWeapon("WeaponTypeAxe", true), true},
		{"mage cannot wield an axe", mage.CanWieldWeapon("WeaponTypeAxe", false), false},
		{"mage sword is one-handed only", mage.CanWieldWeapon("WeaponTypeSword", true), false},
		{"warrior uses a bow", warrior.CanUseRanged("RangedWeaponTypeBow"), true},
		{"warrior cannot use a wand", warrior.CanUseRanged("RangedWeaponTypeWand"), false},
		{"dual wield by spec", capabilities.SpecCanDualWield("SpecDpsWarrior") && !capabilities.SpecCanDualWield("SpecMage"), true},
	} {
		if tt.got != tt.want {
			t.Errorf("%s: got %v", tt.name, tt.got)
		}
	}
}
