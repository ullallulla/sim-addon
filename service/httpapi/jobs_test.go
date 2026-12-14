package httpapi_test

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"needsim/protocol"
	"needsim/service/httpapi"
	"needsim/worker"
	"needsim/worker/fixtures"
)

type dashboardSimulator struct {
	started chan struct{}
	stopped chan struct{}
	release chan struct{}
	calls   atomic.Int32
	failure *protocol.Error
	result  *worker.ComparisonResult
	// placements is returned for version 2 comparisons (imports).
	placements *worker.PlacementResult
	// prepareFailure makes ComparisonFromExport refuse input; prepared counts calls.
	prepareFailure *protocol.Error
	prepared       atomic.Int32
	// revision overrides the reported engine revision; settings records the last import settings.
	revision string
	settings atomic.Pointer[worker.ExportSettings]
	// active and maxActive observe how many comparisons ran at once; order records
	// the request IDs in the order they started; failFor fails one request by ID.
	active, maxActive atomic.Int32
	mu                sync.Mutex
	order             []string
	failFor           string
}

func (s *dashboardSimulator) enter(requestID string) {
	now := s.active.Add(1)
	for {
		seen := s.maxActive.Load()
		if now <= seen || s.maxActive.CompareAndSwap(seen, now) {
			break
		}
	}
	s.mu.Lock()
	s.order = append(s.order, requestID)
	s.mu.Unlock()
}

func (s *dashboardSimulator) started_order() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.order...)
}

func newDashboardSimulator() *dashboardSimulator {
	return &dashboardSimulator{started: make(chan struct{}, 4), stopped: make(chan struct{}, 4), release: make(chan struct{}),
		result: &worker.ComparisonResult{Status: "complete", Baseline: &worker.Result{Status: "complete", DPS: 300}, Candidate: &worker.Result{Status: "complete", DPS: 310}},
		placements: &worker.PlacementResult{Status: "complete", Baseline: &worker.Result{Status: "complete", DPS: 300},
			Variants: []worker.PlacementVariant{{Placement: "chest", Result: &worker.Result{Status: "complete", DPS: 310}}}}}
}

func (s *dashboardSimulator) Info() worker.Info {
	if s.revision != "" {
		return worker.Info{EngineRevision: s.revision, EngineSHA256: "test-sha"}
	}
	return worker.Info{EngineRevision: "test", EngineSHA256: "test-sha"}
}
func (s *dashboardSimulator) ComparisonFromExport(request *protocol.Request, settings worker.ExportSettings) (*worker.PlacementComparison, *protocol.Error) {
	s.prepared.Add(1)
	s.settings.Store(&settings)
	if s.prepareFailure != nil {
		return nil, s.prepareFailure
	}
	return &worker.PlacementComparison{ComparisonVersion: 2, RequestID: request.RequestID}, nil
}
func (s *dashboardSimulator) ComparePlacements(ctx context.Context, request *worker.PlacementComparison) (*worker.PlacementResult, *protocol.Error) {
	s.calls.Add(1)
	s.enter(request.RequestID)
	defer s.active.Add(-1)
	s.started <- struct{}{}
	defer func() { s.stopped <- struct{}{} }()
	select {
	case <-ctx.Done():
		return nil, &protocol.Error{Code: "simulation_canceled", Message: "Service stopped."}
	case <-s.release:
		if s.failFor != "" && request.RequestID == s.failFor {
			return nil, &protocol.Error{Code: "engine_process_failed", Message: "Engine crashed."}
		}
		return s.placements, s.failure
	}
}
func (s *dashboardSimulator) Run(context.Context, *worker.Job) (*worker.Result, *protocol.Error) {
	panic("dashboard must use Compare")
}
func (s *dashboardSimulator) Compare(ctx context.Context, _ *worker.Comparison) (*worker.ComparisonResult, *protocol.Error) {
	s.calls.Add(1)
	s.started <- struct{}{}
	defer func() { s.stopped <- struct{}{} }()
	select {
	case <-ctx.Done():
		return nil, &protocol.Error{Code: "simulation_canceled", Message: "Service stopped."}
	case <-s.release:
		return s.result, s.failure
	}
}

func dashboardServer(t *testing.T, simulator *dashboardSimulator) *httptest.Server {
	return dashboardServerWith(t, simulator, httpapi.Options{})
}

