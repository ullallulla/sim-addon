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
	"needsim/worker"
)

// ComparisonJob is an in-memory dashboard job. Only the latest job is retained;
// the worker keeps the real inputs and results in its artifact directories.
type ComparisonJob struct {
	ID          string                   `json:"id"`
	RequestID   string                   `json:"request_id"`
	State       string                   `json:"state"`
	Sequence    int                      `json:"sequence"`
	QueuedAt    time.Time                `json:"queued_at"`
	StartedAt   *time.Time               `json:"started_at,omitempty"`
	CompletedAt *time.Time               `json:"completed_at,omitempty"`
	Result      *worker.ComparisonResult `json:"result,omitempty"`
	// Placements holds a version 2 result. A job carries exactly one of Result
	// (comparison version 1) and Placements.
	Placements *worker.PlacementResult `json:"placements,omitempty"`
	Error      *protocol.Error         `json:"error,omitempty"`
	// Import identifies the export, settings and engine behind a job created by
	// POST /api/v1/imports. The export itself is not repeated in every event.
	Import *ImportInfo `json:"import,omitempty"`
}

func (j ComparisonJob) terminal() bool { return j.State == "complete" || j.State == "failed" }

type jobRecord struct {
	events  []ComparisonJob // At most queued, running, and one terminal event.
	changed chan struct{}
}

type comparisonJobs struct {
	mu      sync.Mutex
	latest  *jobRecord
	ctx     context.Context
	options Options
	gate    workGate
	// In-memory import identities (bounded); durable deduplication is chunk 14.
	imports     map[importKey]*importEntry
	importOrder []importKey
}

func (jobs *comparisonJobs) register(mux *http.ServeMux) {
	mux.HandleFunc("/api/v1/comparison-jobs", jobs.submit)
	mux.HandleFunc("/api/v1/comparison-jobs/latest", jobs.getLatest)
	mux.HandleFunc("/api/v1/comparison-jobs/{id}/events", jobs.events)
	mux.HandleFunc("/api/v1/imports", jobs.importExport)
}

// enqueueLocked admits one job under the single-active-job rule. jobs.mu must be
// held. A refusal records nothing, so the caller can simply retry later.
// jobWork is the comparison a job runs: exactly one field is set.
type jobWork struct {
	compare    *worker.Comparison
	placements *worker.PlacementComparison
}

func (w jobWork) requestID() string {
	if w.placements != nil {
		return w.placements.RequestID
	}
	return w.compare.RequestID
}

func (jobs *comparisonJobs) enqueueLocked(work jobWork, info *ImportInfo) (ComparisonJob, *protocol.Error) {
	if jobs.latest != nil && !jobs.latest.events[len(jobs.latest.events)-1].terminal() {
		return ComparisonJob{}, &protocol.Error{Code: "worker_busy", Message: "A dashboard comparison is already queued or running."}
	}
	if !jobs.gate.tryAcquire() {
		return ComparisonJob{}, errWorkerBusy
	}
	job := ComparisonJob{ID: rand.Text(), RequestID: work.requestID(), State: "queued", Sequence: 1, QueuedAt: time.Now().UTC(), Import: info}
	record := &jobRecord{events: []ComparisonJob{job}, changed: make(chan struct{})}
	jobs.latest = record
	// The response and progress connection may close without canceling a job.
	// Service shutdown and the worker deadline still cancel the native processes.
	go jobs.run(record, work)
	return job, nil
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
	job, busy := jobs.enqueueLocked(jobWork{compare: request}, nil)
	jobs.mu.Unlock()
	if busy != nil {
		writeWorkerError(w, busy)
		return
	}
	w.Header().Set("Location", "/api/v1/comparison-jobs/"+job.ID+"/events")
	writeJSON(w, http.StatusAccepted, job)
}

func (jobs *comparisonJobs) run(record *jobRecord, work jobWork) {
	jobs.mu.Lock()
	job := record.events[0]
	started := time.Now().UTC()
	job.State, job.StartedAt = "running", &started
	jobs.publish(record, job)
	jobs.mu.Unlock()
	ctx, cancel := context.WithTimeout(jobs.ctx, worker.MaxTimeout)
	defer cancel()
	var result *worker.ComparisonResult
	var placements *worker.PlacementResult
	var failure *protocol.Error
	if work.placements != nil {
		placements, failure = jobs.options.Worker.ComparePlacements(ctx, work.placements)
	} else {
		result, failure = jobs.options.Worker.Compare(ctx, work.compare)
	}
	if failure == nil && ctx.Err() != nil {
		failure = &protocol.Error{Code: "simulation_canceled", Message: "The service stopped or the comparison exceeded its deadline."}
		if ctx.Err() == context.DeadlineExceeded {
			failure.Code = "simulation_timeout"
		}
	}
	if failure == nil && !completeResult(result, placements) {
		failure = &protocol.Error{Code: "comparison_result_invalid", Message: "The worker returned an incomplete comparison."}
	}
	jobs.mu.Lock()
	defer jobs.mu.Unlock()
	completed := time.Now().UTC()
	job.CompletedAt = &completed
	if failure != nil {
		job.State, job.Error = "failed", failure
	} else {
		job.State, job.Result, job.Placements = "complete", result, placements
	}
	// Acquired by submit before the job was accepted. Release it under mu, in
	// the same section that publishes the terminal state, so a submit that sees
	// the terminal job can never be refused by a gate still held for it.
	jobs.gate.release()
	jobs.publish(record, job)
}

// completeResult checks the one result a finished job must carry.
func completeResult(result *worker.ComparisonResult, placements *worker.PlacementResult) bool {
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
	record.events = append(record.events, job)
	close(record.changed)
	record.changed = make(chan struct{})
}

func (jobs *comparisonJobs) getLatest(w http.ResponseWriter, r *http.Request) {
	if !jobMethod(w, r, http.MethodGet) {
		return
	}
	jobs.mu.Lock()
	var job *ComparisonJob
	if jobs.latest != nil {
		value := jobs.latest.events[len(jobs.latest.events)-1]
		job = &value
	}
	jobs.mu.Unlock()
	writeJSON(w, http.StatusOK, struct {
		Job *ComparisonJob `json:"job"`
	}{job})
}

func (jobs *comparisonJobs) events(w http.ResponseWriter, r *http.Request) {
	if !jobMethod(w, r, http.MethodGet) {
		return
	}
	jobs.mu.Lock()
	record := jobs.latest
	if record == nil || record.events[0].ID != r.PathValue("id") {
		jobs.mu.Unlock()
		writeError(w, http.StatusNotFound, "job_not_found", "This job is no longer retained. Import a fixture to start a new comparison.")
		return
	}
	jobs.mu.Unlock()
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
	for {
		jobs.mu.Lock()
		var pending []ComparisonJob
		for _, job := range record.events {
			if job.Sequence > after {
				pending = append(pending, job)
			}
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
