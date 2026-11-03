package worker

import (
	"context"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"needsim/protocol"
	"needsim/worker/fixtures"
)

func presetTarget(t *testing.T, path string, index int) json.RawMessage {
	t.Helper()
	for _, preset := range encounterPresets() {
		if preset.Path == path {
			return preset.Targets[index]
		}
	}
	t.Fatalf("no preset %s", path)
	return nil
}

func TestEncounterOptionsAreCheckedAgainstTheEngineSchema(t *testing.T) {
	revision := pinnedRevision(t)
	f := func(v float64) *float64 { return &v }
	good := &RunOptions{Encounter: &EncounterOptions{Preset: "Default/Movement", Targets: []json.RawMessage{presetTarget(t, "Default/Movement", 0)},
		DurationVariationSeconds: f(5), Execute20Percent: f(0), Execute35Percent: f(40), AreaTypes: []string{"AreaTypeVolcanic", "AreaTypeCavernous", "AreaTypeVolcanic"}}}
	normalized, failure := good.Normalize(revision)
	if failure != nil {
		t.Fatal(failure)
	}
	if got := normalized.Encounter.AreaTypes; len(got) != 2 || got[0] != "AreaTypeCavernous" {
		t.Fatalf("area types must be sorted and unique: %v", got)
	}
	if *normalized.Encounter.Execute20Percent != 0 {
		t.Fatal("an explicit 0% execute share must survive; it turns the window off")
	}
	// Equal choices fingerprint equally.
	again, _ := good.Normalize(revision)
	a, _ := json.Marshal(normalized)
	b, _ := json.Marshal(again)
	if string(a) != string(b) {
		t.Fatal("normalizing twice must give the same options")
	}

	target := presetTarget(t, "Default/Raid Target", 0)
	for name, encounter := range map[string]*EncounterOptions{
		"unknown encounter":     {Preset: "Default/Nope"},
		"unknown target field":  {Targets: []json.RawMessage{json.RawMessage(`{"level":63,"armour":5}`)}},
		"wrong type":            {Targets: []json.RawMessage{json.RawMessage(`{"level":"high"}`)}},
		"level zero":            {Targets: []json.RawMessage{json.RawMessage(`{"mobType":"MobTypeBeast"}`)}},
		"unknown mob type":      {Targets: []json.RawMessage{json.RawMessage(`{"level":63,"mobType":"MobTypeDragon"}`)}},
		"negative swing":        {Targets: []json.RawMessage{json.RawMessage(`{"level":63,"swingSpeed":-1}`)}},
		"too many targets":      {Targets: []json.RawMessage{target, target, target, target, target, target, target, target, target, target, target}},
		"variation too long":    {DurationVariationSeconds: f(100000)},
		"execute over 100":      {Execute35Percent: f(101)},
		"negative execute":      {Execute20Percent: f(-1)},
		"unknown area":          {AreaTypes: []string{"AreaTypeMoon"}},
		"unknown area marker":   {AreaTypes: []string{"AreaTypeUnknown"}},
		"health without any":    {UseHealth: true},
		"health target without": {UseHealth: true, Targets: []json.RawMessage{json.RawMessage(`{"level":63}`)}},
	} {
		if _, failure := (&RunOptions{Encounter: encounter}).Normalize(revision); failure == nil {
			t.Errorf("%s must be refused", name)
		}
	}
	// A fight that runs to the targets' health is fine when they have it.
	if _, failure := (&RunOptions{Encounter: &EncounterOptions{UseHealth: true, Targets: []json.RawMessage{target}}}).Normalize(revision); failure != nil {
		t.Fatalf("the raid target has health: %v", failure)
	}
	if !(&RunOptions{Encounter: &EncounterOptions{}}).IsZero() {
		t.Fatal("an empty encounter changes nothing")
	}
}

