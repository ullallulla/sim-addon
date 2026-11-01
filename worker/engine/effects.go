package engine

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

// RegisteredEffectsFile is written next to the engine source, once per revision.
const RegisteredEffectsFile = "registered_effects.txt"

// probeFile is a throwaway test written into the cached source for one run. The
// engine registers effects in sim.RegisterAll, which also covers class packages
// (upstream's own TestRegisteredEffects calls only sim/common and misses about a
// third of them), so the list must come from the CLI's own registration path.
const probeFile = "sim/needsim_registered_effects_test.go"

const probeSource = `//go:build with_db

package sim_test

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	assetsdb "github.com/wowsims/forever/assets/database"
	"github.com/wowsims/forever/sim"
	"github.com/wowsims/forever/sim/core"
)

func TestNeedSimRegisteredEffects(t *testing.T) {
	sim.RegisterAll()
	db := assetsdb.Load()
	var items, enchants []int32
	for _, item := range db.Items {
		if core.HasItemEffect(item.Id) {
			items = append(items, item.Id)
		}
	}
	for _, enchant := range db.Enchants {
		if core.HasEnchantEffect(enchant.EffectId) {
			enchants = append(enchants, enchant.EffectId)
		}
	}
	var out strings.Builder
	out.WriteString("# Items and enchants with a registered effect after sim.RegisterAll.\n\n# items\n")
	for _, id := range slices.Compact(slices.Sorted(slices.Values(items))) {
		fmt.Fprintf(&out, "%d\n", id)
	}
	out.WriteString("\n# enchants\n")
	for _, id := range slices.Compact(slices.Sorted(slices.Values(enchants))) {
		fmt.Fprintf(&out, "%d\n", id)
	}
	if err := os.WriteFile(os.Getenv("NEEDSIM_EFFECTS_OUT"), []byte(out.String()), 0644); err != nil {
		t.Fatal(err)
	}
}
`

// EnsureRegisteredEffects records which items and enchants the pinned engine
// simulates an effect for. The engine silently skips the effect of any item it
// has no handler for, so the service needs this list to say when a result
// cannot reflect an item's effect. It is a best-effort extra: a failure leaves
// the file absent and effect support "unknown", never wrong.
func EnsureRegisteredEffects(ctx context.Context, options BuildOptions, log io.Writer) (string, error) {
	if log == nil {
		log = io.Discard
	}
	lock, err := Pinned()
	if err != nil {
		return "", err
	}
	p, err := buildPaths(options, lock)
	if err != nil {
		return "", err
	}
	destination := filepath.Join(p.root, RegisteredEffectsFile)
	if _, err := os.Stat(destination); err == nil {
		return destination, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	probe := filepath.Join(p.source, filepath.FromSlash(probeFile))
	if err := os.WriteFile(probe, []byte(probeSource), 0644); err != nil {
		return "", err
	}
	defer os.Remove(probe)
	temporary := destination + ".tmp"
	defer os.Remove(temporary)
	env := setEnv(buildEnv(p.cache, runtime.GOOS, runtime.GOARCH), map[string]string{"NEEDSIM_EFFECTS_OUT": temporary})
	if err := run(ctx, p.source, env, log, "go", "test", "-tags=with_db", "./sim/", "-run", "TestNeedSimRegisteredEffects", "-count=1"); err != nil {
		return "", fmt.Errorf("generate registered effects: %w", err)
	}
	data, err := os.ReadFile(temporary)
	if err != nil {
		return "", err
	}
	if _, _, err := ParseRegisteredEffects(strings.NewReader(string(data))); err != nil {
		return "", err
	}
	return destination, os.Rename(temporary, destination)
}

// ParseRegisteredEffects reads the item and enchant sections of the list.
func ParseRegisteredEffects(reader io.Reader) (items, enchants map[int]bool, err error) {
	items, enchants = map[int]bool{}, map[int]bool{}
	var target map[int]bool
	scanner := bufio.NewScanner(reader)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		switch {
		case line == "# items":
			target = items
		case line == "# enchants":
			target = enchants
		case line == "" || strings.HasPrefix(line, "#"):
		case target == nil:
			return nil, nil, fmt.Errorf("registered effects list has an entry before its section")
		default:
			id, parseErr := strconv.Atoi(strings.Fields(line)[0])
			if parseErr != nil || id <= 0 {
				return nil, nil, fmt.Errorf("registered effects list has an invalid entry")
			}
			target[id] = true
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, nil, err
	}
	if len(items) == 0 {
		return nil, nil, fmt.Errorf("registered effects list names no items")
	}
	return items, enchants, nil
}
