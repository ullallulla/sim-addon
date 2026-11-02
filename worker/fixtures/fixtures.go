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
