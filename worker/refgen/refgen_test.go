package refgen

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"needsim/worker/engine"
)

// The committed fixtures are exactly what the tool writes from the pinned source: nothing in them was edited by
// hand, and the upstream files they were built from still have the checksums their provenance records.
func TestCommittedFixturesAreWhatTheToolGeneratesFromThePinnedSource(t *testing.T) {
	cache := os.Getenv("NEEDSIM_ENGINE_CACHE")
	if cache == "" {
		t.Skip("set NEEDSIM_ENGINE_CACHE to regenerate the reference fixtures from the pinned source")
	}
	lock, err := engine.Pinned()
	if err != nil {
		t.Fatal(err)
	}
	manifest, err := engine.Installed(context.Background(), engine.BuildOptions{CacheDir: cache})
	if err != nil {
		t.Fatal(err)
	}
	outcomes, err := Run(Options{Source: filepath.Join(cache, "forever", lock.Revision, "source"), Revision: lock.Revision, Engine: manifest.BinaryPath, Dir: filepath.Join("..", "fixtures")})
	if err != nil {
		t.Fatal(err)
	}
	if len(outcomes) != len(recipes)+1 {
		t.Fatalf("%d outcomes for %d recipes and the chest fixture", len(outcomes), len(recipes))
	}
	for _, outcome := range outcomes {
		if outcome.Status != "unchanged" || len(outcome.SourceChanges) > 0 {
			t.Errorf("%s: %s %v %v", outcome.Name, outcome.Status, outcome.Changes, outcome.SourceChanges)
		}
	}
}

