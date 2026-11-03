package httpapi_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"needsim/service/httpapi"
	"needsim/service/store"
)

// storeServer is one "process": a handler over a store in dir. close stops the
// jobs it started, then closes the store, in the order the service uses.
func storeServer(t *testing.T, simulator *dashboardSimulator, dir string) (*httptest.Server, func()) {
	t.Helper()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	running := new(sync.WaitGroup)
	server := httptest.NewServer(httpapi.NewHandler("test", httpapi.Options{Worker: simulator, Context: ctx, Store: st, Running: running}))
	return server, func() {
		cancel()
		server.Close()
		running.Wait()
		st.Close()
	}
}

func TestRestartKeepsCompletedWorkAndDeduplicates(t *testing.T) {
	dir := t.TempDir()
	first := fastSimulator()
	server, stop := storeServer(t, first, dir)
	accepted := postImport(t, server.URL, importQuery, exportBody(t, nil))
	if accepted.status != 202 {
		t.Fatalf("first import: %+v", accepted)
	}
	waitTerminal(t, server.URL)
	stop()

	second := fastSimulator()
	server, stop = storeServer(t, second, dir)
	defer stop()
	// The completed comparison survived the restart and is what the page restores.
	if latest := latestJob(t, server.URL); latest == nil || latest.ID != accepted.response.Job.ID || latest.State != "complete" || latest.Placements == nil {
		t.Fatalf("a completed comparison was lost: %+v", latest)
	}
	// Pasting the same export again returns the stored job and runs nothing.
	again := postImport(t, server.URL, importQuery, exportBody(t, nil))
	if again.status != 200 || !again.response.Duplicate || again.response.Job.ID != accepted.response.Job.ID || again.response.Job.Placements == nil || second.calls.Load() != 0 {
		t.Fatalf("restart must not rerun a completed request: %+v (calls %d)", again, second.calls.Load())
	}
	// Different content under the same identity is refused.
	if changed := postImport(t, server.URL, importQuery, exportBody(t, func(e map[string]any) { e["captured_at"] = "2026-11-01T10:00:00Z" })); changed.status != 409 {
		t.Fatalf("a conflicting paste must be refused after a restart: %d", changed.status)
	}
	// A reconnecting client gets the final event and a closed stream, not heartbeats.
	response, stream := jobStream(t, server.URL, accepted.response.Job.ID, "")
	if response.StatusCode != 200 || nextJob(t, stream).State != "complete" {
		t.Fatalf("a restored job's stream must replay its final event: %d", response.StatusCode)
	}
	extra := make(chan string, 1)
	go func() {
		for stream.Scan() {
			if line := stream.Text(); line != "" {
				extra <- line // anything after the final event's blank line is a defect
				return
			}
		}
		extra <- ""
	}()
	select {
	case line := <-extra:
		if line != "" {
			t.Fatalf("the stream carried more than the final event: %q", line)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the stream of a finished job must close")
	}
}

func TestAJobLeftRunningByACrashBecomesInterruptedAndCanBeRetried(t *testing.T) {
	dir := t.TempDir()
	crashed := newDashboardSimulator() // blocks until released: the "process" is killed mid-job
	crashedStore, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	crashedCtx, cancelCrashed := context.WithCancel(context.Background())
	crashedRunning := new(sync.WaitGroup)
	server := httptest.NewServer(httpapi.NewHandler("test", httpapi.Options{Worker: crashed, Context: crashedCtx, Store: crashedStore, Running: crashedRunning}))
	stopCrashed := func() {
		cancelCrashed()
		crashedRunning.Wait()
	}
	accepted := postImport(t, server.URL, importQuery, exportBody(t, nil))
	if accepted.status != 202 {
		t.Fatalf("import: %+v", accepted)
	}
	select {
	case <-crashed.started:
	case <-time.After(2 * time.Second):
		t.Fatal("the job did not start")
	}

	// The process dies mid-job: the operating system releases its data-directory lock
	// and it records nothing more, so its job row still says running. Closing its store
	// without stopping its job is that crash; the abandoned job's later writes fail.
	server.Close()
	crashedStore.Close()

	// A new process starts on the same directory while the old row still says running.
	recovered := fastSimulator()
	next, stopNext := storeServer(t, recovered, dir)
	defer stopNext()
	job := latestJob(t, next.URL)
	if job == nil || job.State != "failed" || job.Error == nil || job.Error.Code != "interrupted" || job.Sequence != 3 {
		t.Fatalf("a stale running job must be marked interrupted, not left running forever: %+v", job)
	}
	if recovered.calls.Load() != 0 {
		t.Fatal("recovery must not rerun anything at startup")
	}
	// The same export again is a new attempt under the same identity; changed content is not.
	if conflict := postImport(t, next.URL, importQuery, exportBody(t, func(e map[string]any) { e["captured_at"] = "2026-11-01T10:00:00Z" })); conflict.status != 409 {
		t.Fatalf("changed content must conflict: %d", conflict.status)
	}
	retry := postImport(t, next.URL, importQuery, exportBody(t, nil))
	if retry.status != 202 || retry.response.Duplicate || retry.response.Job.ID == accepted.response.Job.ID {
		t.Fatalf("an interrupted import must be retryable: %+v", retry)
	}
	if done := waitTerminal(t, next.URL); done.State != "complete" || recovered.calls.Load() != 1 {
		t.Fatalf("the retry did not complete: %+v", done)
	}
	if again := postImport(t, next.URL, importQuery, exportBody(t, nil)); again.status != 200 || again.response.Job.ID != retry.response.Job.ID {
		t.Fatalf("after the retry the identity must point at the new job: %+v", again)
	}
	close(crashed.release) // let the abandoned goroutine of the "dead" process finish
	stopCrashed()
}

func TestDefaultHandlerStillWorksWithoutAStore(t *testing.T) {
	server := dashboardServer(t, fastSimulator())
	if response, err := http.Get(server.URL + "/api/v1/comparison-jobs/latest"); err != nil || response.StatusCode != 200 || strings.Contains(response.Status, "500") {
		t.Fatalf("latest without a job: %v %v", response, err)
	}
}
