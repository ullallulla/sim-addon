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

// upstreamEffectsBaseline is where upstream's TestRegisteredEffects writes its
// list, relative to the source tree.
var upstreamEffectsBaseline = filepath.Join("sim", "common", "forever", "registered_effects.txt")

// EnsureRegisteredEffects records which items and enchants the pinned engine
// simulates an effect for. The engine silently skips the effect of any item it
// has no handler for, so the service needs this list to say when a result
// cannot reflect an item's effect. The list comes from upstream's own test, so
// it reads the same registry the simulation uses. It is a best-effort extra:
// a failure leaves the file absent and effect support "unknown", never wrong.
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
	env := setEnv(buildEnv(p.cache, runtime.GOOS, runtime.GOARCH), map[string]string{"UPDATE_REGISTERED_EFFECTS": "1"})
	if err := run(ctx, p.source, env, log, "go", "test", "-tags=with_db", "./sim/common/", "-run", "TestRegisteredEffects", "-count=1"); err != nil {
		return "", fmt.Errorf("generate registered effects: %w", err)
	}
	data, err := os.ReadFile(filepath.Join(p.source, upstreamEffectsBaseline))
	if err != nil {
		return "", err
	}
	if _, _, err := ParseRegisteredEffects(strings.NewReader(string(data))); err != nil {
		return "", err
	}
	temporary := destination + ".tmp"
	if err := os.WriteFile(temporary, data, 0644); err != nil {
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
