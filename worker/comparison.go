package worker

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"time"

	"needsim/protocol"
	"needsim/worker/classes"
)

const ComparisonVersion = 1
const chestIndex = 4

type ArmorCandidate struct {
	Slot   string `json:"slot"`
	ItemID int    `json:"item_id"`
}

type Comparison struct {
	ComparisonVersion int            `json:"comparison_version"`
	RequestID         string         `json:"request_id"`
	Baseline          *Job           `json:"baseline"`
	Candidate         ArmorCandidate `json:"candidate"`
}

type ComparedItem struct {
	ItemID  int    `json:"item_id"`
	Name    string `json:"name"`
	Enchant int    `json:"enchant"`
}

type DifferenceUncertainty struct {
	Method                  string   `json:"method"`
	StandardErrorUpperBound float64  `json:"standard_error_upper_bound"`
	ConfidenceLevel         float64  `json:"confidence_level"`
	ConfidenceInterval      Interval `json:"confidence_interval"`
}

type DPSDifference struct {
	Absolute    float64               `json:"absolute"`
	Percentage  *float64              `json:"percentage"`
	Outcome     string                `json:"outcome"`
	Uncertainty DifferenceUncertainty `json:"uncertainty"`
}

type ComparisonArtifacts struct {
	Request string `json:"request"`
	Summary string `json:"summary"`
}

type ComparisonResult struct {
	Status            string              `json:"status"`
	ComparisonVersion int                 `json:"comparison_version"`
	RequestID         string              `json:"request_id"`
	ComparisonID      string              `json:"comparison_id"`
	EngineRevision    string              `json:"engine_revision"`
	EngineSHA256      string              `json:"engine_sha256"`
	Slot              string              `json:"slot"`
	CandidatePolicy   string              `json:"candidate_policy"`
	BaselineItem      ComparedItem        `json:"baseline_item"`
	CandidateItem     ComparedItem        `json:"candidate_item"`
	Baseline          *Result             `json:"baseline"`
	BaselineCached    bool                `json:"baseline_cached"`
	Candidate         *Result             `json:"candidate"`
	Difference        DPSDifference       `json:"difference"`
	ElapsedMS         int64               `json:"elapsed_ms"`
	Artifacts         ComparisonArtifacts `json:"artifacts"`
}

func ReadComparison(reader io.Reader) (*Comparison, *protocol.Error) {
	var request Comparison
	if err := protocol.DecodeObject(reader, &request); err != nil {
		return nil, err
	}
	if _, err := validateComparison(&request); err != nil {
		return nil, err
	}
	return &request, nil
}

func validateComparison(request *Comparison) (*validatedJob, *protocol.Error) {
	if request == nil {
		return nil, problem("invalid_comparison_request", "A comparison request is required.")
	}
	if request.ComparisonVersion != ComparisonVersion {
		return nil, problem("unsupported_comparison_version", "Expected comparison_version 1.")
	}
	if !requestIdentifier.MatchString(request.RequestID) {
		return nil, problem("invalid_comparison_request", "request_id must be a 1–128 character identifier.")
	}
	if request.Candidate.Slot != "chest" || request.Candidate.ItemID <= 0 || int64(request.Candidate.ItemID) > math.MaxInt32 {
		return nil, problem("invalid_armor_candidate", "Specify slot chest and a positive 32-bit item_id.")
	}
	return validateJob(request.Baseline)
}

type preparedComparison struct {
	request                     Comparison
	baseline, candidate         *validatedJob
	baselineItem, candidateItem ComparedItem
}

// baselineGear is a validated baseline with its decoded native input.
type baselineGear struct {
	validated *validatedJob
	input     map[string]any
	items     []any // the 17 native equipment entries, aliasing input
	catalog   *itemCatalog
	spec      specDefinition
	class     classes.Class
	rules     *classes.Capabilities
}

// nativeSlotTypes lists the item type each of the 17 native positions requires.
var nativeSlotTypes = []string{"Head", "Neck", "Shoulder", "Back", "Chest", "Wrist", "Hands", "Waist", "Legs", "Feet", "Finger", "Finger", "Trinket", "Trinket", "Weapon", "Weapon", "Ranged"}