func dashboardServerWith(t *testing.T, simulator *dashboardSimulator, options httpapi.Options) *httptest.Server {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	options.Worker, options.Context = simulator, ctx
	server := httptest.NewServer(httpapi.NewHandler("test", options))
	t.Cleanup(func() { cancel(); server.Close() })
	return server
}

func submitDashboardJob(t *testing.T, address string) httpapi.ComparisonJob {
	t.Helper()
	response, err := http.Post(address+"/api/v1/comparison-jobs", "application/json", strings.NewReader(fixtures.WarriorChest()))
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusAccepted {
		data, _ := io.ReadAll(response.Body)
		t.Fatalf("submit: %d %s", response.StatusCode, data)
	}
	var job httpapi.ComparisonJob
	if err := json.NewDecoder(response.Body).Decode(&job); err != nil {
		t.Fatal(err)
	}
	if job.State != "queued" || job.ID == "" || job.Sequence != 1 || response.Header.Get("Location") != "/api/v1/comparison-jobs/"+job.ID+"/events" {
		t.Fatalf("invalid accepted job: %+v", job)
	}
	return job
}

func jobStream(t *testing.T, address, id, after string) (*http.Response, *bufio.Scanner) {
	t.Helper()
	request, _ := http.NewRequest("GET", address+"/api/v1/comparison-jobs/"+id+"/events", nil)
	if after != "" {
		request.Header.Set("Last-Event-ID", after)
	}
	response, err := (&http.Client{Timeout: 5 * time.Second}).Do(request)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { response.Body.Close() })
	return response, bufio.NewScanner(response.Body)
}

func nextJob(t *testing.T, scanner *bufio.Scanner) httpapi.ComparisonJob {
	t.Helper()
	for scanner.Scan() {
		if data, ok := strings.CutPrefix(scanner.Text(), "data: "); ok {
			var job httpapi.ComparisonJob
			if err := json.Unmarshal([]byte(data), &job); err != nil {
				t.Fatal(err)
			}
			return job
		}
	}
	t.Fatalf("missing job event: %v", scanner.Err())
	return httpapi.ComparisonJob{}
}

func waitSignal(t *testing.T, signal <-chan struct{}) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(3 * time.Second):
		t.Fatal("worker did not change state")
	}
}

func TestDashboardJobLifecycleAndReplay(t *testing.T) {
	simulator := newDashboardSimulator()
	server := dashboardServer(t, simulator)
	job := submitDashboardJob(t, server.URL)
	waitSignal(t, simulator.started)
	response, stream := jobStream(t, server.URL, job.ID, "")
	if response.StatusCode != 200 || response.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("invalid progress stream: %d %v", response.StatusCode, response.Header)
	}
	queued := nextJob(t, stream)
	running := nextJob(t, stream)
	if queued.State != "queued" || running.State != "running" || running.Sequence != 2 || queued.StartedAt != nil || running.StartedAt == nil {
		t.Fatalf("invalid state sequence: %+v %+v", queued, running)
	}
	// Reconnecting after the queued event replays running, even before completion.
	reconnected, replay := jobStream(t, server.URL, job.ID, "1")
	if nextJob(t, replay).State != "running" {
		t.Fatal("missing running replay")
	}
	reconnected.Body.Close()
	close(simulator.release)
	complete := nextJob(t, stream)
	if complete.State != "complete" || complete.Sequence != 3 || complete.Result == nil || complete.Error != nil ||
		complete.CompletedAt == nil || !complete.StartedAt.Equal(*running.StartedAt) || complete.CompletedAt.Before(*complete.StartedAt) {
		t.Fatalf("invalid completed job: %+v", complete)
	}
	for stream.Scan() {
		if strings.HasPrefix(stream.Text(), "data:") {
			t.Fatal("unexpected extra terminal event")
		}
	}
	if stream.Err() != nil {
		t.Fatal(stream.Err())
	}
	_, replay = jobStream(t, server.URL, job.ID, "2")
	if nextJob(t, replay).State != "complete" {
		t.Fatal("terminal result not replayed")
	}
	latest, err := http.Get(server.URL + "/api/v1/comparison-jobs/latest")
	if err != nil {
		t.Fatal(err)
	}
	defer latest.Body.Close()
	var snapshot struct{ Job httpapi.ComparisonJob }
	if err := json.NewDecoder(latest.Body).Decode(&snapshot); err != nil || snapshot.Job.State != "complete" || snapshot.Job.ID != job.ID {
		t.Fatalf("latest job not retained: %+v %v", snapshot, err)
	}
	newJob := submitDashboardJob(t, server.URL)
	if newJob.ID == job.ID {
		t.Fatal("new comparison reused the job id")
	}
	_, replay = jobStream(t, server.URL, newJob.ID, "")
	for i := 0; i < 3; i++ {
		nextJob(t, replay)
	}
	// Finished jobs stay in history: an older job's stream replays its final event and closes.
	old, oldStream := jobStream(t, server.URL, job.ID, "2") // after "running": only the final event remains
	if old.StatusCode != 200 || nextJob(t, oldStream).State != "complete" {
		t.Fatalf("an older finished job must be replayable from history: %d", old.StatusCode)
	}
	if missing, _ := jobStream(t, server.URL, "no-such-job", ""); missing.StatusCode != 404 {
		t.Fatal("an unknown job must be 404")
	}
}