// A synthetic source tree: the tool follows the upstream files and says where a change landed.
func TestAChangedUpstreamFileIsReportedWhereItLanded(t *testing.T) {
	source := t.TempDir()
	write := func(relative, content string) {
		path := filepath.Join(source, filepath.FromSlash(relative))
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	write("gear.json", `{"items":[{"id":1},{"id":2,"enchant":7}]}`)
	write("apl.json", `{"type":"TypeAPL","priorityList":[{"action":{"castSpell":{"spellId":{"spellId":5}}}}]}`)
	write("build.json", `{"player":{"race":"RaceHuman","profession1":"Tailoring","profession2":"Enchanting","talentsString":"0-1","distanceFromTarget":20,"consumables":{"flaskId":1},"rotation":{"type":"TypeAPL"},"warlock":{"options":{"classOptions":{}}}}}`)
	write("test.go", "package x")
	dir := t.TempDir()
	player := `{"apiVersion":2,"class":"ClassMage","name":"n","reactionTimeMs":100}`
	apl := Recipe{Name: "apl", RequestID: "r", Gear: "gear.json", Rotation: "apl.json", Player: player, Sources: []string{"test.go"}}
	build := Recipe{Name: "build", RequestID: "b", Gear: "gear.json", Build: "build.json", Tanks: true, Player: player, Sources: []string{"test.go"}}

	fixture, sources, err := Build(apl, source, "rev1", "")
	if err != nil {
		t.Fatal(err)
	}
	var job struct {
		Revision string `json:"engine_revision"`
		Input    struct {
			Raid struct {
				Parties []struct {
					Players []map[string]any `json:"players"`
				} `json:"parties"`
				Tanks []any `json:"tanks"`
			} `json:"raid"`
			Encounter struct {
				Execute35 float64 `json:"executeProportion35"`
			} `json:"encounter"`
		} `json:"input"`
	}
	if err := json.Unmarshal(fixture, &job); err != nil {
		t.Fatal(err)
	}
	player0 := job.Input.Raid.Parties[0].Players[0]
	if job.Revision != "rev1" || len(job.Input.Raid.Tanks) != 0 || job.Input.Encounter.Execute35 != 0.35 || player0["rotation"] == nil || player0["equipment"] == nil || len(sources) != 3 {
		t.Fatalf("fixture %s sources %v", fixture, sources)
	}
	// A build file brings the setup it was written for, and a tank recipe names its tank.
	built, _, err := Build(build, source, "rev1", "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(built), `"talentsString": "0-1"`) || !strings.Contains(string(built), `"warlock"`) || !strings.Contains(string(built), `"tanks"`) {
		t.Fatalf("build fixture %s", built)
	}

	options := Options{Source: source, Revision: "rev1", Dir: dir, Write: true}
	if outcome, err := settle(options, "apl", fixture, sources, nil); err != nil || outcome.Status != "new" {
		t.Fatalf("%+v %v", outcome, err)
	}
	options.Write = false
	if outcome, _ := settle(options, "apl", fixture, sources, nil); outcome.Status != "unchanged" || len(outcome.SourceChanges) != 0 {
		t.Fatalf("a fixture just written is unchanged: %+v", outcome)
	}
	// The descriptive provenance is kept when the machine-written part is rewritten.
	provenance := filepath.Join(dir, "apl.v1.provenance.json")
	data, _ := os.ReadFile(provenance)
	var written map[string]any
	_ = json.Unmarshal(data, &written)
	written["recipe"] = "kept"
	data, _ = json.Marshal(written)
	_ = os.WriteFile(provenance, data, 0644)
	options.Write = true
	if _, err := settle(options, "apl", fixture, sources, nil); err != nil {
		t.Fatal(err)
	}
	data, _ = os.ReadFile(provenance)
	if !strings.Contains(string(data), `"recipe": "kept"`) {
		t.Fatalf("the descriptive provenance was lost: %s", data)
	}
	// A new revision with a changed rotation and a changed constant file is reported at both places.
	write("apl.json", `{"type":"TypeAPL","priorityList":[{"action":{"castSpell":{"spellId":{"spellId":6}}}}]}`)
	write("test.go", "package y")
	changed, sources, err := Build(apl, source, "rev2", "")
	if err != nil {
		t.Fatal(err)
	}
	options = Options{Source: source, Revision: "rev2", Dir: dir}
	outcome, _ := settle(options, "apl", changed, sources, nil)
	reported := strings.Join(outcome.Changes, " ") + " | " + strings.Join(outcome.SourceChanges, " | ")
	if outcome.Status != "changed" || !strings.Contains(reported, "input/raid/parties[0]/players[0]/rotation") || !strings.Contains(reported, "changed apl.json") ||
		!strings.Contains(reported, "changed test.go") || !strings.Contains(reported, "engine revision rev1 -> rev2") || !strings.Contains(reported, "input/raid/parties[0]/players[0]/rotation") {
		t.Fatalf("status %s: %s", outcome.Status, reported)
	}
	if strings.Contains(reported, "equipment") {
		t.Fatalf("an unchanged gear set must not be reported: %s", reported)
	}
	// The unchanged recipe and the missing file cases.
	if _, _, err := Build(Recipe{Name: "x", Gear: "missing.json", Rotation: "apl.json", Player: player}, source, "r", ""); err == nil {
		t.Fatal("a missing upstream file must fail")
	}
	if _, _, err := Build(Recipe{Name: "x", Gear: "gear.json", Player: player}, source, "r", ""); err == nil {
		t.Fatal("a recipe needs a rotation or a build")
	}
	// A build can supply only some of its player's fields, with its own equipment when no gear file is named.
	partial, _, err := Build(Recipe{Name: "x", RequestID: "p", Build: "build.json", BuildKeys: []string{"talentsString", "rotation"}, Player: player}, source, "r", "")
	if err == nil {
		t.Fatalf("a build without equipment must fail: %s", partial)
	}
	write("build2.json", `{"player":{"talentsString":"1-2","rotation":{"type":"TypeAPL"},"equipment":{"items":[{"id":9}]},"race":"RaceUndead"}}`)
	partial, _, err = Build(Recipe{Name: "x", RequestID: "p", Build: "build2.json", BuildKeys: []string{"talentsString", "rotation"}, Player: player}, source, "r", "")
	if err != nil || !strings.Contains(string(partial), `"talentsString": "1-2"`) || !strings.Contains(string(partial), `"id": 9`) || strings.Contains(string(partial), "RaceUndead") {
		t.Fatalf("%v %s", err, partial)
	}
}

func TestEveryRecipeIsNamedOnceAndHasItsGearAndRotationOrBuild(t *testing.T) {
	seen := map[string]bool{}
	for _, recipe := range recipes {
		if seen[recipe.Name] || recipe.Name == "" || recipe.RequestID == "" || (recipe.Gear == "" && recipe.Build == "") || (recipe.Rotation == "") == (recipe.Build == "") {
			t.Errorf("recipe %+v", recipe.Name)
		}
		seen[recipe.Name] = true
		if !json.Valid([]byte(recipe.Player)) {
			t.Errorf("%s: the player constants are not JSON", recipe.Name)
		}
	}
	if len(seen) != 28 {
		t.Errorf("%d recipes", len(seen))
	}
}

// A SIML gear set or rotation is read through the engine (`siml parse -json`), and the checksums of the file and of
// every file it imports are recorded, so a change to a shared part is reported too. Without an engine it is an error.
func TestSIMLFilesAreReadThroughTheEngineWithTheirImports(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in engine is a shell script")
	}
	source := t.TempDir()
	files := map[string]string{
		"gear.json":            `{"items":[{"id":1}]}`,
		"apls/rotation.siml":   "siml 1\nuse \"common.apl.siml\"\n",
		"apls/common.apl.siml": "siml 1\n",
	}
	for name, text := range files {
		path := filepath.Join(source, filepath.FromSlash(name))
		_ = os.MkdirAll(filepath.Dir(path), 0o755)
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	engine := filepath.Join(t.TempDir(), "wowsimcli")
	script := "#!/bin/sh\n[ \"$1 $2 $3 $4\" = \"siml parse -json apls/rotation.siml\" ] || exit 3\necho '{\"type\":\"TypeAPL\"}'\n"
	if err := os.WriteFile(engine, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	recipe := Recipe{Name: "x", RequestID: "x", Gear: "gear.json", Rotation: "apls/rotation.siml", Player: `{"class":"ClassWarrior"}`}
	fixture, sources, err := Build(recipe, source, "r", engine)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(fixture), `"type": "TypeAPL"`) {
		t.Fatalf("the rotation is not what the engine printed: %s", fixture)
	}
	if len(sources) != 3 || sources["apls/common.apl.siml"] == "" || sources["apls/rotation.siml"] == "" {
		t.Fatalf("sources %v, want the gear, the rotation and its import", sources)
	}
	if _, _, err := Build(recipe, source, "r", ""); err == nil || !strings.Contains(err.Error(), "needs the engine") {
		t.Fatalf("a SIML file without an engine: %v", err)
	}
}