// loadBaselineGear performs the checks shared by every comparison shape.
// requiredIndex names a position that must be occupied, or -1.
func (r *Runner) loadBaselineGear(job *Job, validated *validatedJob, requiredIndex int) (*baselineGear, *protocol.Error) {
	if validated.job.EngineRevision != r.manifest.Revision {
		return nil, problem("engine_revision_mismatch", "Comparison revision does not match the connected worker.")
	}
	catalog, err := r.loadCatalog()
	if err != nil {
		return nil, err
	}
	decoder := json.NewDecoder(bytes.NewReader(validated.native))
	decoder.UseNumber()
	var input map[string]any
	if err := decoder.Decode(&input); err != nil {
		return nil, problem("invalid_native_input", err.Error())
	}
	player := input["raid"].(map[string]any)["parties"].([]any)[0].(map[string]any)["players"].([]any)[0].(map[string]any)
	if _, exists := player["database"]; exists {
		return nil, problem("unsupported_armor_candidate", "Custom item databases are not supported in armor comparisons.")
	}
	className, _ := player["class"].(string)
	fields := map[string]json.RawMessage{}
	for key := range player {
		fields[key] = nil
	}
	spec, verified := specForNativePlayer(className, fields)
	rules, rulesErr := classes.Load()
	if !verified || rulesErr != nil {
		return nil, problem("unsupported_character", "The baseline is not a verified specialization.")
	}
	class, _ := rules.ByEngineName(className)
	if containsSwap(input) {
		return nil, problem("unsupported_armor_candidate", "Item swaps are not supported in armor comparisons.")
	}
	equipment := player["equipment"].(map[string]any)
	items, _ := equipment["items"].([]any)
	if len(items) != 17 {
		return nil, problem("invalid_armor_candidate", "Baseline equipment must use all 17 native slot positions, including empty objects for unequipped slots.")
	}
	// Chest, finger, trinket and weapon items are placed by the native loader by
	// item type and order, not by list index; checking every occupied position
	// keeps the baseline's own layout unambiguous.
	for index, value := range items {
		item := value.(map[string]any)
		id := jsonInt(item, "id")
		if id == 0 && len(item) == 0 && index != requiredIndex {
			continue
		}
		row, exists := catalog.items[id]
		if !exists || row.Type != "ItemType"+nativeSlotTypes[index] {
			return nil, problem("invalid_armor_candidate", fmt.Sprintf("Baseline equipment item at index %d is missing, unknown, or in the wrong native slot.", index))
		}
	}
	return &baselineGear{validated: validated, input: input, items: items, catalog: catalog, spec: spec, class: class, rules: rules}, nil
}

func (r *Runner) prepareComparison(request *Comparison) (*preparedComparison, *protocol.Error) {
	baseline, err := validateComparison(request)
	if err != nil {
		return nil, err
	}
	gear, err := r.loadBaselineGear(request.Baseline, baseline, chestIndex)
	if err != nil {
		return nil, err
	}
	catalog, input, items := gear.catalog, gear.input, gear.items
	oldSpec := items[chestIndex].(map[string]any)
	old, err := catalog.ordinaryChest(jsonInt(oldSpec, "id"))
	if err != nil {
		return nil, err
	}
	candidate, err := catalog.ordinaryChest(request.Candidate.ItemID)
	if err != nil {
		return nil, err
	}
	enchant := jsonInt(oldSpec, "enchant")
	if jsonInt(oldSpec, "randomSuffix") != 0 || (enchant != 0 && !catalog.chestEnchants[enchant]) {
		return nil, problem("unsupported_armor_candidate", "Baseline chest has an unsupported random variant or enchant.")
	}
	// Both copies retain the seed, rotation, talents, encounter, buffs, and all
	// other slots. A dropped candidate starts without the old chest's enchant.
	baseline.job.RequestID = request.RequestID
	items[chestIndex] = map[string]any{"id": candidate.ID}
	candidateJob := baseline.job
	candidateJob.Input, _ = json.Marshal(input)
	validatedCandidate, err := validateJob(&candidateJob)
	if err != nil {
		return nil, err
	}
	snapshot := *request
	snapshot.Baseline = &baseline.job
	return &preparedComparison{request: snapshot, baseline: baseline, candidate: validatedCandidate,
		baselineItem:  ComparedItem{ItemID: old.ID, Name: old.Name, Enchant: enchant},
		candidateItem: ComparedItem{ItemID: candidate.ID, Name: candidate.Name}}, nil
}

