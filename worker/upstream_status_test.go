package worker

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The statuses in the registry are WoWSims Forever's own, read from its UI at the pinned revision.
func TestUpstreamStatusesMatchThePinnedSource(t *testing.T) {
	cache := os.Getenv("NEEDSIM_ENGINE_CACHE")
	if cache == "" {
		t.Skip("set NEEDSIM_ENGINE_CACHE to check the upstream launch statuses")
	}
	runner, failure := New(context.Background(), Config{CacheDir: cache})
	if failure != nil {
		t.Fatal(failure)
	}
	files, _ := filepath.Glob(filepath.Join(runner.manifest.SourcePath, "ui/sim/player/specs/*.ts"))
	declaration := regexp.MustCompile(`(?s)export class (\w+)[^{]*\{.*?static launch: SimStatus = \{.*?status: LaunchStatus\.(\w+)`)
	names := map[string]string{"Unlaunched": "unlaunched", "GearPlanner": "gear_planner", "Alpha": "alpha", "Beta": "beta"}
	seen := 0
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, match := range declaration.FindAllStringSubmatch(string(data), -1) {
			seen++
			if got, want := upstreamStatus["Spec"+match[1]], names[match[2]]; got != want {
				t.Errorf("%s: the registry says %q, upstream says %q", match[1], got, want)
			}
		}
	}
	if seen != len(upstreamStatus) {
		t.Fatalf("upstream declares %d specs, the registry lists %d", seen, len(upstreamStatus))
	}
	// The wording used in results is the engine's own.
	translation, err := os.ReadFile(filepath.Join(runner.manifest.SourcePath, "assets/locales/en/translation.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, phrase := range []string{"bugs are expected", "WORK IN PROGRESS", "should not be used for general purposes", "GEAR PLANNER only", "no simulation planned for this spec"} {
		if !strings.Contains(strings.ToLower(string(translation)), strings.ToLower(phrase)) {
			t.Errorf("upstream no longer says %q", phrase)
		}
	}
}

// A healer is a gear planner upstream, so it is refused for that reason, and a verified spec says what upstream calls it.
func TestHealersAreGearPlannerOnlyAndStatusIsSaid(t *testing.T) {
	for class, rotation := range map[string]string{"PRIEST": "holy_discipline", "PALADIN": "holy", "DRUID": "restoration", "SHAMAN": "restoration"} {
		_, failure := resolveSpec(class, rotation)
		if failure == nil || !strings.Contains(failure.Message, "gear planner") {
			t.Errorf("%s %s: %+v", class, rotation, failure)
		}
		for _, spec := range specs {
			if spec.Class == class && spec.Name == rotation && (!spec.GearPlannerOnly() || spec.Verified) {
				t.Errorf("%s %s must be a gear planner and never verified", class, rotation)
			}
		}
	}
	bear, _ := resolveSpec("DRUID", "feral_bear")
	mage, _ := resolveSpec("MAGE", "frost")
	if note := upstreamStatusNote(bear); !strings.Contains(note, "ALPHA") {
		t.Fatalf("Feral Bear is alpha upstream since engine f6ef2e6: %q", note)
	}
	// No spec is unlaunched at the pinned revision; one that becomes so again is worded as upstream words it.
	upstreamStatus["SpecFeralBearDruid"] = "unlaunched"
	note := upstreamStatusNote(bear)
	upstreamStatus["SpecFeralBearDruid"] = "alpha"
	if !strings.Contains(note, "WORK IN PROGRESS") || !strings.Contains(note, "should not be used for general purposes") {
		t.Fatalf("an unlaunched spec: %q", note)
	}
	if note := upstreamStatusNote(mage); !strings.Contains(note, "ALPHA") {
		t.Fatalf("Mage is alpha upstream: %q", note)
	}
	for _, spec := range specs {
		if spec.Verified && upstreamStatusNote(spec) == "" {
			t.Errorf("%s is verified but carries no upstream status", spec.Key())
		}
	}
}
