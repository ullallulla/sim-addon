package httpapi_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync"
	"testing"
	"time"

	"needsim/service/httpapi"
	"needsim/service/store"
)

func importID(t *testing.T, base, id string) importOutcome {
	t.Helper()
	return postImport(t, base, importQuery, exportBody(t, withRequestID(id)))
}

func cancelJob(t *testing.T, base, id string) (int, httpapi.ComparisonJob) {
	t.Helper()
	response, err := http.Post(base+"/api/v1/comparison-jobs/"+id+"/cancel", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var job httpapi.ComparisonJob
	_ = json.NewDecoder(response.Body).Decode(&job)
	return response.StatusCode, job
}

func jobByID(t *testing.T, base, id string) httpapi.ComparisonJob {
	t.Helper()
	response, stream := jobStream(t, base, id, "")
	if response.StatusCode != 200 {
		t.Fatalf("job %s: status %d", id, response.StatusCode)
	}
	var last httpapi.ComparisonJob
	for stream.Scan() {
		if data, ok := cutData(stream.Text()); ok {
			if err := json.Unmarshal([]byte(data), &last); err != nil {
				t.Fatal(err)
			}
			if last.State == "complete" || last.State == "failed" {
				return last
			}
		}
	}
	t.Fatalf("job %s never finished: %+v", id, last)
	return last
}

func cutData(line string) (string, bool) {
	const prefix = "data: "
	if len(line) > len(prefix) && line[:len(prefix)] == prefix {
		return line[len(prefix):], true
	}
	return "", false
}

// A burst of rolls waits in a bounded queue, runs one at a time in order, and the
// queue refuses what it cannot hold instead of growing without limit.
func TestBurstIsBoundedSerializedAndFirstInFirstOut(t *testing.T) {
	simulator := newDashboardSimulator()
	server := dashboardServerWith(t, simulator, httpapi.Options{QueueSize: 3})
	first := importID(t, server.URL, "r0")
	waitSignal(t, simulator.started) // r0 runs; the three below fill the queue
	for i := 1; i <= 3; i++ {
		if outcome := importID(t, server.URL, fmt.Sprintf("r%d", i)); outcome.status != 202 {
			t.Fatalf("r%d must be queued: %+v", i, outcome)
		}
	}
	for i := 4; i <= 6; i++ {
		if outcome := importID(t, server.URL, fmt.Sprintf("r%d", i)); outcome.status != 503 || outcome.failure.Code != "worker_busy" || outcome.header.Get("Retry-After") == "" {
			t.Fatalf("r%d must be refused as the queue is full: %+v", i, outcome)
		}
	}
	close(simulator.release)
	for i := 1; i <= 3; i++ {
		waitSignal(t, simulator.started)
	}
	for _, id := range []string{first.response.Job.ID} {
		if job := jobByID(t, server.URL, id); job.State != "complete" {
			t.Fatalf("%+v", job)
		}
	}
	waitFor(t, func() bool {
		return len(simulator.started_order()) == 4 && latestJob(t, server.URL).State == "complete"
	})
	if want := []string{"r0", "r1", "r2", "r3"}; !reflect.DeepEqual(simulator.started_order(), want) {
		t.Fatalf("jobs must run first in, first out: %v", simulator.started_order())
	}
	if simulator.maxActive.Load() != 1 {
		t.Fatalf("at most one comparison may run at once, saw %d", simulator.maxActive.Load())
	}
	// Refused submissions left nothing behind and can be sent again.
	if retry := importID(t, server.URL, "r4"); retry.status != 202 {
		t.Fatalf("a refused import must be retryable: %+v", retry)
	}
}

func waitFor(t *testing.T, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("condition not reached")
}

func TestCancelingAWaitingJobNeverRunsIt(t *testing.T) {
	simulator := newDashboardSimulator()
	server := dashboardServer(t, simulator)
	importID(t, server.URL, "running")
	waitSignal(t, simulator.started)
	waiting := importID(t, server.URL, "waiting")
	status, canceled := cancelJob(t, server.URL, waiting.response.Job.ID)
	if status != http.StatusAccepted || canceled.State != "failed" || canceled.Error == nil || canceled.Error.Code != "simulation_canceled" {
		t.Fatalf("cancel of a waiting job: %d %+v", status, canceled)
	}
	close(simulator.release)
	if job := jobByID(t, server.URL, waiting.response.Job.ID); job.State != "failed" {
		t.Fatalf("a canceled job must stay canceled: %+v", job)
	}
	waitFor(t, func() bool { return latestJob(t, server.URL).State == "failed" })
	if simulator.calls.Load() != 1 {
		t.Fatalf("the canceled job must never run, calls %d", simulator.calls.Load())
	}
	// A canceled import can be started again by pasting it again.
	if retry := importID(t, server.URL, "waiting"); retry.status != 202 || retry.response.Duplicate {
		t.Fatalf("a canceled import must be retryable: %+v", retry)
	}
}

func TestCancelingTheRunningJobStopsItAndReleasesTheQueue(t *testing.T) {
	simulator := newDashboardSimulator()
	server := dashboardServer(t, simulator)
	running := importID(t, server.URL, "doomed")
	waitSignal(t, simulator.started)
	next := importID(t, server.URL, "next")
	if status, _ := cancelJob(t, server.URL, running.response.Job.ID); status != http.StatusAccepted {
		t.Fatalf("cancel status %d", status)
	}
	waitSignal(t, simulator.stopped) // the simulator saw its context canceled
	if job := jobByID(t, server.URL, running.response.Job.ID); job.State != "failed" || job.Error.Code != "simulation_canceled" || job.Error.Message != "Canceled." {
		t.Fatalf("running job after cancel: %+v", job)
	}
	// The queue moved on: the next job starts, and completes once released.
	waitSignal(t, simulator.started)
	close(simulator.release)
	if job := jobByID(t, server.URL, next.response.Job.ID); job.State != "complete" {
		t.Fatalf("the job behind a canceled one must run: %+v", job)
	}
}

func TestAWorkerFailureReleasesTheQueueForTheNextJob(t *testing.T) {
	simulator := newDashboardSimulator()
	simulator.failFor = "crashes"
	server := dashboardServer(t, simulator)
	crashing := importID(t, server.URL, "crashes")
	waitSignal(t, simulator.started)
	next := importID(t, server.URL, "survivor")
	close(simulator.release)
	if job := jobByID(t, server.URL, crashing.response.Job.ID); job.State != "failed" || job.Error.Code != "engine_process_failed" {
		t.Fatalf("crashing job: %+v", job)
	}
	if job := jobByID(t, server.URL, next.response.Job.ID); job.State != "complete" {
		t.Fatalf("a crash must not wedge the queue: %+v", job)
	}
}

func TestShutdownRecordsWaitingJobsAsCanceledBeforeTheStoreCloses(t *testing.T) {
	st, err := store.Open("")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	simulator := newDashboardSimulator()
	ctx, cancel := context.WithCancel(context.Background())
	running := new(sync.WaitGroup)
	server := httptest.NewServer(httpapi.NewHandler("test", httpapi.Options{Worker: simulator, Context: ctx, Store: st, Running: running}))
	defer server.Close()
	importID(t, server.URL, "active")
	waitSignal(t, simulator.started)
	waiting := importID(t, server.URL, "waiting")
	cancel()
	running.Wait()
	for _, id := range []string{waiting.response.Job.ID} {
		row, err := st.Get(context.Background(), id)
		if err != nil || row == nil || row.State != "failed" || row.ErrorCode != "simulation_canceled" {
			t.Fatalf("a waiting job must be recorded as canceled at shutdown: %+v %v", row, err)
		}
	}
}

func TestCancelRefusesFinishedAndUnknownJobs(t *testing.T) {
	simulator := fastSimulator()
	server := dashboardServer(t, simulator)
	done := importID(t, server.URL, "done")
	waitTerminal(t, server.URL)
	if status, _ := cancelJob(t, server.URL, done.response.Job.ID); status != http.StatusConflict {
		t.Fatalf("a finished job cannot be canceled: %d", status)
	}
	if status, _ := cancelJob(t, server.URL, "no-such-job"); status != http.StatusNotFound {
		t.Fatalf("an unknown job: %d", status)
	}
}

func TestHistoryListsPastJobsNewestFirstAndEachCanBeOpened(t *testing.T) {
	server := dashboardServer(t, fastSimulator())
	var ids []string
	for _, id := range []string{"first", "second", "third"} {
		outcome := importID(t, server.URL, id)
		ids = append(ids, outcome.response.Job.ID)
		waitTerminal(t, server.URL)
	}
	response, err := http.Get(server.URL + "/api/v1/comparison-jobs?limit=2")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var listed struct{ Jobs []httpapi.HistoryEntry }
	if err := json.NewDecoder(response.Body).Decode(&listed); err != nil || response.StatusCode != 200 {
		t.Fatalf("history: %d %v", response.StatusCode, err)
	}
	if len(listed.Jobs) != 2 || listed.Jobs[0].ID != ids[2] || listed.Jobs[1].ID != ids[1] || listed.Jobs[0].State != "complete" {
		t.Fatalf("history order or size: %+v", listed.Jobs)
	}
	if len(listed.Jobs[0].Verdicts) != 1 || listed.Jobs[0].Verdicts[0].Placement != "chest" && listed.Jobs[0].Verdicts[0].Placement != "" {
		t.Logf("verdicts: %+v", listed.Jobs[0].Verdicts)
	}
	one, err := http.Get(server.URL + "/api/v1/comparison-jobs/" + ids[0])
	if err != nil {
		t.Fatal(err)
	}
	defer one.Body.Close()
	var opened struct{ Job httpapi.ComparisonJob }
	if err := json.NewDecoder(one.Body).Decode(&opened); err != nil || opened.Job.ID != ids[0] || opened.Job.Placements == nil {
		t.Fatalf("opening an earlier job: %v %+v", err, opened.Job)
	}
	if missing, _ := http.Get(server.URL + "/api/v1/comparison-jobs/none"); missing.StatusCode != 404 {
		t.Fatal("an unknown job must be 404")
	}
	for _, bad := range []string{"0", "51", "x"} {
		if r, _ := http.Get(server.URL + "/api/v1/comparison-jobs?limit=" + bad); r.StatusCode != 400 {
			t.Fatalf("limit %q must be refused", bad)
		}
	}
}
