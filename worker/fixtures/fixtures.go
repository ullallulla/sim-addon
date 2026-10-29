// Package fixtures provides saved development inputs, never simulated results.
package fixtures

import _ "embed"

//go:embed warrior-chest.v1.json
var warriorChest string

func WarriorChest() string { return warriorChest }