func TestDashboardFailureNeverPublishesPartialResults(t *testing.T) {
	for _, code := range []string{"engine_process_failed", "simulation_timeout", "worker_busy", "nil_result", "partial_result"} {
		t.Run(code, func(t *testing.T) {
			simulator := newDashboardSimulator()
			switch code {
			case "nil_result":
				simulator.result = nil
			case "partial_result":
				simulator.result.Candidate.Status = "failed"
			default:
				simulator.failure = &protocol.Error{Code: code, Message: "Real worker failure."}
			}
			close(simulator.release)
			server := dashboardServer(t, simulator)
			job := submitDashboardJob(t, server.URL)
			_, stream := jobStream(t, server.URL, job.ID, "")
			nextJob(t, stream)
			nextJob(t, stream)
			failed := nextJob(t, stream)
			if failed.State != "failed" || failed.Result != nil || failed.Error == nil || failed.CompletedAt == nil {
				t.Fatalf("failure became success: %+v", failed)
			}
			if code == "nil_result" || code == "partial_result" {
				code = "comparison_result_invalid"
			}
			if failed.Error.Code != code {
				t.Fatalf("lost worker error: %+v", failed.Error)
			}
		})
	}
}

func TestDashboardEventCursorValidation(t *testing.T) {
	simulator := newDashboardSimulator()
	server := dashboardServer(t, simulator)
	job := submitDashboardJob(t, server.URL)
	for _, cursor := range []string{"-1", "4", "not-a-number"} {
		response, _ := jobStream(t, server.URL, job.ID, cursor)
		if response.StatusCode != 400 {
			t.Fatalf("invalid event cursor %q accepted: %d", cursor, response.StatusCode)
		}
	}
	// A cursor ahead of the currently published state must not index past the
	// bounded replay list or cause the stream handler to panic.
	response, scanner := jobStream(t, server.URL, job.ID, "3")
	if response.StatusCode != 200 {
		t.Fatalf("valid future cursor rejected: %d", response.StatusCode)
	}
	close(simulator.release)
	for scanner.Scan() {
		if strings.HasPrefix(scanner.Text(), "data:") {
			t.Fatal("replayed an event already acknowledged by the cursor")
		}
	}
	if scanner.Err() != nil {
		t.Fatal(scanner.Err())
	}
}

func TestDashboardDisconnectDoesNotCancelAndShutdownDoes(t *testing.T) {
	simulator := newDashboardSimulator()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	server := httptest.NewServer(httpapi.NewHandler("test", httpapi.Options{Worker: simulator, Context: ctx}))
	defer server.Close()
	job := submitDashboardJob(t, server.URL)
	waitSignal(t, simulator.started)
	connection, stream := jobStream(t, server.URL, job.ID, "")
	nextJob(t, stream)
	connection.Body.Close()
	select {
	case <-simulator.stopped:
		t.Fatal("closing progress canceled the accepted comparison")
	default:
	}
	cancel()
	_, stream = jobStream(t, server.URL, job.ID, "2")
	failed := nextJob(t, stream)
	if failed.State != "failed" || failed.Error == nil || failed.Error.Code != "simulation_canceled" {
		t.Fatalf("shutdown not propagated: %+v", failed)
	}
}

