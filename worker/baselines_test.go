package worker

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func countRuns(t *testing.T, marker string) int {
	t.Helper()
	data, _ := os.ReadFile(marker)
	return len(strings.Fields(string(data)))
}

func TestBaselineIsSimulatedOnceForAnIdenticalCharacter(t *testing.T) {
	t.Setenv("NEEDSIM_TEST_ENGINE", "comparison")
	marker := filepath.Join(t.TempDir(), "runs")
	t.Setenv("NEEDSIM_TEST_RUNS", marker)
	runner := placementRunner(t)

	first, failure := runner.ComparePlacements(context.Background(), placementRequest(t, testRing, nil))
	if failure != nil || first.BaselineCached {
		t.Fatalf("first comparison: cached=%v %v", first != nil && first.BaselineCached, failure)
	}
	if got := countRuns(t, marker); got != 3 { // baseline + two ring slots
		t.Fatalf("first comparison ran %d simulations, want 3", got)
	}
	// Another item for the same character: only its placements are simulated.
	second, failure := runner.ComparePlacements(context.Background(), placementRequest(t, 900011, nil))
	if failure != nil || !second.BaselineCached || second.Baseline.DPS != first.Baseline.DPS {
		t.Fatalf("second comparison must reuse the baseline: %+v %v", second, failure)
	}
	if got := countRuns(t, marker); got != 5 {
		t.Fatalf("second comparison added %d simulations, want 2", got-3)
	}
	// The same item again is a complete rerun of its placements but not of the baseline.
	if again, _ := runner.ComparePlacements(context.Background(), placementRequest(t, testRing, nil)); again == nil || !again.BaselineCached || countRuns(t, marker) != 7 {
		t.Fatalf("repeat: %+v runs %d", again, countRuns(t, marker))
	}
}

func TestChangedCharacterSettingsOrEngineInvalidateTheCachedBaseline(t *testing.T) {
	t.Setenv("NEEDSIM_TEST_ENGINE", "comparison")
	marker := filepath.Join(t.TempDir(), "runs")
	t.Setenv("NEEDSIM_TEST_RUNS", marker)
	runner := placementRunner(t)
	if _, failure := runner.ComparePlacements(context.Background(), placementRequest(t, testRing, nil)); failure != nil {
		t.Fatal(failure)
	}
	base := countRuns(t, marker)

	edit := func(name string, change func(player map[string]any, input map[string]any)) {
		t.Helper()
		request := placementRequest(t, testRing, nil)
		var input map[string]any
		_ = json.Unmarshal(request.Baseline.Input, &input)
		change(nativePlayer(map[string]any{"input": input}), input)
		request.Baseline.Input, _ = json.Marshal(input)
		before := countRuns(t, marker)
		result, failure := runner.ComparePlacements(context.Background(), request)
		if failure != nil || result.BaselineCached {
			t.Fatalf("%s must not reuse the cached baseline: %v %+v", name, failure, result)
		}
		if countRuns(t, marker)-before != 3 {
			t.Fatalf("%s: expected a full rerun", name)
		}
	}
	edit("a gear change", func(player, _ map[string]any) {
		object(player, "equipment")["items"].([]any)[12] = map[string]any{"id": 10779} // another trinket
	})
	edit("talents", func(player, _ map[string]any) { player["talentsString"] = "30305213001-15053105102210501" })
	edit("a setting", func(player, _ map[string]any) { player["distanceFromTarget"] = float64(9) })
	edit("the encounter", func(_ map[string]any, input map[string]any) { object(input, "encounter")["duration"] = float64(45) })
	edit("the seed", func(_ map[string]any, input map[string]any) { object(input, "simOptions")["randomSeed"] = "202" })
	edit("the iterations", func(_ map[string]any, input map[string]any) { object(input, "simOptions")["iterations"] = float64(500) })

	// A different engine binary (an update, chunk 17) or adapter must not share results.
	before := countRuns(t, marker)
	runner.manifest.BinarySHA256 = "another-engine-build"
	if result, failure := runner.ComparePlacements(context.Background(), placementRequest(t, testRing, nil)); failure != nil || result.BaselineCached || countRuns(t, marker)-before != 3 {
		t.Fatalf("a new engine must recompute the baseline: %v %+v", failure, result)
	}
	if base == 0 {
		t.Fatal("no runs were counted")
	}
}

func TestFailedBaselinesAreNeverCached(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "runs")
	t.Setenv("NEEDSIM_TEST_RUNS", marker)
	runner := placementRunner(t)
	t.Setenv("NEEDSIM_TEST_ENGINE", "baseline_error")
	// baseline_error fails the chest-11604 baseline; the placement baseline has that chest.
	if _, failure := runner.ComparePlacements(context.Background(), placementRequest(t, testRing, nil)); failure == nil {
		t.Fatal("expected the baseline to fail")
	}
	t.Setenv("NEEDSIM_TEST_ENGINE", "comparison")
	result, failure := runner.ComparePlacements(context.Background(), placementRequest(t, testRing, nil))
	if failure != nil || result.BaselineCached {
		t.Fatalf("a failure must not poison later comparisons: %v %+v", failure, result)
	}
}

func TestBaselineCacheIsBounded(t *testing.T) {
	var cache baselineCache
	for i := 0; i < baselineCacheSize+5; i++ {
		cache.put(string(rune('a'+i)), &Result{DPS: float64(i)})
	}
	if _, ok := cache.get("a"); ok {
		t.Fatal("the oldest entry must be evicted")
	}
	if result, ok := cache.get(string(rune('a' + baselineCacheSize + 4))); !ok || result.DPS != float64(baselineCacheSize+4) {
		t.Fatal("the newest entry must be kept")
	}
	if len(cache.entries) != baselineCacheSize {
		t.Fatalf("cache holds %d entries, want %d", len(cache.entries), baselineCacheSize)
	}
}

func TestEngineThreadLimitIsPassedToTheProcess(t *testing.T) {
	runner := helperRunner(t)
	runner.threads = 5
	found := false
	for _, entry := range runner.environment() {
		if entry == "GOMAXPROCS=5" {
			found = true
		}
		if strings.HasPrefix(entry, "GOMAXPROCS=") && entry != "GOMAXPROCS=5" {
			t.Fatalf("a stale GOMAXPROCS survived: %s", entry)
		}
	}
	if !found {
		t.Fatal("the thread limit was not applied")
	}
	if !contains(workerEnvironment(), "GOMAXPROCS=2") {
		t.Fatal("the default limit must stay 2")
	}
}

func contains(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}
