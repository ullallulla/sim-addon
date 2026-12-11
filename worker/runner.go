package worker

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"needsim/protocol"
	"needsim/worker/engine"
	"needsim/worker/schema"
)

const DefaultTimeout = 30 * time.Second
const MaxTimeout = time.Minute
const DefaultBulkTimeout = 30 * time.Minute
const MaxBulkTimeout = 2 * time.Hour
const DefaultBulkMaxCombinations = 500000
const BulkWarnCombinations = 10000
const maxResultBytes = 16 * 1024 * 1024

// maxPairedResultBytes bounds a result that keeps every iteration's values: about ten
// arrays of one number per iteration, roughly 14 MB at the 100,000-iteration maximum.
const maxPairedResultBytes = 64 * 1024 * 1024
const maxLogBytes = 64 * 1024

type Config struct {
	CacheDir string
	Timeout  time.Duration
	// Threads limits the CPU threads one native simulation may use (GOMAXPROCS for
	// the engine process). Zero means DefaultThreads.
	Threads int
	// BulkTimeout bounds one multi-slot Gear Optimizer run. Zero means DefaultBulkTimeout.
	BulkTimeout time.Duration
	// BulkThreads limits CPU threads for a Gear Optimizer run. Zero uses max(DefaultThreads, NumCPU-1).
	BulkThreads int
	// BulkMaxCombinations caps the gear combinations one bulk run may evaluate. Zero means DefaultBulkMaxCombinations.
	BulkMaxCombinations int
	// ArtifactsDir holds the runs/ and comparisons/ folders every call writes, which
	// are pruned to the newest few (see prune.go). It is the service's data directory,
	// so an engine or application update never strands them. Empty keeps them next to
	// the engine executable.
	ArtifactsDir string
}

// DefaultThreads keeps one simulation from taking the whole machine while the game runs.
const DefaultThreads = 2

// MaxThreads bounds the configurable limit.
const MaxThreads = 64

type Info struct {
	WorkerVersion     int      `json:"worker_version"`
	EngineRevision    string   `json:"engine_revision"`
	EngineSHA256      string   `json:"engine_sha256"`
	Target            string   `json:"target"`
	CharacterLevel    int      `json:"character_level"`
	TimeoutMS         int64    `json:"timeout_ms"`
	MaxIterations     int      `json:"max_iterations"`
	ComparisonVersion int      `json:"comparison_version"`
	ComparisonSlots   []string `json:"comparison_slots"`
	Threads           int      `json:"threads"`
	// PlacementVersion is the comparison_version that evaluates every legal
	// placement of an item; ComparisonVersion remains the chest-only version.
	PlacementVersion     int   `json:"placement_comparison_version"`
	BulkAvailable        bool  `json:"bulk_available"`
	BulkTimeoutMS        int64 `json:"bulk_timeout_ms"`
	BulkThreads          int   `json:"bulk_threads"`
	BulkMaxCombinations  int   `json:"bulk_max_combinations"`
	BulkWarnCombinations int   `json:"bulk_warn_combinations"`
}

type Runner struct {
	manifest            *engine.Manifest
	timeout             time.Duration
	threads             int
	bulkTimeout         time.Duration
	bulkThreads         int
	bulkMaxCombinations int
	artifacts           string // see Config.ArtifactsDir; "" means next to the engine
	baselines       baselineCache
	active          chan struct{}
	catalogOnce     sync.Once
	spellOnce       sync.Once
	consumableOnce  sync.Once
	consumableNames map[int]string
	spellNames      map[int]string
	catalog         *itemCatalog
	catalogError    *protocol.Error
}

