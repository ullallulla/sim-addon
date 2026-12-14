package httpapi

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"mime"
	"net/http"
	"strconv"
	"sync"
	"time"

	"needsim/protocol"
	"needsim/service/store"
	"needsim/worker"
)

// ComparisonJob is an in-memory dashboard job. Only the latest job is retained;
// the worker keeps the real inputs and results in its artifact directories.
type ComparisonJob struct {
	ID          string                   `json:"id"`
	Kind        string                   `json:"kind,omitempty"`
	RequestID   string                   `json:"request_id"`
	State       string                   `json:"state"`
	Sequence    int                      `json:"sequence"`
	QueuedAt    time.Time                `json:"queued_at"`
	StartedAt   *time.Time               `json:"started_at,omitempty"`
	CompletedAt *time.Time               `json:"completed_at,omitempty"`
	Result      *worker.ComparisonResult `json:"result,omitempty"`
	// Placements holds a version 2 result. A job carries exactly one of Result
	// (comparison version 1), Placements (version 2), Bulk (Gear Optimizer), or Baseline (single character sim).
	Placements *worker.PlacementResult `json:"placements,omitempty"`
	Bulk       *worker.BulkResult      `json:"bulk,omitempty"`
	Baseline   *worker.BaselineResult  `json:"baseline,omitempty"`
	Progress   *worker.BulkProgress    `json:"progress,omitempty"`
	Error      *protocol.Error         `json:"error,omitempty"`
	// Import identifies the export, settings and engine behind a job created by
	// POST /api/v1/imports. The export itself is not repeated in every event.
	Import *ImportInfo `json:"import,omitempty"`
	// BulkMeta identifies the character, settings and combination count behind a Gear Optimizer job.
	BulkMeta *BulkJobMeta `json:"bulk_meta,omitempty"`
}

func (j ComparisonJob) terminal() bool { return j.State == "complete" || j.State == "failed" }

type jobRecord struct {
	events  []ComparisonJob // At most queued, running, and one terminal event.
	changed chan struct{}
	// progress holds the latest ephemeral bulk progress tick (not persisted to SQLite).
	progress    *worker.BulkProgress
	progressSeq int
	// cancel stops the running job's native processes; canceled records that a
	// person asked for it, so the job ends as canceled whatever the worker reports.
	cancel   context.CancelFunc
	canceled bool
}

// pendingJob is a job waiting for its turn.
type pendingJob struct {
	record *jobRecord
	work   jobWork
}

// DefaultQueueSize is how many comparisons may wait behind the running one.
const DefaultQueueSize = 8

// finishedKept bounds the finished jobs whose full event list stays in memory;
// older ones are replayed from the store.
const finishedKept = 16

type comparisonJobs struct {
	mu      sync.Mutex
	ctx     context.Context
	options Options
	gate    workGate
	// store is the record of every job and import identity; the live records
	// only stream progress and hold the means to cancel.
	store   *store.Store
	running *sync.WaitGroup

	queueSize int
	queue     []pendingJob // FIFO: the next job to run is first
	active    string       // ID of the running job, or ""
	live      map[string]*jobRecord
	finished  []string // IDs of finished records still in live, oldest first
	wake      chan struct{}
}

// RetainedJobs matches the worker's retained comparison folders, so a stored
// result rarely points at artifacts that have already been pruned.
const RetainedJobs = worker.RetainedComparisons

func (jobs *comparisonJobs) register(mux *http.ServeMux) {
	mux.HandleFunc("/api/v1/comparison-jobs", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			jobs.history(w, r)
			return
		}
		jobs.submit(w, r)
	})
	mux.HandleFunc("/api/v1/comparison-jobs/{id}", jobs.getJob)
	mux.HandleFunc("/api/v1/comparison-jobs/latest", jobs.getLatest)
	mux.HandleFunc("/api/v1/comparison-jobs/{id}/events", jobs.events)
	mux.HandleFunc("/api/v1/comparison-jobs/{id}/cancel", jobs.cancel)
	mux.HandleFunc("/api/v1/comparison-jobs/{id}/export", jobs.getExport)
	mux.HandleFunc("/api/v1/imports", jobs.importExport)
	mux.HandleFunc("/api/v1/simulate-export", jobs.simulateExport)
	mux.HandleFunc("/api/v1/bulk-jobs", jobs.submitBulk)
}

