package worker

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"needsim/worker/schema"
)

func comparisonFixture(t *testing.T) []byte {
	t.Helper()
	data, err := os.ReadFile("fixtures/warrior-chest.v1.json")
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func comparisonRequest(t *testing.T) *Comparison {
	t.Helper()
	request, err := ReadComparison(bytes.NewReader(comparisonFixture(t)))
	if err != nil {
		t.Fatal(err)
	}
	return request
}

func comparisonRunner(t *testing.T) *Runner {
	t.Helper()
	runner := helperRunner(t)
	runner.catalogOnce.Do(func() {
		catalog := &itemCatalog{items: map[int]catalogItem{}, chestEnchants: map[int]bool{1891: true}}
		ids := []int{12620, 18404, 12625, 10148, 11604, 16735, 13072, 13077, 12619, 13070, 18821, 15855, 10659, 10779, 12774, 17016, 16996}
		types := []string{"Head", "Neck", "Shoulder", "Back", "Chest", "Wrist", "Hands", "Waist", "Legs", "Feet", "Finger", "Finger", "Trinket", "Trinket", "Weapon", "Weapon", "Ranged"}
		for i, id := range ids {
			catalog.items[id] = catalogItem{ID: id, Name: "Reference item", Type: "ItemType" + types[i], ArmorType: "ArmorTypePlate", HasScaling: true}
		}
		catalog.items[12618] = catalogItem{ID: 12618, Name: "Enchanted Thorium Breastplate", Type: "ItemTypeChest", ArmorType: "ArmorTypePlate", HasScaling: true}
		runner.catalog = catalog
	})
	return runner
}

func TestComparisonFixtureProvenance(t *testing.T) {
	request := comparisonRequest(t)
	var provenance struct {
		SHA256     string `json:"fixture_sha256"`
		BaseSHA256 string `json:"baseline_fixture_sha256"`
		Revision   string `json:"engine_revision"`
	}
	data, err := os.ReadFile("fixtures/warrior-chest.v1.provenance.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &provenance); err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(comparisonFixture(t))
	baseDigest := sha256.Sum256(fixture(t))
	if provenance.SHA256 != hex.EncodeToString(digest[:]) || provenance.BaseSHA256 != hex.EncodeToString(baseDigest[:]) || provenance.Revision != request.Baseline.EngineRevision {
		t.Fatal("comparison provenance mismatch")
	}
	var reference, baseline map[string]any
	_ = json.Unmarshal(fixture(t), &reference)
	_ = json.Unmarshal(request.Baseline.Input, &baseline)
	object(baseline, "simOptions")["iterations"] = float64(100)
	want, _ := json.Marshal(reference["input"])
	got, _ := json.Marshal(baseline)
	if !bytes.Equal(want, got) {
		t.Fatal("baseline differs from upstream reference beyond iteration count")
	}
}

func TestComparisonChangesOnlyChestAndPreservesRequest(t *testing.T) {
	request := comparisonRequest(t)
	var input map[string]any
	_ = json.Unmarshal(request.Baseline.Input, &input)
	player := nativePlayer(map[string]any{"input": input})
	object(player, "equipment")["items"].([]any)[chestIndex].(map[string]any)["enchant"] = 1891
	request.Baseline.Input, _ = json.Marshal(input)
	before, _ := json.Marshal(request)
	prepared, err := comparisonRunner(t).prepareComparison(request)
	if err != nil {
		t.Fatal(err)
	}
	if prepared.baselineItem.Enchant != 1891 || prepared.candidateItem.Enchant != 0 {
		t.Fatal("incorrect enchant policy")
	}
	object(player, "equipment")["items"].([]any)[chestIndex] = map[string]any{"id": 12618}
	expected, _ := json.Marshal(input)
	expected, _ = schema.Normalize(expected, request.Baseline.EngineRevision)
	if !bytes.Equal(expected, prepared.candidate.native) {
		t.Fatal("candidate changed a setting other than the chest")
	}
	after, _ := json.Marshal(request)
	if !bytes.Equal(before, after) {
		t.Fatal("caller request mutated")
	}
	if prepared.baseline.job.RequestID != request.RequestID || prepared.candidate.job.RequestID != request.RequestID {
		t.Fatal("variants lack shared request identity")
	}
}

func TestComparisonRejectsUnsupportedGearBeforeProcess(t *testing.T) {
	t.Setenv("NEEDSIM_TEST_ENGINE", "comparison")
	marker := filepath.Join(t.TempDir(), "runs")
	t.Setenv("NEEDSIM_TEST_RUNS", marker)
	tests := []struct {
		name, code string
		change     func(*Comparison, *Runner)
	}{
		{"slot", "invalid_armor_candidate", func(c *Comparison, r *Runner) { c.Candidate.Slot = "main_hand" }},
		{"unknown item", "invalid_armor_candidate", func(c *Comparison, r *Runner) { c.Candidate.ItemID = 999999 }},
		{"wrong type", "invalid_armor_candidate", func(c *Comparison, r *Runner) { c.Candidate.ItemID = 12620 }},
		{"class restriction", "invalid_armor_candidate", func(c *Comparison, r *Runner) {
			v := r.catalog.items[12618]
			v.Classes = []int{9}
			r.catalog.items[12618] = v
		}},
		{"armor type", "invalid_armor_candidate", func(c *Comparison, r *Runner) {
			v := r.catalog.items[12618]
			v.ArmorType = "ArmorTypeCloth"
			r.catalog.items[12618] = v
		}},
		{"special restriction", "unsupported_armor_candidate", func(c *Comparison, r *Runner) {
			v := r.catalog.items[12618]
			v.HasRandomSuffix = true
			r.catalog.items[12618] = v
		}},
		{"missing scaling", "unsupported_armor_candidate", func(c *Comparison, r *Runner) {
			v := r.catalog.items[12618]
			v.HasScaling = false
			r.catalog.items[12618] = v
		}},
		{"duplicate chest", "invalid_armor_candidate", func(c *Comparison, r *Runner) {
			changeBaseline(c, func(p map[string]any) { object(p, "equipment")["items"].([]any)[0] = map[string]any{"id": 11604} })
		}},
		{"unknown enchant", "unsupported_armor_candidate", func(c *Comparison, r *Runner) {
			changeBaseline(c, func(p map[string]any) { object(p, "equipment")["items"].([]any)[4].(map[string]any)["enchant"] = 99999 })
		}},
		{"random variant", "unsupported_armor_candidate", func(c *Comparison, r *Runner) {
			changeBaseline(c, func(p map[string]any) {
				object(p, "equipment")["items"].([]any)[4].(map[string]any)["randomSuffix"] = 123
			})
		}},
		{"short equipment", "invalid_armor_candidate", func(c *Comparison, r *Runner) {
			changeBaseline(c, func(p map[string]any) { object(p, "equipment")["items"] = []any{map[string]any{"id": 11604}} })
		}},
		{"database override", "unsupported_armor_candidate", func(c *Comparison, r *Runner) {
			changeBaseline(c, func(p map[string]any) { p["database"] = map[string]any{} })
		}},
		{"item swap", "unsupported_armor_candidate", func(c *Comparison, r *Runner) {
			changeBaseline(c, func(p map[string]any) { p["enableItemSwap"] = true })
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			runner := comparisonRunner(t)
			request := comparisonRequest(t)
			tt.change(request, runner)
			if result, err := runner.Compare(context.Background(), request); result != nil || err == nil || err.Code != tt.code {
				t.Fatalf("want %s, got %+v %+v", tt.code, result, err)
			}
		})
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("invalid gear started an engine process")
	}
}

func changeBaseline(request *Comparison, change func(map[string]any)) {
	var input map[string]any
	_ = json.Unmarshal(request.Baseline.Input, &input)
	change(nativePlayer(map[string]any{"input": input}))
	request.Baseline.Input, _ = json.Marshal(input)
}

func TestComparisonEnvelopeValidation(t *testing.T) {
	for _, tt := range []struct{ old, new, code string }{
		{`"comparison_version": 1`, `"comparison_version": 2`, "unsupported_comparison_version"},
		{`"slot": "chest"`, `"slot": "ring"`, "invalid_armor_candidate"},
		{`"item_id": 12618`, `"item_id": 0`, "invalid_armor_candidate"},
		{`"item_id": 12618`, `"item_id": 2147483648`, "invalid_armor_candidate"},
		{`"item_id": 12618`, `"item_id": 12618,"enchant":1891`, "invalid_request"},
		{`"comparison_version": 1`, `"comparison_version": 1,"comparison_version":1`, "invalid_json"},
		{`"request_id": "warrior-chest-reference-v1"`, `"request_id": "../invalid"`, "invalid_comparison_request"},
	} {
		_, err := ReadComparison(strings.NewReader(strings.Replace(string(comparisonFixture(t)), tt.old, tt.new, 1)))
		if err == nil || err.Code != tt.code {
			t.Fatalf("want %s, got %+v", tt.code, err)
		}
	}
	if _, err := validateComparison(nil); err == nil {
		t.Fatal("nil accepted")
	}
}

func TestComparisonProcessAndArtifacts(t *testing.T) {
	t.Setenv("NEEDSIM_TEST_ENGINE", "comparison")
	runner := comparisonRunner(t)
	result, err := runner.Compare(context.Background(), comparisonRequest(t))
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != "complete" || result.Baseline.DPS != 500 || result.Candidate.DPS != 550 || result.Difference.Absolute != 50 || *result.Difference.Percentage != 10 || result.Difference.Outcome != "upgrade" {
		t.Fatalf("incorrect comparison: %+v", result)
	}
	if result.Baseline.Iterations != 1000 || result.Candidate.Iterations != 1000 || result.CandidatePolicy != "as_dropped_unenchanted" {
		t.Fatal("incorrect settings or assumptions")
	}
	for _, path := range []string{result.Artifacts.Request, result.Artifacts.Summary, result.Baseline.Artifacts.Input, result.Candidate.Artifacts.Input} {
		if _, err := os.Stat(path); err != nil {
			t.Fatal(err)
		}
	}
	if result.Baseline.InputSHA256 == result.Candidate.InputSHA256 || result.Baseline.RunID == result.Candidate.RunID {
		t.Fatal("variants were not separately retained")
	}
}

func TestComparisonFailureCannotBecomeSuccess(t *testing.T) {
	for _, mode := range []string{"baseline_error", "candidate_error"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("NEEDSIM_TEST_ENGINE", mode)
			marker := filepath.Join(t.TempDir(), "runs")
			t.Setenv("NEEDSIM_TEST_RUNS", marker)
			runner := comparisonRunner(t)
			result, err := runner.Compare(context.Background(), comparisonRequest(t))
			if result != nil || err == nil || err.Code != "engine_process_failed" {
				t.Fatalf("failure became success: %+v %+v", result, err)
			}
			data, _ := os.ReadFile(marker)
			want := 1
			if mode == "candidate_error" {
				want = 2
			}
			if len(strings.Fields(string(data))) != want {
				t.Fatal("wrong number of runs after failure")
			}
			t.Setenv("NEEDSIM_TEST_ENGINE", "comparison")
			if _, err := runner.Compare(context.Background(), comparisonRequest(t)); err != nil {
				t.Fatalf("worker did not recover: %v", err)
			}
		})
	}
}