// New connects only an already built native artifact. Startup never downloads
// or builds an engine, and missing/corrupt artifacts remain unavailable.
func New(ctx context.Context, config Config) (*Runner, *protocol.Error) {
	if config.Timeout == 0 {
		config.Timeout = DefaultTimeout
	}
	if config.Timeout < time.Millisecond || config.Timeout > MaxTimeout {
		return nil, problem("worker_unavailable", "Worker timeout must be between 1ms and 1m.")
	}
	if config.Threads == 0 {
		config.Threads = DefaultThreads
	}
	if config.Threads < 1 || config.Threads > MaxThreads {
		return nil, problem("worker_unavailable", fmt.Sprintf("Worker threads must be between 1 and %d.", MaxThreads))
	}
	if config.BulkTimeout == 0 {
		config.BulkTimeout = DefaultBulkTimeout
	}
	if config.BulkTimeout < time.Millisecond || config.BulkTimeout > MaxBulkTimeout {
		return nil, problem("worker_unavailable", "Bulk timeout must be between 1ms and 2h.")
	}
	if config.BulkThreads == 0 {
		config.BulkThreads = min(MaxThreads, max(DefaultThreads, runtime.NumCPU()-1))
	}
	if config.BulkThreads < 1 || config.BulkThreads > MaxThreads {
		return nil, problem("worker_unavailable", fmt.Sprintf("Bulk threads must be between 1 and %d.", MaxThreads))
	}
	if config.BulkMaxCombinations == 0 {
		config.BulkMaxCombinations = DefaultBulkMaxCombinations
	}
	if config.BulkMaxCombinations < 1 {
		return nil, problem("worker_unavailable", "Bulk max combinations must be positive.")
	}
	startupCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	manifest, err := engine.Installed(startupCtx, engine.BuildOptions{CacheDir: config.CacheDir})
	if err != nil {
		return nil, problem("worker_unavailable", "Build the native engine with needsim engine build, then restart: "+shortMessage(err.Error()))
	}
	if err := schema.Verify(manifest.Revision); err != nil {
		return nil, problem("worker_unavailable", err.Error())
	}
	runner := &Runner{manifest: manifest, timeout: config.Timeout, threads: config.Threads,
		bulkTimeout: config.BulkTimeout, bulkThreads: config.BulkThreads, bulkMaxCombinations: config.BulkMaxCombinations,
		artifacts: config.ArtifactsDir, active: make(chan struct{}, 1)}
	if _, err := runner.loadCatalog(); err != nil {
		return nil, err
	}
	if config.ArtifactsDir != "" {
		removeEngineArtifacts(config.CacheDir, filepath.Dir(manifest.BinaryPath))
	}
	return runner, nil
}

// artifactRoot is the folder holding runs/ and comparisons/.
func (r *Runner) artifactRoot() string {
	if r.artifacts != "" {
		return r.artifacts
	}
	return filepath.Dir(r.manifest.BinaryPath)
}

func (r *Runner) Info() Info {
	return Info{WorkerVersion: Version, EngineRevision: r.manifest.Revision, EngineSHA256: r.manifest.BinarySHA256,
		Target: r.manifest.Target, CharacterLevel: 60, TimeoutMS: r.timeout.Milliseconds(), MaxIterations: MaxIterations,
		ComparisonVersion: ComparisonVersion, ComparisonSlots: []string{"chest"},
		PlacementVersion: PlacementComparisonVersion, Threads: r.threads,
		BulkAvailable: r.manifest.BulkBinaryPath != "", BulkTimeoutMS: r.bulkTimeout.Milliseconds(),
		BulkThreads: r.bulkThreads, BulkMaxCombinations: r.bulkMaxCombinations, BulkWarnCombinations: BulkWarnCombinations}
}

func (r *Runner) Run(ctx context.Context, job *Job) (*Result, *protocol.Error) {
	if err := ctx.Err(); err != nil {
		return nil, contextError(err)
	}
	validated, validationError := validateJob(job)
	if validationError != nil {
		return nil, validationError
	}
	if validated.job.EngineRevision != r.manifest.Revision {
		return nil, problem("engine_revision_mismatch", "Job revision does not match the connected worker.")
	}
	if err := r.acquire(ctx); err != nil {
		return nil, err
	}
	defer func() { <-r.active }()
	r.pruneArtifacts()
	return r.execute(ctx, validated, false)
}

func (r *Runner) acquire(ctx context.Context) *protocol.Error {
	if err := ctx.Err(); err != nil {
		return contextError(err)
	}
	select {
	case r.active <- struct{}{}:
		return nil
	default:
		return problem("worker_busy", "One simulation or comparison is already running; retry after it finishes.")
	}
}