// enqueueLocked admits one job under the single-active-job rule. jobs.mu must be
// held. A refusal records nothing, so the caller can simply retry later.
// jobWork is the comparison a job runs: exactly one field is set.
type jobWork struct {
	compare    *worker.Comparison
	placements *worker.PlacementComparison
	bulk       *worker.BulkRequest
	baseline   *worker.BaselineJob
}

func (w jobWork) requestID() string {
	if w.baseline != nil && w.baseline.Job != nil {
		return w.baseline.Job.RequestID
	}
	if w.bulk != nil && w.bulk.Export != nil {
		return w.bulk.Export.RequestID
	}
	if w.placements != nil {
		return w.placements.RequestID
	}
	return w.compare.RequestID
}

// persistence says how a job is recorded: imports carry an identity, the export
// they came from and its fingerprint.
type persistence struct {
	key         *store.ImportKey
	fingerprint string
	export      []byte
}

func storedJob(job ComparisonJob) (store.Job, error) {
	data, err := json.Marshal(job)
	if err != nil {
		return store.Job{}, err
	}
	row := store.Job{ID: job.ID, RequestID: job.RequestID, State: job.State, QueuedAt: job.QueuedAt, JSON: data}
	if job.Error != nil {
		row.ErrorCode = job.Error.Code
	}
	return row, nil
}

// enqueueLocked admits one job under the single-active-job rule and records it,
// with its identity, before it starts, so a crash right after acceptance leaves
// something to recover. jobs.mu must be held. A refusal records nothing. If the
// identity already exists the stored import is returned and nothing runs.
func (jobs *comparisonJobs) enqueueLocked(work jobWork, info *ImportInfo, bulkMeta *BulkJobMeta, saved persistence) (ComparisonJob, *store.Existing, *protocol.Error) {
	if len(jobs.queue) >= jobs.queueSize {
		return ComparisonJob{}, nil, &protocol.Error{Code: "worker_busy", Message: fmt.Sprintf("%d comparisons are already waiting behind the running one; try again when one finishes.", len(jobs.queue))}
	}
	kind := ""
	switch {
	case work.bulk != nil:
		kind = "bulk"
	case work.baseline != nil:
		kind = "baseline"
	}
	job := ComparisonJob{ID: rand.Text(), Kind: kind, RequestID: work.requestID(), State: "queued", Sequence: 1, QueuedAt: time.Now().UTC(), Import: info, BulkMeta: bulkMeta}
	row, err := storedJob(job)
	var comparison []byte
	if err == nil {
		switch {
		case work.bulk != nil:
			comparison, err = json.Marshal(work.bulk)
		case work.baseline != nil:
			comparison, err = json.Marshal(work.baseline)
		case work.placements != nil:
			comparison, err = json.Marshal(work.placements)
		default:
			comparison, err = json.Marshal(work.compare)
		}
	}
	var existing *store.Existing
	if err == nil {
		existing, err = jobs.store.CreateJob(context.Background(), row, store.Inputs{Export: saved.export, Comparison: comparison}, saved.key, saved.fingerprint)
	}
	if err != nil {
		return ComparisonJob{}, nil, &protocol.Error{Code: "store_error", Message: "The comparison could not be recorded: " + err.Error()}
	}
	if existing != nil {
		return ComparisonJob{}, existing, nil
	}
	record := &jobRecord{events: []ComparisonJob{job}, changed: make(chan struct{})}
	jobs.live[job.ID] = record
	jobs.queue = append(jobs.queue, pendingJob{record: record, work: work})
	jobs.signal()
	return job, nil, nil
}

// signal wakes the dispatcher without ever blocking.
func (jobs *comparisonJobs) signal() {
	select {
	case jobs.wake <- struct{}{}:
	default:
	}
}

