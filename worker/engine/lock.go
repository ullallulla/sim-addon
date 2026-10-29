// Package engine builds and smoke-checks the pinned upstream native executable.
// The service's export-to-simulator adapter is implemented separately.
package engine

import (
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
)

//go:embed engine.lock.json
var lockJSON []byte

type Lock struct {
	Repository               string            `json:"repository"`
	Revision                 string            `json:"revision"`
	ProtobufGeneratorVersion string            `json:"protobuf_generator_version"`
	CharacterLevel           int               `json:"character_level"`
	ProtoVersion             int               `json:"proto_version"`
	WarriorTalents           string            `json:"warrior_talents"`
	GearPath                 string            `json:"gear_path"`
	RotationPath             string            `json:"rotation_path"`
	Files                    map[string]string `json:"files"`
}

func Pinned() (Lock, error) {
	var lock Lock
	if err := json.Unmarshal(lockJSON, &lock); err != nil {
		return lock, fmt.Errorf("decode engine lock: %w", err)
	}
	if lock.Repository != "https://github.com/wowsims/forever.git" || !isHex(lock.Revision, 40) {
		return lock, fmt.Errorf("engine lock must name an exact official WoWSims Forever commit")
	}
	if lock.ProtobufGeneratorVersion == "" || lock.CharacterLevel != 60 || lock.ProtoVersion <= 0 || lock.WarriorTalents == "" {
		return lock, fmt.Errorf("engine lock is missing build or Warrior reference settings")
	}
	for path, digest := range lock.Files {
		if !filepath.IsLocal(path) || strings.Contains(path, `\`) || !isHex(digest, 64) {
			return lock, fmt.Errorf("invalid engine input checksum: %s", path)
		}
	}
	for _, path := range []string{"assets/database/db.bin", "assets/database/leftover_db.bin", "assets/db_inputs/spell_store_inputs.json", lock.GearPath, lock.RotationPath} {
		if _, ok := lock.Files[path]; !ok {
			return lock, fmt.Errorf("engine lock is missing required file %s", path)
		}
	}
	return lock, nil
}

func isHex(value string, length int) bool {
	_, err := hex.DecodeString(value)
	return len(value) == length && err == nil && strings.ToLower(value) == value
}
