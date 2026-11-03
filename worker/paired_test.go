package worker

import (
	"context"
	"encoding/json"
	"math"
	"os"
	"strings"
	"testing"
	"time"

	"needsim/protocol"
)

// noisy returns n values around center whose spread is far larger than any difference
// the tests below look for, the way per-iteration DPS varies with luck.
func noisy(n int, center float64) []float64 {
	values := make([]float64, n)
	for i := range values {
		values[i] = center + 30*math.Sin(float64(i)*1.7)
	}
	return values
}

func shifted(values []float64, by func(i int) float64) []float64 {
	out := make([]float64, len(values))
	for i, value := range values {
		out[i] = value + by(i)
	}
	return out
}

func meanAndStdev(values []float64) (float64, float64) {
	mean := 0.0
	for _, value := range values {
		mean += value
	}
	mean /= float64(len(values))
	squares := 0.0
	for _, value := range values {
		squares += (value - mean) * (value - mean)
	}
	return mean, math.Sqrt(squares / float64(len(values)))
}

func runs(values []float64) metricRuns {
	mean, stdev := meanAndStdev(values)
	return metricRuns{average: mean, stdev: stdev, values: values}
}

func TestPairingDecidesWhatTheConservativeBoundCannot(t *testing.T) {
	const n = 100 // the engine's old default, where the bound could not decide a +1% item
	baseline := noisy(n, 300)
	upgrade := shifted(baseline, func(i int) float64 { return 3 + 0.5*math.Cos(float64(i)) }) // +1%, with a little noise of its own
	paired, failure := compareMetric(runs(baseline), runs(upgrade), n, false)
	if failure != nil {
		t.Fatal(failure)
	}
	if paired.Uncertainty.Method != "paired_normal" || paired.Outcome != "upgrade" || paired.Uncertainty.StandardError <= 0 ||
		paired.Uncertainty.StandardErrorUpperBound != 0 {
		t.Fatalf("paired: %+v", paired)
	}
	unpaired, _ := compareMetric(metricRuns{runs(baseline).average, runs(baseline).stdev, nil}, metricRuns{runs(upgrade).average, runs(upgrade).stdev, nil}, n, false)
	if unpaired.Uncertainty.Method != "conservative_normal_bound" || unpaired.Outcome != "inconclusive" || unpaired.Uncertainty.StandardErrorUpperBound <= 0 {
		t.Fatalf("without values the conservative bound must still be used: %+v", unpaired)
	}
	if width := func(d *DPSDifference) float64 {
		return d.Uncertainty.ConfidenceInterval.Upper - d.Uncertainty.ConfidenceInterval.Lower
	}; width(paired) >= width(unpaired)/10 {
		t.Fatalf("pairing must narrow the interval a lot here: paired %+v, unpaired %+v", paired.Uncertainty, unpaired.Uncertainty)
	}
	if paired.Absolute != unpaired.Absolute {
		t.Fatal("pairing changes the uncertainty, never the difference itself")
	}
}

func TestPracticallySameAndOtherOutcomes(t *testing.T) {
	const n = 1000
	baseline := noisy(n, 300) // margin: 0.5% of 300 = 1.5 DPS
	for name, tt := range map[string]struct {
		by            func(i int) float64
		lowerIsBetter bool
		want          string
	}{
		"a tiny but certain change is the same":  {func(int) float64 { return 0.2 }, false, "same"},
		"no change at all is the same":           {func(int) float64 { return 0 }, false, "same"},
		"a small certain gain is an upgrade":     {func(int) float64 { return 2 }, false, "upgrade"},
		"a small certain loss is a downgrade":    {func(int) float64 { return -2 }, false, "downgrade"},
		"noisy around a small gain is not sure":  {func(i int) float64 { return 1 + 40*math.Sin(float64(i)*0.37) }, false, "inconclusive"},
		"less of a lower-is-better metric helps": {func(int) float64 { return -2 }, true, "upgrade"},
		"more of a lower-is-better metric hurts": {func(int) float64 { return 2 }, true, "downgrade"},
	} {
		got, failure := compareMetric(runs(baseline), runs(shifted(baseline, tt.by)), n, tt.lowerIsBetter)
		if failure != nil {
			t.Fatalf("%s: %v", name, failure)
		}
		if got.Outcome != tt.want || math.Abs(got.Uncertainty.EquivalenceMargin-1.5) > 0.01 {
			t.Errorf("%s: got %s (margin %v, interval %+v), want %s", name, got.Outcome, got.Uncertainty.EquivalenceMargin, got.Uncertainty.ConfidenceInterval, tt.want)
		}
	}
}

func TestPairingNeedsOneFiniteValuePerIteration(t *testing.T) {
	baseline := noisy(100, 300)
	for name, candidate := range map[string][]float64{
		"too few values":   noisy(99, 303),
		"a value is NaN":   append(noisy(99, 303), math.NaN()),
		"no values at all": nil,
	} {
		got, failure := compareMetric(runs(baseline), metricRuns{303, 30, candidate}, 100, false)
		if failure != nil || got.Uncertainty.Method != "conservative_normal_bound" {
			t.Errorf("%s: must fall back to the conservative bound: %+v %v", name, got, failure)
		}
	}
}

