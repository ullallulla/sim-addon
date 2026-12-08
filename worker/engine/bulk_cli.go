package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

const bulkCLIDir = "cmd/needsim_bulk"

func bulkCLISourceSHA256() string {
	sum := sha256.Sum256([]byte(bulkCLISource))
	return hex.EncodeToString(sum[:])
}

// bulkCLISource is compiled temporarily inside the pinned WoWSims Forever source
// tree during `needsim engine build`, then removed so tracked upstream files stay
// completely untouched. It exposes combination counting from sim/core/bulk and runs
// a fast 3-stage progressive precision funnel (low -> medium -> high) with iteration
// carry-over and paired statistical culling over NDJSON progress lines.
const bulkCLISource = `//go:build with_db

package main

import (
	"cmp"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"math"
	"os"
	"os/signal"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/wowsims/forever/sim"
	"github.com/wowsims/forever/sim/core"
	"github.com/wowsims/forever/sim/core/bulk"
	"github.com/wowsims/forever/sim/core/proto"
	"github.com/wowsims/forever/sim/core/simsignals"
	"google.golang.org/protobuf/encoding/protojson"
	googleProto "google.golang.org/protobuf/proto"
)

var (
	Version      string
	subSimSeq    atomic.Uint64
	activeSubMu  sync.Mutex
	activeSubIDs = map[string]struct{}{}
)

func registerSubSim(id string) {
	activeSubMu.Lock()
	activeSubIDs[id] = struct{}{}
	activeSubMu.Unlock()
}

func unregisterSubSim(id string) {
	activeSubMu.Lock()
	delete(activeSubIDs, id)
	activeSubMu.Unlock()
}

func abortAllActiveSims(reqID string) {
	simsignals.AbortById(reqID)
	activeSubMu.Lock()
	ids := make([]string, 0, len(activeSubIDs))
	for id := range activeSubIDs {
		ids = append(ids, id)
	}
	activeSubMu.Unlock()
	for _, id := range ids {
		simsignals.AbortById(id)
	}
}

func init() {
	sim.RegisterAll()
}

const (
	defaultHighIterations   = 5000
	defaultTopResults       = 10
	minLowStageIterations   = 250
	cullingZBase            = 1.65
	progressThrottle        = 100 * time.Millisecond
)

type stageSummaryLine struct {
	Stage            string  ` + "`json:\"stage\"`" + `
	InputGearSets    int     ` + "`json:\"input_gear_sets\"`" + `
	Survivors        int     ` + "`json:\"survivors\"`" + `
	Iterations       int     ` + "`json:\"iterations\"`" + `
	DurationSeconds  float64 ` + "`json:\"duration_seconds\"`" + `
	TargetErrorPct   float64 ` + "`json:\"target_error_pct\"`" + `
	ObservedErrorPct float64 ` + "`json:\"observed_error_pct\"`" + `
}

type progressLine struct {
	Stage               string             ` + "`json:\"stage\"`" + `
	StageIndex          int                ` + "`json:\"stage_index,omitempty\"`" + `
	TotalStages         int                ` + "`json:\"total_stages,omitempty\"`" + `
	PlannedStages       []string           ` + "`json:\"planned_stages,omitempty\"`" + `
	StageIterations     int                ` + "`json:\"stage_iterations,omitempty\"`" + `
	CompletedStages     []stageSummaryLine ` + "`json:\"completed_stages,omitempty\"`" + `
	CompletedSims       int                ` + "`json:\"completed_sims\"`" + `
	TotalSims           int                ` + "`json:\"total_sims\"`" + `
	CompletedIterations int64              ` + "`json:\"completed_iterations\"`" + `
	TotalIterations     int64              ` + "`json:\"total_iterations\"`" + `
	DPS                 float64            ` + "`json:\"dps\"`" + `
}

type precisionStagePlan struct {
	Stage        string
	Name         string
	MaxInputSets int
	MinSurvivors int
	MaxSurvivors int
	Iterations   int32
}

type bulkItemSpecOut struct {
	ID           int32 ` + "`json:\"id\"`" + `
	Enchant      int32 ` + "`json:\"enchant\"`" + `
	RandomSuffix int32 ` + "`json:\"randomSuffix\"`" + `
}

type bulkGearOut struct {
	Items []bulkItemSpecOut ` + "`json:\"items\"`" + `
}

type bulkDPSMetricsOut struct {
	Avg   float64 ` + "`json:\"avg\"`" + `
	Stdev float64 ` + "`json:\"stdev\"`" + `
}

type bulkGearResultOut struct {
	CandidateIndex          int32             ` + "`json:\"candidateIndex\"`" + `
	Gear                    bulkGearOut       ` + "`json:\"gear\"`" + `
	DPSMetrics              bulkDPSMetricsOut ` + "`json:\"dpsMetrics\"`" + `
	PairedErrorToNextResult float64           ` + "`json:\"pairedErrorToNextResult\"`" + `
	PairedErrorToBaseline   float64           ` + "`json:\"pairedErrorToBaseline\"`" + `
}

type bulkStageMetricsOut struct {
	Stage               string  ` + "`json:\"stage\"`" + `
	InputGearSets       int32   ` + "`json:\"inputGearSets\"`" + `
	Survivors           int32   ` + "`json:\"survivors\"`" + `
	Iterations          int32   ` + "`json:\"iterations\"`" + `
	Concurrency         int32   ` + "`json:\"concurrency\"`" + `
	DurationSeconds     float64 ` + "`json:\"durationSeconds\"`" + `
	TargetErrorPct      float64 ` + "`json:\"targetErrorPct\"`" + `
	ObservedErrorPct    float64 ` + "`json:\"observedErrorPct\"`" + `
	BaselineAvgDps      float64 ` + "`json:\"baselineAvgDps\"`" + `
	BestCandidateAvgDps float64 ` + "`json:\"bestCandidateAvgDps\"`" + `
}

type bulkTimingsOut struct {
	TotalSeconds       float64 ` + "`json:\"totalSeconds\"`" + `
	SimmingSeconds     float64 ` + "`json:\"simmingSeconds\"`" + `
	LowStageSeconds    float64 ` + "`json:\"lowStageSeconds\"`" + `
	MediumStageSeconds float64 ` + "`json:\"mediumStageSeconds\"`" + `
	HighStageSeconds   float64 ` + "`json:\"highStageSeconds\"`" + `
}

type bulkErrorOut struct {
	Type    string ` + "`json:\"type\"`" + `
	Message string ` + "`json:\"message\"`" + `
}

type bulkSimResultOut struct {
	Baseline     *bulkGearResultOut     ` + "`json:\"baseline,omitempty\"`" + `
	TopResults   []*bulkGearResultOut   ` + "`json:\"topResults\"`" + `
	StageMetrics []*bulkStageMetricsOut ` + "`json:\"stageMetrics\"`" + `
	Timings      *bulkTimingsOut        ` + "`json:\"timings,omitempty\"`" + `
	Error        *bulkErrorOut          ` + "`json:\"error,omitempty\"`" + `
}

type bulkCandidate struct {
	Index int32
	Gear  *proto.EquipmentSpec
}

type candidateResult struct {
	Candidate  bulkCandidate
	DpsMetrics *proto.DistributionMetrics
	Error      *proto.ErrorOutcome
}

type stageCarryOver struct {
	iterations  int32
	baseline    *candidateResult
	byCandidate map[int32]*candidateResult
}

func errorOutcomeOut(err *proto.ErrorOutcome) *bulkErrorOut {
	if err == nil {
		return nil
	}
	return &bulkErrorOut{
		Type:    err.GetType().String(),
		Message: err.GetMessage(),
	}
}

func main() {
	log.SetOutput(os.Stderr)
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: needsim-bulk <version|count|run> [flags]")
		os.Exit(2)
	}
	switch os.Args[1] {
	case "version":
		fmt.Println(Version)
	case "count":
		runCount(os.Args[2:])
	case "run":
		runBulk(os.Args[2:])
	default:
		fmt.Fprintf(os.Stderr, "unknown command: %s\n", os.Args[1])
		os.Exit(2)
	}
}

func runCount(args []string) {
	flags := flag.NewFlagSet("count", flag.ExitOnError)
	infile := flags.String("infile", "", "path to BulkCombinationCountRequest JSON")
	if err := flags.Parse(args); err != nil {
		os.Exit(2)
	}
	if *infile == "" {
		fmt.Fprintln(os.Stderr, "--infile is required")
		os.Exit(2)
	}
	data, err := os.ReadFile(*infile)
	if err != nil {
		fmt.Fprintf(os.Stderr, "read input: %v\n", err)
		os.Exit(1)
	}
	req := &proto.BulkCombinationCountRequest{}
	if err := (protojson.UnmarshalOptions{DiscardUnknown: false}).Unmarshal(data, req); err != nil {
		fmt.Fprintf(os.Stderr, "decode request: %v\n", err)
		os.Exit(1)
	}
	res := bulk.BulkCombinationCount(req)
	out, err := protojson.MarshalOptions{EmitUnpopulated: true}.Marshal(res)
	if err != nil {
		fmt.Fprintf(os.Stderr, "encode result: %v\n", err)
		os.Exit(1)
	}
	fmt.Println(string(out))
}

func runBulk(args []string) {
	flags := flag.NewFlagSet("run", flag.ExitOnError)
	infile := flags.String("infile", "", "path to BulkSimRequest JSON")
	outfile := flags.String("outfile", "", "path to write BulkSimResult JSON")
	abortOnStdinEOF := flags.Bool("abort-on-stdin-eof", false, "abort the bulk simulation when stdin closes")
	excludeEquippedSlots := flags.String("exclude-equipped-slots", "", "comma-separated equipment slot indices to exclude from generated candidates")
	if err := flags.Parse(args); err != nil {
		os.Exit(2)
	}
	if *infile == "" {
		fmt.Fprintln(os.Stderr, "--infile is required")
		os.Exit(2)
	}
	excludedSlots, err := parseSlotIndices(*excludeEquippedSlots)
	if err != nil {
		fmt.Fprintf(os.Stderr, "invalid --exclude-equipped-slots: %v\n", err)
		os.Exit(2)
	}
	data, err := os.ReadFile(*infile)
	if err != nil {
		fmt.Fprintf(os.Stderr, "read input: %v\n", err)
		os.Exit(1)
	}
	req := &proto.BulkSimRequest{}
	if err := (protojson.UnmarshalOptions{DiscardUnknown: false}).Unmarshal(data, req); err != nil {
		fmt.Fprintf(os.Stderr, "decode request: %v\n", err)
		os.Exit(1)
	}
	if len(req.GetCandidates()) == 0 {
		candReq := &proto.BulkCandidatesRequest{
			BaseRequest:  req.GetBaseRequest(),
			BulkSettings: req.GetBulkSettings(),
		}
		if len(excludedSlots) > 0 {
			genReq := googleProto.Clone(req).(*proto.BulkSimRequest)
			clearEquipmentSlots(genReq, excludedSlots)
			candReq.BaseRequest = genReq.GetBaseRequest()
		}
		candRes := bulk.BulkCandidates(candReq)
		if candRes.GetError() != nil && candRes.GetError().GetMessage() != "" {
			fmt.Fprintf(os.Stderr, "generate candidates: %s\n", candRes.GetError().GetMessage())
			os.Exit(1)
		}
		req.Candidates = candRes.GetCandidates()
	}
	applyExplicitItemEnchants(req, excludedSlots)
	reqID := req.GetRequestId()
	if reqID == "" {
		reqID = "needsim-bulk"
	}

	signals, err := simsignals.RegisterWithId(reqID)
	if err != nil {
		fmt.Fprintf(os.Stderr, "register signals: %v\n", err)
		os.Exit(1)
	}
	defer simsignals.UnregisterId(reqID)

	done := make(chan struct{})
	defer close(done)

	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	go func() {
		select {
		case <-sigCh:
			abortAllActiveSims(reqID)
		case <-done:
		}
	}()
	if *abortOnStdinEOF {
		go func() {
			_, _ = io.Copy(io.Discard, os.Stdin)
			select {
			case <-done:
			default:
				abortAllActiveSims(reqID)
			}
		}()
	}

	enc := json.NewEncoder(os.Stdout)
	finalResult := runPrecisionBulk(req, signals, enc)
	if finalResult == nil {
		fmt.Fprintln(os.Stderr, "bulk simulator exited without a final result")
		os.Exit(1)
	}
	out, err := json.Marshal(finalResult)
	if err != nil {
		fmt.Fprintf(os.Stderr, "encode result: %v\n", err)
		os.Exit(1)
	}
	if *outfile == "" {
		fmt.Println(string(out))
		return
	}
	if err := os.WriteFile(*outfile, out, 0600); err != nil {
		fmt.Fprintf(os.Stderr, "write output: %v\n", err)
		os.Exit(1)
	}
}

// planPrecisionStages mirrors worker.PlanBulkStages so estimates and execution agree.
func planPrecisionStages(combinations, topResults, highIterations int) []precisionStagePlan {
	if combinations <= 0 {
		return nil
	}
	if topResults <= 0 {
		topResults = defaultTopResults
	}
	if topResults > combinations {
		topResults = combinations
	}
	if highIterations <= 0 {
		highIterations = defaultHighIterations
	}
	if highIterations < 3 {
		highIterations = 3
	}

	highTarget := max(topResults+5, int(math.Ceil(float64(topResults)*1.5)))
	if combinations <= highTarget || highIterations <= minLowStageIterations {
		return []precisionStagePlan{{
			Stage:        "high",
			Name:         "high",
			MaxInputSets: combinations,
			MinSurvivors: topResults,
			MaxSurvivors: combinations,
			Iterations:   int32(highIterations),
		}}
	}

	lowIters := minLowStageIterations
	mediumIters := highIterations / 10
	if mediumIters < minLowStageIterations*2 {
		mediumIters = minLowStageIterations * 2
	}
	if mediumIters > 1500 {
		mediumIters = 1500
	}
	hasMedium := mediumIters < highIterations

	var stages []precisionStagePlan
	remaining := combinations

	if hasMedium && combinations > highTarget*2 {
		lowMaxCap := max(200, highTarget*6)
		lowMax := int(math.Ceil(math.Sqrt(float64(combinations) * float64(highTarget))))
		if lowMax < highTarget+1 {
			lowMax = highTarget + 1
		}
		if lowMax > lowMaxCap {
			lowMax = lowMaxCap
		}
		if lowMax >= combinations {
			lowMax = combinations - 1
		}
		if lowMax > highTarget {
			lowMin := highTarget + max(1, (lowMax-highTarget)/4)
			if lowMin > lowMax {
				lowMin = lowMax
			}
			stages = append(stages, precisionStagePlan{
				Stage:        "low",
				Name:         "low",
				MaxInputSets: remaining,
				MinSurvivors: lowMin,
				MaxSurvivors: lowMax,
				Iterations:   int32(lowIters),
			})
			remaining = lowMax
		}
	} else if !hasMedium && remaining > highTarget {
		stages = append(stages, precisionStagePlan{
			Stage:        "low",
			Name:         "low",
			MaxInputSets: remaining,
			MinSurvivors: topResults,
			MaxSurvivors: highTarget,
			Iterations:   int32(lowIters),
		})
		remaining = highTarget
	}

	if hasMedium && remaining > highTarget {
		stages = append(stages, precisionStagePlan{
			Stage:        "medium",
			Name:         "medium",
			MaxInputSets: remaining,
			MinSurvivors: topResults,
			MaxSurvivors: highTarget,
			Iterations:   int32(mediumIters),
		})
		remaining = highTarget
	}

	stages = append(stages, precisionStagePlan{
		Stage:        "high",
		Name:         "high",
		MaxInputSets: remaining,
		MinSurvivors: topResults,
		MaxSurvivors: remaining,
		Iterations:   int32(highIterations),
	})

	return stages
}

func runPrecisionBulk(req *proto.BulkSimRequest, signals simsignals.Signals, enc *json.Encoder) *bulkSimResultOut {
	startedAt := time.Now()
	if req == nil || req.GetBaseRequest() == nil || req.GetBaseRequest().GetRaid() == nil || req.GetBaseRequest().GetSimOptions() == nil {
		return &bulkSimResultOut{Error: &bulkErrorOut{Message: "Bulk sim request is incomplete"}}
	}
	baselineGear := bulk.GetBulkSimBaselineGear(req)
	if baselineGear == nil {
		return &bulkSimResultOut{Error: &bulkErrorOut{Message: "Bulk sim baseline gear is missing"}}
	}

	candidates := make([]bulkCandidate, 0, len(req.GetCandidates()))
	for _, c := range req.GetCandidates() {
		if c == nil || c.Gear == nil {
			continue
		}
		candidates = append(candidates, bulkCandidate{Index: c.Index, Gear: c.Gear})
	}

	highIterations := int(req.GetBaseRequest().GetSimOptions().GetIterations())
	if highIterations < 3 {
		highIterations = defaultHighIterations
	}
	topResults := int(req.GetTopResults())
	if req.GetAllResults() {
		topResults = len(candidates)
	} else if topResults <= 0 {
		topResults = defaultTopResults
	}

	result := &bulkSimResultOut{
		TopResults:   []*bulkGearResultOut{},
		StageMetrics: []*bulkStageMetricsOut{},
		Timings:      &bulkTimingsOut{},
	}
	if len(candidates) == 0 {
		baseRes := runSingleCandidateSegment(req, bulkCandidate{Index: -1, Gear: baselineGear}, int32(highIterations), 0, signals, true, nil)
		if baseRes.Error != nil {
			result.Error = errorOutcomeOut(baseRes.Error)
			return result
		}
		result.Baseline = candidateResultToOut(baseRes)
		result.Timings.TotalSeconds = time.Since(startedAt).Seconds()
		result.Timings.SimmingSeconds = result.Timings.TotalSeconds
		return result
	}

	simmingStartedAt := time.Now()
	originalCount := len(candidates)
	stages := planPrecisionStages(originalCount, topResults, highIterations)
	plannedNames := make([]string, len(stages))
	for i, st := range stages {
		plannedNames[i] = st.Name
	}

	var encMu sync.Mutex
	emitProgress := func(line progressLine) {
		if enc == nil {
			return
		}
		encMu.Lock()
		_ = enc.Encode(line)
		encMu.Unlock()
	}

	var carry *stageCarryOver
	var latestBaseline *candidateResult
	var latestResults []*candidateResult
	var completedStages []stageSummaryLine

	for stageIdx, plan := range stages {
		if signals.Abort.IsTriggered() {
			result.Error = errorOutcomeOut(abortedError())
			return result
		}
		stageStart := time.Now()
		carriedIters := int32(0)
		if carry != nil {
			carriedIters = carry.iterations
		}
		deltaIters := plan.Iterations - carriedIters
		if deltaIters <= 0 {
			continue
		}

		workers := max(1, runtime.GOMAXPROCS(0))
		totalSims := len(candidates) + 1
		useConcurrentSim := totalSims < workers
		concurrency := 1
		if !useConcurrentSim {
			concurrency = min(workers, totalSims)
		}

		log.Printf("[Bulk Sim] Stage %d/%d (%s): %d gear sets + baseline, target %d iterations (delta %d, carried %d), concurrency %d (per-sim concurrent=%t)",
			stageIdx+1, len(stages), plan.Name, len(candidates), plan.Iterations, deltaIters, carriedIters, concurrency, useConcurrentSim)

		completedCopy := append([]stageSummaryLine(nil), completedStages...)
		baseRes, candResults := runStageBatch(
			req,
			baselineGear,
			candidates,
			deltaIters,
			carriedIters,
			concurrency,
			useConcurrentSim,
			carry,
			signals,
			func(completedSims int, completedIters, totalIters int64, dps float64) {
				emitProgress(progressLine{
					Stage:               plan.Name,
					StageIndex:          stageIdx + 1,
					TotalStages:         len(stages),
					PlannedStages:       plannedNames,
					StageIterations:     int(plan.Iterations),
					CompletedStages:     completedCopy,
					CompletedSims:       completedSims,
					TotalSims:           totalSims,
					CompletedIterations: completedIters,
					TotalIterations:     totalIters,
					DPS:                 dps,
				})
			},
		)

		if signals.Abort.IsTriggered() {
			result.Error = errorOutcomeOut(abortedError())
			return result
		}
		if baseRes == nil || baseRes.Error != nil {
			if baseRes != nil && baseRes.Error != nil {
				result.Error = errorOutcomeOut(baseRes.Error)
			} else {
				result.Error = &bulkErrorOut{Message: "Baseline simulation did not return a result"}
			}
			return result
		}
		for _, cr := range candResults {
			if cr != nil && cr.Error != nil {
				result.Error = errorOutcomeOut(cr.Error)
				return result
			}
		}

		sortCandidateResults(candResults)
		latestBaseline = baseRes
		latestResults = candResults

		durationSec := time.Since(stageStart).Seconds()
		observedErr := observedStageErrorPct(baseRes, candResults, plan.Iterations, len(candidates))

		nextCandidates := make([]bulkCandidate, 0, len(candResults))
		if stageIdx < len(stages)-1 {
			survivors := selectSurvivors(candResults, topResults, plan.MinSurvivors, plan.MaxSurvivors, originalCount, plan.Iterations)
			nextCarry := &stageCarryOver{
				iterations:  plan.Iterations,
				baseline:    baseRes,
				byCandidate: make(map[int32]*candidateResult, len(survivors)),
			}
			for _, s := range survivors {
				nextCandidates = append(nextCandidates, s.Candidate)
				nextCarry.byCandidate[s.Candidate.Index] = s
			}
			carry = nextCarry
		} else {
			for _, s := range candResults {
				nextCandidates = append(nextCandidates, s.Candidate)
			}
		}

		stageMetrics := &bulkStageMetricsOut{
			Stage:               plan.Stage,
			InputGearSets:       int32(len(candidates)),
			Survivors:           int32(len(nextCandidates)),
			Iterations:          plan.Iterations,
			Concurrency:         int32(concurrency),
			DurationSeconds:     durationSec,
			TargetErrorPct:      0,
			ObservedErrorPct:    observedErr,
			BaselineAvgDps:      baseRes.DpsMetrics.GetAvg(),
			BestCandidateAvgDps: bestAvgDps(candResults),
		}
		result.StageMetrics = append(result.StageMetrics, stageMetrics)
		setStageTiming(result.Timings, plan.Stage, durationSec)

		completedStages = append(completedStages, stageSummaryLine{
			Stage:            plan.Name,
			InputGearSets:    len(candidates),
			Survivors:        len(nextCandidates),
			Iterations:       int(plan.Iterations),
			DurationSeconds:  durationSec,
			ObservedErrorPct: observedErr,
		})

		log.Printf("[Bulk Sim] Stage %s finished in %.2fs: %d -> %d survivors @ %d iterations (best=%.2f, baseline=%.2f, err=%.2f%%)",
			plan.Name, durationSec, len(candidates), len(nextCandidates), plan.Iterations,
			stageMetrics.BestCandidateAvgDps, stageMetrics.BaselineAvgDps, observedErr)

		// Emit final tick for this stage including its completed summary.
		totalIters := int64(totalSims) * int64(deltaIters)
		emitProgress(progressLine{
			Stage:               plan.Name,
			StageIndex:          stageIdx + 1,
			TotalStages:         len(stages),
			PlannedStages:       plannedNames,
			StageIterations:     int(plan.Iterations),
			CompletedStages:     append([]stageSummaryLine(nil), completedStages...),
			CompletedSims:       totalSims,
			TotalSims:           totalSims,
			CompletedIterations: totalIters,
			TotalIterations:     totalIters,
			DPS:                 stageMetrics.BestCandidateAvgDps,
		})

		candidates = nextCandidates
	}

	if signals.Abort.IsTriggered() {
		result.Error = errorOutcomeOut(abortedError())
		return result
	}
	if latestBaseline == nil {
		result.Error = &bulkErrorOut{Message: "Bulk simulation completed without baseline metrics"}
		return result
	}

	result.Baseline = candidateResultToOut(latestBaseline)
	limit := min(topResults, len(latestResults))
	top := latestResults[:limit]
	for idx, cr := range top {
		pr := candidateResultToOut(cr)
		if idx+1 < len(top) {
			if pe, ok := pairedDpsError(top[idx+1].DpsMetrics, cr.DpsMetrics); ok {
				pr.PairedErrorToNextResult = pe
			}
		}
		if pe, ok := pairedDpsError(cr.DpsMetrics, latestBaseline.DpsMetrics); ok {
			pr.PairedErrorToBaseline = pe
		}
		result.TopResults = append(result.TopResults, pr)
	}

	result.Timings.SimmingSeconds = time.Since(simmingStartedAt).Seconds()
	result.Timings.TotalSeconds = time.Since(startedAt).Seconds()
	return result
}

func runStageBatch(
	req *proto.BulkSimRequest,
	baselineGear *proto.EquipmentSpec,
	candidates []bulkCandidate,
	deltaIters int32,
	seedOffset int32,
	concurrency int,
	useConcurrentSim bool,
	carry *stageCarryOver,
	signals simsignals.Signals,
	onProgress func(completedSims int, completedIters, totalIters int64, dps float64),
) (*candidateResult, []*candidateResult) {
	totalSims := len(candidates) + 1
	totalIters := int64(totalSims) * int64(deltaIters)

	type batchTask struct {
		slot       int // 0 = baseline, 1..N = candidate index+1
		isBaseline bool
		candidate  bulkCandidate
	}

	tasks := make(chan batchTask, min(totalSims, max(concurrency*2, 64)))
	var baselineResult *candidateResult
	resultsByPos := make([]*candidateResult, len(candidates))

	var progMu sync.Mutex
	completedBySlot := make([]int32, totalSims)
	completedSims := 0
	var completedIters int64
	var lastEmit time.Time
	reportProgress := func(slot int, iters int32, dps float64, finished bool, force bool) {
		if onProgress == nil {
			return
		}
		progMu.Lock()
		if iters > completedBySlot[slot] {
			completedIters += int64(iters - completedBySlot[slot])
			completedBySlot[slot] = iters
		}
		if finished {
			completedSims++
		}
		now := time.Now()
		shouldEmit := force || lastEmit.IsZero() || now.Sub(lastEmit) >= progressThrottle
		if !shouldEmit && finished && totalSims <= 64 {
			shouldEmit = true
		}
		cs, ci := completedSims, completedIters
		if shouldEmit {
			lastEmit = now
		}
		progMu.Unlock()
		if shouldEmit {
			onProgress(cs, ci, totalIters, dps)
		}
	}

	if onProgress != nil {
		onProgress(0, 0, totalIters, 0)
	}

	var wg sync.WaitGroup
	for range max(1, concurrency) {
		wg.Go(func() {
			for task := range tasks {
				if signals.Abort.IsTriggered() {
					return
				}
				var cb func(*proto.ProgressMetrics)
				if useConcurrentSim || deltaIters >= 500 {
					slot := task.slot
					cb = func(pm *proto.ProgressMetrics) {
						if pm == nil || pm.TotalIterations == 0 {
							return
						}
						reportProgress(slot, min(pm.CompletedIterations, deltaIters), pm.Dps, false, false)
					}
				}
				seg := runSingleCandidateSegment(req, task.candidate, deltaIters, seedOffset, signals, useConcurrentSim, cb)
				var carried *candidateResult
				if carry != nil {
					if task.isBaseline {
						carried = carry.baseline
					} else {
						carried = carry.byCandidate[task.candidate.Index]
					}
				}
				merged := mergeCandidateResults(carried, seg)
				dps := 0.0
				if merged != nil && merged.DpsMetrics != nil {
					dps = merged.DpsMetrics.Avg
				}
				reportProgress(task.slot, deltaIters, dps, true, false)
				if task.isBaseline {
					baselineResult = merged
				} else {
					resultsByPos[task.slot-1] = merged
				}
				if merged != nil && merged.Error != nil {
					signals.Abort.Trigger()
				}
			}
		})
	}

	go func() {
		defer close(tasks)
		if !signals.Abort.IsTriggered() {
			tasks <- batchTask{slot: 0, isBaseline: true, candidate: bulkCandidate{Index: -1, Gear: baselineGear}}
		}
		for i, c := range candidates {
			if signals.Abort.IsTriggered() {
				return
			}
			tasks <- batchTask{slot: i + 1, candidate: c}
		}
	}()

	wg.Wait()

	filtered := make([]*candidateResult, 0, len(candidates))
	for _, r := range resultsByPos {
		if r != nil {
			filtered = append(filtered, r)
		}
	}
	return baselineResult, filtered
}

func runSingleCandidateSegment(
	request *proto.BulkSimRequest,
	candidate bulkCandidate,
	iterations int32,
	seedOffset int32,
	signals simsignals.Signals,
	useConcurrentSim bool,
	progressCallback func(*proto.ProgressMetrics),
) *candidateResult {
	if signals.Abort.IsTriggered() {
		return &candidateResult{Candidate: candidate, Error: abortedError()}
	}

	simRequest := googleProto.Clone(request.BaseRequest).(*proto.RaidSimRequest)
	simRequest.SimOptions.Iterations = iterations
	simRequest.SimOptions.RandomSeed += int64(seedOffset)
	simRequest.SimOptions.DebugFirstIteration = false
	simRequest.SimOptions.Debug = false
	simRequest.SimOptions.SaveAllValues = true

	parties := simRequest.GetRaid().GetParties()
	if len(parties) == 0 || len(parties[0].GetPlayers()) == 0 {
		return &candidateResult{Candidate: candidate, Error: &proto.ErrorOutcome{Message: "Bulk sim player is missing"}}
	}
	player := parties[0].Players[0]
	player.Equipment = googleProto.Clone(candidate.Gear).(*proto.EquipmentSpec)
	adjustCandidateImbues(player)

	var simResult *proto.RaidSimResult
	if useConcurrentSim {
		subID := fmt.Sprintf("needsim-bulk-sub-%d", subSimSeq.Add(1))
		concurrentProgress := make(chan *proto.ProgressMetrics, 16)
		registerSubSim(subID)
		core.RunRaidSimConcurrentAsync(simRequest, concurrentProgress, subID)
		for pm := range concurrentProgress {
			if pm.FinalRaidResult != nil {
				simResult = pm.FinalRaidResult
			} else if progressCallback != nil && !simRequest.SimOptions.IsTest {
				progressCallback(pm)
			}
		}
		unregisterSubSim(subID)
	} else {
		var simProgress chan *proto.ProgressMetrics
		var progressWg sync.WaitGroup
		if progressCallback != nil && !simRequest.SimOptions.IsTest {
			simProgress = make(chan *proto.ProgressMetrics, 16)
			progressWg.Go(func() {
				for pm := range simProgress {
					progressCallback(pm)
				}
			})
		}
		simResult = core.RunSim(simRequest, simProgress, signals)
		if simProgress != nil {
			progressWg.Wait()
		}
	}
	if simResult == nil {
		return &candidateResult{Candidate: candidate, Error: &proto.ErrorOutcome{Message: "Bulk sim did not return a result"}}
	}
	if simResult.Error != nil {
		if simResult.Error.Type == proto.ErrorOutcomeType_ErrorOutcomeAborted && simResult.Error.Message == "" {
			return &candidateResult{Candidate: candidate, Error: abortedError()}
		}
		return &candidateResult{Candidate: candidate, Error: simResult.Error}
	}

	cleaned := googleProto.Clone(simResult.GetRaidMetrics().GetDps()).(*proto.DistributionMetrics)
	if cleaned != nil {
		cleaned.Hist = nil
	}
	return &candidateResult{Candidate: candidate, DpsMetrics: cleaned}
}

func adjustWeaponImbueID(imbueID int32, weapon *proto.ItemSpec) int32 {
	if imbueID != core.DenseSharpeningStoneID && imbueID != core.DenseWeightstoneID {
		return imbueID
	}
	if weapon == nil || weapon.Id == 0 {
		return 0
	}
	item := core.GetItemByID(weapon.Id)
	if item == nil {
		return 0
	}
	if slices.Contains(core.SharpWeaponTypes, item.WeaponType) {
		return core.DenseSharpeningStoneID
	}
	if slices.Contains(core.BluntWeaponTypes, item.WeaponType) {
		return core.DenseWeightstoneID
	}
	return 0
}

func adjustCandidateImbues(player *proto.Player) {
	consumables := player.GetConsumables()
	if consumables == nil || (consumables.MhImbueId == 0 && consumables.OhImbueId == 0) {
		return
	}
	items := player.GetEquipment().GetItems()
	var mhWeapon, ohWeapon *proto.ItemSpec
	if int(proto.ItemSlot_ItemSlotMainHand) < len(items) {
		mhWeapon = items[proto.ItemSlot_ItemSlotMainHand]
	}
	if int(proto.ItemSlot_ItemSlotOffHand) < len(items) {
		ohWeapon = items[proto.ItemSlot_ItemSlotOffHand]
	}
	consumables.MhImbueId = adjustWeaponImbueID(consumables.MhImbueId, mhWeapon)
	consumables.OhImbueId = adjustWeaponImbueID(consumables.OhImbueId, ohWeapon)
}

func mergeCandidateResults(existing, additional *candidateResult) *candidateResult {
	if existing == nil {
		return additional
	}
	if existing.Error != nil {
		return existing
	}
	if additional == nil || additional.Error != nil {
		return additional
	}
	return &candidateResult{
		Candidate:  existing.Candidate,
		DpsMetrics: mergeDistributionMetrics(existing.DpsMetrics, additional.DpsMetrics),
	}
}

func mergeDistributionMetrics(a, b *proto.DistributionMetrics) *proto.DistributionMetrics {
	if a == nil {
		return b
	}
	if b == nil {
		return a
	}
	aggA := aggregatorData(a)
	aggB := aggregatorData(b)
	totalN := aggA.N + aggB.N
	if totalN <= 0 {
		return googleProto.Clone(a).(*proto.DistributionMetrics)
	}
	nA, nB := float64(aggA.N), float64(aggB.N)
	avg := (a.Avg*nA + b.Avg*nB) / float64(totalN)
	sumSq := aggA.SumSq + aggB.SumSq
	stdev := math.Sqrt(math.Max(0, sumSq/float64(totalN)-avg*avg))
	if math.IsNaN(stdev) || math.IsInf(stdev, 0) {
		stdev = 0
	}
	minVal, minSeed := a.Min, a.MinSeed
	if b.Min == 0 || b.Min < minVal {
		minVal, minSeed = b.Min, b.MinSeed
	} else if b.Min == minVal {
		minSeed = b.MinSeed
	}
	maxVal, maxSeed := a.Max, a.MaxSeed
	if b.Max > maxVal {
		maxVal, maxSeed = b.Max, b.MaxSeed
	}
	allValues := make([]float64, 0, len(a.AllValues)+len(b.AllValues))
	allValues = append(allValues, a.AllValues...)
	allValues = append(allValues, b.AllValues...)
	return &proto.DistributionMetrics{
		Avg:            avg,
		Stdev:          stdev,
		Min:            minVal,
		MinSeed:        minSeed,
		Max:            maxVal,
		MaxSeed:        maxSeed,
		AllValues:      allValues,
		AggregatorData: &proto.AggregatorData{N: totalN, SumSq: sumSq},
	}
}

func aggregatorData(m *proto.DistributionMetrics) *proto.AggregatorData {
	if m.AggregatorData != nil && m.AggregatorData.N > 0 {
		return m.AggregatorData
	}
	n := int32(max(1, len(m.AllValues)))
	return &proto.AggregatorData{
		N:     n,
		SumSq: (m.Stdev*m.Stdev + m.Avg*m.Avg) * float64(n),
	}
}

func sortCandidateResults(results []*candidateResult) {
	slices.SortFunc(results, func(a, b *candidateResult) int {
		aAvg, bAvg := -math.MaxFloat64, -math.MaxFloat64
		if a != nil && a.DpsMetrics != nil {
			aAvg = a.DpsMetrics.Avg
		}
		if b != nil && b.DpsMetrics != nil {
			bAvg = b.DpsMetrics.Avg
		}
		if c := cmp.Compare(bAvg, aAvg); c != 0 {
			return c
		}
		return cmp.Compare(a.Candidate.Index, b.Candidate.Index)
	})
}

func selectSurvivors(sorted []*candidateResult, topResults, minSurvivors, maxSurvivors, originalCount int, iterations int32) []*candidateResult {
	if len(sorted) <= minSurvivors || maxSurvivors <= 0 || len(sorted) <= maxSurvivors {
		return sorted
	}
	keepMin := min(max(minSurvivors, topResults), len(sorted))
	keepMax := min(max(maxSurvivors, keepMin), len(sorted))
	cutoffIdx := min(max(topResults, 1), len(sorted)) - 1
	cutoff := sorted[cutoffIdx].DpsMetrics

	intervalMult := cullingZBase * math.Sqrt(math.Max(1, math.Log10(math.Max(float64(originalCount), 10))))
	cutoffSE := 0.0
	if cutoff != nil && iterations > 0 {
		cutoffSE = cutoff.Stdev / math.Sqrt(float64(iterations))
	}

	survivors := make([]*candidateResult, 0, keepMax)
	survivors = append(survivors, sorted[:keepMin]...)
	for _, r := range sorted[keepMin:] {
		if len(survivors) >= keepMax {
			break
		}
		if r == nil || r.DpsMetrics == nil {
			continue
		}
		if isCandidateCulled(r.DpsMetrics, cutoff, cutoffSE, iterations, intervalMult) {
			continue
		}
		survivors = append(survivors, r)
	}
	return survivors
}

func isCandidateCulled(cand, cutoff *proto.DistributionMetrics, cutoffSE float64, iterations int32, intervalMult float64) bool {
	if cand == nil || cutoff == nil {
		return true
	}
	gap := cutoff.Avg - cand.Avg
	if gap <= 0 {
		return false
	}
	if pe, ok := pairedDpsError(cand, cutoff); ok {
		if pe == 0 {
			return gap > 0
		}
		return gap > pe*intervalMult
	}
	candSE := 0.0
	if iterations > 0 {
		candSE = cand.Stdev / math.Sqrt(float64(iterations))
	}
	return gap > (candSE+cutoffSE)*intervalMult
}

func pairedDpsError(a, b *proto.DistributionMetrics) (float64, bool) {
	if a == nil || b == nil {
		return 0, false
	}
	va, vb := a.AllValues, b.AllValues
	if len(va) < 2 || len(va) != len(vb) {
		return 0, false
	}
	var sum, sumSq float64
	for i := range va {
		d := va[i] - vb[i]
		sum += d
		sumSq += d * d
	}
	n := float64(len(va))
	mean := sum / n
	variance := math.Max(0, sumSq/n-mean*mean)
	return math.Sqrt(variance / n), true
}

func observedStageErrorPct(baseline *candidateResult, results []*candidateResult, iterations int32, candidateCount int) float64 {
	if iterations <= 0 {
		return 0
	}
	mult := math.Sqrt(math.Max(1, math.Log10(math.Max(float64(candidateCount), 10))))
	sqrtN := math.Sqrt(float64(iterations))
	errPct := func(m *proto.DistributionMetrics) float64 {
		if m == nil || m.Avg <= 0 {
			return 0
		}
		return (m.Stdev / sqrtN) * mult / m.Avg * 100
	}
	worst := 0.0
	if baseline != nil {
		worst = errPct(baseline.DpsMetrics)
	}
	for _, r := range results {
		if r != nil {
			worst = math.Max(worst, errPct(r.DpsMetrics))
		}
	}
	return worst
}

func bestAvgDps(results []*candidateResult) float64 {
	best := 0.0
	for _, r := range results {
		if r != nil && r.DpsMetrics != nil && r.DpsMetrics.Avg > best {
			best = r.DpsMetrics.Avg
		}
	}
	return best
}

func setStageTiming(timings *bulkTimingsOut, stage string, sec float64) {
	switch stage {
	case "low":
		timings.LowStageSeconds = sec
	case "medium":
		timings.MediumStageSeconds = sec
	case "high":
		timings.HighStageSeconds = sec
	}
}

func candidateResultToOut(r *candidateResult) *bulkGearResultOut {
	if r == nil {
		return nil
	}
	items := make([]bulkItemSpecOut, 0, len(r.Candidate.Gear.GetItems()))
	for _, it := range r.Candidate.Gear.GetItems() {
		if it == nil {
			items = append(items, bulkItemSpecOut{})
			continue
		}
		items = append(items, bulkItemSpecOut{
			ID:           it.GetId(),
			Enchant:      it.GetEnchant(),
			RandomSuffix: it.GetRandomSuffix(),
		})
	}
	return &bulkGearResultOut{
		CandidateIndex: r.Candidate.Index,
		Gear:           bulkGearOut{Items: items},
		DPSMetrics: bulkDPSMetricsOut{
			Avg:   r.DpsMetrics.GetAvg(),
			Stdev: r.DpsMetrics.GetStdev(),
		},
	}
}

func abortedError() *proto.ErrorOutcome {
	return &proto.ErrorOutcome{Type: proto.ErrorOutcomeType_ErrorOutcomeAborted, Message: "Bulk Sim Aborted"}
}

func parseSlotIndices(raw string) (map[int]bool, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	out := map[int]bool{}
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		idx, err := strconv.Atoi(part)
		if err != nil || idx < 0 || idx >= 17 {
			return nil, fmt.Errorf("invalid slot index %q", part)
		}
		out[idx] = true
	}
	return out, nil
}

func clearEquipmentSlots(req *proto.BulkSimRequest, excluded map[int]bool) {
	parties := req.GetBaseRequest().GetRaid().GetParties()
	if len(parties) == 0 || len(parties[0].GetPlayers()) == 0 {
		return
	}
	items := parties[0].GetPlayers()[0].GetEquipment().GetItems()
	for idx := range excluded {
		if idx >= 0 && idx < len(items) {
			items[idx] = &proto.ItemSpec{}
		}
	}
}

type itemEnchantKey struct {
	id           int32
	randomSuffix int32
}

// applyExplicitItemEnchants preserves each user-selected item's exact enchant
// (including 0 for unenchanted items, or the real enchant on a bag item) instead
// of upstream bulk generator's default carry-over from the equipped slot.
func applyExplicitItemEnchants(req *proto.BulkSimRequest, excludedSlots map[int]bool) {
	settings := req.GetBulkSettings()
	if settings == nil || len(settings.GetItems()) == 0 || len(settings.GetEnchants()) > 0 {
		return
	}
	player := req.GetBaseRequest().GetRaid().GetParties()[0].GetPlayers()[0]
	baseItems := player.GetEquipment().GetItems()
	isEnchanter := player.GetProfession1() == proto.Profession_Enchanting || player.GetProfession2() == proto.Profession_Enchanting

	selectedEnchants := map[itemEnchantKey][]int32{}
	for _, spec := range settings.GetItems() {
		if spec == nil || spec.GetId() == 0 {
			continue
		}
		key := itemEnchantKey{id: spec.GetId(), randomSuffix: spec.GetRandomSuffix()}
		list := selectedEnchants[key]
		exists := false
		for _, e := range list {
			if e == spec.GetEnchant() {
				exists = true
				break
			}
		}
		if !exists {
			selectedEnchants[key] = append(list, spec.GetEnchant())
		}
	}

	expanded := make([]*proto.BulkGearCandidate, 0, len(req.Candidates))
	for _, cand := range req.Candidates {
		if cand == nil || cand.Gear == nil {
			continue
		}
		variants := []*proto.EquipmentSpec{cand.Gear}
		for slotIdx, item := range cand.Gear.Items {
			if item == nil || item.GetId() == 0 {
				continue
			}
			key := itemEnchantKey{id: item.GetId(), randomSuffix: item.GetRandomSuffix()}
			enchants, hasSelected := selectedEnchants[key]
			isSameAsBase := !excludedSlots[slotIdx] && slotIdx < len(baseItems) && baseItems[slotIdx] != nil &&
				baseItems[slotIdx].GetId() == item.GetId() && baseItems[slotIdx].GetRandomSuffix() == item.GetRandomSuffix()
			if !hasSelected {
				continue
			}
			var choices []int32
			if isSameAsBase {
				choices = append(choices, baseItems[slotIdx].GetEnchant())
				for _, e := range enchants {
					if e != baseItems[slotIdx].GetEnchant() {
						choices = append(choices, e)
					}
				}
			} else {
				choices = enchants
			}
			isRing := proto.ItemSlot(slotIdx) == proto.ItemSlot_ItemSlotFinger1 || proto.ItemSlot(slotIdx) == proto.ItemSlot_ItemSlotFinger2
			if isRing && !isEnchanter {
				choices = []int32{0}
			}
			if len(choices) == 1 {
				for _, v := range variants {
					v.Items[slotIdx].Enchant = choices[0]
				}
				continue
			}
			next := make([]*proto.EquipmentSpec, 0, len(variants)*len(choices))
			for _, v := range variants {
				for _, e := range choices {
					cloned := googleProto.Clone(v).(*proto.EquipmentSpec)
					cloned.Items[slotIdx].Enchant = e
					next = append(next, cloned)
				}
			}
			variants = next
		}
		for _, gear := range variants {
			expanded = append(expanded, &proto.BulkGearCandidate{
				Index: int32(len(expanded)),
				Gear:  gear,
			})
		}
	}
	req.Candidates = expanded
}
`

// buildBulkCLI compiles the companion needsim-bulk binary against the pinned
// upstream source tree and removes the temporary command directory afterwards.
func buildBulkCLI(ctx context.Context, p paths, lock Lock, buildEnvironment []string, log io.Writer) (string, error) {
	dir := filepath.Join(p.source, filepath.FromSlash(bulkCLIDir))
	if err := os.MkdirAll(dir, 0755); err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte(bulkCLISource), 0644); err != nil {
		return "", err
	}
	temporaryBinary := p.bulkBinary + ".building"
	defer os.Remove(temporaryBinary)
	if err := run(ctx, p.source, buildEnvironment, log, "go", "build", "-mod=readonly", "-trimpath", "-buildvcs=false", "-p=2", "-tags=with_db",
		"-ldflags=-X main.Version="+lock.Revision+" -s -w", "-o", temporaryBinary, "./"+bulkCLIDir); err != nil {
		return "", fmt.Errorf("build needsim-bulk: %w", err)
	}
	digest, err := fileSHA256(temporaryBinary)
	if err != nil {
		return "", err
	}
	if err := os.Rename(temporaryBinary, p.bulkBinary); err != nil {
		return "", err
	}
	return digest, nil
}