// dispatch starts the next waiting job whenever nothing is running and the
// worker is free. The worker gate is shared with the direct endpoints, which can
// hold it briefly, so a waiting job is also retried on a timer. On shutdown the
// jobs still waiting are recorded as canceled, which a re-import retries.
func (jobs *comparisonJobs) dispatch() {
	defer jobs.running.Done()
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-jobs.ctx.Done():
			jobs.mu.Lock()
			for _, waiting := range jobs.queue {
				jobs.finishWaitingLocked(waiting.record, "The service stopped before this comparison started. Import the same export again to retry it.")
			}
			jobs.queue = nil
			jobs.mu.Unlock()
			return
		case <-jobs.wake:
		case <-ticker.C:
		}
		jobs.mu.Lock()
		if jobs.active == "" && len(jobs.queue) > 0 && jobs.gate.tryAcquire() {
			next := jobs.queue[0]
			jobs.queue = jobs.queue[1:]
			jobs.active = next.record.events[0].ID
			// The response and progress connection may close without canceling a job.
			// Service shutdown, a cancel request and the worker deadline still stop it.
			deadline := worker.MaxTimeout
			if next.work.bulk != nil {
				deadline = worker.MaxBulkTimeout
			}
			ctx, cancel := context.WithTimeout(jobs.ctx, deadline)
			next.record.cancel = cancel
			jobs.running.Add(1)
			go jobs.run(ctx, next.record, next.work)
		}
		jobs.mu.Unlock()
	}
}

// finishWaitingLocked ends a job that never started. jobs.mu must be held.
func (jobs *comparisonJobs) finishWaitingLocked(record *jobRecord, message string) {
	job := record.events[len(record.events)-1]
	completed := time.Now().UTC()
	job.State, job.CompletedAt = "failed", &completed
	job.Error = &protocol.Error{Code: "simulation_canceled", Message: message}
	jobs.publish(record, job)
}

// cancel stops a queued or running job on request.
func (jobs *comparisonJobs) cancel(w http.ResponseWriter, r *http.Request) {
	if !jobMethod(w, r, http.MethodPost) {
		return
	}
	id := r.PathValue("id")
	jobs.mu.Lock()
	record := jobs.live[id]
	if record == nil {
		jobs.mu.Unlock()
		if stored, err := jobs.store.Get(r.Context(), id); err == nil && stored != nil {
			writeError(w, http.StatusConflict, "job_not_cancelable", "This comparison already finished.")
			return
		}
		writeError(w, http.StatusNotFound, "job_not_found", "This job is no longer retained.")
		return
	}
	current := record.events[len(record.events)-1]
	switch {
	case current.terminal():
		jobs.mu.Unlock()
		writeError(w, http.StatusConflict, "job_not_cancelable", "This comparison already finished.")
		return
	case record.cancel == nil: // still waiting: it never started, so there is nothing to stop
		for i, waiting := range jobs.queue {
			if waiting.record == record {
				jobs.queue = append(jobs.queue[:i], jobs.queue[i+1:]...)
				break
			}
		}
		jobs.finishWaitingLocked(record, "Canceled before it started.")
	default: // running: stop its native processes; run records the outcome
		record.canceled = true
		record.cancel()
	}
	current = record.events[len(record.events)-1]
	jobs.mu.Unlock()
	writeJSON(w, http.StatusAccepted, current)
}

// recoverInterrupted marks every job a previous process left queued or running
// as failed with the retryable code "interrupted". Nothing is rerun at startup:
// re-importing the same export starts a new attempt under the same identity.
func (jobs *comparisonJobs) recoverInterrupted() {
	stale, err := jobs.store.Unfinished(context.Background())
	if err != nil {
		return
	}
	for _, row := range stale {
		var job ComparisonJob
		if json.Unmarshal(row.JSON, &job) != nil {
			job = ComparisonJob{ID: row.ID, RequestID: row.RequestID, QueuedAt: row.QueuedAt}
		}
		completed := time.Now().UTC()
		job.State, job.Sequence, job.CompletedAt = "failed", 3, &completed
		job.Error = &protocol.Error{Code: "interrupted", Message: "The service stopped before this comparison finished. Import the same export again to retry it."}
		if updated, err := storedJob(job); err == nil {
			_ = jobs.store.UpdateJob(context.Background(), updated)
		}
	}
}

func (jobs *comparisonJobs) submit(w http.ResponseWriter, r *http.Request) {
	if !jobMethod(w, r, http.MethodPost) {
		return
	}
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, "unsupported_media_type", "Content-Type must be application/json.")
		return
	}
	if jobs.options.Worker == nil {
		unavailable(w, jobs.options.WorkerError)
		return
	}
	defer r.Body.Close()
	request, comparisonError := worker.ReadComparison(r.Body)
	if comparisonError != nil {
		writeWorkerError(w, comparisonError)
		return
	}
	if r.Context().Err() != nil || jobs.ctx.Err() != nil {
		writeError(w, http.StatusRequestTimeout, "simulation_canceled", "The request or service is shutting down.")
		return
	}
	jobs.mu.Lock()
	job, _, busy := jobs.enqueueLocked(jobWork{compare: request}, nil, nil, persistence{})
	jobs.mu.Unlock()
	if busy != nil {
		writeWorkerError(w, busy)
		return
	}
	w.Header().Set("Location", "/api/v1/comparison-jobs/"+job.ID+"/events")
	writeJSON(w, http.StatusAccepted, job)
}