func jsonInt(object map[string]any, name string) int {
	number, _ := object[name].(json.Number)
	value, _ := number.Int64()
	return int(value)
}

// A rotation may hold item-swap actions (the Protection APL's Shield Wall swap) without any swap set being
// configured; only a configured swap set changes the gear, so the rotation is not searched.
func containsSwap(value any) bool {
	switch value := value.(type) {
	case map[string]any:
		for key, child := range value {
			if key == "rotation" {
				continue
			}
			if key == "itemSwap" || key == "activeItemSwapSet" || (key == "enableItemSwap" && child == true) || containsSwap(child) {
				return true
			}
		}
	case []any:
		for _, child := range value {
			if containsSwap(child) {
				return true
			}
		}
	}
	return false
}

// Compare reserves the worker for both runs and gives them one shared deadline.
// A failed variant never produces a completed comparison or a cached baseline.
func (r *Runner) Compare(ctx context.Context, request *Comparison) (*ComparisonResult, *protocol.Error) {
	if err := ctx.Err(); err != nil {
		return nil, contextError(err)
	}
	prepared, err := r.prepareComparison(request)
	if err != nil {
		return nil, err
	}
	if err := r.acquire(ctx); err != nil {
		return nil, err
	}
	defer func() { <-r.active }()
	r.pruneArtifacts()
	started := time.Now()
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()
	base := filepath.Join(filepath.Dir(r.manifest.BinaryPath), "comparisons")
	if err := os.MkdirAll(base, 0700); err != nil {
		return nil, problem("worker_io_error", err.Error())
	}
	directory, fileErr := os.MkdirTemp(base, "comparison-")
	if fileErr != nil {
		return nil, problem("worker_io_error", fileErr.Error())
	}
	artifacts := ComparisonArtifacts{Request: filepath.Join(directory, "comparison.json"), Summary: filepath.Join(directory, "summary.json")}
	if err := writeJSONFile(artifacts.Request, &prepared.request); err != nil {
		return nil, problem("worker_io_error", err.Error())
	}
	key := r.baselineKey(prepared.baseline)
	baseline, cached := r.baselines.get(key)
	if !cached {
		var err *protocol.Error
		if baseline, err = r.execute(ctx, prepared.baseline); err != nil {
			return nil, variantError("Baseline", err)
		}
		r.baselines.put(key, baseline)
	}
	candidate, err := r.execute(ctx, prepared.candidate)
	if err != nil {
		return nil, variantError("Candidate", err)
	}
	difference, err := compareResults(baseline, candidate)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, contextError(err)
	}
	result := &ComparisonResult{Status: "complete", ComparisonVersion: ComparisonVersion, RequestID: prepared.request.RequestID,
		ComparisonID: filepath.Base(directory), EngineRevision: r.manifest.Revision, EngineSHA256: r.manifest.BinarySHA256,
		Slot: "chest", CandidatePolicy: "as_dropped_unenchanted", BaselineItem: prepared.baselineItem, CandidateItem: prepared.candidateItem,
		Baseline: baseline, BaselineCached: cached, Candidate: candidate, Difference: *difference, ElapsedMS: time.Since(started).Milliseconds(), Artifacts: artifacts}
	if err := writeJSONFile(artifacts.Summary, result); err != nil {
		return nil, problem("worker_io_error", err.Error())
	}
	return result, nil
}

func variantError(variant string, err *protocol.Error) *protocol.Error {
	copy := *err
	copy.Message = variant + " simulation failed: " + err.Message
	return &copy
}

func compareResults(baseline, candidate *Result) (*DPSDifference, *protocol.Error) {
	if baseline == nil || candidate == nil || baseline.Status != "complete" || candidate.Status != "complete" ||
		baseline.EngineRevision != candidate.EngineRevision || baseline.EngineSHA256 != candidate.EngineSHA256 ||
		baseline.CharacterLevel != candidate.CharacterLevel || baseline.Player != candidate.Player ||
		baseline.Iterations != candidate.Iterations || baseline.Iterations < 3 {
		return nil, problem("comparison_result_invalid", "Cannot compare incomplete results or results from different engines, players, levels, or iteration counts.")
	}
	for _, result := range []*Result{baseline, candidate} {
		if !finite(result.DPS) || result.DPS < 0 || !finite(result.DPSStdev) || result.DPSStdev < 0 {
			return nil, problem("comparison_result_invalid", "Comparison metrics must be finite and nonnegative.")
		}
	}
	return compareMetric(baseline.DPS, baseline.DPSStdev, candidate.DPS, candidate.DPSStdev, baseline.Iterations, false)
}