// The engine's per-iteration values are read for DPS (and a tank's threat and damage
// taken) only when there is one per completed iteration, and never serialized.
func TestResultKeepsIterationValuesOnlyInMemory(t *testing.T) {
	expected := &validatedJob{player: "P", iterations: 3, tank: true}
	data := []byte(`{"error": null, "iterationsDone": 3, "raidMetrics": {"dps": {"avg": 10}, "parties": [{"players": [{"name": "P",
		"dps": {"avg": 10, "stdev": 1, "allValues": [9, 10, 11]},
		"threat": {"avg": 20, "stdev": 2, "allValues": [18, 20, 22]},
		"dtps": {"avg": 5, "stdev": 1, "allValues": [4, 5, 6]}}]}]}}`)
	result, err := readResult(data, expected)
	if err != nil {
		t.Fatal(err)
	}
	if result.values == nil || len(result.values.dps) != 3 || len(result.values.tps) != 3 || len(result.values.dtps) != 3 {
		t.Fatalf("values: %+v", result.values)
	}
	encoded, _ := json.Marshal(result)
	if strings.Contains(string(encoded), "values") { // no field of a serialized result holds them
		t.Fatalf("per-iteration values must never be serialized: %s", encoded)
	}
	short := []byte(strings.Replace(string(data), `"allValues": [9, 10, 11]`, `"allValues": [9, 10]`, 1))
	if result, err = readResult(short, expected); err != nil || result.values != nil {
		t.Fatalf("a value list of the wrong length must be ignored: %+v %v", result.values, err)
	}
}

func TestComparisonRunsAskTheEngineForIterationValues(t *testing.T) {
	native := []byte(`{"simOptions": {"isTest": true, "iterations": 100, "randomSeed": "101"}, "type": "SimTypeIndividual"}`)
	kept, err := keepIterationValues(native)
	if err != nil {
		t.Fatal(err)
	}
	var input struct {
		SimOptions map[string]any `json:"simOptions"`
		Type       string         `json:"type"`
	}
	if json.Unmarshal(kept, &input) != nil || input.SimOptions["saveAllValues"] != true || input.SimOptions["randomSeed"] != "101" ||
		input.SimOptions["iterations"] != float64(100) || input.Type != "SimTypeIndividual" {
		t.Fatalf("only saveAllValues may change: %s", kept)
	}

	// A comparison run records what the engine really ran; a direct simulation runs its job unchanged.
	t.Setenv("NEEDSIM_TEST_ENGINE", "success")
	runner := helperRunner(t)
	validated, failure := validateJob(fixtureJob(t))
	if failure != nil {
		t.Fatal(failure)
	}
	for keep, want := range map[bool]bool{true: true, false: false} {
		result, failure := runner.execute(context.Background(), validated, keep)
		if failure != nil {
			t.Fatal(failure)
		}
		saved, _ := os.ReadFile(result.Artifacts.Input)
		if got := strings.Contains(string(saved), `"saveAllValues":true`); got != want {
			t.Fatalf("keepValues=%v: request.json saveAllValues=%v", keep, got)
		}
	}
}

// With the real engine an import runs DefaultComparisonIterations, pairs its runs, and
// decides the Warrior reference chest (+1.45%, which 100 unpaired iterations called
// inconclusive); a tank pairs its threat and damage taken as well.
func TestRealComparisonsArePaired(t *testing.T) {
	cache := os.Getenv("NEEDSIM_ENGINE_CACHE")
	if cache == "" {
		t.Skip("set NEEDSIM_ENGINE_CACHE to run real paired comparisons")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	runner, failure := New(ctx, Config{CacheDir: cache, ArtifactsDir: t.TempDir()})
	if failure != nil {
		t.Fatal(failure)
	}
	comparison, failure := runner.ComparisonFromExport(readExportFixture(t, "warrior-export.v1.json"), ExportSettings{Rotation: "fury", Preset: "unbuffed-v1"})
	if failure != nil {
		t.Fatalf("%v %+v", failure, failure.Issues)
	}
	result, failure := runner.ComparePlacements(ctx, comparison)
	if failure != nil || len(result.Variants) != 1 {
		t.Fatalf("%+v %+v", failure, result)
	}
	chest := result.Variants[0].Difference
	if result.Baseline.Iterations != DefaultComparisonIterations || chest.Uncertainty.Method != "paired_normal" || chest.Outcome != "upgrade" {
		t.Fatalf("the reference chest must be a paired upgrade at %d iterations: %d iterations, %+v", DefaultComparisonIterations, result.Baseline.Iterations, chest)
	}
	t.Logf("chest %+.2f DPS (%+.2f%%), paired 95%% interval %+.2f..%+.2f, %d ms", chest.Absolute, *chest.Percentage,
		chest.Uncertainty.ConfidenceInterval.Lower, chest.Uncertainty.ConfidenceInterval.Upper, result.ElapsedMS)

	request := feralBearExportRequest(t)
	request.Candidate = protocol.Candidate{Item: protocol.Item{ID: 21189, Link: "item:21189:0:0:0:0:0:0:0:60"}, EquipLocation: "INVTYPE_FINGER"}
	if comparison, failure = runner.ComparisonFromExport(request, feralBearSettings); failure != nil {
		t.Fatalf("%v %+v", failure, failure.Issues)
	}
	if result, failure = runner.ComparePlacements(ctx, comparison); failure != nil || len(result.Variants) == 0 || result.Variants[0].Tank == nil {
		t.Fatalf("%+v %+v", failure, result)
	}
	tank := result.Variants[0].Tank
	for name, difference := range map[string]DPSDifference{"threat": tank.TPS, "damage taken": tank.DTPS, "dps": tank.DPS} {
		if difference.Uncertainty.Method != "paired_normal" {
			t.Fatalf("a tank's %s must be paired too: %+v", name, difference.Uncertainty)
		}
	}
	t.Logf("tank ring: %s overall (threat %s, damage taken %s, DPS %s)", tank.Overall, tank.TPS.Outcome, tank.DTPS.Outcome, tank.DPS.Outcome)
}