func (jobs *comparisonJobs) run(ctx context.Context, record *jobRecord, work jobWork) {
	defer jobs.running.Done()
	defer record.cancel()
	jobs.mu.Lock()
	job := record.events[0]
	started := time.Now().UTC()
	job.State, job.StartedAt = "running", &started
	jobs.publish(record, job)
	jobs.mu.Unlock()
	var result *worker.ComparisonResult
	var placements *worker.PlacementResult
	var bulkResult *worker.BulkResult
	var baselineResult *worker.BaselineResult
	var failure *protocol.Error
	switch {
	case work.bulk != nil:
		bulkResult, failure = jobs.options.Worker.RunBulk(ctx, work.bulk, func(p worker.BulkProgress) {
			jobs.mu.Lock()
			cp := p
			record.progress = &cp
			record.progressSeq++
			close(record.changed)
			record.changed = make(chan struct{})
			jobs.mu.Unlock()
		})
	case work.baseline != nil:
		var single *worker.Result
		single, failure = jobs.options.Worker.Run(ctx, work.baseline.Job)
		if failure == nil && single != nil {
			baselineResult = &worker.BaselineResult{
				Result:      single,
				Assumptions: work.baseline.Assumptions,
				Tank:        work.baseline.Tank,
			}
		}
	case work.placements != nil:
		placements, failure = jobs.options.Worker.ComparePlacements(ctx, work.placements)
	default:
		result, failure = jobs.options.Worker.Compare(ctx, work.compare)
	}
	jobs.mu.Lock()
	byRequest := record.canceled
	jobs.mu.Unlock()
	if byRequest {
		failure = &protocol.Error{Code: "simulation_canceled", Message: "Canceled."}
	} else if failure == nil && ctx.Err() != nil {
		failure = &protocol.Error{Code: "simulation_canceled", Message: "The service stopped or the comparison exceeded its deadline."}
		if ctx.Err() == context.DeadlineExceeded {
			failure.Code = "simulation_timeout"
		}
	}
	if failure == nil && !completeResult(result, placements, bulkResult, baselineResult) {
		failure = &protocol.Error{Code: "comparison_result_invalid", Message: "The worker returned an incomplete comparison."}
	}
	jobs.mu.Lock()
	defer jobs.mu.Unlock()
	completed := time.Now().UTC()
	job.CompletedAt = &completed
	if failure != nil {
		job.State, job.Error = "failed", failure
	} else {
		job.State, job.Result, job.Placements, job.Bulk, job.Baseline = "complete", result, placements, bulkResult, baselineResult
	}
	// Release the worker under mu, in the same section that publishes the terminal
	// state, so the next job (or direct request) is never refused by a gate still
	// held for a job that already looks finished.
	jobs.gate.release()
	jobs.active = ""
	jobs.publish(record, job)
	jobs.signal()
}

// completeResult checks the one result a finished job must carry.
func completeResult(result *worker.ComparisonResult, placements *worker.PlacementResult, bulk *worker.BulkResult, baseline *worker.BaselineResult) bool {
	if baseline != nil {
		return baseline.Result != nil && baseline.Result.Status == "complete"
	}
	if bulk != nil {
		return bulk.Status == "complete" && len(bulk.TopResults) > 0
	}
	if placements != nil {
		if placements.Status != "complete" || placements.Baseline == nil || placements.Baseline.Status != "complete" || len(placements.Variants) == 0 {
			return false
		}
		for _, variant := range placements.Variants {
			if variant.Result == nil || variant.Result.Status != "complete" {
				return false
			}
		}
		return true
	}
	return result != nil && result.Status == "complete" && result.Baseline != nil && result.Candidate != nil &&
		result.Baseline.Status == "complete" && result.Candidate.Status == "complete"
}