func TestEncounterChoicesListThePresetsAndEnums(t *testing.T) {
	choices, failure := RunOptionChoices(pinnedRevision(t))
	if failure != nil {
		t.Fatal(failure)
	}
	paths := []string{}
	for _, preset := range choices.Encounters {
		paths = append(paths, preset.Path)
	}
	if strings.Join(paths, ",") != "Default/Raid Target,Default/Movement,Default/Dynamic Adds,Default/Custom Boss" || choices.MaxTargets != maxTargets ||
		len(choices.MobTypes) < 5 || len(choices.AreaTypes) < 5 || len(choices.SpellSchools) != 7 {
		t.Fatalf("%v %+v", paths, choices)
	}
}

func TestEncounterNoteIsWordedForResults(t *testing.T) {
	var none *EncounterOptions
	if none.note() != "" {
		t.Fatal("the default encounter needs no note")
	}
	v := 35.0
	note := (&EncounterOptions{Preset: "Default/Movement", Execute35Percent: &v}).note()
	if !strings.Contains(note, "Default/Movement") || !strings.Contains(note, "35% of the fight below 35% health") || !strings.Contains(note, "not checked") {
		t.Fatal(note)
	}
}

// The committed presets are the engine's own saved encounters; a changed engine database fails this test.
func TestEncounterPresetsEqualTheEnginesDatabase(t *testing.T) {
	cache := os.Getenv("NEEDSIM_ENGINE_CACHE")
	if cache == "" {
		t.Skip("set NEEDSIM_ENGINE_CACHE to compare the encounter presets with the engine database")
	}
	runner, failure := New(context.Background(), Config{CacheDir: cache})
	if failure != nil {
		t.Fatal(failure)
	}
	data, err := os.ReadFile(filepath.Join(runner.manifest.SourcePath, "assets", "database", "db.json"))
	if err != nil {
		t.Fatal(err)
	}
	var database struct {
		Encounters []struct {
			Path    string `json:"path"`
			Targets []struct {
				Target json.RawMessage `json:"target"`
			} `json:"targets"`
		} `json:"encounters"`
	}
	if err := json.Unmarshal(data, &database); err != nil {
		t.Fatal(err)
	}
	canonical := func(raw []byte) string {
		var v any
		_ = json.Unmarshal(raw, &v)
		out, _ := json.Marshal(v)
		return string(out)
	}
	presets := encounterPresets()
	if len(presets) != len(database.Encounters) {
		t.Fatalf("%d presets, the engine has %d; regenerate fixtures/encounters.v1.json from assets/database/db.json", len(presets), len(database.Encounters))
	}
	for i, encounter := range database.Encounters {
		if presets[i].Path != encounter.Path || len(presets[i].Targets) != len(encounter.Targets) {
			t.Fatalf("%s differs from the engine's", encounter.Path)
		}
		for j, target := range encounter.Targets {
			if canonical(presets[i].Targets[j]) != canonical(target.Target) {
				t.Fatalf("%s target %d differs from the engine's; regenerate fixtures/encounters.v1.json", encounter.Path, j+1)
			}
		}
	}
}