func TestDashboardHTTPBoundaries(t *testing.T) {
	for _, tt := range []struct {
		name, method, path, body, media, origin, site, host string
		status                                              int
	}{
		{name: "page", method: "GET", path: "/", status: 200},
		{name: "head", method: "HEAD", path: "/", status: 200},
		{name: "script", method: "GET", path: "/dashboard.js", status: 200},
		{name: "styles", method: "GET", path: "/dashboard.css", status: 200},
		{name: "fixture", method: "GET", path: "/api/v1/fixtures/warrior-chest", status: 200},
		{name: "no latest job", method: "GET", path: "/api/v1/comparison-jobs/latest", status: 200},
		{name: "missing job", method: "GET", path: "/api/v1/comparison-jobs/missing/events", status: 404},
		{name: "history", method: "GET", path: "/api/v1/comparison-jobs", status: 200},
		{name: "wrong method", method: "PUT", path: "/api/v1/comparison-jobs", status: 405},
		{name: "job mutation", method: "POST", path: "/api/v1/comparison-jobs/someone", status: 405},
		{name: "latest mutation", method: "POST", path: "/api/v1/comparison-jobs/latest", status: 405},
		{name: "stream mutation", method: "POST", path: "/api/v1/comparison-jobs/missing/events", status: 405},
		{name: "preflight", method: "OPTIONS", path: "/api/v1/comparison-jobs", origin: "https://evil.example", status: 403},
		{name: "external origin", origin: "https://evil.example", status: 403},
		{name: "different local port", origin: "http://127.0.0.1:9999", status: 403},
		{name: "null origin", origin: "null", status: 403},
		{name: "origin with path", origin: "http://127.0.0.1:7331/path", status: 403},
		{name: "origin with user", origin: "http://user@127.0.0.1:7331", status: 403},
		{name: "dns rebinding host", host: "evil.example:7331", status: 403},
		{name: "cross-site without origin", site: "cross-site", status: 403},
		{name: "different same-site port without origin", site: "same-site", status: 403},
		{name: "form submission", media: "application/x-www-form-urlencoded", status: 415},
		{name: "malformed", body: "{", status: 400},
		{name: "too large", body: strings.Repeat(" ", protocol.MaxRequestBytes+1), status: 413},
		{name: "invalid candidate", body: strings.Replace(fixtures.WarriorChest(), `"slot": "chest"`, `"slot": "head"`, 1), status: 422},
	} {
		t.Run(tt.name, func(t *testing.T) {
			simulator := newDashboardSimulator()
			handler := httpapi.NewHandler("test", httpapi.Options{Worker: simulator})
			if tt.method == "" {
				tt.method = "POST"
			}
			if tt.path == "" {
				tt.path = "/api/v1/comparison-jobs"
			}
			if tt.body == "" {
				tt.body = fixtures.WarriorChest()
			}
			if tt.media == "" {
				tt.media = "application/json"
			}
			request := httptest.NewRequest(tt.method, "http://127.0.0.1:7331"+tt.path, strings.NewReader(tt.body))
			request.Header.Set("Content-Type", tt.media)
			request.Header.Set("Origin", tt.origin)
			request.Header.Set("Sec-Fetch-Site", tt.site)
			if tt.host != "" {
				request.Host = tt.host
			}
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			if response.Code != tt.status || simulator.calls.Load() != 0 {
				t.Fatalf("status %d calls %d: %s", response.Code, simulator.calls.Load(), response.Body)
			}
			if response.Header().Get("Access-Control-Allow-Origin") != "" || response.Header().Get("Content-Security-Policy") == "" {
				t.Fatal("dashboard origin protection missing")
			}
			if tt.name == "page" && (!strings.Contains(response.Body.String(), "Import fixture") || !strings.Contains(response.Header().Get("Content-Type"), "text/html")) {
				t.Fatal("dashboard HTML missing")
			}
			if tt.name == "fixture" {
				if _, err := worker.ReadComparison(response.Body); err != nil {
					t.Fatal("embedded fixture is not a valid native comparison:", err)
				}
			}
		})
	}
	handler := httpapi.NewHandler("test", httpapi.Options{})
	request := httptest.NewRequest("POST", "http://127.0.0.1:7331/api/v1/comparison-jobs", strings.NewReader(fixtures.WarriorChest()))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != 503 {
		t.Fatal("missing worker accepted a fake job")
	}
}

func TestDashboardServerShutdown(t *testing.T) {
	simulator := newDashboardSimulator()
	server := httpapi.NewServer("127.0.0.1:0", "test", httpapi.Options{Worker: simulator})
	listener, err := net.Listen("tcp", server.Addr)
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	go server.Serve(listener)
	submitDashboardJob(t, "http://"+listener.Addr().String())
	waitSignal(t, simulator.started)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := server.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	waitSignal(t, simulator.stopped)
}

