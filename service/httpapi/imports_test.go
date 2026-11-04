package httpapi_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"needsim/protocol"
	"needsim/service/httpapi"
	"needsim/worker"
	"needsim/worker/engine"
)

const importQuery = "?rotation=fury&preset=fury-reference-v1"

// exportBody returns the genuine reference export after change has edited it.
func exportBody(t *testing.T, change func(map[string]any)) []byte {
	t.Helper()
	data, err := os.ReadFile("../../fixtures/warrior-export.v1.json")
	if err != nil {
		t.Fatal(err)
	}
	var export map[string]any
	if err := json.Unmarshal(data, &export); err != nil {
		t.Fatal(err)
	}
	if change != nil {
		change(export)
	}
	out, err := json.Marshal(export)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func withRequestID(id string) func(map[string]any) {
	return func(export map[string]any) { export["request_id"] = id }
}

type importOutcome struct {
	status   int
	header   http.Header
	response httpapi.ImportResponse
	failure  *protocol.Error
}

func postImport(t *testing.T, base, query string, body []byte) importOutcome {
	t.Helper()
	response, err := http.Post(base+"/api/v1/imports"+query, "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	data, _ := io.ReadAll(response.Body)
	outcome := importOutcome{status: response.StatusCode, header: response.Header}
	if response.StatusCode == 200 || response.StatusCode == 202 {
		if err := json.Unmarshal(data, &outcome.response); err != nil {
			t.Fatalf("%v: %s", err, data)
		}
	} else {
		var envelope protocol.ErrorResponse
		if err := json.Unmarshal(data, &envelope); err != nil || envelope.Error == nil {
			t.Fatalf("status %d without an error envelope: %s", response.StatusCode, data)
		}
		outcome.failure = envelope.Error
	}
	return outcome
}

func latestJob(t *testing.T, base string) *httpapi.ComparisonJob {
	t.Helper()
	response, err := http.Get(base + "/api/v1/comparison-jobs/latest")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var snapshot struct{ Job *httpapi.ComparisonJob }
	if err := json.NewDecoder(response.Body).Decode(&snapshot); err != nil {
		t.Fatal(err)
	}
	return snapshot.Job
}

func waitTerminal(t *testing.T, base string) *httpapi.ComparisonJob {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if job := latestJob(t, base); job != nil && (job.State == "complete" || job.State == "failed") {
			return job
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("job did not finish")
	return nil
}

// fastSimulator finishes comparisons immediately, however many are run.
func fastSimulator() *dashboardSimulator {
	simulator := newDashboardSimulator()
	// Tests that run many comparisons never read these signals; do not block on them.
	simulator.started, simulator.stopped = make(chan struct{}, 256), make(chan struct{}, 256)
	close(simulator.release)
	return simulator
}

func TestImportQueuesARealIdentityAndRunsOnce(t *testing.T) {
	simulator := newDashboardSimulator()
	server := dashboardServer(t, simulator)
	outcome := postImport(t, server.URL, importQuery, exportBody(t, nil))
	job := outcome.response.Job
	if outcome.status != 202 || outcome.response.Duplicate || job.State != "queued" || job.Sequence != 1 ||
		outcome.header.Get("Location") != "/api/v1/comparison-jobs/"+job.ID+"/events" {
		t.Fatalf("unexpected acceptance: %+v", outcome)
	}
	info := job.Import
	if info == nil || info.SessionID != "export-reference-session" || info.RequestID != "warrior-export-reference-001" ||
		info.CharacterID == "" || info.CapturedAt == "" || info.CandidateItemID != 12618 || info.Rotation != "fury" ||
		info.Preset != "fury-reference-v1" || len(info.Fingerprint) != 64 || info.AdapterVersion != worker.AdapterVersion ||
		info.EngineRevision != "test" || info.EngineSHA256 != "test-sha" || job.RequestID != info.RequestID {
		t.Fatalf("job does not retain snapshot and engine identity: %+v", info)
	}
	waitSignal(t, simulator.started)
	close(simulator.release)
	done := waitTerminal(t, server.URL)
	if done.State != "complete" || done.ID != job.ID || done.Import == nil || done.Import.Fingerprint != info.Fingerprint || done.Placements == nil || done.Result != nil {
		t.Fatalf("unexpected final job: %+v", done)
	}
	if simulator.calls.Load() != 1 {
		t.Fatalf("expected one comparison, got %d", simulator.calls.Load())
	}
}

func TestIdenticalResubmissionReturnsTheExistingJobEvenReformatted(t *testing.T) {
	simulator := newDashboardSimulator()
	server := dashboardServer(t, simulator)
	first := postImport(t, server.URL, importQuery, exportBody(t, nil))
	waitSignal(t, simulator.started)
	// Same export, different bytes: indentation and the CRLF a textarea would produce.
	var pretty bytes.Buffer
	if err := json.Indent(&pretty, exportBody(t, nil), "", "  "); err != nil {
		t.Fatal(err)
	}
	reformatted := []byte("\r\n  " + strings.ReplaceAll(pretty.String(), "\n", "\r\n") + "\r\n\r\n")
	second := postImport(t, server.URL, importQuery, reformatted)
	if second.status != 200 || !second.response.Duplicate || second.response.Job.ID != first.response.Job.ID ||
		second.header.Get("Location") == "" {
		t.Fatalf("running duplicate: %+v", second)
	}
	close(simulator.release)
	waitTerminal(t, server.URL)
	third := postImport(t, server.URL, importQuery, exportBody(t, nil))
	if third.status != 200 || !third.response.Duplicate || third.response.Job.State != "complete" || third.response.Job.Placements == nil ||
		third.header.Get("Location") != "" {
		t.Fatalf("finished duplicate must carry the result and no stream: %+v", third)
	}
	if simulator.calls.Load() != 1 {
		t.Fatalf("duplicates started extra work: %d", simulator.calls.Load())
	}
}

func TestConcurrentIdenticalSubmissionsCreateOneJob(t *testing.T) {
	simulator := newDashboardSimulator()
	server := dashboardServer(t, simulator)
	body := exportBody(t, nil)
	const attempts = 8
	outcomes := make([]importOutcome, attempts)
	var group sync.WaitGroup
	start := make(chan struct{})
	for i := range outcomes {
		group.Add(1)
		go func() {
			defer group.Done()
			<-start
			outcomes[i] = postImport(t, server.URL, importQuery, body)
		}()
	}
	close(start)
	group.Wait()
	created, ids := 0, map[string]bool{}
	for _, outcome := range outcomes {
		switch outcome.status {
		case 202:
			created++
		case 200:
			if !outcome.response.Duplicate {
				t.Fatal("a 200 must be a duplicate")
			}
		default:
			t.Fatalf("unexpected outcome: %+v %+v", outcome, outcome.failure)
		}
		ids[outcome.response.Job.ID] = true
	}
	if created != 1 || len(ids) != 1 {
		t.Fatalf("want one job, got %d created and %d ids", created, len(ids))
	}
	waitSignal(t, simulator.started)
	close(simulator.release)
	waitTerminal(t, server.URL)
	if simulator.calls.Load() != 1 {
		t.Fatalf("expected one comparison, got %d", simulator.calls.Load())
	}
}

// Changed content under the same identity is refused; the same content with another preset runs as a new comparison.
func TestChangedContentWithTheSameIdentityIsRejectedAndOtherSettingsRun(t *testing.T) {
	simulator := fastSimulator()
	server := dashboardServer(t, simulator)
	first := postImport(t, server.URL, importQuery, exportBody(t, nil))
	waitTerminal(t, server.URL)
	changed := postImport(t, server.URL, importQuery, exportBody(t, func(e map[string]any) { e["captured_at"] = "2026-11-01T10:00:00Z" }))
	if changed.status != 409 || changed.failure.Code != "import_conflict" || changed.header.Get("Retry-After") != "" ||
		!strings.Contains(changed.failure.Message, "Click Sim again") {
		t.Fatalf("conflict not rejected: %+v %+v", changed, changed.failure)
	}
	if latestJob(t, server.URL).ID != first.response.Job.ID || simulator.calls.Load() != 1 {
		t.Fatal("a conflicting payload replaced or restarted the original")
	}
	if again := postImport(t, server.URL, importQuery, exportBody(t, nil)); again.status != 200 || again.response.Job.ID != first.response.Job.ID {
		t.Fatal("the original is no longer returned after a rejected conflict")
	}
	preset := postImport(t, server.URL, "?rotation=fury&preset=unbuffed-v1", exportBody(t, nil))
	if preset.status != 202 || preset.response.Job.ID == first.response.Job.ID {
		t.Fatalf("another preset for the same export must run: %+v %+v", preset.status, preset.failure)
	}
	waitTerminal(t, server.URL)
	if simulator.calls.Load() != 2 {
		t.Fatalf("expected two comparisons, got %d", simulator.calls.Load())
	}
	if again := postImport(t, server.URL, importQuery, exportBody(t, nil)); again.status != 200 || again.response.Job.ID != first.response.Job.ID {
		t.Fatal("the first settings must still return the first comparison")
	}
}

func TestFullQueueRefusalIsNotRecordedAndCanBeRetried(t *testing.T) {
	simulator := newDashboardSimulator()
	server := dashboardServerWith(t, simulator, httpapi.Options{QueueSize: 1})
	running := submitDashboardJob(t, server.URL) // another comparison holds the worker
	waitSignal(t, simulator.started)
	waiting := postImport(t, server.URL, importQuery, exportBody(t, withRequestID("waiting"))) // takes the one queue slot
	if waiting.status != 202 {
		t.Fatalf("the queue has room for one: %+v", waiting)
	}
	busy := postImport(t, server.URL, importQuery, exportBody(t, nil))
	if busy.status != 503 || busy.failure.Code != "worker_busy" || busy.header.Get("Retry-After") == "" {
		t.Fatalf("expected a retryable refusal: %+v %+v", busy, busy.failure)
	}
	close(simulator.release)
	waitSignal(t, simulator.started) // the queued job runs after the first
	waitTerminal(t, server.URL)
	retry := postImport(t, server.URL, importQuery, exportBody(t, nil))
	if retry.status != 202 || retry.response.Duplicate || retry.response.Job.ID == running.ID {
		t.Fatalf("a refused import was consumed: %+v", retry)
	}
}

func TestUnsupportedInputIsRefusedBeforeQueueingAndCanBeRetried(t *testing.T) {
	simulator := fastSimulator()
	simulator.prepareFailure = &protocol.Error{Code: "unsupported_candidate", Message: "Only chest armor comparisons are supported."}
	server := dashboardServer(t, simulator)
	refused := postImport(t, server.URL, importQuery, exportBody(t, nil))
	if refused.status != 422 || refused.failure.Code != "unsupported_candidate" || latestJob(t, server.URL) != nil || simulator.calls.Load() != 0 {
		t.Fatalf("unsupported input reached the queue: %+v", refused)
	}
	simulator.prepareFailure = nil
	if retry := postImport(t, server.URL, importQuery, exportBody(t, nil)); retry.status != 202 {
		t.Fatalf("refusal consumed the request: %+v", retry)
	}
}

func TestMissingWorkerRefusesImportsWithoutRecordingThem(t *testing.T) {
	handler := httpapi.NewHandler("test", httpapi.Options{WorkerError: &protocol.Error{Code: "worker_unavailable", Message: "No engine."}})
	request := httptest.NewRequest("POST", "http://127.0.0.1:7331/api/v1/imports"+importQuery, bytes.NewReader(exportBody(t, nil)))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != 503 || !strings.Contains(response.Body.String(), "worker_unavailable") {
		t.Fatalf("expected worker_unavailable: %d %s", response.Code, response.Body.String())
	}
}

func TestFailedJobIsReturnedNotSilentlyRerun(t *testing.T) {
	simulator := fastSimulator()
	simulator.failure = &protocol.Error{Code: "engine_process_failed", Message: "Engine crashed."}
	server := dashboardServer(t, simulator)
	first := postImport(t, server.URL, importQuery, exportBody(t, nil))
	failed := waitTerminal(t, server.URL)
	if failed.State != "failed" || failed.Error == nil {
		t.Fatalf("expected a failed job: %+v", failed)
	}
	again := postImport(t, server.URL, importQuery, exportBody(t, nil))
	if again.status != 200 || !again.response.Duplicate || again.response.Job.ID != first.response.Job.ID || again.response.Job.State != "failed" ||
		simulator.calls.Load() != 1 {
		t.Fatalf("a failed job must be returned, not rerun: %+v", again)
	}
	if changed := postImport(t, server.URL, importQuery, exportBody(t, func(e map[string]any) { e["captured_at"] = "2026-11-01T10:00:00Z" })); changed.status != 409 {
		t.Fatalf("changed content must stay a conflict even after a failure: %d", changed.status)
	}
}

func TestEarlierImportIsStillAnsweredAfterNewerOnes(t *testing.T) {
	simulator := fastSimulator()
	server := dashboardServer(t, simulator)
	a := postImport(t, server.URL, importQuery, exportBody(t, withRequestID("request-a")))
	waitTerminal(t, server.URL)
	b := postImport(t, server.URL, importQuery, exportBody(t, withRequestID("request-b")))
	if b.status != 202 {
		t.Fatalf("second import: %+v", b)
	}
	waitTerminal(t, server.URL)
	again := postImport(t, server.URL, importQuery, exportBody(t, withRequestID("request-a")))
	if again.status != 200 || !again.response.Duplicate || again.response.Job.ID != a.response.Job.ID ||
		again.response.Job.State != "complete" || again.response.Job.Placements == nil || simulator.calls.Load() != 2 {
		t.Fatalf("an older import was not answered from memory: %+v", again)
	}
}

func TestOldestIdentityIsForgottenAtTheRetentionLimit(t *testing.T) {
	simulator := fastSimulator()
	server := dashboardServer(t, simulator)
	total := httpapi.RetainedJobs + 1
	var ids []string
	for i := 0; i < total; i++ {
		outcome := postImport(t, server.URL, importQuery, exportBody(t, withRequestID(fmt.Sprintf("request-%03d", i))))
		if outcome.status != 202 {
			t.Fatalf("import %d: %+v %+v", i, outcome, outcome.failure)
		}
		ids = append(ids, outcome.response.Job.ID)
		waitTerminal(t, server.URL)
	}
	last := total - 1
	if recent := postImport(t, server.URL, importQuery, exportBody(t, withRequestID(fmt.Sprintf("request-%03d", last)))); recent.status != 200 || recent.response.Job.ID != ids[last] {
		t.Fatalf("a recent identity was forgotten: %+v", recent)
	}
	if oldest := postImport(t, server.URL, importQuery, exportBody(t, withRequestID("request-000"))); oldest.status != 202 || oldest.response.Job.ID == ids[0] {
		t.Fatalf("the pruned identity must start a new job: %+v", oldest)
	}
}

func TestMalformedIncompleteOrMisusedImportsNeverCreateJobs(t *testing.T) {
	simulator := fastSimulator()
	server := dashboardServer(t, simulator)
	good := exportBody(t, nil)
	cases := []struct {
		name, query string
		body        []byte
		status      int
		code        string
	}{
		{"malformed", importQuery, []byte("{"), 400, "invalid_json"},
		{"truncated", importQuery, good[:len(good)/2], 400, "invalid_json"},
		{"two documents", importQuery, append(append([]byte{}, good...), good...), 400, "invalid_json"},
		{"oversized", importQuery, bytes.Repeat([]byte(" "), protocol.MaxRequestBytes+1), 413, "request_too_large"},
		{"incomplete", importQuery, exportBody(t, func(e map[string]any) { e["snapshot"].(map[string]any)["complete"] = false }), 422, "incomplete_snapshot"},
		{"unsupported version", importQuery, exportBody(t, func(e map[string]any) { e["protocol_version"] = 2 }), 422, "unsupported_protocol_version"},
		{"unknown query parameter", importQuery + "&force=1", good, 400, "invalid_query"},
		{"repeated query parameter", "?rotation=fury&rotation=arms&preset=fury-reference-v1", good, 400, "invalid_query"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			outcome := postImport(t, server.URL, tc.query, tc.body)
			if outcome.status != tc.status || outcome.failure == nil || outcome.failure.Code != tc.code {
				t.Fatalf("want %d %s, got %d %+v", tc.status, tc.code, outcome.status, outcome.failure)
			}
		})
	}
	response, err := http.Post(server.URL+"/api/v1/imports"+importQuery, "text/plain", bytes.NewReader(good))
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != 415 {
		t.Fatalf("wrong media type: %d", response.StatusCode)
	}
	crossRequest, _ := http.NewRequest("POST", server.URL+"/api/v1/imports"+importQuery, bytes.NewReader(good))
	crossRequest.Header.Set("Content-Type", "application/json")
	crossRequest.Header.Set("Origin", "https://evil.example")
	cross, err := http.DefaultClient.Do(crossRequest)
	if err != nil {
		t.Fatal(err)
	}
	cross.Body.Close()
	if cross.StatusCode != 403 {
		t.Fatalf("cross-origin import: %d", cross.StatusCode)
	}
	get, err := http.Get(server.URL + "/api/v1/imports")
	if err != nil {
		t.Fatal(err)
	}
	get.Body.Close()
	if get.StatusCode != 405 {
		t.Fatalf("GET import: %d", get.StatusCode)
	}
	if latestJob(t, server.URL) != nil || simulator.calls.Load() != 0 {
		t.Fatal("a refused import created a job")
	}
}

func TestValidationEndpointStillQueuesNothing(t *testing.T) {
	simulator := fastSimulator()
	server := dashboardServer(t, simulator)
	response, err := http.Post(server.URL+"/api/v1/validate", "application/json", bytes.NewReader(exportBody(t, nil)))
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != 200 || latestJob(t, server.URL) != nil || simulator.prepared.Load() != 0 || simulator.calls.Load() != 0 {
		t.Fatal("validation must stay validation-only")
	}
}

// A Rogue export goes through the same import API; rotation and preset are
// passed to the worker untouched, never checked against a Warrior-only list.
func TestRogueImportIsAcceptedWithItsOwnRotationAndPreset(t *testing.T) {
	data, err := os.ReadFile("../../fixtures/rogue-export.v1.json")
	if err != nil {
		t.Fatal(err)
	}
	simulator := fastSimulator()
	server := dashboardServer(t, simulator)
	outcome := postImport(t, server.URL, "?rotation=combat&preset=combat-reference-v1", data)
	info := outcome.response.Job.Import
	if outcome.status != 202 || info == nil || info.Rotation != "combat" || info.Preset != "combat-reference-v1" || info.CandidateItemID != 22384 {
		t.Fatalf("Rogue import not accepted as sent: %+v", outcome)
	}
}

func pinnedSimulator(t *testing.T) *dashboardSimulator {
	t.Helper()
	lock, err := engine.Pinned()
	if err != nil {
		t.Fatal(err)
	}
	simulator := fastSimulator()
	simulator.revision = lock.Revision
	return simulator
}

func TestImportOptionsReachTheWorkerAreRetainedAndPartOfTheIdentity(t *testing.T) {
	simulator := pinnedSimulator(t)
	server := dashboardServer(t, simulator)
	first := `{"duration_seconds":120,"raid_buffs":["windfuryTotem","arcaneIntellect","windfuryTotem"],"debuffs":["sunderArmor"]}`
	reordered := `{"debuffs":["sunderArmor"],"raid_buffs":["arcaneIntellect","windfuryTotem"],"duration_seconds":120}`
	outcome := postImport(t, server.URL, importQuery+"&options="+url.QueryEscape(first), exportBody(t, nil))
	if outcome.status != 202 {
		t.Fatalf("options import refused: %+v %+v", outcome.status, outcome.failure)
	}
	got := simulator.settings.Load()
	if got == nil || got.Options == nil || got.Options.DurationSeconds != 120 ||
		strings.Join(got.Options.RaidBuffs, ",") != "arcaneIntellect,windfuryTotem" || strings.Join(got.Options.Debuffs, ",") != "sunderArmor" {
		t.Fatalf("the worker did not receive the normalized options: %+v", got)
	}
	retained := outcome.response.Job.Import.Options
	if retained == nil || retained.DurationSeconds != 120 || len(retained.RaidBuffs) != 2 {
		t.Fatalf("the job does not retain its options: %+v", retained)
	}
	// The same choices in another order are the same submission.
	again := postImport(t, server.URL, importQuery+"&options="+url.QueryEscape(reordered), exportBody(t, nil))
	if again.status != 200 || !again.response.Duplicate {
		t.Fatalf("equal options must be a duplicate: %+v", again.status)
	}
	// The same export with other options is a new comparison beside the first (the dashboard's Load does this).
	changed := postImport(t, server.URL, importQuery+"&options="+url.QueryEscape(`{"duration_seconds":30}`), exportBody(t, nil))
	if changed.status != 202 || changed.response.Duplicate || changed.response.Job.ID == outcome.response.Job.ID {
		t.Fatalf("other options for the same export must run as a new comparison: %+v %+v", changed.status, changed.failure)
	}
}

func TestBadImportOptionsAreRefusedBeforeAnythingIsQueued(t *testing.T) {
	simulator := pinnedSimulator(t)
	server := dashboardServer(t, simulator)
	for name, options := range map[string]string{
		"an unknown buff":          `{"raid_buffs":["notABuff"]}`,
		"a valued field":           `{"party_buffs":["manaSpringTotem"]}`,
		"a buff in the wrong list": `{"raid_buffs":["sunderArmor"]}`,
		"a negative length":        `{"duration_seconds":-5}`,
		"too long a fight":         `{"duration_seconds":100000}`,
		"too few iterations":       `{"iterations":1}`,
		"an unknown field":         `{"seed":7}`,
		"not json":                 `duration=120`,
	} {
		outcome := postImport(t, server.URL, importQuery+"&options="+url.QueryEscape(options), exportBody(t, nil))
		if outcome.status < 400 || latestJob(t, server.URL) != nil {
			t.Fatalf("%s was not refused: %+v", name, outcome.status)
		}
	}
	if simulator.prepared.Load() != 0 {
		t.Fatal("a refused option reached the worker")
	}
}

func TestRunOptionsEndpointListsTheEnginesSwitches(t *testing.T) {
	server := dashboardServer(t, pinnedSimulator(t))
	response, err := http.Get(server.URL + "/api/v1/run-options")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var choices worker.OptionChoices
	if err := json.NewDecoder(response.Body).Decode(&choices); err != nil || response.StatusCode != 200 {
		t.Fatalf("%d %v", response.StatusCode, err)
	}
	if len(choices.Groups["raid_buffs"]) == 0 || len(choices.Groups["debuffs"]) == 0 || len(choices.Packages) == 0 || choices.MaxDurationSeconds != worker.MaxEncounterSeconds {
		t.Fatalf("incomplete choices: %+v", choices)
	}
	// The consumables chooser's data comes from the worker, slot by slot.
	if len(choices.ConsumableSlots) == 0 || len(choices.Consumables) == 0 || choices.Consumables[0].Slots[0] != choices.ConsumableSlots[0].Field {
		t.Fatalf("no consumables for the chooser: %+v %+v", choices.ConsumableSlots, choices.Consumables)
	}
	for _, name := range choices.Packages[0].Options.RaidBuffs {
		found := false
		for _, known := range choices.Groups["raid_buffs"] {
			found = found || known == name
		}
		if !found {
			t.Fatalf("package buff %q is not an engine switch", name)
		}
	}
}
