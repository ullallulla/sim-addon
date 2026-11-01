// Package classes holds the class equip rules of the pinned engine: armor
// proficiency, weapon types, ranged types and dual wield. The data is generated
// from sim/core/character_constants.go by scripts/class-capabilities; the rules
// below mirror the engine's own sim/core/bulk canEquipItem check.
package classes

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
)

//go:embed capabilities.v1.json
var capabilitiesJSON []byte

type WeaponType struct {
	Type      string `json:"type"`
	TwoHanded bool   `json:"two_handed"`
}

// Class describes what one class may equip. ArmorTypes is ordered best first.
type Class struct {
	ID          int          `json:"id"`
	ArmorTypes  []string     `json:"armor_types"`
	ArmorRanks  []int        `json:"armor_ranks"`
	WeaponTypes []WeaponType `json:"weapon_types"`
	Ranged      []string     `json:"ranged_weapon_types"`
	Skills      []string     `json:"weapon_skills"`
}

type Capabilities struct {
	Revision     string           `json:"engine_revision"`
	SourcePath   string           `json:"source_path"`
	SourceSHA256 string           `json:"source_sha256"`
	Classes      map[string]Class `json:"classes"`
	DualWield    []string         `json:"dual_wield_specs"`
	// SkillByType maps a weapon type to the skill it uses: "one_hand",
	// "two_hand" and "ranged" give engine skill names such as WeaponSkillAxes.
	SkillByType map[string]map[string]string `json:"weapon_skill_by_type"`
}

var (
	once         sync.Once
	capabilities *Capabilities
	armorRank    map[string]int
	loadErr      error
)

// Load decodes the embedded file once.
func Load() (*Capabilities, error) {
	once.Do(func() {
		var c Capabilities
		if err := json.Unmarshal(capabilitiesJSON, &c); err != nil {
			loadErr = fmt.Errorf("class capabilities: %w", err)
			return
		}
		ranks := map[string]int{}
		for name, class := range c.Classes {
			if len(class.ArmorTypes) == 0 || len(class.ArmorTypes) != len(class.ArmorRanks) || class.ID <= 0 {
				loadErr = fmt.Errorf("class capabilities: %s is incomplete", name)
				return
			}
			for i, armor := range class.ArmorTypes {
				ranks[armor] = class.ArmorRanks[i]
			}
		}
		capabilities, armorRank = &c, ranks
	})
	return capabilities, loadErr
}

// ByEngineName looks a class up by its engine name, such as "ClassWarrior".
func (c *Capabilities) ByEngineName(name string) (Class, bool) {
	class, ok := c.Classes[name]
	return class, ok
}

// CanWearArmor applies the engine's rule: the first listed armor type is the
// class's best, and anything of equal or lower rank may be worn. Items with no
// armor type (rings, trinkets, necks) are always allowed.
func (c Class) CanWearArmor(armorType string) bool {
	return armorRank[armorType] <= c.ArmorRanks[0]
}

// CanWieldWeapon reports whether the class can use a weapon type, and in two hands.
func (c Class) CanWieldWeapon(weaponType string, twoHanded bool) bool {
	for _, weapon := range c.WeaponTypes {
		if weapon.Type == weaponType {
			return !twoHanded || weapon.TwoHanded
		}
	}
	return false
}

func (c Class) CanUseRanged(rangedType string) bool {
	for _, ranged := range c.Ranged {
		if ranged == rangedType {
			return true
		}
	}
	return false
}

// SpecCanDualWield reports whether an engine spec (for example "SpecDpsWarrior")
// may hold a one-handed weapon in the off hand.
func (c *Capabilities) SpecCanDualWield(spec string) bool {
	for _, name := range c.DualWield {
		if name == spec {
			return true
		}
	}
	return false
}

// WeaponSkill names the skill a melee weapon uses, without the engine's
// "WeaponSkill" prefix (for example "TwoHandedAxes"), or "" if none applies.
func (c *Capabilities) WeaponSkill(weaponType string, twoHanded bool) string {
	table := "one_hand"
	if twoHanded {
		table = "two_hand"
	}
	return strings.TrimPrefix(c.SkillByType[table][weaponType], "WeaponSkill")
}

// RangedSkill names the skill a ranged weapon type uses, or "" if none applies.
func (c *Capabilities) RangedSkill(rangedType string) string {
	return strings.TrimPrefix(c.SkillByType["ranged"][rangedType], "WeaponSkill")
}
