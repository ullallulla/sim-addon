// Package refgen builds the reference fixtures (the jobs the worker starts every export from) out of the upstream
// WoWSims Forever source at a revision, and reports what a new revision changes. A fixture is the constants of the
// setup upstream's own test uses (recipes.go) plus the gear set and the rotation read from the upstream files, so
// moving the pinned revision means running this tool, not editing JSON by hand.
//
// The tool rewrites each fixture and the machine-written part of its provenance (the fixture checksum, the revision
// and the checksums of the upstream files it came from). The descriptive provenance (recipe, the upstream lines it
// matched) is kept as written; whether the recorded lines still match is what the engine-gated tests check.
package refgen

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Recipe is one reference fixture.
type Recipe struct {
	Name      string // file stem under worker/fixtures: Name + ".v1.json"
	RequestID string
	Gear      string // upstream gear set file, relative to the source tree; empty takes the build file's own equipment
	// Rotation is an upstream APL file; Build is an upstream build file whose player supplies the rotation and the
	// setup the build was written for (race, talents, professions, consumables, class options, distance). Exactly one is set.
	Rotation string
	Build    string
	// BuildKeys lists the build player's fields that override the constants; empty means the full setup a build was
	// written for (see defaultBuildKeys). The Shadow Priest takes only its talents and rotation: upstream's test sets
	// the rest itself.
	BuildKeys []string
	Tanks     bool   // the raid names the player as its tank
	Player    string // JSON of the player's constant fields (everything except the gear and the rotation)
	Sources   []string
}

// Recipes lists every reference fixture.
func Recipes() []Recipe { return append([]Recipe(nil), recipes...) }

// defaultBuildKeys is the whole setup a build file holds, which the Warlock reference follows.
var defaultBuildKeys = []string{"race", "profession1", "profession2", "talentsString", "warlock", "distanceFromTarget", "consumables", "rotation"}

const (
	workerVersion  = 1
	characterLevel = 60
	// target is upstream's default test target (sim/core/test_utils.go, FreshDefaultTargetConfig); its file is
	// among every recipe's sources, so a change there is reported.
	target = `{"canCrush":true,"damageSpread":0.5,"level":63,"minBaseDamage":2601,"mobType":"MobTypeMechanical","parryHaste":true,"stats":[0,0,0,0,0,0,0,0,0,0,0,0,0,0,320,0,0,0,0,0,0,0,0,0,0,0,0,3731],"swingSpeed":2}`
)

func decode(data []byte) (any, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	return value, nil
}

// encode is the one format every generated file uses: sorted keys, two-space indent, no HTML escaping.
func encode(value any) ([]byte, error) {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(value); err != nil {
		return nil, err
	}
	return buffer.Bytes(), nil
}

// readJSON reads an upstream JSON or SIML file as a JSON object, with the raw files it came from (a SIML file and its
// imports, or the one JSON file) by path.
func readJSON(source, relative, engine string) (map[string]any, map[string][]byte, error) {
	var data []byte
	var files map[string][]byte
	if IsSIML(relative) {
		var err error
		if data, files, err = ReadSIML(engine, source, relative); err != nil {
			return nil, nil, err
		}
	} else {
		var err error
		if data, err = os.ReadFile(filepath.Join(source, filepath.FromSlash(relative))); err != nil {
			return nil, nil, err
		}
		files = map[string][]byte{relative: data}
	}
	value, err := decode(data)
	if err != nil {
		return nil, nil, fmt.Errorf("%s: %w", relative, err)
	}
	object, ok := value.(map[string]any)
	if !ok {
		return nil, nil, fmt.Errorf("%s: not a JSON object", relative)
	}
	return object, files, nil
}

func sha(data []byte) string {
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:])
}

