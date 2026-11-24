// Regenerate worker/classes/capabilities.v1.json from the exact cached upstream
// commit. Upstream keeps the class equip rules in sim/core/character_constants.go
// (the same tables its own UI and bulk-sim equip checks use); a throwaway test
// is written into the cached source to dump them, then removed.
package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"needsim/worker/engine"
)

const probePath = "sim/core/needsim_capabilities_test.go"

const probe = `//go:build with_db

package core

import (
	"encoding/json"
	"os"
	"slices"
	"testing"

	"github.com/wowsims/forever/sim/core/proto"
)

type outWeapon struct {
	Type      string ` + "`json:\"type\"`" + `
	TwoHanded bool   ` + "`json:\"two_handed\"`" + `
}

type outClass struct {
	ID           int         ` + "`json:\"id\"`" + `
	Armor        []string    ` + "`json:\"armor_types\"`" + `
	ArmorRanks   []int       ` + "`json:\"armor_ranks\"`" + `
	Weapons      []outWeapon ` + "`json:\"weapon_types\"`" + `
	Ranged       []string    ` + "`json:\"ranged_weapon_types\"`" + `
	Skills       []string    ` + "`json:\"weapon_skills\"`" + `
}

func TestNeedSimCapabilities(t *testing.T) {
	classes := map[string]outClass{}
	for class, armor := range ClassArmorTypeCapabilities {
		c := outClass{ID: int(class)}
		for _, a := range armor {
			c.Armor = append(c.Armor, a.String())
			c.ArmorRanks = append(c.ArmorRanks, int(a))
		}
		var weaponKeys []int
		for weapon := range ClassWeaponTypeCapabilities[class] {
			weaponKeys = append(weaponKeys, int(weapon))
		}
		slices.Sort(weaponKeys)
		for _, key := range weaponKeys {
			weapon := proto.WeaponType(key)
			c.Weapons = append(c.Weapons, outWeapon{Type: weapon.String(), TwoHanded: ClassWeaponTypeCapabilities[class][weapon].CanUseTwoHand})
		}
		for _, r := range ClassRangedWeaponTypeCapabilities[class] {
			c.Ranged = append(c.Ranged, r.String())
		}
		for _, s := range ClassWeaponSkills(class) {
			c.Skills = append(c.Skills, s.String())
		}
		classes[class.String()] = c
	}
	var dual []string
	for spec, can := range SpecCanDualWieldCapabilities {
		if can {
			dual = append(dual, spec.String())
		}
	}
	slices.Sort(dual)
	skills := map[string]map[string]string{"one_hand": {}, "two_hand": {}, "ranged": {}}
	for weapon, skill := range OneHandWeaponSkills {
		skills["one_hand"][weapon.String()] = skill.String()
	}
	for weapon, skill := range TwoHandWeaponSkills {
		skills["two_hand"][weapon.String()] = skill.String()
	}
	for ranged, skill := range rangedWeaponSkills {
		skills["ranged"][ranged.String()] = skill.String()
	}
	data, err := json.MarshalIndent(map[string]any{"classes": classes, "dual_wield_specs": dual, "weapon_skill_by_type": skills}, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(os.Getenv("NEEDSIM_CAPABILITIES_OUT"), append(data, '\n'), 0644); err != nil {
		t.Fatal(err)
	}
}
`

func main() {
	cache := flag.String("cache-dir", engine.DefaultCacheDir, "cache containing the pinned upstream source")
	output := flag.String("out", "worker/classes/capabilities.v1.json", "output file")
	flag.Parse()
	if err := generate(*cache, *output); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func generate(cache, output string) error {
	lock, err := engine.Pinned()
	if err != nil {
		return err
	}
	cache, err = filepath.Abs(cache)
	if err != nil {
		return err
	}
	source := filepath.Join(cache, "forever", lock.Revision, "source")
	rules, err := os.ReadFile(filepath.Join(source, "sim", "core", "character_constants.go"))
	if err != nil {
		return err
	}
	digest := sha256.Sum256(rules)
	probeFile := filepath.Join(source, filepath.FromSlash(probePath))
	if err := os.WriteFile(probeFile, []byte(probe), 0644); err != nil {
		return err
	}
	defer os.Remove(probeFile)
	raw := filepath.Join(filepath.Dir(output), ".capabilities.raw.json")
	defer os.Remove(raw)
	absRaw, err := filepath.Abs(raw)
	if err != nil {
		return err
	}
	command := exec.CommandContext(context.Background(), "go", "test", "-tags=with_db", "./sim/core/", "-run", "TestNeedSimCapabilities", "-count=1")
	command.Dir = source
	command.Env = append(os.Environ(), "NEEDSIM_CAPABILITIES_OUT="+absRaw, "GOFLAGS=", "GOTOOLCHAIN=local",
		"GOMODCACHE="+filepath.Join(cache, "go-mod"), "GOCACHE="+filepath.Join(cache, "go-build"), "GOPATH="+filepath.Join(cache, "go-path"))
	if out, err := command.CombinedOutput(); err != nil {
		return fmt.Errorf("dump capabilities: %w\n%s", err, out)
	}
	data, err := os.ReadFile(absRaw)
	if err != nil {
		return err
	}
	header := fmt.Sprintf("{\n  \"engine_revision\": %q,\n  \"source_path\": \"sim/core/character_constants.go\",\n  \"source_sha256\": %q,\n", lock.Revision, hex.EncodeToString(digest[:]))
	// Splice the header into the dumped object, keeping one stable file layout.
	return os.WriteFile(output, append([]byte(header), data[2:]...), 0644)
}