// A direct comparison holds the shared worker gate, so a dashboard submit waits in
// the queue until it finishes instead of being accepted and then failing.
func TestDashboardSubmitWaitsWhileDirectComparisonRuns(t *testing.T) {
	simulator := newDashboardSimulator()
	server := dashboardServer(t, simulator)
	done := make(chan int, 1)
	go func() {
		response, err := http.Post(server.URL+"/api/v1/compare", "application/json", strings.NewReader(fixtures.WarriorChest()))
		if err != nil {
			done <- -1
			return
		}
		response.Body.Close()
		done <- response.StatusCode
	}()
	waitSignal(t, simulator.started)
	queued := submitDashboardJob(t, server.URL)
	time.Sleep(400 * time.Millisecond) // longer than the dispatcher's retry interval
	if got := latestJob(t, server.URL); got == nil || got.ID != queued.ID || got.State != "queued" || simulator.calls.Load() != 1 {
		t.Fatalf("a job must wait while a direct comparison holds the worker: %+v (calls %d)", got, simulator.calls.Load())
	}
	close(simulator.release)
	if status := <-done; status != http.StatusOK {
		t.Fatalf("direct comparison finished with %d", status)
	}
	if finished := waitTerminal(t, server.URL); finished.ID != queued.ID || finished.State != "complete" {
		t.Fatalf("the waiting job must run once the worker is free: %+v", finished)
	}
}

func (s *dashboardSimulator) ConsumableChoices() ([]worker.ConsumableSlot, []worker.ConsumableOption, *protocol.Error) {
	return []worker.ConsumableSlot{{Field: "flaskId", Label: "Flask"}}, []worker.ConsumableOption{{ID: 13512, Name: "Flask of Supreme Power", Slots: []string{"flaskId"}}}, nil
}

func (s *dashboardSimulator) SearchItems(worker.ItemSearchFilter) ([]worker.CatalogItemView, *protocol.Error) {
	return []worker.CatalogItemView{}, nil
}

func (s *dashboardSimulator) ItemEnchants(string, int) ([]worker.CatalogEnchantView, *protocol.Error) {
	return []worker.CatalogEnchantView{}, nil
}

func (s *dashboardSimulator) ItemTooltip(itemID, _, _ int) (*worker.ItemTooltip, *protocol.Error) {
	return &worker.ItemTooltip{
		ItemID: itemID, Name: "Stub Item", Quality: "rare", Source: "catalog",
		Rows: []worker.TooltipRow{{Left: []worker.TooltipSpan{{Text: "Stub Item", Class: "q3 bold"}}}},
	}, nil
}

func (s *dashboardSimulator) InspectExport(*protocol.Request) (*worker.ExportInspection, *protocol.Error) {
	return &worker.ExportInspection{}, nil
}

func (s *dashboardSimulator) EstimateBulk(context.Context, *worker.BulkRequest) (*worker.BulkEstimate, *protocol.Error) {
	return &worker.BulkEstimate{Combinations: 2, MaxCombinations: worker.DefaultBulkMaxCombinations}, nil
}

func (s *dashboardSimulator) ValidateBulk(context.Context, *worker.BulkRequest) (*worker.BulkEstimate, *protocol.Error) {
	return &worker.BulkEstimate{Combinations: 2, MaxCombinations: worker.DefaultBulkMaxCombinations}, nil
}

func (s *dashboardSimulator) RunBulk(context.Context, *worker.BulkRequest, func(worker.BulkProgress)) (*worker.BulkResult, *protocol.Error) {
	return &worker.BulkResult{Status: "complete", TopResults: []worker.BulkRankedLoadout{{Rank: 1, DPS: 500}}}, nil
}

func (s *dashboardSimulator) BaselineFromExport(request *protocol.Request, _ worker.ExportSettings) (*worker.BaselineJob, *protocol.Error) {
	if s.prepareFailure != nil {
		return nil, s.prepareFailure
	}
	return &worker.BaselineJob{
		Job:         &worker.Job{WorkerVersion: worker.Version, RequestID: request.RequestID, CharacterLevel: 60},
		Assumptions: []string{"Test baseline assumption."},
	}, nil
}

func (s *dashboardSimulator) BuildCharacterExport(req *worker.CharacterBuildRequest) (*worker.CharacterBuildResponse, *protocol.Error) {
	return worker.BuildCharacterExportOffline(req)
}