// Build produces the fixture file for a recipe and the upstream files it was built from, with their checksums. engine
// is the engine binary built from source, which reads the recipe's SIML files; it may be empty when none is SIML.
func Build(recipe Recipe, source, revision, engine string) (fixture []byte, sources map[string]string, err error) {
	if (recipe.Rotation == "") == (recipe.Build == "") {
		return nil, nil, fmt.Errorf("%s: set exactly one of Rotation and Build", recipe.Name)
	}
	playerValue, err := decode([]byte(recipe.Player))
	if err != nil {
		return nil, nil, fmt.Errorf("%s: player constants: %w", recipe.Name, err)
	}
	player := playerValue.(map[string]any)
	sources = map[string]string{}
	read := func(relative string) (map[string]any, error) {
		object, files, err := readJSON(source, relative, engine)
		if err != nil {
			return nil, err
		}
		for path, data := range files {
			sources[path] = sha(data)
		}
		return object, nil
	}
	if recipe.Gear != "" {
		gear, err := read(recipe.Gear)
		if err != nil {
			return nil, nil, err
		}
		player["equipment"] = gear
	}
	if recipe.Rotation != "" {
		rotation, err := read(recipe.Rotation)
		if err != nil {
			return nil, nil, err
		}
		player["rotation"] = rotation
	} else {
		build, err := read(recipe.Build)
		if err != nil {
			return nil, nil, err
		}
		buildPlayer, ok := build["player"].(map[string]any)
		if !ok {
			return nil, nil, fmt.Errorf("%s: no player in the build file", recipe.Build)
		}
		keys := recipe.BuildKeys
		if len(keys) == 0 {
			keys = defaultBuildKeys
		}
		if recipe.Gear == "" {
			keys = append(append([]string(nil), keys...), "equipment")
		}
		for _, key := range keys {
			value, present := buildPlayer[key]
			if !present {
				return nil, nil, fmt.Errorf("%s: the build file has no %s", recipe.Build, key)
			}
			player[key] = value
		}
	}
	for _, relative := range recipe.Sources {
		if _, done := sources[relative]; done {
			continue
		}
		data, err := os.ReadFile(filepath.Join(source, filepath.FromSlash(relative)))
		if err != nil {
			return nil, nil, err
		}
		sources[relative] = sha(data)
	}
	targetValue, _ := decode([]byte(target))
	raid := map[string]any{"parties": []any{map[string]any{"players": []any{player}}}}
	if recipe.Tanks {
		raid["tanks"] = []any{map[string]any{"type": "Player", "index": json.Number("0")}}
	}
	input := map[string]any{
		"type": "SimTypeIndividual",
		"encounter": map[string]any{"apiVersion": json.Number("2"), "duration": json.Number("60"), "durationVariation": json.Number("0"),
			"executeProportion20": json.Number("0.2"), "executeProportion35": json.Number("0.35"), "targets": []any{targetValue}},
		"simOptions": map[string]any{"isTest": true, "iterations": json.Number("100"), "randomSeed": "101"},
		"raid":       raid,
	}
	fixture, err = encode(map[string]any{"worker_version": workerVersion, "request_id": recipe.RequestID, "engine_revision": revision,
		"character_level": characterLevel, "input": input})
	return fixture, sources, err
}

// Outcome is what one recipe came to.
type Outcome struct {
	Name string
	// Status is "unchanged" (the file is exactly what the tool writes), "reformatted" (the same content in another
	// layout), "changed" (the content differs: Changes says where) or "new" (no file yet).
	Status        string
	Changes       []string // paths of the content that differs
	SourceChanges []string // upstream files whose checksum differs from the provenance's, or that appeared or vanished
}

// Options for Run.
type Options struct {
	Source   string // the upstream source tree
	Engine   string // the engine binary built from Source, which reads SIML files
	Revision string // the revision it is, which the fixtures record
	Dir      string // worker/fixtures
	Write    bool
	Only     string // restrict to one recipe name
}

// Run builds every recipe, compares it with what is on disk, and writes it if asked to. The legacy chest comparison
// fixture is derived from the Fury reference and follows it.
func Run(options Options) ([]Outcome, error) {
	var outcomes []Outcome
	var fury []byte
	for _, recipe := range recipes {
		if options.Only != "" && options.Only != recipe.Name && !(options.Only == chestName && recipe.Name == furyName) {
			continue
		}
		fixture, sources, err := Build(recipe, options.Source, options.Revision, options.Engine)
		if err != nil {
			return outcomes, err
		}
		if recipe.Name == furyName {
			fury = fixture
		}
		if options.Only == chestName {
			continue
		}
		outcome, err := settle(options, recipe.Name, fixture, sources, nil)
		if err != nil {
			return outcomes, err
		}
		outcomes = append(outcomes, outcome)
	}
	if fury != nil && (options.Only == "" || options.Only == chestName) {
		chest, err := buildChest(fury)
		if err != nil {
			return outcomes, err
		}
		outcome, err := settle(options, chestName, chest, nil, map[string]any{"baseline_fixture_sha256": sha(fury)})
		if err != nil {
			return outcomes, err
		}
		outcomes = append(outcomes, outcome)
	}
	return outcomes, nil
}

const (
	furyName  = "warrior-fury"
	chestName = "warrior-chest"
)

// buildChest derives the legacy chest comparison from the Fury reference: the same job run 1000 iterations, with the
// Enchanted Thorium Breastplate (12618) as the candidate for the chest slot.
func buildChest(fury []byte) ([]byte, error) {
	value, err := decode(fury)
	if err != nil {
		return nil, err
	}
	job := value.(map[string]any)
	job["input"].(map[string]any)["simOptions"].(map[string]any)["iterations"] = json.Number("1000")
	return encode(map[string]any{"comparison_version": 1, "request_id": "warrior-chest-reference-v1", "baseline": job,
		"candidate": map[string]any{"slot": "chest", "item_id": json.Number("12618")}})
}

