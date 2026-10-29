// Package fixtures provides saved development inputs, never simulated results.
package fixtures

import _ "embed"

//go:embed warrior-chest.v1.json
var warriorChest string

//go:embed warrior-fury.v1.json
var warriorFury string

func WarriorFury() string { return warriorFury }

func WarriorChest() string { return warriorChest }
