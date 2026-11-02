// Package fixtures provides saved development inputs, never simulated results.
package fixtures

import _ "embed"

//go:embed warrior-chest.v1.json
var warriorChest string

//go:embed warrior-fury.v1.json
var warriorFury string

//go:embed warrior-arms.v1.json
var warriorArms string

//go:embed rogue.v1.json
var rogue string

func Rogue() string { return rogue }

func WarriorFury() string { return warriorFury }

func WarriorArms() string { return warriorArms }

func WarriorChest() string { return warriorChest }

//go:embed hunter-default.v1.json
var hunterDefault string

//go:embed hunter-clean_weave.v1.json
var hunterCleanWeave string

//go:embed hunter-melee.v1.json
var hunterMelee string

//go:embed hunter-turret.v1.json
var hunterTurret string

//go:embed hunter-turret_hawk.v1.json
var hunterTurretHawk string

// Hunter returns the reference job of one of upstream's Hunter APLs, by APL name.
func Hunter(apl string) string {
	switch apl {
	case "default":
		return hunterDefault
	case "clean_weave":
		return hunterCleanWeave
	case "melee":
		return hunterMelee
	case "turret":
		return hunterTurret
	case "turret_hawk":
		return hunterTurretHawk
	}
	return ""
}

//go:embed mage-arcaneFrostFill.v1.json
var mageArcaneFrostFill string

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
	case "arcaneFrostFill":
		return mageArcaneFrostFill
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