// publish is called with jobs.mu held. Closing a notification never blocks on
// a slow browser; stream readers replay the bounded event list on reconnect.
func (jobs *comparisonJobs) publish(record *jobRecord, job ComparisonJob) {
	job.Sequence = len(record.events) + 1
	if row, err := storedJob(job); err == nil {
		_ = jobs.store.UpdateJob(context.Background(), row)
	}
	if job.terminal() {
		_, _ = jobs.store.Prune(context.Background(), RetainedJobs)
		jobs.finished = append(jobs.finished, job.ID)
		for len(jobs.finished) > finishedKept {
			delete(jobs.live, jobs.finished[0])
			jobs.finished = jobs.finished[1:]
		}
	}
	record.events = append(record.events, job)
	close(record.changed)
	record.changed = make(chan struct{})
}

func (jobs *comparisonJobs) getLatest(w http.ResponseWriter, r *http.Request) {
	if !jobMethod(w, r, http.MethodGet) {
		return
	}
	var job *ComparisonJob
	jobs.mu.Lock()
	row, err := jobs.store.Latest(r.Context())
	jobs.mu.Unlock()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "store_error", "The latest comparison could not be read: "+err.Error())
		return
	}
	if row != nil {
		var stored ComparisonJob
		if json.Unmarshal(row.JSON, &stored) == nil {
			job = &stored
		}
	}
	writeJSON(w, http.StatusOK, struct {
		Job *ComparisonJob `json:"job"`
	}{job})
}

func (jobs *comparisonJobs) events(w http.ResponseWriter, r *http.Request) {
	if !jobMethod(w, r, http.MethodGet) {
		return
	}
	jobs.mu.Lock()
	record := jobs.live[r.PathValue("id")]
	jobs.mu.Unlock()
	if record == nil {
		jobs.replayStored(w, r)
		return
	}
	after := 0
	if value := r.Header.Get("Last-Event-ID"); value != "" {
		var err error
		after, err = strconv.Atoi(value)
		if err != nil || after < 0 || after > 3 {
			writeError(w, http.StatusBadRequest, "invalid_event_id", "Last-Event-ID must be a job sequence between 0 and 3.")
			return
		}
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("X-Accel-Buffering", "no")
	controller := http.NewResponseController(w)
	heartbeat := time.NewTicker(10 * time.Second)
	defer heartbeat.Stop()
	sentProgress := 0
	for {
		jobs.mu.Lock()
		var pending []ComparisonJob
		for _, job := range record.events {
			if job.Sequence > after {
				pending = append(pending, job)
			}
		}
		var progressTick *worker.BulkProgress
		if record.progress != nil && record.progressSeq > sentProgress {
			cp := *record.progress
			progressTick = &cp
			sentProgress = record.progressSeq
		}
		changed := record.changed
		terminal := record.events[len(record.events)-1].terminal()
		jobs.mu.Unlock()
		_ = controller.SetWriteDeadline(time.Now().Add(5 * time.Second))
		for _, job := range pending {
			data, err := json.Marshal(job)
			if err != nil {
				return
			}
			if _, err := fmt.Fprintf(w, "id: %d\nevent: job\ndata: %s\n\n", job.Sequence, data); err != nil {
				return
			}
			after = job.Sequence
		}
		if progressTick != nil && !terminal {
			if data, err := json.Marshal(progressTick); err == nil {
				if _, err := fmt.Fprintf(w, "event: progress\ndata: %s\n\n", data); err != nil {
					return
				}
			}
		}
		if err := controller.Flush(); err != nil || terminal {
			return
		}
		select {
		case <-r.Context().Done():
			return
		case <-changed:
		case <-heartbeat.C:
			_ = controller.SetWriteDeadline(time.Now().Add(5 * time.Second))
			if _, err := fmt.Fprint(w, ": keepalive\n\n"); err != nil {
				return
			}
			if err := controller.Flush(); err != nil {
				return
			}
		}
	}
}

func jobMethod(w http.ResponseWriter, r *http.Request, method string) bool {
	if r.Method == method {
		return true
	}
	w.Header().Set("Allow", method)
	writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "Use "+method+" for this endpoint.")
	return false
}