// Engine runs on the Fury reference (30 iterations, seed 101): the default target is the Raid Target preset exactly,
// and each other encounter feature changes the fight the way the engine says.
func TestEncounterFeaturesRunInTheEngine(t *testing.T) {
	cache := os.Getenv("NEEDSIM_ENGINE_CACHE")
	if cache == "" {
		t.Skip("set NEEDSIM_ENGINE_CACHE to run the encounter features in the pinned engine")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	runner, failure := New(ctx, Config{CacheDir: cache})
	if failure != nil {
		t.Fatal(failure)
	}
	revision := runner.manifest.Revision
	f := func(v float64) *float64 { return &v }
	run := func(encounter *EncounterOptions) float64 {
		t.Helper()
		var job Job
		_ = json.Unmarshal([]byte(fixtures.WarriorFury()), &job)
		var input map[string]any
		_ = json.Unmarshal(job.Input, &input)
		input["simOptions"].(map[string]any)["iterations"] = 30
		options, failure := (&RunOptions{Encounter: encounter}).Normalize(revision)
		if failure != nil {
			t.Fatal(failure)
		}
		options.apply(input)
		job.Input, _ = json.Marshal(input)
		result, failure := runner.Run(ctx, &job)
		if failure != nil {
			t.Fatalf("%+v", failure)
		}
		return result.DPS
	}
	raid, movement := presetTarget(t, "Default/Raid Target", 0), presetTarget(t, "Default/Movement", 0)
	same := func(name string, got, want float64) {
		t.Helper()
		if math.Abs(got-want) > 0.005 {
			t.Errorf("%s: DPS %.3f, engine run gave %.2f", name, got, want)
		}
	}
	// These values were produced by running the CLI directly on the same request with the encounter changed (engine 2990867).
	same("the raid target preset is the default target", run(&EncounterOptions{Preset: "Default/Raid Target", Targets: []json.RawMessage{raid}}), 280.41)
	same("movement", run(&EncounterOptions{Preset: "Default/Movement", Targets: []json.RawMessage{movement}}), 280.44)
	same("two targets", run(&EncounterOptions{Targets: []json.RawMessage{raid, raid}}), 306.96)
	same("dynamic adds", run(&EncounterOptions{Targets: []json.RawMessage{presetTarget(t, "Default/Dynamic Adds", 0), presetTarget(t, "Default/Dynamic Adds", 1)}}), 297.58)
	same("custom boss", run(&EncounterOptions{Targets: []json.RawMessage{presetTarget(t, "Default/Custom Boss", 0)}}), 276.59)
	same("variation", run(&EncounterOptions{DurationVariationSeconds: f(10)}), 277.52)
	same("no execute", run(&EncounterOptions{Execute20Percent: f(0), Execute35Percent: f(0)}), 243.34)
	if got := run(&EncounterOptions{AreaTypes: []string{"AreaTypeCavernous"}}); math.Abs(got-280.41) > 0.005 {
		t.Errorf("an area type this build does not use must not change a Fury run: %.3f", got)
	}
	// Ending by health: the fight lasts as long as it takes to kill the target, so it differs from the 60 s fight.
	if got := run(&EncounterOptions{UseHealth: true, Targets: []json.RawMessage{raid}}); got <= 0 {
		t.Errorf("a health fight must produce DPS: %.3f", got)
	}
}

func TestEncounterReachesTheConvertedJobAndTheResultNote(t *testing.T) {
	runner, request := feralCatRunner(t)
	runner.catalog.items[900191] = catalogItem{ID: 900191, Name: "Test Ring", Type: "ItemTypeFinger", HasScaling: true}
	request.Candidate = protocol.Candidate{Item: protocol.Item{ID: 900191, Link: "item:900191:0:0:0:0:0:0:0:60"}, EquipLocation: "INVTYPE_FINGER"}
	raid := presetTarget(t, "Default/Raid Target", 0)
	settings := feralCatSettings
	settings.Options = &RunOptions{Encounter: &EncounterOptions{Preset: "Custom", Targets: []json.RawMessage{raid, raid}}}
	comparison, failure := runner.ComparisonFromExport(request, settings)
	if failure != nil {
		t.Fatalf("%v %+v", failure, failure.Issues)
	}
	var input struct {
		Encounter struct {
			Targets []json.RawMessage `json:"targets"`
		} `json:"encounter"`
	}
	if err := json.Unmarshal(comparison.Baseline.Input, &input); err != nil || len(input.Encounter.Targets) != 2 {
		t.Fatalf("the converted job must carry both targets: %v %d", err, len(input.Encounter.Targets))
	}
	if text := strings.Join(comparison.Assumptions, " "); !strings.Contains(text, "2 target(s)") || !strings.Contains(text, "not checked against them") {
		t.Fatalf("assumptions %q", text)
	}
	// Different encounters are different comparisons.
	plain, _ := runner.ComparisonFromExport(request, feralCatSettings)
	if string(plain.Baseline.Input) == string(comparison.Baseline.Input) {
		t.Fatal("the encounter must change the native input")
	}
	for _, option := range []*RunOptions{{Encounter: &EncounterOptions{Targets: []json.RawMessage{json.RawMessage(`{"level":90}`)}}}} {
		s := feralCatSettings
		s.Options = option
		if _, failure := runner.ComparisonFromExport(request, s); failure == nil {
			t.Fatal("an invalid encounter must be refused before anything is queued")
		}
	}
}
