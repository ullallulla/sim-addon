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