// replayStored answers an event stream for a job this process is not running: a
// finished job from before a restart gets its final event and a closed stream.
func (jobs *comparisonJobs) replayStored(w http.ResponseWriter, r *http.Request) {
	row, err := jobs.store.Get(r.Context(), r.PathValue("id"))
	var job ComparisonJob
	if err != nil || row == nil || json.Unmarshal(row.JSON, &job) != nil || !job.terminal() {
		writeError(w, http.StatusNotFound, "job_not_found", "This job is no longer retained. Import a fixture to start a new comparison.")
		return
	}
	after := 0
	if value := r.Header.Get("Last-Event-ID"); value != "" {
		if after, err = strconv.Atoi(value); err != nil || after < 0 || after > 3 {
			writeError(w, http.StatusBadRequest, "invalid_event_id", "Last-Event-ID must be a job sequence between 0 and 3.")
			return
		}
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("X-Accel-Buffering", "no")
	if job.Sequence > after {
		data, err := json.Marshal(job)
		if err != nil {
			return
		}
		fmt.Fprintf(w, "id: %d\nevent: job\ndata: %s\n\n", job.Sequence, data)
	}
}

// HistoryEntry is one line of the job history: enough to recognise a comparison and
// its verdicts; the full job is fetched when it is opened.
type HistoryEntry struct {
	ID          string     `json:"id"`
	Kind        string     `json:"kind,omitempty"`
	RequestID   string     `json:"request_id"`
	State       string     `json:"state"`
	QueuedAt    time.Time  `json:"queued_at"`
	CompletedAt *time.Time `json:"completed_at,omitempty"`
	Candidate   string     `json:"candidate,omitempty"`
	// CandidateQuality is the candidate's item quality ("epic"), for its colour; empty for results saved before it.
	CandidateQuality string           `json:"candidate_quality,omitempty"`
	CandidateID      int              `json:"candidate_item_id,omitempty"`
	Rotation         string           `json:"rotation,omitempty"`
	Preset           string           `json:"preset,omitempty"`
	ErrorCode        string           `json:"error_code,omitempty"`
	Verdicts         []HistoryVerdict `json:"verdicts,omitempty"`
	BulkCombinations int              `json:"bulk_combinations,omitempty"`
	BulkBestDelta    *float64         `json:"bulk_best_delta,omitempty"`
	BulkBestOutcome  string           `json:"bulk_best_outcome,omitempty"`
	BaselineDPS      *float64         `json:"baseline_dps,omitempty"`
	// Loadable marks an imported comparison or bulk job, whose export and settings the dashboard can load to run it again.
	Loadable bool `json:"loadable,omitempty"`
	// Example marks a comparison of the dashboard's example export, not the friend's own character.
	Example bool `json:"example,omitempty"`
	// Options are the run options it used, so the History can describe its setup in the result's own words.
	Options *worker.RunOptions `json:"options,omitempty"`
}

type HistoryVerdict struct {
	Placement string  `json:"placement"`
	Outcome   string  `json:"outcome"`
	Absolute  float64 `json:"absolute"`
}

const maxHistory = 50

// history lists the newest jobs, newest first.
func (jobs *comparisonJobs) history(w http.ResponseWriter, r *http.Request) {
	limit := 20
	if value := r.URL.Query().Get("limit"); value != "" {
		parsed, err := strconv.Atoi(value)
		if err != nil || parsed < 1 || parsed > maxHistory {
			writeError(w, http.StatusBadRequest, "invalid_limit", fmt.Sprintf("limit must be between 1 and %d.", maxHistory))
			return
		}
		limit = parsed
	}
	rows, err := jobs.store.List(r.Context(), limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "store_error", "The history could not be read: "+err.Error())
		return
	}
	entries := make([]HistoryEntry, 0, len(rows))
	for _, row := range rows {
		var job ComparisonJob
		if json.Unmarshal(row.JSON, &job) != nil {
			continue
		}
		entry := HistoryEntry{ID: job.ID, Kind: job.Kind, RequestID: job.RequestID, State: job.State, QueuedAt: job.QueuedAt, CompletedAt: job.CompletedAt, ErrorCode: row.ErrorCode}
		if job.Import != nil {
			entry.CandidateID, entry.Rotation, entry.Preset = job.Import.CandidateItemID, job.Import.Rotation, job.Import.Preset
			entry.Loadable, entry.Example, entry.Options = true, job.Import.Example, job.Import.Options
		}
		if job.BulkMeta != nil {
			entry.Rotation, entry.Preset = job.BulkMeta.Rotation, job.BulkMeta.Preset
			entry.BulkCombinations = job.BulkMeta.Combinations
			entry.Loadable, entry.Example, entry.Options = true, job.BulkMeta.Example, job.BulkMeta.Options
		}
		if job.Baseline != nil && job.Baseline.Result != nil {
			dps := job.Baseline.Result.DPS
			entry.BaselineDPS = &dps
		}
		if job.Bulk != nil {
			entry.BulkCombinations = job.Bulk.Combinations
			if len(job.Bulk.TopResults) > 0 {
				best := job.Bulk.TopResults[0]
				delta := best.Difference.Absolute
				entry.BulkBestDelta = &delta
				entry.BulkBestOutcome = best.Difference.Outcome
			}
		}
		if job.Placements != nil {
			entry.Candidate, entry.CandidateQuality = job.Placements.Candidate.Name, job.Placements.Candidate.Quality
			if entry.CandidateID == 0 {
				entry.CandidateID = job.Placements.Candidate.ItemID
			}
			for _, variant := range job.Placements.Variants {
				entry.Verdicts = append(entry.Verdicts, HistoryVerdict{Placement: variant.Placement, Outcome: variant.Difference.Outcome, Absolute: variant.Difference.Absolute})
			}
		} else if job.Result != nil {
			if entry.Candidate == "" && job.Result.CandidateItem.Name != "" {
				entry.Candidate, entry.CandidateQuality = job.Result.CandidateItem.Name, job.Result.CandidateItem.Quality
			}
			if entry.CandidateID == 0 && job.Result.CandidateItem.ItemID > 0 {
				entry.CandidateID = job.Result.CandidateItem.ItemID
			}
		}
		entries = append(entries, entry)
	}
	writeJSON(w, http.StatusOK, struct {
		Jobs []HistoryEntry `json:"jobs"`
	}{entries})
}

