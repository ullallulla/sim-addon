// Package fixtures provides saved development inputs, never simulated results.
package fixtures

import _ "embed"

//go:embed warrior-chest.v1.json
var warriorChest string

//go:embed warrior-fury.v1.json
var warriorFury string

//go:embed warrior-fury_2h.v1.json
var warriorFury2H string

//go:embed warrior-arms.v1.json
var warriorArms string

//go:embed rogue.v1.json
var rogue string

func Rogue() string { return rogue }

func WarriorFury() string { return warriorFury }

func WarriorFury2H() string { return warriorFury2H }

func WarriorArms() string { return warriorArms }

func WarriorChest() string { return warriorChest }

//go:embed hunter-default.v1.json
var hunterDefault string

//go:embed hunter-normal_weave.v1.json
var hunterNormalWeave string

//go:embed hunter-clean_weave.v1.json
var hunterCleanWeave string

//go:embed hunter-melee.v1.json
var hunterMelee string

//go:embed hunter-turret.v1.json
var hunterTurret string

//go:embed hunter-turret_multi.v1.json
var hunterTurretMulti string

//go:embed hunter-turret_hawk.v1.json
var hunterTurretHawk string

// Hunter returns the reference job of one of upstream's Hunter APLs, by APL name.
func Hunter(apl string) string {
	switch apl {
	case "default":
		return hunterDefault
	case "normal_weave":
		return hunterNormalWeave
	case "clean_weave":
		return hunterCleanWeave
	case "melee":
		return hunterMelee
	case "turret":
		return hunterTurret
	case "turret_multi":
		return hunterTurretMulti
	case "turret_hawk":
		return hunterTurretHawk
	}
	return ""
}

//go:embed mage-arcane.v1.json
var mageArcane string

//go:embed mage-arcaneFireFill.v1.json
var mageArcaneFireFill string

//go:embed mage-ffb.v1.json
var mageFFB string

//go:embed mage-deepFire.v1.json
var mageDeepFire string

//go:embed mage-frost.v1.json
var mageFrost string

// Mage returns the reference job of one of upstream's Mage APLs, by APL name.
func Mage(apl string) string {
	switch apl {
	case "arcane":
		return mageArcane
	case "arcaneFireFill":
		return mageArcaneFireFill
	case "ffb":
		return mageFFB
	case "deepFire":
		return mageDeepFire
	case "frost":
		return mageFrost
	}
	return ""
}

//go:embed druid-balance.v1.json
var druidBalance string

func DruidBalance() string { return druidBalance }

//go:embed priest-shadow.v1.json
var priestShadow string

func PriestShadow() string { return priestShadow }

//go:embed warlock-aff_wrack.v1.json
var warlockAffWrack string

//go:embed warlock-demo_fire_brand.v1.json
var warlockDemoFireBrand string

//go:embed warlock-demo_shadow_brand.v1.json
var warlockDemoShadowBrand string

//go:embed warlock-destro.v1.json
var warlockDestro string

//go:embed warlock-sm_ruin.v1.json
var warlockSmRuin string

// Warlock returns the reference job of one of upstream's Warlock builds, by build name.
func Warlock(build string) string {
	switch build {
	case "aff_wrack":
		return warlockAffWrack
	case "demo_fire_brand":
		return warlockDemoFireBrand
	case "demo_shadow_brand":
		return warlockDemoShadowBrand
	case "destro":
		return warlockDestro
	case "sm_ruin":
		return warlockSmRuin
	}
	return ""
}

//go:embed warrior-protection.v1.json
var warriorProtection string

func WarriorProtection() string { return warriorProtection }

//go:embed paladin-protection.v1.json
var paladinProtection string

func PaladinProtection() string { return paladinProtection }

//go:embed druid-feralbear.v1.json
var druidFeralBear string

func DruidFeralBear() string { return druidFeralBear }

//go:embed shaman-elemental_default.v1.json
var shamanElementalDefault string

func ShamanElemental() string { return shamanElementalDefault }

//go:embed paladin-retribution.v1.json
var paladinRetribution string

//go:embed paladin-uw_sor_sof.v1.json
var paladinUwSorSof string

//go:embed paladin-holy_shock.v1.json
var paladinHolyShock string

// Retribution returns the reference job of one of upstream's Retribution APLs, by rotation name.
func Retribution(rotation string) string {
	switch rotation {
	case "retribution":
		return paladinRetribution
	case "uw_sor_sof":
		return paladinUwSorSof
	case "holy_shock":
		return paladinHolyShock
	}
	return ""
}

//go:embed druid-feralcat.v1.json
var druidFeralCat string

func DruidFeralCat() string { return druidFeralCat }

//go:embed shaman-enhancement_default.v1.json
var shamanEnhancementDefault string

func ShamanEnhancement() string { return shamanEnhancementDefault }
