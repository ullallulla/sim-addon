// Package fixtures embeds the reference export the dashboard offers as "Try an example": a genuine addon export of a
// level-60 Fury Warrior, so a friend can see a full result before the Forever client is out.
package fixtures

import _ "embed"

//go:embed warrior-export.v1.json
var ExampleExport []byte