func TestComparisonUsesOneDeadline(t *testing.T) {
	t.Setenv("NEEDSIM_TEST_ENGINE", "comparison_slow")
	runner := comparisonRunner(t)
	runner.timeout = 300 * time.Millisecond
	marker := filepath.Join(t.TempDir(), "runs")
	t.Setenv("NEEDSIM_TEST_RUNS", marker)
	if result, err := runner.Compare(context.Background(), comparisonRequest(t)); result != nil || err == nil || err.Code != "simulation_timeout" || !strings.HasPrefix(err.Message, "Candidate") {
		t.Fatalf("two runs did not share a deadline: %+v %+v", result, err)
	}
	data, _ := os.ReadFile(marker)
	if len(strings.Fields(string(data))) != 2 {
		t.Fatal("candidate did not start within shared budget")
	}
}

func TestComparisonOwnsWorkerDuringCandidate(t *testing.T) {
	t.Setenv("NEEDSIM_TEST_ENGINE", "comparison_slow")
	marker := filepath.Join(t.TempDir(), "runs")
	t.Setenv("NEEDSIM_TEST_RUNS", marker)
	runner := comparisonRunner(t)
	request := comparisonRequest(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan string, 1)
	go func() {
		_, err := runner.Compare(ctx, request)
		if err == nil {
			done <- "success"
		} else {
			done <- err.Code
		}
	}()
	deadline := time.After(2 * time.Second)
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	for {
		data, _ := os.ReadFile(marker)
		if len(strings.Fields(string(data))) == 2 {
			break
		}
		select {
		case <-ticker.C:
		case <-deadline:
			t.Fatal("candidate did not start")
		}
	}
	if _, err := runner.Run(context.Background(), request.Baseline); err == nil || err.Code != "worker_busy" {
		t.Fatalf("simulation interleaved: %+v", err)
	}
	if _, err := runner.Compare(context.Background(), request); err == nil || err.Code != "worker_busy" {
		t.Fatalf("comparison interleaved: %+v", err)
	}
	cancel()
	select {
	case code := <-done:
		if code != "simulation_canceled" {
			t.Fatal(code)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("comparison did not cancel")
	}
}

func TestDifferenceUncertaintyAndUndefinedPercentage(t *testing.T) {
	base := Result{Status: "complete", EngineRevision: "same", EngineSHA256: "same", Player: "Warrior", CharacterLevel: 60, Iterations: 100, DPS: 500, DPSStdev: 20}
	for _, tt := range []struct {
		dps, delta float64
		outcome    string
	}{{550, 50, "upgrade"}, {450, -50, "downgrade"}, {501, 1, "inconclusive"}, {500, 0, "inconclusive"}} {
		candidate := base
		candidate.DPS = tt.dps
		result, err := compareResults(&base, &candidate)
		if err != nil {
			t.Fatal(err)
		}
		if result.Absolute != tt.delta || result.Outcome != tt.outcome || result.Uncertainty.StandardErrorUpperBound != 4 || math.Abs(result.Uncertainty.ConfidenceInterval.Lower-(tt.delta-7.84)) > 1e-9 {
			t.Fatalf("incorrect uncertainty: %+v", result)
		}
	}
	zero := base
	zero.DPS = 0
	result, err := compareResults(&zero, &base)
	if err != nil || result.Percentage != nil {
		t.Fatal("zero baseline produced a defined percentage")
	}
	for _, change := range []func(*Result){func(r *Result) { r.EngineSHA256 = "other" }, func(r *Result) { r.Iterations++ }, func(r *Result) { r.Status = "failed" }, func(r *Result) { r.DPS = math.NaN() }, func(r *Result) { r.DPSStdev = -1 }} {
		candidate := base
		change(&candidate)
		if _, err := compareResults(&base, &candidate); err == nil {
			t.Fatal("invalid comparison results accepted")
		}
	}
}