// execute runs one native job. keepValues asks the engine for every iteration's values
// (saveAllValues), which comparisons pair; a direct simulation runs its job unchanged.
func (r *Runner) execute(ctx context.Context, validated *validatedJob, keepValues bool) (*Result, *protocol.Error) {
	started := time.Now()
	native, limit := validated.native, int64(maxResultBytes)
	if keepValues {
		var err error
		if native, err = keepIterationValues(native); err != nil {
			return nil, problem("invalid_native_input", "Could not ask the engine for per-iteration values: "+err.Error())
		}
		limit = maxPairedResultBytes
	}
	runCtx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()
	base := filepath.Join(r.artifactRoot(), "runs")
	if err := os.MkdirAll(base, 0700); err != nil {
		return nil, problem("worker_io_error", err.Error())
	}
	directory, err := os.MkdirTemp(base, "run-")
	if err != nil {
		return nil, problem("worker_io_error", err.Error())
	}
	artifacts := Artifacts{Job: filepath.Join(directory, "job.json"), Input: filepath.Join(directory, "request.json"),
		Result: filepath.Join(directory, "result.json"), Log: filepath.Join(directory, "engine.log")}
	if err := writeJSONFile(artifacts.Job, &validated.job); err != nil {
		return nil, problem("worker_io_error", err.Error())
	}
	if err := os.WriteFile(artifacts.Input, native, 0600); err != nil {
		return nil, problem("worker_io_error", err.Error())
	}
	log, err := os.OpenFile(artifacts.Log, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return nil, problem("worker_io_error", err.Error())
	}
	boundedLog := &limitedLog{writer: log, remaining: maxLogBytes}
	command := exec.CommandContext(runCtx, r.manifest.BinaryPath, "sim", "--infile", artifacts.Input, "--outfile", artifacts.Result)
	command.Dir = directory
	command.Env = r.environment()
	command.WaitDelay = 2 * time.Second
	command.Stdout, command.Stderr = boundedLog, boundedLog
	err = command.Run()
	closeError := log.Close()
	if runCtx.Err() != nil {
		return nil, contextError(runCtx.Err())
	}
	if err != nil {
		return nil, problem("engine_process_failed", "Engine process failed; see "+artifacts.Log+": "+shortMessage(err.Error()))
	}
	if closeError != nil {
		return nil, problem("worker_io_error", closeError.Error())
	}
	file, err := os.Open(artifacts.Result)
	if err != nil {
		return nil, problem("engine_result_invalid", "Engine did not write a result; see "+artifacts.Log)
	}
	data, readError := io.ReadAll(io.LimitReader(file, limit+1))
	file.Close()
	if readError != nil || int64(len(data)) > limit {
		return nil, problem("engine_result_invalid", fmt.Sprintf("Engine result is unreadable or exceeds %d MiB.", limit>>20))
	}
	result, err := readResult(data, validated)
	if err != nil {
		return nil, problem("engine_result_invalid", shortMessage(err.Error())+" See "+artifacts.Log)
	}
	result.Abilities = abilitiesFrom(data, validated.iterations, r.abilityName)
	digest := sha256.Sum256(native) // what the engine actually ran
	result.RunID, result.EngineSHA256 = filepath.Base(directory), r.manifest.BinarySHA256
	result.InputSHA256, result.ElapsedMS, result.Artifacts = hex.EncodeToString(digest[:]), time.Since(started).Milliseconds(), artifacts
	if err := writeJSONFile(filepath.Join(directory, "summary.json"), result); err != nil {
		return nil, problem("worker_io_error", err.Error())
	}
	return result, nil
}

// keepIterationValues returns the native input with simOptions.saveAllValues set, so
// the engine reports one value per iteration. Validation refuses the flag in submitted
// jobs; only the worker sets it, for the comparisons it pairs.
func keepIterationValues(native []byte) ([]byte, error) {
	decoder := json.NewDecoder(bytes.NewReader(native))
	decoder.UseNumber()
	var input map[string]any
	if err := decoder.Decode(&input); err != nil {
		return nil, err
	}
	options, ok := input["simOptions"].(map[string]any)
	if !ok {
		return nil, fmt.Errorf("the input has no simOptions")
	}
	options["saveAllValues"] = true
	return json.Marshal(input)
}

func workerEnvironment() []string { return environmentWithThreads(DefaultThreads) }

func (r *Runner) environment() []string {
	if r.threads < 1 {
		return workerEnvironment()
	}
	return environmentWithThreads(r.threads)
}

func environmentWithThreads(threads int) []string {
	env := make([]string, 0, len(os.Environ())+1)
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		if !strings.EqualFold(key, "GOMAXPROCS") {
			env = append(env, entry)
		}
	}
	return append(env, "GOMAXPROCS="+strconv.Itoa(threads))
}

// bulkEnvironmentWithThreads configures GOMAXPROCS and raises GOGC (when not already set by
// the user) to reduce garbage-collection pauses during multi-million-fight Gear Optimizer runs.
func bulkEnvironmentWithThreads(threads int) []string {
	env := make([]string, 0, len(os.Environ())+2)
	hasGOGC := false
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		if strings.EqualFold(key, "GOMAXPROCS") {
			continue
		}
		if strings.EqualFold(key, "GOGC") {
			hasGOGC = true
		}
		env = append(env, entry)
	}
	env = append(env, "GOMAXPROCS="+strconv.Itoa(threads))
	if !hasGOGC {
		env = append(env, "GOGC=400")
	}
	return env
}

func contextError(err error) *protocol.Error {
	if err == context.DeadlineExceeded {
		return problem("simulation_timeout", "Simulation exceeded its time budget.")
	}
	return problem("simulation_canceled", "Simulation was canceled.")
}

func writeJSONFile(path string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0600)
}

type limitedLog struct {
	writer    io.Writer
	remaining int
	truncated bool
}

func (w *limitedLog) Write(data []byte) (int, error) {
	original := len(data)
	if len(data) > w.remaining {
		data = data[:w.remaining]
	}
	if len(data) > 0 {
		n, err := w.writer.Write(data)
		w.remaining -= n
		if err != nil {
			return n, err
		}
	}
	if original > len(data) && !w.truncated {
		w.truncated = true
		if _, err := fmt.Fprintln(w.writer, "\n[engine log truncated]"); err != nil {
			return 0, err
		}
	}
	return original, nil
}