// settle compares one built fixture with its file and provenance, and writes both if asked to. extra is merged into
// the provenance (derived fixtures record what they derive from).
func settle(options Options, name string, fixture []byte, sources map[string]string, extra map[string]any) (Outcome, error) {
	outcome := Outcome{Name: name}
	fixturePath := filepath.Join(options.Dir, name+".v1.json")
	provenancePath := filepath.Join(options.Dir, name+".v1.provenance.json")
	existing, readErr := os.ReadFile(fixturePath)
	switch {
	case readErr != nil:
		outcome.Status = "new"
	case bytes.Equal(existing, fixture):
		outcome.Status = "unchanged"
	default:
		old, oldErr := decode(existing)
		fresh, _ := decode(fixture)
		if oldErr == nil && equal(old, fresh) {
			outcome.Status = "reformatted"
		} else {
			outcome.Status = "changed"
			if oldErr == nil {
				outcome.Changes = diff("", old, fresh, nil)
			}
		}
	}
	provenance := map[string]any{}
	if data, err := os.ReadFile(provenancePath); err == nil {
		if value, err := decode(data); err == nil {
			provenance, _ = value.(map[string]any)
		}
	}
	if sources != nil {
		if recorded, ok := provenance["source_files"].(map[string]any); ok {
			outcome.SourceChanges = sourceChanges(recorded, sources)
		}
	}
	if recorded, _ := provenance["engine_revision"].(string); recorded != "" && recorded != options.Revision {
		outcome.SourceChanges = append(outcome.SourceChanges, fmt.Sprintf("engine revision %s -> %s", short(recorded), short(options.Revision)))
	}
	for key, value := range extra {
		if old, _ := provenance[key].(string); old != value && old != "" {
			outcome.SourceChanges = append(outcome.SourceChanges, "changed "+key)
		}
	}
	if !options.Write {
		return outcome, nil
	}
	if err := os.WriteFile(fixturePath, fixture, 0644); err != nil {
		return outcome, err
	}
	if sources != nil {
		recordedSources := map[string]any{}
		for path, digest := range sources {
			recordedSources[path] = digest
		}
		provenance["source_files"] = recordedSources
	}
	provenance["fixture_sha256"], provenance["engine_revision"] = sha(fixture), options.Revision
	for key, value := range extra {
		provenance[key] = value
	}
	data, err := encode(provenance)
	if err != nil {
		return outcome, err
	}
	return outcome, os.WriteFile(provenancePath, data, 0644)
}

func short(revision string) string {
	if len(revision) > 8 {
		return revision[:8]
	}
	return revision
}

func sourceChanges(recorded map[string]any, now map[string]string) []string {
	var changes []string
	for path, digest := range now {
		old, present := recorded[path].(string)
		switch {
		case !present:
			changes = append(changes, "added "+path)
		case old != digest:
			changes = append(changes, "changed "+path)
		}
	}
	for path := range recorded {
		if _, still := now[path]; !still {
			changes = append(changes, "no longer used "+path)
		}
	}
	sort.Strings(changes)
	return changes
}

func equal(a, b any) bool {
	left, _ := encode(a)
	right, _ := encode(b)
	return bytes.Equal(left, right)
}

// diff lists where two JSON values differ. A rotation or a gear set is reported as one line, objects are followed
// down to their fields, and a list is followed element by element when the two have the same length.
func diff(path string, a, b any, out []string) []string {
	if equal(a, b) {
		return out
	}
	name := strings.TrimPrefix(path, "/")
	if strings.HasSuffix(path, "/rotation") || strings.HasSuffix(path, "/equipment") || strings.Count(path, "/") >= 8 {
		return append(out, name)
	}
	switch left := a.(type) {
	case map[string]any:
		right, ok := b.(map[string]any)
		if !ok {
			return append(out, name)
		}
		keys := map[string]bool{}
		for key := range left {
			keys[key] = true
		}
		for key := range right {
			keys[key] = true
		}
		names := make([]string, 0, len(keys))
		for key := range keys {
			names = append(names, key)
		}
		sort.Strings(names)
		for _, key := range names {
			out = diff(path+"/"+key, left[key], right[key], out)
		}
		return out
	case []any:
		right, ok := b.([]any)
		if !ok || len(left) != len(right) {
			return append(out, name)
		}
		for i := range left {
			out = diff(fmt.Sprintf("%s[%d]", path, i), left[i], right[i], out)
		}
		return out
	}
	return append(out, name)
}