// StoredExport is what the dashboard loads to run an earlier comparison again: the
// export as the service stored it (canonical JSON, which imports as the same export)
// and the settings that comparison ran with.
type StoredExport struct {
	Export      json.RawMessage    `json:"export"`
	Kind        string             `json:"kind,omitempty"`
	BulkRequest json.RawMessage    `json:"bulk_request,omitempty"`
	Rotation    string             `json:"rotation"`
	Preset      string             `json:"preset"`
	Options     *worker.RunOptions `json:"options,omitempty"`
	Candidate   string             `json:"candidate,omitempty"`
	QueuedAt    time.Time          `json:"queued_at"`
}

// getExport returns an imported comparison's or bulk job's export and settings. A fixture run has
// no export, and a pruned comparison is gone.
func (jobs *comparisonJobs) getExport(w http.ResponseWriter, r *http.Request) {
	if !jobMethod(w, r, http.MethodGet) {
		return
	}
	id := r.PathValue("id")
	row, err := jobs.store.Get(r.Context(), id)
	var job ComparisonJob
	if err != nil || row == nil || json.Unmarshal(row.JSON, &job) != nil {
		writeError(w, http.StatusNotFound, "job_not_found", "This comparison is no longer kept, so its export cannot be loaded.")
		return
	}
	inputs, err := jobs.store.Inputs(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "store_error", "The stored export could not be read: "+err.Error())
		return
	}
	if (job.Import == nil && job.BulkMeta == nil) || inputs == nil || len(inputs.Export) == 0 {
		writeError(w, http.StatusNotFound, "export_not_kept", "This comparison was not imported from an export, so there is nothing to load.")
		return
	}
	stored := StoredExport{Export: inputs.Export, Kind: job.Kind, QueuedAt: job.QueuedAt}
	if job.Import != nil {
		stored.Rotation, stored.Preset, stored.Options = job.Import.Rotation, job.Import.Preset, job.Import.Options
	} else if job.BulkMeta != nil {
		stored.Rotation, stored.Preset, stored.Options = job.BulkMeta.Rotation, job.BulkMeta.Preset, job.BulkMeta.Options
		if len(inputs.Comparison) > 0 {
			stored.BulkRequest = inputs.Comparison
		}
	}
	if job.Placements != nil {
		stored.Candidate = job.Placements.Candidate.Name
	}
	writeJSON(w, http.StatusOK, stored)
}

// getJob returns one stored job.
func (jobs *comparisonJobs) getJob(w http.ResponseWriter, r *http.Request) {
	if !jobMethod(w, r, http.MethodGet) {
		return
	}
	row, err := jobs.store.Get(r.Context(), r.PathValue("id"))
	var job ComparisonJob
	if err != nil || row == nil || json.Unmarshal(row.JSON, &job) != nil {
		writeError(w, http.StatusNotFound, "job_not_found", "This job is no longer retained.")
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Job ComparisonJob `json:"job"`
	}{job})
}