// compareMetric compares one metric of two runs. Shared seeds can correlate runs, but the CLI supplies
// no paired samples, so Cauchy-Schwarz bounds SE(delta) by SE(baseline)+SE(candidate), regardless of that
// correlation: an approximate normal, conservative interval. "upgrade" always means the candidate is better
// at this metric: more of it, or less of it when lowerIsBetter (damage taken). The absolute difference
// keeps its sign (candidate minus baseline), so a damage-taken upgrade has a negative number.
func compareMetric(baseline, baselineStdev, candidate, candidateStdev float64, iterations int, lowerIsBetter bool) (*DPSDifference, *protocol.Error) {
	delta := candidate - baseline
	bound := (baselineStdev + candidateStdev) / math.Sqrt(float64(iterations))
	interval := Interval{Lower: delta - 1.96*bound, Upper: delta + 1.96*bound}
	if !finite(bound) || !finite(interval.Lower) || !finite(interval.Upper) {
		return nil, problem("comparison_result_invalid", "Comparison uncertainty overflowed.")
	}
	result := &DPSDifference{Absolute: delta, Outcome: "inconclusive", Uncertainty: DifferenceUncertainty{
		Method: "conservative_normal_bound", StandardErrorUpperBound: bound, ConfidenceLevel: 0.95, ConfidenceInterval: interval}}
	if baseline > 0 {
		percentage := delta / baseline * 100
		if !finite(percentage) {
			return nil, problem("comparison_result_invalid", "Percentage difference overflowed.")
		}
		result.Percentage = &percentage
	}
	better, worse := interval.Lower > 0, interval.Upper < 0
	if lowerIsBetter {
		better, worse = worse, better
	}
	if better {
		result.Outcome = "upgrade"
	} else if worse {
		result.Outcome = "downgrade"
	}
	return result, nil
}

// TankDifferences are a tank candidate's three differences: threat, damage taken and DPS, each with
// its own uncertainty and outcome. Overall is the plain reading of the three:
//   - "better": at least one is an upgrade and none a downgrade;
//   - "worse": at least one is a downgrade and none an upgrade;
//   - "trade-off": some are upgrades and some downgrades;
//   - "inconclusive": none differs beyond the noise.
type TankDifferences struct {
	TPS     DPSDifference `json:"tps"`
	DTPS    DPSDifference `json:"dtps"`
	DPS     DPSDifference `json:"dps"`
	Overall string        `json:"overall"`
}

func compareTank(baseline, candidate *Result, dps DPSDifference) (*TankDifferences, *protocol.Error) {
	if baseline.Tank == nil || candidate.Tank == nil {
		return nil, nil
	}
	threat, err := compareMetric(baseline.Tank.TPS, baseline.Tank.TPSStdev, candidate.Tank.TPS, candidate.Tank.TPSStdev, baseline.Iterations, false)
	if err != nil {
		return nil, err
	}
	taken, err := compareMetric(baseline.Tank.DTPS, baseline.Tank.DTPSStdev, candidate.Tank.DTPS, candidate.Tank.DTPSStdev, baseline.Iterations, true)
	if err != nil {
		return nil, err
	}
	differences := &TankDifferences{TPS: *threat, DTPS: *taken, DPS: dps}
	better, worse := 0, 0
	for _, outcome := range []string{threat.Outcome, taken.Outcome, dps.Outcome} {
		switch outcome {
		case "upgrade":
			better++
		case "downgrade":
			worse++
		}
	}
	switch {
	case better > 0 && worse > 0:
		differences.Overall = "trade-off"
	case better > 0:
		differences.Overall = "better"
	case worse > 0:
		differences.Overall = "worse"
	default:
		differences.Overall = "inconclusive"
	}
	return differences, nil
}
