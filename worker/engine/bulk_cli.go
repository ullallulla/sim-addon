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
	"runtime/pprof"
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
	"github.com/wowsims/forever/sim/core/stats"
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
	defaultHighIterations         = 5000
	defaultTopResults             = 10
	minLowStageIterations         = 250
	cullingZBase                  = 1.65
	dominancePruneMinCombinations = 500
	lowEarlyMinCandidates         = 150
	lowWave1Iterations            = 50
	lowWave1ZBase                 = 2.0
	lowWave2Iterations            = 120
	lowWave2ZBase                 = 1.85
	minChunkIterations            = 200
	progressThrottle              = 100 * time.Millisecond
	defaultMaxFilterCandidates    = 100000
	hitCapTolerancePct            = 1e-4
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

type hitStatsOut struct {
	MeleeHitPct float64 ` + "`json:\"meleeHitPct\"`" + `
	MeleeCapPct float64 ` + "`json:\"meleeCapPct\"`" + `
	SpellHitPct float64 ` + "`json:\"spellHitPct\"`" + `
	SpellCapPct float64 ` + "`json:\"spellCapPct\"`" + `
}

type hitCapSummaryOut struct {
	MeleeCapMinPct      float64 ` + "`json:\"meleeCapMinPct\"`" + `
	MeleeCapMaxPct      float64 ` + "`json:\"meleeCapMaxPct\"`" + `
	SpellCapPct         float64 ` + "`json:\"spellCapPct\"`" + `
	BaselineMeleeHitPct float64 ` + "`json:\"baselineMeleeHitPct\"`" + `
	BaselineMeleeCapPct float64 ` + "`json:\"baselineMeleeCapPct\"`" + `
	BaselineSpellHitPct float64 ` + "`json:\"baselineSpellHitPct\"`" + `
	BaselineSpellCapPct float64 ` + "`json:\"baselineSpellCapPct\"`" + `
	BestMeleeHitPct     float64 ` + "`json:\"bestMeleeHitPct\"`" + `
	BestSpellHitPct     float64 ` + "`json:\"bestSpellHitPct\"`" + `
}

type countResultOut struct {
	Combinations           int               ` + "`json:\"combinations\"`" + `
	UnfilteredCombinations int               ` + "`json:\"unfilteredCombinations,omitempty\"`" + `
	RawCombinations        int               ` + "`json:\"rawCombinations\"`" + `
	DominatedPruned        int               ` + "`json:\"dominatedPruned,omitempty\"`" + `
	HitCap                 *hitCapSummaryOut ` + "`json:\"hitCap,omitempty\"`" + `
	Error                  *bulkErrorOut     ` + "`json:\"error,omitempty\"`" + `
}

type bulkGearResultOut struct {
	CandidateIndex          int32             ` + "`json:\"candidateIndex\"`" + `
	Gear                    bulkGearOut       ` + "`json:\"gear\"`" + `
	DPSMetrics              bulkDPSMetricsOut ` + "`json:\"dpsMetrics\"`" + `
	HitStats                *hitStatsOut      ` + "`json:\"hitStats,omitempty\"`" + `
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
	Baseline               *bulkGearResultOut     ` + "`json:\"baseline,omitempty\"`" + `
	TopResults             []*bulkGearResultOut   ` + "`json:\"topResults\"`" + `
	StageMetrics           []*bulkStageMetricsOut ` + "`json:\"stageMetrics\"`" + `
	Timings                *bulkTimingsOut        ` + "`json:\"timings,omitempty\"`" + `
	Combinations           int                    ` + "`json:\"combinations,omitempty\"`" + `
	UnfilteredCombinations int                    ` + "`json:\"unfilteredCombinations,omitempty\"`" + `
	DominatedPruned        int                    ` + "`json:\"dominatedPruned,omitempty\"`" + `
	HitCap                 *hitCapSummaryOut      ` + "`json:\"hitCap,omitempty\"`" + `
	Error                  *bulkErrorOut          ` + "`json:\"error,omitempty\"`" + `
}

type bulkCandidate struct {
	Index    int32
	Gear     *proto.EquipmentSpec
	HitStats *hitStatsOut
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
		fmt.Fprintln(os.Stderr, "usage: needsim-bulk <version|count|run|pgo-profile> [flags]")
		os.Exit(2)
	}
	switch os.Args[1] {
	case "version":
		fmt.Println(Version)
	case "count":
		runCount(os.Args[2:])
	case "run":
		runBulk(os.Args[2:])
	case "pgo-profile":
		runPGOProfile(os.Args[2:])
	default:
		fmt.Fprintf(os.Stderr, "unknown command: %s\n", os.Args[1])
		os.Exit(2)
	}
}

func runPGOProfile(args []string) {
	flags := flag.NewFlagSet("pgo-profile", flag.ExitOnError)
	outfile := flags.String("out", "", "path to write CPU pprof file for Go PGO")
	iterations := flags.Int("iterations", 600, "iterations per input fixture")
	if err := flags.Parse(args); err != nil {
		os.Exit(2)
	}
	infiles := flags.Args()
	if *outfile == "" || len(infiles) == 0 || *iterations < 1 {
		fmt.Fprintln(os.Stderr, "usage: needsim-bulk pgo-profile --out <cpu.pprof> [--iterations 600] <request1.json> [request2.json ...]")
		os.Exit(2)
	}
	requests := make([]*proto.RaidSimRequest, 0, len(infiles))
	for _, path := range infiles {
		data, err := os.ReadFile(path)
		if err != nil {
			fmt.Fprintf(os.Stderr, "read %s: %v\n", path, err)
			os.Exit(1)
		}
		req := &proto.RaidSimRequest{}
		if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(data, req); err != nil {
			fmt.Fprintf(os.Stderr, "decode %s: %v\n", path, err)
			os.Exit(1)
		}
		if req.SimOptions == nil {
			req.SimOptions = &proto.SimOptions{}
		}
		req.SimOptions.Iterations = int32(*iterations)
		req.SimOptions.IsTest = false
		req.SimOptions.Debug = false
		req.SimOptions.DebugFirstIteration = false
		req.SimOptions.SaveAllValues = true
		if req.SimOptions.RandomSeed == 0 {
			req.SimOptions.RandomSeed = 101
		}
		requests = append(requests, req)
	}

	f, err := os.Create(*outfile)
	if err != nil {
		fmt.Fprintf(os.Stderr, "create profile %s: %v\n", *outfile, err)
		os.Exit(1)
	}
	if err := pprof.StartCPUProfile(f); err != nil {
		f.Close()
		fmt.Fprintf(os.Stderr, "start cpu profile: %v\n", err)
		os.Exit(1)
	}

	workers := min(len(requests), max(1, runtime.GOMAXPROCS(0)))
	jobs := make(chan *proto.RaidSimRequest, len(requests))
	for _, r := range requests {
		jobs <- r
	}
	close(jobs)

	var failed atomic.Bool
	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() {
			for r := range jobs {
				res := core.RunSim(r, nil, simsignals.CreateSignals())
				if res == nil || res.Error != nil {
					if res != nil && res.Error != nil {
						fmt.Fprintf(os.Stderr, "pgo-profile sim error: %s\n", res.Error.GetMessage())
					}
					failed.Store(true)
				}
			}
		})
	}
	wg.Wait()

	pprof.StopCPUProfile()
	if err := f.Close(); err != nil {
		fmt.Fprintf(os.Stderr, "close profile: %v\n", err)
		os.Exit(1)
	}
	if failed.Load() {
		os.Exit(1)
	}
}

func runCount(args []string) {
	flags := flag.NewFlagSet("count", flag.ExitOnError)
	infile := flags.String("infile", "", "path to BulkCombinationCountRequest JSON")
	excludeEquippedSlots := flags.String("exclude-equipped-slots", "", "comma-separated equipment slot indices to exclude from generated candidates")
	equippedEnchantOverridesFlag := flags.String("equipped-enchant-overrides", "", "comma-separated slot=enchantId overrides for equipped items in generated candidates")
	requireMeleeHitCap := flags.Bool("require-melee-hit-cap", false, "keep only combinations that meet the melee hit cap")
	requireSpellHitCap := flags.Bool("require-spell-hit-cap", false, "keep only combinations that meet the spell hit cap")
	maxFilterCandidates := flags.Int("max-filter-candidates", defaultMaxFilterCandidates, "maximum unfiltered combinations to evaluate for hit cap filtering")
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
	equippedEnchants, err := parseSlotEnchants(*equippedEnchantOverridesFlag)
	if err != nil {
		fmt.Fprintf(os.Stderr, "invalid --equipped-enchant-overrides: %v\n", err)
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
	countReq := makeCountRequest(req.GetBaseRequest(), req.GetBulkSettings(), excludedSlots, equippedEnchants)
	res := bulk.BulkCombinationCount(countReq)
	if res.GetError() != nil && res.GetError().GetMessage() != "" {
		out, _ := json.Marshal(countResultOut{Error: &bulkErrorOut{Message: res.GetError().GetMessage()}})
		fmt.Println(string(out))
		return
	}
	rawCount := int(res.GetRawCombinations())
	beforePrune := int(res.GetCombinations())
	effectiveSettings, effectiveExcluded, prunedItems := pruneDominatedSlotItems(req.GetBaseRequest(), req.GetBulkSettings(), excludedSlots, equippedEnchants, beforePrune)
	dominatedPruned := 0
	if prunedItems > 0 {
		prunedCountReq := makeCountRequest(req.GetBaseRequest(), effectiveSettings, effectiveExcluded, equippedEnchants)
		prunedRes := bulk.BulkCombinationCount(prunedCountReq)
		if prunedRes.GetError() == nil || prunedRes.GetError().GetMessage() == "" {
			if int(prunedRes.GetCombinations()) > 0 && int(prunedRes.GetCombinations()) < beforePrune {
				dominatedPruned = beforePrune - int(prunedRes.GetCombinations())
				res = prunedRes
			} else {
				effectiveSettings, effectiveExcluded = req.GetBulkSettings(), excludedSlots
			}
		} else {
			effectiveSettings, effectiveExcluded = req.GetBulkSettings(), excludedSlots
		}
	}
	if !*requireMeleeHitCap && !*requireSpellHitCap {
		out, err := json.Marshal(countResultOut{
			Combinations:    int(res.GetCombinations()),
			RawCombinations: rawCount,
			DominatedPruned: dominatedPruned,
		})
		if err != nil {
			fmt.Fprintf(os.Stderr, "encode result: %v\n", err)
			os.Exit(1)
		}
		fmt.Println(string(out))
		return
	}
	unfiltered := int(res.GetCombinations())
	limit := *maxFilterCandidates
	if limit <= 0 {
		limit = defaultMaxFilterCandidates
	}
	if unfiltered > limit {
		out, _ := json.Marshal(countResultOut{
			Combinations:           unfiltered,
			UnfilteredCombinations: unfiltered,
			RawCombinations:        rawCount,
			DominatedPruned:        dominatedPruned,
			Error:                  &bulkErrorOut{Message: fmt.Sprintf("Too many combinations (%d) to filter by hit cap (limit %d). Uncheck some items or freeze a slot first.", unfiltered, limit)},
		})
		fmt.Println(string(out))
		return
	}
	simReq := &proto.BulkSimRequest{
		BaseRequest:  req.GetBaseRequest(),
		BulkSettings: effectiveSettings,
	}
	if err := populateCandidates(simReq, effectiveExcluded, equippedEnchants); err != nil {
		out, _ := json.Marshal(countResultOut{Error: &bulkErrorOut{Message: err.Error()}})
		fmt.Println(string(out))
		return
	}
	totalGenerated := len(simReq.GetCandidates())
	if totalGenerated > limit {
		out, _ := json.Marshal(countResultOut{
			Combinations:           totalGenerated,
			UnfilteredCombinations: totalGenerated,
			RawCombinations:        rawCount,
			DominatedPruned:        dominatedPruned,
			Error:                  &bulkErrorOut{Message: fmt.Sprintf("Too many combinations (%d) to filter by hit cap (limit %d). Uncheck some items or freeze a slot first.", totalGenerated, limit)},
		})
		fmt.Println(string(out))
		return
	}
	baselineGear := bulk.GetBulkSimBaselineGear(simReq)
	filtered, _, summary, filterErr := filterCandidatesByHitCap(simReq.GetBaseRequest(), baselineGear, simReq.GetCandidates(), *requireMeleeHitCap, *requireSpellHitCap)
	if filterErr != nil {
		out, _ := json.Marshal(countResultOut{Error: &bulkErrorOut{Message: filterErr.Error()}})
		fmt.Println(string(out))
		return
	}
	out, err := json.Marshal(countResultOut{
		Combinations:           len(filtered),
		UnfilteredCombinations: totalGenerated,
		RawCombinations:        rawCount,
		DominatedPruned:        dominatedPruned,
		HitCap:                 summary,
	})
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
	equippedEnchantOverridesFlag := flags.String("equipped-enchant-overrides", "", "comma-separated slot=enchantId overrides for equipped items in generated candidates")
	requireMeleeHitCap := flags.Bool("require-melee-hit-cap", false, "keep only combinations that meet the melee hit cap")
	requireSpellHitCap := flags.Bool("require-spell-hit-cap", false, "keep only combinations that meet the spell hit cap")
	maxFilterCandidates := flags.Int("max-filter-candidates", defaultMaxFilterCandidates, "maximum unfiltered combinations to evaluate for hit cap filtering")
	maxCombinations := flags.Int("max-combinations", 0, "maximum allowed gear combinations (0 = unlimited)")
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
	equippedEnchants, err := parseSlotEnchants(*equippedEnchantOverridesFlag)
	if err != nil {
		fmt.Fprintf(os.Stderr, "invalid --equipped-enchant-overrides: %v\n", err)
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
	effectiveExcluded := excludedSlots
	dominatedPruned := 0
	if len(req.GetCandidates()) == 0 {
		countReq := makeCountRequest(req.GetBaseRequest(), req.GetBulkSettings(), excludedSlots, equippedEnchants)
		countRes := bulk.BulkCombinationCount(countReq)
		if countRes.GetError() != nil && countRes.GetError().GetMessage() != "" {
			writeBulkResult(outfile, &bulkSimResultOut{
				Error: &bulkErrorOut{Type: "invalid_bulk_request", Message: countRes.GetError().GetMessage()},
			})
			return
		}
		beforePrune := int(countRes.GetCombinations())
		prunedSettings, prunedExcluded, prunedItems := pruneDominatedSlotItems(req.GetBaseRequest(), req.GetBulkSettings(), excludedSlots, equippedEnchants, beforePrune)
		if prunedItems > 0 {
			prunedCountReq := makeCountRequest(req.GetBaseRequest(), prunedSettings, prunedExcluded, equippedEnchants)
			prunedRes := bulk.BulkCombinationCount(prunedCountReq)
			if prunedRes.GetError() == nil || prunedRes.GetError().GetMessage() == "" {
				if int(prunedRes.GetCombinations()) > 0 && int(prunedRes.GetCombinations()) < beforePrune {
					dominatedPruned = beforePrune - int(prunedRes.GetCombinations())
					req.BulkSettings = prunedSettings
					effectiveExcluded = prunedExcluded
					countRes = prunedRes
					log.Printf("[Bulk Sim] Pruned %d strictly dominated item(s): %d -> %d combinations (skipped %d)",
						prunedItems, beforePrune, int(prunedRes.GetCombinations()), dominatedPruned)
				}
			}
		}
		plannedCount := int(countRes.GetCombinations())
		if !*requireMeleeHitCap && !*requireSpellHitCap {
			if *maxCombinations > 0 && plannedCount > *maxCombinations {
				writeBulkResult(outfile, &bulkSimResultOut{
					Combinations:    plannedCount,
					DominatedPruned: dominatedPruned,
					Error: &bulkErrorOut{
						Type:    "bulk_limit_exceeded",
						Message: fmt.Sprintf("This selection produces %d gear combinations, which exceeds the limit of %d.", plannedCount, *maxCombinations),
					},
				})
				return
			}
			if plannedCount <= 0 {
				writeBulkResult(outfile, &bulkSimResultOut{
					Combinations: 0,
					Error: &bulkErrorOut{
						Type:    "no_legal_placement",
						Message: "No valid gear combinations can be built from these items.",
					},
				})
				return
			}
		} else {
			limit := *maxFilterCandidates
			if limit <= 0 {
				limit = defaultMaxFilterCandidates
			}
			if plannedCount > limit {
				writeBulkResult(outfile, &bulkSimResultOut{
					Combinations:           plannedCount,
					UnfilteredCombinations: plannedCount,
					DominatedPruned:        dominatedPruned,
					Error: &bulkErrorOut{
						Type:    "invalid_bulk_request",
						Message: fmt.Sprintf("Too many combinations (%d) to filter by hit cap (limit %d). Uncheck some items or freeze a slot first.", plannedCount, limit),
					},
				})
				return
			}
		}
	}
	if err := populateCandidates(req, effectiveExcluded, equippedEnchants); err != nil {
		writeBulkResult(outfile, &bulkSimResultOut{
			Error: &bulkErrorOut{Type: "invalid_bulk_request", Message: err.Error()},
		})
		return
	}
	var hitStatsByIdx map[int32]*hitStatsOut
	var baselineHitStats *hitStatsOut
	var hitCapSummary *hitCapSummaryOut
	var unfilteredCombinations int
	if *requireMeleeHitCap || *requireSpellHitCap {
		unfilteredCombinations = len(req.GetCandidates())
		limit := *maxFilterCandidates
		if limit <= 0 {
			limit = defaultMaxFilterCandidates
		}
		if unfilteredCombinations > limit {
			writeBulkResult(outfile, &bulkSimResultOut{
				Combinations:           unfilteredCombinations,
				UnfilteredCombinations: unfilteredCombinations,
				DominatedPruned:        dominatedPruned,
				Error: &bulkErrorOut{
					Type:    "invalid_bulk_request",
					Message: fmt.Sprintf("Too many combinations (%d) to filter by hit cap (limit %d). Uncheck some items or freeze a slot first.", unfilteredCombinations, limit),
				},
			})
			return
		}
		baselineGear := bulk.GetBulkSimBaselineGear(req)
		filtered, byIdx, summary, filterErr := filterCandidatesByHitCap(req.GetBaseRequest(), baselineGear, req.GetCandidates(), *requireMeleeHitCap, *requireSpellHitCap)
		if filterErr != nil {
			writeBulkResult(outfile, &bulkSimResultOut{Error: &bulkErrorOut{Message: filterErr.Error()}})
			return
		}
		if len(filtered) == 0 {
			writeBulkResult(outfile, &bulkSimResultOut{
				Combinations:           0,
				UnfilteredCombinations: unfilteredCombinations,
				DominatedPruned:        dominatedPruned,
				HitCap:                 summary,
				Error:                  &bulkErrorOut{Type: "no_legal_placement", Message: noHitCapMatchMessage(*requireMeleeHitCap, *requireSpellHitCap, unfilteredCombinations, summary)},
			})
			return
		}
		req.Candidates = filtered
		hitStatsByIdx = byIdx
		hitCapSummary = summary
		if summary != nil {
			baselineHitStats = &hitStatsOut{
				MeleeHitPct: summary.BaselineMeleeHitPct,
				MeleeCapPct: summary.BaselineMeleeCapPct,
				SpellHitPct: summary.BaselineSpellHitPct,
				SpellCapPct: summary.BaselineSpellCapPct,
			}
		}
	}
	finalCombinations := len(req.GetCandidates())
	if *maxCombinations > 0 && finalCombinations > *maxCombinations {
		writeBulkResult(outfile, &bulkSimResultOut{
			Combinations:           finalCombinations,
			UnfilteredCombinations: unfilteredCombinations,
			DominatedPruned:        dominatedPruned,
			HitCap:                 hitCapSummary,
			Error: &bulkErrorOut{
				Type:    "bulk_limit_exceeded",
				Message: fmt.Sprintf("This selection produces %d gear combinations, which exceeds the limit of %d.", finalCombinations, *maxCombinations),
			},
		})
		return
	}
	if finalCombinations <= 0 {
		writeBulkResult(outfile, &bulkSimResultOut{
			Combinations:           0,
			UnfilteredCombinations: unfilteredCombinations,
			DominatedPruned:        dominatedPruned,
			HitCap:                 hitCapSummary,
			Error:                  &bulkErrorOut{Type: "no_legal_placement", Message: "No valid gear combinations can be built from these items."},
		})
		return
	}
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
	finalResult := runPrecisionBulk(req, signals, enc, baselineHitStats, hitStatsByIdx)
	if finalResult == nil {
		fmt.Fprintln(os.Stderr, "bulk simulator exited without a final result")
		os.Exit(1)
	}
	finalResult.Combinations = finalCombinations
	if unfilteredCombinations > 0 {
		finalResult.UnfilteredCombinations = unfilteredCombinations
	}
	if dominatedPruned > 0 {
		finalResult.DominatedPruned = dominatedPruned
	}
	if hitCapSummary != nil {
		finalResult.HitCap = hitCapSummary
	}
	writeBulkResult(outfile, finalResult)
}

func writeBulkResult(outfile *string, finalResult *bulkSimResultOut) {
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

func makeCountRequest(baseReq *proto.RaidSimRequest, settings *proto.BulkSettings, excludedSlots map[int]bool, equippedEnchants map[int]int32) *proto.BulkCombinationCountRequest {
	req := &proto.BulkCombinationCountRequest{
		BaseRequest:  baseReq,
		BulkSettings: settings,
	}
	if len(excludedSlots) > 0 || len(equippedEnchants) > 0 {
		cloned := googleProto.Clone(baseReq).(*proto.RaidSimRequest)
		applyBaseRequestEnchantOverrides(cloned, equippedEnchants)
		clearBaseRequestSlots(cloned, excludedSlots)
		req.BaseRequest = cloned
	}
	return req
}

func itemTypeToSingleSlot(t proto.ItemType) int {
	switch t {
	case proto.ItemType_ItemTypeHead:
		return int(proto.ItemSlot_ItemSlotHead)
	case proto.ItemType_ItemTypeNeck:
		return int(proto.ItemSlot_ItemSlotNeck)
	case proto.ItemType_ItemTypeShoulder:
		return int(proto.ItemSlot_ItemSlotShoulder)
	case proto.ItemType_ItemTypeBack:
		return int(proto.ItemSlot_ItemSlotBack)
	case proto.ItemType_ItemTypeChest:
		return int(proto.ItemSlot_ItemSlotChest)
	case proto.ItemType_ItemTypeWrist:
		return int(proto.ItemSlot_ItemSlotWrist)
	case proto.ItemType_ItemTypeHands:
		return int(proto.ItemSlot_ItemSlotHands)
	case proto.ItemType_ItemTypeWaist:
		return int(proto.ItemSlot_ItemSlotWaist)
	case proto.ItemType_ItemTypeLegs:
		return int(proto.ItemSlot_ItemSlotLegs)
	case proto.ItemType_ItemTypeFeet:
		return int(proto.ItemSlot_ItemSlotFeet)
	default:
		return -1
	}
}

func isDefensiveOnlyStat(s stats.Stat) bool {
	switch s {
	case stats.DefenseRating, stats.BlockRating, stats.BlockValue,
		stats.DodgeRating, stats.ParryRating, stats.Armor, stats.BonusArmor,
		stats.ArmorNoMods, stats.HP5,
		stats.ArcaneResistance, stats.FireResistance, stats.FrostResistance,
		stats.NatureResistance, stats.ShadowResistance,
		stats.BlockPercent, stats.DodgePercent, stats.ParryPercent,
		stats.ReducedCritTakenPercent:
		return true
	default:
		return false
	}
}

func isDefensiveOnlyPseudoStat(p proto.PseudoStat) bool {
	switch p {
	case proto.PseudoStat_PseudoStatBlockValueMultiplier,
		proto.PseudoStat_PseudoStatDodgePercent,
		proto.PseudoStat_PseudoStatParryPercent,
		proto.PseudoStat_PseudoStatBlockPercent,
		proto.PseudoStat_PseudoStatBlockValuePerStrength,
		proto.PseudoStat_PseudoStatReducedCritTakenPercent:
		return true
	default:
		return false
	}
}

type dominanceProfile struct {
	eligible         bool
	fromEquipped     bool
	bulkIdx          int
	enchant          int32
	hasEnchantEffect bool
	stats            stats.Stats
	pseudo           []float64
	weaponSkills     map[proto.WeaponSkill]int32
}

func safeNewItem(spec core.ItemSpec) (item core.Item, ok bool) {
	defer func() {
		if recover() != nil {
			ok = false
		}
	}()
	return core.NewItem(spec), true
}

func buildDominanceProfile(spec *proto.ItemSpec, fromEquipped bool, bulkIdx int) dominanceProfile {
	prof := dominanceProfile{fromEquipped: fromEquipped, bulkIdx: bulkIdx}
	if spec == nil || spec.GetId() <= 0 {
		return prof
	}
	rawItem := core.GetItemByID(spec.GetId())
	if rawItem == nil || len(rawItem.ScalingOptions) == 0 || rawItem.ScalingOptions[0] == nil {
		return prof
	}
	if rawItem.SetName != "" || rawItem.SetID != 0 || rawItem.LimitCategory != 0 ||
		len(rawItem.ItemEffects) > 0 || core.HasItemEffect(rawItem.ID) {
		return prof
	}
	opt0 := rawItem.ScalingOptions[0]
	if len(opt0.GetAreaStats()) > 0 || len(opt0.GetMobTypeStats()) > 0 {
		return prof
	}
	item, ok := safeNewItem(core.ItemSpec{
		ID:           spec.GetId(),
		Enchant:      spec.GetEnchant(),
		RandomSuffix: spec.GetRandomSuffix(),
	})
	if !ok {
		return prof
	}
	hasEnchEff := false
	if spec.GetEnchant() != 0 {
		if core.HasEnchantEffect(spec.GetEnchant()) || len(item.Enchant.EnchantEffects) > 0 || item.Enchant.WeaponDamage != 0 {
			hasEnchEff = true
		}
	}
	totalStats := core.ItemEquipmentBaseStats(item).Add(core.ItemEquipmentEnchantStats(item))
	maxPseudo := max(len(item.PseudoStats), len(item.RandomSuffix.PseudoStats), len(item.Enchant.PseudoStats))
	var combinedPseudo []float64
	if maxPseudo > 0 {
		combinedPseudo = make([]float64, maxPseudo)
		for i, v := range item.PseudoStats {
			combinedPseudo[i] += v
		}
		for i, v := range item.RandomSuffix.PseudoStats {
			combinedPseudo[i] += v
		}
		for i, v := range item.Enchant.PseudoStats {
			combinedPseudo[i] += v
		}
	}
	var skills map[proto.WeaponSkill]int32
	if len(opt0.GetWeaponSkills()) > 0 {
		skills = make(map[proto.WeaponSkill]int32, len(opt0.GetWeaponSkills()))
		for _, ws := range opt0.GetWeaponSkills() {
			if ws != nil && ws.Value != 0 {
				skills[ws.Skill] += ws.Value
			}
		}
	}
	prof.eligible = true
	prof.enchant = spec.GetEnchant()
	prof.hasEnchantEffect = hasEnchEff
	prof.stats = totalStats
	prof.pseudo = combinedPseudo
	prof.weaponSkills = skills
	return prof
}

func strictlyDominates(a, b dominanceProfile) bool {
	if !a.eligible || !b.eligible {
		return false
	}
	if a.hasEnchantEffect || b.hasEnchantEffect {
		if a.enchant != b.enchant {
			return false
		}
	}
	const eps = 1e-9
	strictlyBetter := false
	for s := stats.Stat(0); s < stats.SimStatsLen; s++ {
		if isDefensiveOnlyStat(s) {
			continue
		}
		va, vb := a.stats[s], b.stats[s]
		if va+eps < vb {
			return false
		}
		if va > vb+eps {
			strictlyBetter = true
		}
	}
	maxPseudo := max(len(a.pseudo), len(b.pseudo))
	for i := 0; i < maxPseudo; i++ {
		p := proto.PseudoStat(i)
		if isDefensiveOnlyPseudoStat(p) {
			continue
		}
		var va, vb float64
		if i < len(a.pseudo) {
			va = a.pseudo[i]
		}
		if i < len(b.pseudo) {
			vb = b.pseudo[i]
		}
		if p == proto.PseudoStat_PseudoStatRangedCritSuppressionPercent {
			if va > vb+eps {
				return false
			}
			if va+eps < vb {
				strictlyBetter = true
			}
			continue
		}
		if va+eps < vb {
			return false
		}
		if va > vb+eps {
			strictlyBetter = true
		}
	}
	for ws, vb := range b.weaponSkills {
		va := a.weaponSkills[ws]
		if va < vb {
			return false
		}
		if va > vb {
			strictlyBetter = true
		}
	}
	for ws, va := range a.weaponSkills {
		if va > b.weaponSkills[ws] {
			strictlyBetter = true
		}
	}
	return strictlyBetter
}

// pruneDominatedSlotItems removes strictly dominated plain-stat items from single
// non-paired armor/accessory slots on non-tank specs when the combination count exceeds
// dominancePruneMinCombinations. Because an item is only dropped when another active option
// in the same slot has >= every offensive/primary/resource/hit/skill stat and no special
// effects/sets differ, this cannot change the #1 optimal loadout or hit-cap reachability.
func pruneDominatedSlotItems(
	baseReq *proto.RaidSimRequest,
	settings *proto.BulkSettings,
	excludedSlots map[int]bool,
	equippedEnchants map[int]int32,
	initialCount int,
) (*proto.BulkSettings, map[int]bool, int) {
	if initialCount <= dominancePruneMinCombinations || settings == nil || len(settings.GetItems()) == 0 || len(settings.GetEnchants()) > 0 {
		return settings, excludedSlots, 0
	}
	if baseReq == nil || len(baseReq.GetRaid().GetTanks()) > 0 {
		return settings, excludedSlots, 0
	}
	parties := baseReq.GetRaid().GetParties()
	if len(parties) == 0 || len(parties[0].GetPlayers()) == 0 {
		return settings, excludedSlots, 0
	}
	baseItems := parties[0].Players[0].GetEquipment().GetItems()

	var bySlot [10][]dominanceProfile
	for slotIdx := 0; slotIdx < len(bySlot); slotIdx++ {
		if excludedSlots[slotIdx] || slotIdx >= len(baseItems) {
			continue
		}
		baseItem := baseItems[slotIdx]
		if baseItem == nil || baseItem.GetId() <= 0 {
			continue
		}
		ench := baseItem.GetEnchant()
		if override, ok := equippedEnchants[slotIdx]; ok {
			ench = override
		}
		spec := &proto.ItemSpec{
			Id:           baseItem.GetId(),
			Enchant:      ench,
			RandomSuffix: baseItem.GetRandomSuffix(),
		}
		bySlot[slotIdx] = append(bySlot[slotIdx], buildDominanceProfile(spec, true, -1))
	}
	for idx, spec := range settings.GetItems() {
		if spec == nil || spec.GetId() <= 0 {
			continue
		}
		rawItem := core.GetItemByID(spec.GetId())
		if rawItem == nil {
			continue
		}
		slotIdx := itemTypeToSingleSlot(rawItem.Type)
		if slotIdx < 0 || slotIdx >= len(bySlot) {
			continue
		}
		bySlot[slotIdx] = append(bySlot[slotIdx], buildDominanceProfile(spec, false, idx))
	}

	dropBulkIdx := map[int]bool{}
	dropEquippedSlot := map[int]bool{}
	prunedItems := 0
	for slotIdx := 0; slotIdx < len(bySlot); slotIdx++ {
		opts := bySlot[slotIdx]
		if len(opts) < 2 {
			continue
		}
		dominated := make([]bool, len(opts))
		kept := 0
		for i, b := range opts {
			for j, a := range opts {
				if i == j {
					continue
				}
				if strictlyDominates(a, b) {
					dominated[i] = true
					break
				}
			}
			if !dominated[i] {
				kept++
			}
		}
		if kept == 0 {
			continue
		}
		// Never exclude the equipped slot unless at least one surviving non-equipped item remains for this slot.
		keptNonEquipped := 0
		for i, opt := range opts {
			if !dominated[i] && !opt.fromEquipped {
				keptNonEquipped++
			}
		}
		for i, opt := range opts {
			if !dominated[i] {
				continue
			}
			if opt.fromEquipped {
				if keptNonEquipped > 0 {
					dropEquippedSlot[slotIdx] = true
					prunedItems++
				}
			} else {
				dropBulkIdx[opt.bulkIdx] = true
				prunedItems++
			}
		}
	}
	if prunedItems == 0 {
		return settings, excludedSlots, 0
	}

	newSettings := googleProto.Clone(settings).(*proto.BulkSettings)
	filteredItems := make([]*proto.ItemSpec, 0, len(settings.GetItems())-len(dropBulkIdx))
	for idx, spec := range newSettings.GetItems() {
		if dropBulkIdx[idx] {
			continue
		}
		filteredItems = append(filteredItems, spec)
	}
	newSettings.Items = filteredItems

	newExcluded := excludedSlots
	if len(dropEquippedSlot) > 0 {
		newExcluded = make(map[int]bool, len(excludedSlots)+len(dropEquippedSlot))
		for k, v := range excludedSlots {
			newExcluded[k] = v
		}
		for k := range dropEquippedSlot {
			newExcluded[k] = true
		}
	}
	return newSettings, newExcluded, prunedItems
}

func populateCandidates(req *proto.BulkSimRequest, excludedSlots map[int]bool, equippedEnchants map[int]int32) error {
	if len(req.GetCandidates()) == 0 {
		candReq := &proto.BulkCandidatesRequest{
			BaseRequest:  req.GetBaseRequest(),
			BulkSettings: req.GetBulkSettings(),
		}
		if len(excludedSlots) > 0 || len(equippedEnchants) > 0 {
			genReq := googleProto.Clone(req).(*proto.BulkSimRequest)
			applyBaseRequestEnchantOverrides(genReq.GetBaseRequest(), equippedEnchants)
			clearEquipmentSlots(genReq, excludedSlots)
			candReq.BaseRequest = genReq.GetBaseRequest()
		}
		candRes := bulk.BulkCandidates(candReq)
		if candRes.GetError() != nil && candRes.GetError().GetMessage() != "" {
			return fmt.Errorf("%s", candRes.GetError().GetMessage())
		}
		req.Candidates = candRes.GetCandidates()
	}
	applyExplicitItemEnchants(req, excludedSlots, equippedEnchants)
	return nil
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

func runPrecisionBulk(req *proto.BulkSimRequest, signals simsignals.Signals, enc *json.Encoder, baselineHit *hitStatsOut, hitByIdx map[int32]*hitStatsOut) *bulkSimResultOut {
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
		candidates = append(candidates, bulkCandidate{Index: c.Index, Gear: c.Gear, HitStats: hitByIdx[c.Index]})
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
		baseRes := runSingleCandidateSegment(req, bulkCandidate{Index: -1, Gear: baselineGear, HitStats: baselineHit}, int32(highIterations), 0, signals, true, nil)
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
		stageInputCount := len(candidates)
		totalSims := stageInputCount + 1
		completedCopy := append([]stageSummaryLine(nil), completedStages...)

		var baseRes *candidateResult
		var candResults []*candidateResult
		var stageCompletedIters int64
		var stageTotalIters int64

		useEarlyLowWave := plan.Stage == "low" &&
			carriedIters == 0 &&
			plan.Iterations >= 200 &&
			stageInputCount >= lowEarlyMinCandidates

		if useEarlyLowWave {
			type lowLadderWave struct {
				targetIters int32
				zBase       float64
			}
			waves := []lowLadderWave{
				{targetIters: lowWave1Iterations, zBase: lowWave1ZBase},
				{targetIters: lowWave2Iterations, zBase: lowWave2ZBase},
			}
			log.Printf("[Bulk Sim] Stage %d/%d (%s): %d gear sets + baseline, target %d iterations (3-wave uncapped ladder %d -> %d -> %d iters), workers %d",
				stageIdx+1, len(stages), plan.Name, stageInputCount, plan.Iterations, lowWave1Iterations, lowWave2Iterations, plan.Iterations, workers)

			curCandidates := candidates
			var waveCarry *stageCarryOver
			var waveCarried int32
			var doneItersBeforeWave int64
			minKeep := max(plan.MaxSurvivors, topResults*4)

			for waveIdx, wave := range waves {
				if wave.targetIters <= waveCarried || wave.targetIters >= plan.Iterations {
					continue
				}
				waveDelta := wave.targetIters - waveCarried
				curSims := len(curCandidates) + 1
				skippedSims := stageInputCount - len(curCandidates)
				remAfterWave := plan.Iterations - wave.targetIters
				waveTotalBudget := doneItersBeforeWave + int64(curSims)*int64(waveDelta+remAfterWave)

				waveBase, waveResults := runStageBatch(
					req,
					baselineGear,
					curCandidates,
					waveDelta,
					waveCarried,
					workers,
					waveCarry,
					signals,
					func(completedSims int, completedIters, _ int64, dps float64) {
						emitProgress(progressLine{
							Stage:               plan.Name,
							StageIndex:          stageIdx + 1,
							TotalStages:         len(stages),
							PlannedStages:       plannedNames,
							StageIterations:     int(plan.Iterations),
							CompletedStages:     completedCopy,
							CompletedSims:       skippedSims + completedSims,
							TotalSims:           totalSims,
							CompletedIterations: doneItersBeforeWave + completedIters,
							TotalIterations:     waveTotalBudget,
							DPS:                 dps,
						})
					},
				)
				if signals.Abort.IsTriggered() {
					result.Error = errorOutcomeOut(abortedError())
					return result
				}
				if waveBase == nil || waveBase.Error != nil {
					if waveBase != nil && waveBase.Error != nil {
						result.Error = errorOutcomeOut(waveBase.Error)
					} else {
						result.Error = &bulkErrorOut{Message: "Baseline simulation did not return a result"}
					}
					return result
				}
				for _, cr := range waveResults {
					if cr != nil && cr.Error != nil {
						result.Error = errorOutcomeOut(cr.Error)
						return result
					}
				}

				doneItersBeforeWave += int64(curSims) * int64(waveDelta)
				sortCandidateResults(waveResults)
				zMult := wave.zBase * math.Sqrt(math.Max(1, math.Log10(math.Max(float64(originalCount), 10))))
				survivors := selectUncappedEarlySurvivors(waveResults, topResults, minKeep, originalCount, wave.targetIters, wave.zBase)
				nextCarry := &stageCarryOver{
					iterations:  wave.targetIters,
					baseline:    waveBase,
					byCandidate: make(map[int32]*candidateResult, len(survivors)),
				}
				nextWaveCandidates := make([]bulkCandidate, 0, len(survivors))
				for _, s := range survivors {
					nextWaveCandidates = append(nextWaveCandidates, s.Candidate)
					nextCarry.byCandidate[s.Candidate.Index] = s
				}
				log.Printf("[Bulk Sim] Stage %s wave %d (@ %d iters, z=%.2f): %d -> %d contenders kept (%d clearly weaker sets skipped)",
					plan.Name, waveIdx+1, wave.targetIters, zMult, len(curCandidates), len(nextWaveCandidates), len(curCandidates)-len(nextWaveCandidates))

				curCandidates = nextWaveCandidates
				waveCarry = nextCarry
				waveCarried = wave.targetIters
			}

			remIters := plan.Iterations - waveCarried
			finalWaveSims := len(curCandidates) + 1
			stageTotalIters = doneItersBeforeWave + int64(finalWaveSims)*int64(remIters)
			skippedSims := stageInputCount - len(curCandidates)

			baseRes, candResults = runStageBatch(
				req,
				baselineGear,
				curCandidates,
				remIters,
				waveCarried,
				workers,
				waveCarry,
				signals,
				func(completedSims int, completedIters, _ int64, dps float64) {
					emitProgress(progressLine{
						Stage:               plan.Name,
						StageIndex:          stageIdx + 1,
						TotalStages:         len(stages),
						PlannedStages:       plannedNames,
						StageIterations:     int(plan.Iterations),
						CompletedStages:     completedCopy,
						CompletedSims:       skippedSims + completedSims,
						TotalSims:           totalSims,
						CompletedIterations: doneItersBeforeWave + completedIters,
						TotalIterations:     stageTotalIters,
						DPS:                 dps,
					})
				},
			)
			stageCompletedIters = stageTotalIters
		} else {
			log.Printf("[Bulk Sim] Stage %d/%d (%s): %d gear sets + baseline, target %d iterations (delta %d, carried %d), workers %d",
				stageIdx+1, len(stages), plan.Name, stageInputCount, plan.Iterations, deltaIters, carriedIters, workers)

			stageTotalIters = int64(totalSims) * int64(deltaIters)
			stageCompletedIters = stageTotalIters
			baseRes, candResults = runStageBatch(
				req,
				baselineGear,
				candidates,
				deltaIters,
				carriedIters,
				workers,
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
		}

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
		observedErr := observedStageErrorPct(baseRes, candResults, plan.Iterations, stageInputCount)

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
			InputGearSets:       int32(stageInputCount),
			Survivors:           int32(len(nextCandidates)),
			Iterations:          plan.Iterations,
			Concurrency:         int32(workers),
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
			InputGearSets:    stageInputCount,
			Survivors:        len(nextCandidates),
			Iterations:       int(plan.Iterations),
			DurationSeconds:  durationSec,
			ObservedErrorPct: observedErr,
		})

		log.Printf("[Bulk Sim] Stage %s finished in %.2fs: %d -> %d survivors @ %d iterations (best=%.2f, baseline=%.2f, err=%.2f%%)",
			plan.Name, durationSec, stageInputCount, len(nextCandidates), plan.Iterations,
			stageMetrics.BestCandidateAvgDps, stageMetrics.BaselineAvgDps, observedErr)

		// Emit final tick for this stage including its completed summary.
		emitProgress(progressLine{
			Stage:               plan.Name,
			StageIndex:          stageIdx + 1,
			TotalStages:         len(stages),
			PlannedStages:       plannedNames,
			StageIterations:     int(plan.Iterations),
			CompletedStages:     append([]stageSummaryLine(nil), completedStages...),
			CompletedSims:       totalSims,
			TotalSims:           totalSims,
			CompletedIterations: stageCompletedIters,
			TotalIterations:     stageTotalIters,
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
	if result.Baseline != nil && baselineHit != nil {
		result.Baseline.HitStats = baselineHit
	}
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

func gearEqual(a, b *proto.EquipmentSpec) bool {
	if a == b {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	ai, bi := a.GetItems(), b.GetItems()
	if len(ai) != len(bi) {
		return false
	}
	for i := range ai {
		if ai[i].GetId() != bi[i].GetId() ||
			ai[i].GetEnchant() != bi[i].GetEnchant() ||
			ai[i].GetRandomSuffix() != bi[i].GetRandomSuffix() {
			return false
		}
	}
	return true
}

func runStageBatch(
	req *proto.BulkSimRequest,
	baselineGear *proto.EquipmentSpec,
	candidates []bulkCandidate,
	deltaIters int32,
	seedOffset int32,
	workers int,
	carry *stageCarryOver,
	signals simsignals.Signals,
	onProgress func(completedSims int, completedIters, totalIters int64, dps float64),
) (*candidateResult, []*candidateResult) {
	workers = max(1, workers)

	// Deduplicate any candidate identical to baselineGear so baseline is never simmed twice.
	type simItem struct {
		isBaseline bool
		candPos    int // -1 for baseline, 0..len(candidates)-1 for candidates
		candidate  bulkCandidate
	}
	simItems := make([]simItem, 0, len(candidates)+1)
	simItems = append(simItems, simItem{
		isBaseline: true,
		candPos:    -1,
		candidate:  bulkCandidate{Index: -1, Gear: baselineGear},
	})
	var baselineDupPositions []int
	for i, c := range candidates {
		if gearEqual(c.Gear, baselineGear) {
			baselineDupPositions = append(baselineDupPositions, i)
			continue
		}
		simItems = append(simItems, simItem{
			isBaseline: false,
			candPos:    i,
			candidate:  c,
		})
	}

	totalSims := len(candidates) + 1
	totalIters := int64(totalSims) * int64(deltaIters)
	uniqueSims := len(simItems)

	// Split each candidate's deltaIters into contiguous chunks when uniqueSims is small
	// relative to worker count, keeping every CPU thread saturated through the tail wave
	// while merging chunks in ascending order for bit-for-bit identical results.
	chunksPerSim := 1
	if uniqueSims < workers*8 && deltaIters >= minChunkIterations*2 {
		desired := (workers*4 + uniqueSims - 1) / uniqueSims
		maxByIters := int(deltaIters) / minChunkIterations
		chunksPerSim = min(desired, maxByIters, workers)
		if chunksPerSim < 1 {
			chunksPerSim = 1
		}
	}

	totalChunks := uniqueSims * chunksPerSim
	numWorkers := min(workers, totalChunks)

	type chunkTask struct {
		simIdx     int
		chunkIdx   int
		segIters   int32
		segOffset  int32
		isBaseline bool
		candidate  bulkCandidate
	}

	tasks := make(chan chunkTask, min(totalChunks, max(numWorkers*2, 64)))
	slotChunks := make([][]*candidateResult, uniqueSims)
	for i := range slotChunks {
		slotChunks[i] = make([]*candidateResult, chunksPerSim)
	}
	slotDone := make([]atomic.Int32, uniqueSims)

	var baselineResult *candidateResult
	resultsByPos := make([]*candidateResult, len(candidates))

	var progMu sync.Mutex
	completedByChunk := make([]int32, totalChunks)
	completedSims := 0
	var completedIters int64
	var lastEmit time.Time
	reportProgress := func(chunkKey int, iters int32, dps float64, finishedSims int, extraIters int64, force bool) {
		if onProgress == nil {
			return
		}
		progMu.Lock()
		if chunkKey >= 0 && iters > completedByChunk[chunkKey] {
			completedIters += int64(iters - completedByChunk[chunkKey])
			completedByChunk[chunkKey] = iters
		}
		if extraIters > 0 {
			completedIters += extraIters
		}
		if finishedSims > 0 {
			completedSims += finishedSims
		}
		now := time.Now()
		shouldEmit := force || lastEmit.IsZero() || now.Sub(lastEmit) >= progressThrottle
		if !shouldEmit && finishedSims > 0 && totalSims <= 64 {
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

	baseSeed := req.GetBaseRequest().GetSimOptions().GetRandomSeed()
	var baseMhImbue, baseOhImbue int32
	if parties := req.GetBaseRequest().GetRaid().GetParties(); len(parties) > 0 && len(parties[0].GetPlayers()) > 0 {
		if cons := parties[0].Players[0].GetConsumables(); cons != nil {
			baseMhImbue = cons.MhImbueId
			baseOhImbue = cons.OhImbueId
		}
	}

	var wg sync.WaitGroup
	for range numWorkers {
		wg.Go(func() {
			// Clone BaseRequest once per worker instead of once per candidate/chunk.
			workerReq := googleProto.Clone(req.BaseRequest).(*proto.RaidSimRequest)
			for task := range tasks {
				if signals.Abort.IsTriggered() {
					return
				}
				chunkKey := task.simIdx*chunksPerSim + task.chunkIdx
				var cb func(*proto.ProgressMetrics)
				if task.segIters >= 500 {
					cb = func(pm *proto.ProgressMetrics) {
						if pm == nil || pm.TotalIterations == 0 {
							return
						}
						reportProgress(chunkKey, min(pm.CompletedIterations, task.segIters), pm.Dps, 0, 0, false)
					}
				}
				seg := runSegmentWithTemplate(workerReq, baseSeed, baseMhImbue, baseOhImbue, task.candidate, task.segIters, task.segOffset, signals, cb)
				slotChunks[task.simIdx][task.chunkIdx] = seg
				if seg != nil && seg.Error != nil {
					signals.Abort.Trigger()
				}
				if slotDone[task.simIdx].Add(1) == int32(chunksPerSim) {
					var carried *candidateResult
					if carry != nil {
						if task.isBaseline {
							carried = carry.baseline
						} else {
							carried = carry.byCandidate[task.candidate.Index]
						}
					}
					merged := carried
					for cIdx := 0; cIdx < chunksPerSim; cIdx++ {
						merged = mergeCandidateResults(merged, slotChunks[task.simIdx][cIdx])
					}
					dps := 0.0
					if merged != nil && merged.DpsMetrics != nil {
						dps = merged.DpsMetrics.Avg
					}
					finishedCount := 1
					extraIters := int64(0)
					if task.isBaseline {
						baselineResult = merged
						finishedCount += len(baselineDupPositions)
						extraIters = int64(len(baselineDupPositions)) * int64(deltaIters)
					} else {
						resultsByPos[simItems[task.simIdx].candPos] = merged
					}
					reportProgress(chunkKey, task.segIters, dps, finishedCount, extraIters, false)
				} else {
					dps := 0.0
					if seg != nil && seg.DpsMetrics != nil {
						dps = seg.DpsMetrics.Avg
					}
					reportProgress(chunkKey, task.segIters, dps, 0, 0, false)
				}
			}
		})
	}

	go func() {
		defer close(tasks)
		basePerChunk := deltaIters / int32(chunksPerSim)
		remainder := deltaIters % int32(chunksPerSim)
		for simIdx, item := range simItems {
			curOffset := seedOffset
			for cIdx := 0; cIdx < chunksPerSim; cIdx++ {
				if signals.Abort.IsTriggered() {
					return
				}
				segIters := basePerChunk
				if int32(cIdx) < remainder {
					segIters++
				}
				tasks <- chunkTask{
					simIdx:     simIdx,
					chunkIdx:   cIdx,
					segIters:   segIters,
					segOffset:  curOffset,
					isBaseline: item.isBaseline,
					candidate:  item.candidate,
				}
				curOffset += segIters
			}
		}
	}()

	wg.Wait()

	if baselineResult != nil {
		for _, pos := range baselineDupPositions {
			dup := &candidateResult{
				Candidate: candidates[pos],
				Error:     baselineResult.Error,
			}
			if baselineResult.DpsMetrics != nil {
				dup.DpsMetrics = googleProto.Clone(baselineResult.DpsMetrics).(*proto.DistributionMetrics)
			}
			resultsByPos[pos] = dup
		}
	}

	filtered := make([]*candidateResult, 0, len(candidates))
	for _, r := range resultsByPos {
		if r != nil {
			filtered = append(filtered, r)
		}
	}
	return baselineResult, filtered
}

func runSegmentWithTemplate(
	simRequest *proto.RaidSimRequest,
	baseSeed int64,
	baseMhImbue int32,
	baseOhImbue int32,
	candidate bulkCandidate,
	iterations int32,
	seedOffset int32,
	signals simsignals.Signals,
	progressCallback func(*proto.ProgressMetrics),
) *candidateResult {
	if signals.Abort.IsTriggered() {
		return &candidateResult{Candidate: candidate, Error: abortedError()}
	}

	simRequest.SimOptions.Iterations = iterations
	simRequest.SimOptions.RandomSeed = baseSeed + int64(seedOffset)
	simRequest.SimOptions.DebugFirstIteration = false
	simRequest.SimOptions.Debug = false
	simRequest.SimOptions.SaveAllValues = true

	parties := simRequest.GetRaid().GetParties()
	if len(parties) == 0 || len(parties[0].GetPlayers()) == 0 {
		return &candidateResult{Candidate: candidate, Error: &proto.ErrorOutcome{Message: "Bulk sim player is missing"}}
	}
	player := parties[0].Players[0]
	player.Equipment = candidate.Gear
	if cons := player.GetConsumables(); cons != nil {
		cons.MhImbueId = baseMhImbue
		cons.OhImbueId = baseOhImbue
		adjustCandidateImbues(player)
	}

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
	simResult := core.RunSim(simRequest, simProgress, signals)
	if simProgress != nil {
		progressWg.Wait()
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

	dps := simResult.GetRaidMetrics().GetDps()
	var cleaned *proto.DistributionMetrics
	if dps != nil {
		cleaned = &proto.DistributionMetrics{
			Avg:            dps.Avg,
			Stdev:          dps.Stdev,
			Min:            dps.Min,
			MinSeed:        dps.MinSeed,
			Max:            dps.Max,
			MaxSeed:        dps.MaxSeed,
			AllValues:      dps.AllValues,
			AggregatorData: dps.AggregatorData,
		}
	}
	return &candidateResult{Candidate: candidate, DpsMetrics: cleaned}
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
	baseSeed := simRequest.GetSimOptions().GetRandomSeed()
	var baseMhImbue, baseOhImbue int32
	if parties := simRequest.GetRaid().GetParties(); len(parties) > 0 && len(parties[0].GetPlayers()) > 0 {
		if cons := parties[0].Players[0].GetConsumables(); cons != nil {
			baseMhImbue = cons.MhImbueId
			baseOhImbue = cons.OhImbueId
		}
	}
	if !useConcurrentSim {
		return runSegmentWithTemplate(simRequest, baseSeed, baseMhImbue, baseOhImbue, candidate, iterations, seedOffset, signals, progressCallback)
	}
	simRequest.SimOptions.Iterations = iterations
	simRequest.SimOptions.RandomSeed = baseSeed + int64(seedOffset)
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
	if simResult == nil {
		return &candidateResult{Candidate: candidate, Error: &proto.ErrorOutcome{Message: "Bulk sim did not return a result"}}
	}
	if simResult.Error != nil {
		if simResult.Error.Type == proto.ErrorOutcomeType_ErrorOutcomeAborted && simResult.Error.Message == "" {
			return &candidateResult{Candidate: candidate, Error: abortedError()}
		}
		return &candidateResult{Candidate: candidate, Error: simResult.Error}
	}
	dps := simResult.GetRaidMetrics().GetDps()
	var cleaned *proto.DistributionMetrics
	if dps != nil {
		cleaned = &proto.DistributionMetrics{
			Avg:            dps.Avg,
			Stdev:          dps.Stdev,
			Min:            dps.Min,
			MinSeed:        dps.MinSeed,
			Max:            dps.Max,
			MaxSeed:        dps.MaxSeed,
			AllValues:      dps.AllValues,
			AggregatorData: dps.AggregatorData,
		}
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
	if b.Min < minVal {
		minVal, minSeed = b.Min, b.MinSeed
	} else if b.Min == minVal && b.MinSeed < minSeed {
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

// selectUncappedEarlySurvivors culls only clearly non-competitive loadouts after the
// fast early wave in the low stage, with NO hard upper cap so tightly clustered gear sets
// all advance to the full low iteration count without truncation risk.
func selectUncappedEarlySurvivors(sorted []*candidateResult, topResults, minKeep, originalCount int, iterations int32, zBase float64) []*candidateResult {
	if len(sorted) <= minKeep {
		return sorted
	}
	keepMin := min(max(minKeep, topResults), len(sorted))
	cutoffIdx := min(max(topResults, 1), len(sorted)) - 1
	cutoff := sorted[cutoffIdx].DpsMetrics

	intervalMult := zBase * math.Sqrt(math.Max(1, math.Log10(math.Max(float64(originalCount), 10))))
	cutoffSE := 0.0
	if cutoff != nil && iterations > 0 {
		cutoffSE = cutoff.Stdev / math.Sqrt(float64(iterations))
	}

	survivors := make([]*candidateResult, 0, len(sorted))
	survivors = append(survivors, sorted[:keepMin]...)
	for _, r := range sorted[keepMin:] {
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
	variance := math.Max(0, (sumSq-n*mean*mean)/(n-1))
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
		HitStats: r.Candidate.HitStats,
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

func parseSlotEnchants(raw string) (map[int]int32, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	out := map[int]int32{}
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		slotStr, enchStr, ok := strings.Cut(part, "=")
		if !ok {
			return nil, fmt.Errorf("invalid slot enchant override %q", part)
		}
		idx, err := strconv.Atoi(strings.TrimSpace(slotStr))
		if err != nil || idx < 0 || idx >= 17 {
			return nil, fmt.Errorf("invalid slot index %q", slotStr)
		}
		ench, err := strconv.Atoi(strings.TrimSpace(enchStr))
		if err != nil || ench < 0 || int64(ench) > math.MaxInt32 {
			return nil, fmt.Errorf("invalid enchant id %q", enchStr)
		}
		out[idx] = int32(ench)
	}
	return out, nil
}

func applyBaseRequestEnchantOverrides(baseReq *proto.RaidSimRequest, overrides map[int]int32) {
	if len(overrides) == 0 {
		return
	}
	parties := baseReq.GetRaid().GetParties()
	if len(parties) == 0 || len(parties[0].GetPlayers()) == 0 {
		return
	}
	items := parties[0].GetPlayers()[0].GetEquipment().GetItems()
	for idx, enchantID := range overrides {
		if idx >= 0 && idx < len(items) && items[idx] != nil && items[idx].GetId() != 0 {
			items[idx].Enchant = enchantID
		}
	}
}

func clearEquipmentSlots(req *proto.BulkSimRequest, excluded map[int]bool) {
	clearBaseRequestSlots(req.GetBaseRequest(), excluded)
}

func clearBaseRequestSlots(baseReq *proto.RaidSimRequest, excluded map[int]bool) {
	parties := baseReq.GetRaid().GetParties()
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

type hitSigSlot struct {
	id           int32
	enchant      int32
	randomSuffix int32
}

type hitSignature [17]hitSigSlot

func hasHitPseudoStat(ps []float64) bool {
	for _, idx := range []proto.PseudoStat{
		proto.PseudoStat_PseudoStatMeleeHitPercent,
		proto.PseudoStat_PseudoStatOffHandHitPercent,
		proto.PseudoStat_PseudoStatRangedHitPercent,
		proto.PseudoStat_PseudoStatSpellHitPercent,
		proto.PseudoStat_PseudoStatSchoolHitPercentArcane,
		proto.PseudoStat_PseudoStatSchoolHitPercentFire,
		proto.PseudoStat_PseudoStatSchoolHitPercentFrost,
		proto.PseudoStat_PseudoStatSchoolHitPercentHoly,
		proto.PseudoStat_PseudoStatSchoolHitPercentNature,
		proto.PseudoStat_PseudoStatSchoolHitPercentShadow,
		proto.PseudoStat_PseudoStatFeralCombatSkill,
		proto.PseudoStat_PseudoStatMainHandHitRating,
		proto.PseudoStat_PseudoStatOffHandHitRating,
		proto.PseudoStat_PseudoStatRangedHitRating,
	} {
		if int(idx) < len(ps) && ps[idx] != 0 {
			return true
		}
	}
	return false
}

func isSlotItemHitRelevant(slotIdx int, spec *proto.ItemSpec) bool {
	if spec == nil || spec.GetId() == 0 {
		// Weapon slots matter even when empty (e.g. dual wield vs 1H).
		return slotIdx >= int(proto.ItemSlot_ItemSlotMainHand)
	}
	if slotIdx >= int(proto.ItemSlot_ItemSlotMainHand) {
		return true
	}
	if spec.GetRandomSuffix() != 0 {
		return true
	}
	item := core.GetItemByID(spec.GetId())
	if item == nil {
		return true
	}
	if item.SetName != "" || item.SetID != 0 || len(item.ItemEffects) > 0 || core.HasItemEffect(item.ID) {
		return true
	}
	if hasHitPseudoStat(item.PseudoStats) {
		return true
	}
	for _, opt := range item.ScalingOptions {
		if opt == nil {
			continue
		}
		if opt.GetStats()[int32(proto.Stat_StatHitRating)] != 0 ||
			len(opt.GetWeaponSkills()) > 0 ||
			len(opt.GetAreaStats()) > 0 ||
			len(opt.GetMobTypeStats()) > 0 {
			return true
		}
	}
	if spec.GetEnchant() != 0 {
		ench := core.GetEnchantByEffectID(spec.GetEnchant())
		if ench == nil ||
			ench.Stats[stats.HitRating] != 0 ||
			ench.Stats[stats.PhysicalHitPercent] != 0 ||
			ench.Stats[stats.RangedHitPercent] != 0 ||
			ench.Stats[stats.SpellHitPercent] != 0 ||
			hasHitPseudoStat(ench.PseudoStats) ||
			len(ench.EnchantEffects) > 0 ||
			core.HasEnchantEffect(ench.EffectID) {
			return true
		}
	}
	return false
}

func gearHitSignature(gear *proto.EquipmentSpec) hitSignature {
	var sig hitSignature
	if gear == nil {
		return sig
	}
	for i, spec := range gear.GetItems() {
		if i >= len(sig) {
			break
		}
		if isSlotItemHitRelevant(i, spec) && spec != nil {
			sig[i] = hitSigSlot{
				id:           spec.GetId(),
				enchant:      spec.GetEnchant(),
				randomSuffix: spec.GetRandomSuffix(),
			}
		}
	}
	return sig
}

func pseudoStatAt(ps []float64, idx proto.PseudoStat) float64 {
	if int(idx) >= 0 && int(idx) < len(ps) {
		return ps[idx]
	}
	return 0
}

func effectiveSpellHitPct(player *proto.Player, ps []float64) float64 {
	if player != nil {
		switch {
		case player.GetDpsPriest() != nil:
			return pseudoStatAt(ps, proto.PseudoStat_PseudoStatSchoolHitPercentShadow)
		case player.GetRetributionPaladin() != nil, player.GetProtectionPaladin() != nil:
			return pseudoStatAt(ps, proto.PseudoStat_PseudoStatSchoolHitPercentHoly)
		case player.GetElementalShaman() != nil:
			return pseudoStatAt(ps, proto.PseudoStat_PseudoStatSchoolHitPercentNature)
		}
	}
	return pseudoStatAt(ps, proto.PseudoStat_PseudoStatSpellHitPercent)
}

func evaluateCandidateHitStats(baseReq *proto.RaidSimRequest, gear *proto.EquipmentSpec) (*hitStatsOut, error) {
	raid := googleProto.Clone(baseReq.GetRaid()).(*proto.Raid)
	if raid == nil || len(raid.GetParties()) == 0 || len(raid.Parties[0].GetPlayers()) == 0 {
		return nil, fmt.Errorf("missing player in bulk sim request")
	}
	player := raid.Parties[0].Players[0]
	player.Equipment = googleProto.Clone(gear).(*proto.EquipmentSpec)
	adjustCandidateImbues(player)
	encounter := baseReq.GetEncounter()
	if encounter == nil {
		encounter = &proto.Encounter{}
	}
	env, raidStats, _ := core.NewEnvironment(raid, encounter, false, true)
	if env == nil || len(env.Raid.Parties) == 0 || len(env.Raid.Parties[0].Players) == 0 ||
		raidStats == nil || len(raidStats.Parties) == 0 || len(raidStats.Parties[0].Players) == 0 {
		return nil, fmt.Errorf("could not evaluate character stats")
	}
	char := env.Raid.Parties[0].Players[0].GetCharacter()
	ps := raidStats.Parties[0].Players[0].GetFinalStats().GetPseudoStats()
	var meleeCap, spellCap float64
	if char.CurrentTarget != nil && int(char.CurrentTarget.UnitIndex) < len(char.AttackTables) {
		table := char.AttackTables[char.CurrentTarget.UnitIndex]
		if table != nil {
			meleeCap = table.MH.BaseMissChance * 100
			spellCap = table.BaseSpellMissChance * 100
		}
	}
	return &hitStatsOut{
		MeleeHitPct: pseudoStatAt(ps, proto.PseudoStat_PseudoStatMeleeHitPercent),
		MeleeCapPct: meleeCap,
		SpellHitPct: effectiveSpellHitPct(player, ps),
		SpellCapPct: spellCap,
	}, nil
}

func filterCandidatesByHitCap(
	baseReq *proto.RaidSimRequest,
	baselineGear *proto.EquipmentSpec,
	candidates []*proto.BulkGearCandidate,
	requireMelee bool,
	requireSpell bool,
) ([]*proto.BulkGearCandidate, map[int32]*hitStatsOut, *hitCapSummaryOut, error) {
	baseStats, err := evaluateCandidateHitStats(baseReq, baselineGear)
	if err != nil {
		return nil, nil, nil, err
	}
	type uniqueSig struct {
		sig  hitSignature
		gear *proto.EquipmentSpec
	}
	sigToPos := make(map[hitSignature]int, min(len(candidates), 1024))
	uniques := make([]uniqueSig, 0, min(len(candidates), 1024))
	candSigPos := make([]int, len(candidates))
	for i, c := range candidates {
		if c == nil || c.Gear == nil {
			candSigPos[i] = -1
			continue
		}
		sig := gearHitSignature(c.Gear)
		pos, ok := sigToPos[sig]
		if !ok {
			pos = len(uniques)
			sigToPos[sig] = pos
			uniques = append(uniques, uniqueSig{sig: sig, gear: c.Gear})
		}
		candSigPos[i] = pos
	}

	uniqueResults := make([]*hitStatsOut, len(uniques))
	var evalErrMu sync.Mutex
	var evalErr error
	workers := min(max(1, runtime.GOMAXPROCS(0)), max(1, len(uniques)))
	jobs := make(chan int, min(len(uniques), max(workers*2, 64)))
	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() {
			for pos := range jobs {
				st, err := evaluateCandidateHitStats(baseReq, uniques[pos].gear)
				if err != nil {
					evalErrMu.Lock()
					if evalErr == nil {
						evalErr = err
					}
					evalErrMu.Unlock()
					continue
				}
				uniqueResults[pos] = st
			}
		})
	}
	for pos := range uniques {
		jobs <- pos
	}
	close(jobs)
	wg.Wait()
	if evalErr != nil {
		return nil, nil, nil, evalErr
	}

	summary := &hitCapSummaryOut{
		MeleeCapMinPct:      baseStats.MeleeCapPct,
		MeleeCapMaxPct:      baseStats.MeleeCapPct,
		SpellCapPct:         baseStats.SpellCapPct,
		BaselineMeleeHitPct: baseStats.MeleeHitPct,
		BaselineMeleeCapPct: baseStats.MeleeCapPct,
		BaselineSpellHitPct: baseStats.SpellHitPct,
		BaselineSpellCapPct: baseStats.SpellCapPct,
	}
	hasAny := false
	filtered := make([]*proto.BulkGearCandidate, 0, len(candidates))
	byIdx := make(map[int32]*hitStatsOut, len(candidates))
	for i, c := range candidates {
		pos := candSigPos[i]
		if pos < 0 || uniqueResults[pos] == nil {
			continue
		}
		st := uniqueResults[pos]
		if !hasAny {
			hasAny = true
			summary.MeleeCapMinPct = st.MeleeCapPct
			summary.MeleeCapMaxPct = st.MeleeCapPct
			summary.SpellCapPct = st.SpellCapPct
			summary.BestMeleeHitPct = st.MeleeHitPct
			summary.BestSpellHitPct = st.SpellHitPct
		} else {
			if st.MeleeCapPct < summary.MeleeCapMinPct {
				summary.MeleeCapMinPct = st.MeleeCapPct
			}
			if st.MeleeCapPct > summary.MeleeCapMaxPct {
				summary.MeleeCapMaxPct = st.MeleeCapPct
			}
			if st.MeleeHitPct > summary.BestMeleeHitPct {
				summary.BestMeleeHitPct = st.MeleeHitPct
			}
			if st.SpellHitPct > summary.BestSpellHitPct {
				summary.BestSpellHitPct = st.SpellHitPct
			}
		}
		if requireMelee && st.MeleeHitPct+hitCapTolerancePct < st.MeleeCapPct {
			continue
		}
		if requireSpell && st.SpellHitPct+hitCapTolerancePct < st.SpellCapPct {
			continue
		}
		filtered = append(filtered, c)
		byIdx[c.Index] = st
	}
	return filtered, byIdx, summary, nil
}

func formatCapRange(minPct, maxPct float64) string {
	if math.Abs(maxPct-minPct) < 0.05 {
		return fmt.Sprintf("%.1f%%", minPct)
	}
	return fmt.Sprintf("%.1f%%–%.1f%%", minPct, maxPct)
}

func noHitCapMatchMessage(requireMelee, requireSpell bool, unfiltered int, summary *hitCapSummaryOut) string {
	if summary == nil {
		return fmt.Sprintf("0 of %d gear combinations meet the required hit cap.", unfiltered)
	}
	switch {
	case requireMelee && requireSpell:
		return fmt.Sprintf("0 of %d combinations meet both melee hit cap (%s; best %.1f%%) and spell hit cap (%.1f%%; best %.1f%%).",
			unfiltered, formatCapRange(summary.MeleeCapMinPct, summary.MeleeCapMaxPct), summary.BestMeleeHitPct, summary.SpellCapPct, summary.BestSpellHitPct)
	case requireMelee:
		return fmt.Sprintf("0 of %d combinations meet the melee hit cap (%s required; highest available is %.1f%%).",
			unfiltered, formatCapRange(summary.MeleeCapMinPct, summary.MeleeCapMaxPct), summary.BestMeleeHitPct)
	default:
		return fmt.Sprintf("0 of %d combinations meet the spell hit cap (%.1f%% required; highest available is %.1f%%).",
			unfiltered, summary.SpellCapPct, summary.BestSpellHitPct)
	}
}

type itemEnchantKey struct {
	id           int32
	randomSuffix int32
}

func pairedSlotIndex(slotIdx int) int {
	switch proto.ItemSlot(slotIdx) {
	case proto.ItemSlot_ItemSlotFinger1:
		return int(proto.ItemSlot_ItemSlotFinger2)
	case proto.ItemSlot_ItemSlotFinger2:
		return int(proto.ItemSlot_ItemSlotFinger1)
	case proto.ItemSlot_ItemSlotMainHand:
		return int(proto.ItemSlot_ItemSlotOffHand)
	case proto.ItemSlot_ItemSlotOffHand:
		return int(proto.ItemSlot_ItemSlotMainHand)
	default:
		return -1
	}
}

// applyExplicitItemEnchants preserves each user-selected item's exact enchant
// (including 0 for unenchanted items, or the real enchant on a bag item) and
// each equipped item's effective enchant (including overrides when swapped
// across paired slots) instead of upstream bulk generator's default carry-over
// from the equipped slot.
func applyExplicitItemEnchants(req *proto.BulkSimRequest, excludedSlots map[int]bool, equippedEnchants map[int]int32) {
	settings := req.GetBulkSettings()
	if settings == nil || (len(settings.GetItems()) == 0 && len(equippedEnchants) == 0) || len(settings.GetEnchants()) > 0 {
		return
	}
	player := req.GetBaseRequest().GetRaid().GetParties()[0].GetPlayers()[0]
	baseItems := player.GetEquipment().GetItems()
	isEnchanter := player.GetProfession1() == proto.Profession_Enchanting || player.GetProfession2() == proto.Profession_Enchanting

	effectiveBaseEnchant := func(slotIdx int) int32 {
		if override, ok := equippedEnchants[slotIdx]; ok {
			return override
		}
		if slotIdx >= 0 && slotIdx < len(baseItems) && baseItems[slotIdx] != nil {
			return baseItems[slotIdx].GetEnchant()
		}
		return 0
	}
	matchesBaseSlot := func(slotIdx int, item *proto.ItemSpec) bool {
		return slotIdx >= 0 && !excludedSlots[slotIdx] && slotIdx < len(baseItems) && baseItems[slotIdx] != nil &&
			baseItems[slotIdx].GetId() == item.GetId() && baseItems[slotIdx].GetRandomSuffix() == item.GetRandomSuffix()
	}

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
			isSameAsBase := matchesBaseSlot(slotIdx, item)
			otherSlot := pairedSlotIndex(slotIdx)
			isFromPairedBase := !isSameAsBase && matchesBaseSlot(otherSlot, item)

			isRing := proto.ItemSlot(slotIdx) == proto.ItemSlot_ItemSlotFinger1 || proto.ItemSlot(slotIdx) == proto.ItemSlot_ItemSlotFinger2
			if !hasSelected {
				if isFromPairedBase {
					ench := effectiveBaseEnchant(otherSlot)
					if isRing && !isEnchanter {
						ench = 0
					}
					for _, v := range variants {
						v.Items[slotIdx].Enchant = ench
					}
				}
				continue
			}
			var choices []int32
			if isSameAsBase {
				baseEnch := effectiveBaseEnchant(slotIdx)
				choices = append(choices, baseEnch)
				for _, e := range enchants {
					if e != baseEnch {
						choices = append(choices, e)
					}
				}
			} else if isFromPairedBase {
				pairedEnch := effectiveBaseEnchant(otherSlot)
				choices = append(choices, pairedEnch)
				for _, e := range enchants {
					if e != pairedEnch {
						choices = append(choices, e)
					}
				}
			} else {
				choices = enchants
			}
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
func buildBulkCLI(ctx context.Context, p paths, lock Lock, buildEnvironment []string, pgoPath string, log io.Writer) (string, error) {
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
	args := []string{"build", "-mod=readonly", "-trimpath", "-buildvcs=false", "-p=2", "-tags=with_db"}
	if pgoPath != "" {
		args = append(args, "-pgo="+pgoPath)
	}
	args = append(args, "-ldflags=-X main.Version="+lock.Revision+" -s -w", "-o", temporaryBinary, "./"+bulkCLIDir)
	if err := run(ctx, p.source, buildEnvironment, log, "go", args...); err != nil {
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
