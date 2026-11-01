package worker

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"needsim/worker/engine"
)

func fixture(t *testing.T) []byte {
	t.Helper()
	data, err := os.ReadFile("fixtures/warrior-fury.v1.json")
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func fixtureJob(t *testing.T) *Job {
	t.Helper()
	job, err := ReadJob(bytes.NewReader(fixture(t)))
	if err != nil {
		t.Fatalf("reference job invalid: %+v", err)
	}
	return job
}

func mutate(t *testing.T, change func(map[string]any)) []byte {
	t.Helper()
	var job map[string]any
	if err := json.Unmarshal(fixture(t), &job); err != nil {
		t.Fatal(err)
	}
	change(job)
	data, err := json.Marshal(job)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func object(parent map[string]any, field string) map[string]any {
	return parent[field].(map[string]any)
}
func nativePlayer(job map[string]any) map[string]any {
	return object(object(job, "input"), "raid")["parties"].([]any)[0].(map[string]any)["players"].([]any)[0].(map[string]any)
}

func TestReferenceFixtureAndProvenance(t *testing.T) {
	job := fixtureJob(t)
	validated, err := validateJob(job)
	if err != nil || validated.iterations != 100 || validated.player != "NeedSim Fury reference" {
		t.Fatalf("bad reference: %+v %v", validated, err)
	}
	var provenance struct {
		SHA256   string `json:"fixture_sha256"`
		Revision string `json:"engine_revision"`
	}
	data, fileErr := os.ReadFile("fixtures/warrior-fury.v1.provenance.json")
	if fileErr != nil {
		t.Fatal(fileErr)
	}
	if err := json.Unmarshal(data, &provenance); err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(fixture(t))
	if provenance.Revision != job.EngineRevision || provenance.SHA256 != hex.EncodeToString(digest[:]) {
		t.Fatal("fixture provenance does not match its content")
	}
}

func TestInvalidJobsFailBeforeExecution(t *testing.T) {
	tests := []struct {
		name, code string
		change     func(map[string]any)
	}{
		{"worker version", "unsupported_worker_version", func(j map[string]any) { j["worker_version"] = 2 }},
		{"addon export is not native", "unsupported_worker_version", func(j map[string]any) { delete(j, "worker_version") }},
		{"engine revision", "engine_revision_mismatch", func(j map[string]any) { j["engine_revision"] = strings.Repeat("0", 40) }},
		{"character level", "unsupported_character", func(j map[string]any) { j["character_level"] = 30 }},
		{"request identity", "invalid_simulation_request", func(j map[string]any) { j["request_id"] = "../escape" }},
		{"outer typo", "invalid_request", func(j map[string]any) { j["typo"] = true }},
		{"unknown native field", "invalid_native_input", func(j map[string]any) { object(j, "input")["typo"] = true }},
		{"unknown rotation field", "invalid_native_input", func(j map[string]any) { object(nativePlayer(j), "rotation")["typo"] = true }},
		{"duplicate protobuf aliases", "invalid_native_input", func(j map[string]any) { nativePlayer(j)["api_version"] = 2 }},
		{"unsupported class", "unsupported_character", func(j map[string]any) { nativePlayer(j)["class"] = "ClassMage" }},
		{"missing Warrior options", "invalid_native_input", func(j map[string]any) { nativePlayer(j)["dpsWarrior"] = map[string]any{} }},
		{"missing native input", "invalid_native_input", func(j map[string]any) { delete(j, "input") }},
		{"too many iterations", "invalid_native_input", func(j map[string]any) { object(object(j, "input"), "simOptions")["iterations"] = MaxIterations + 1 }},
		{"too few iterations", "invalid_native_input", func(j map[string]any) { object(object(j, "input"), "simOptions")["iterations"] = 1 }},
		{"unbounded CPU splitting", "invalid_native_input", func(j map[string]any) { object(object(j, "input"), "simOptions")["isTest"] = false }},
		{"debug output", "invalid_native_input", func(j map[string]any) { object(object(j, "input"), "simOptions")["debug"] = true }},
		{"missing sim options", "invalid_native_input", func(j map[string]any) { delete(object(j, "input"), "simOptions") }},
		{"missing seed", "invalid_native_input", func(j map[string]any) { delete(object(object(j, "input"), "simOptions"), "randomSeed") }},
		{"zero seed", "invalid_native_input", func(j map[string]any) { object(object(j, "input"), "simOptions")["randomSeed"] = "0" }},
		{"missing gear", "invalid_native_input", func(j map[string]any) { delete(nativePlayer(j), "equipment") }},
		{"missing rotation", "invalid_native_input", func(j map[string]any) { delete(nativePlayer(j), "rotation") }},
		{"long encounter", "invalid_native_input", func(j map[string]any) { object(object(j, "input"), "encounter")["duration"] = 601 }},
		{"nonfinite duration", "invalid_native_input", func(j map[string]any) { object(object(j, "input"), "encounter")["duration"] = "NaN" }},
		{"null input", "invalid_json", func(j map[string]any) { j["input"] = nil }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := ReadJob(bytes.NewReader(mutate(t, tt.change)))
			if err == nil || err.Code != tt.code {
				t.Fatalf("want %s, got %+v", tt.code, err)
			}
		})
	}
	duplicate := strings.Replace(string(fixture(t)), `"worker_version": 1`, `"worker_version": 1, "worker_version": 2`, 1)
	if _, err := ReadJob(strings.NewReader(duplicate)); err == nil || err.Code != "invalid_json" {
		t.Fatalf("duplicate keys accepted: %+v", err)
	}
}

func TestNormalizationIsStableAcrossAliases(t *testing.T) {
	first, err := validateJob(fixtureJob(t))
	if err != nil {
		t.Fatal(err)
	}
	other := mutate(t, func(j map[string]any) {
		p := nativePlayer(j)
		p["api_version"] = p["apiVersion"]
		delete(p, "apiVersion")
	})
	job, err := ReadJob(bytes.NewReader(other))
	if err != nil {
		t.Fatal(err)
	}
	second, err := validateJob(job)
	if err != nil || !bytes.Equal(first.native, second.native) {
		t.Fatal("equivalent protobuf inputs normalized differently")
	}
}

// The subprocess double lives entirely in the test binary and uses the same
// file/process boundary as the real CLI. Production code has no fake-engine flag.
func TestMain(m *testing.M) {
	if mode := os.Getenv("NEEDSIM_TEST_ENGINE"); mode != "" {
		helperEngine(mode)
		return
	}
	os.Exit(m.Run())
}

func helperEngine(mode string) {
	if marker := os.Getenv("NEEDSIM_TEST_STARTED"); marker != "" {
		_ = os.WriteFile(marker, []byte("started"), 0600)
	}
	if mode == "sleep" {
		time.Sleep(10 * time.Second)
		os.Exit(0)
	}
	if mode == "exit" {
		fmt.Fprintln(os.Stderr, "test process failure")
		os.Exit(42)
	}
	if mode == "missing" {
		os.Exit(0)
	}
	var output, input string
	for i, arg := range os.Args {
		if arg == "--outfile" && i+1 < len(os.Args) {
			output = os.Args[i+1]
		}
		if arg == "--infile" && i+1 < len(os.Args) {
			input = os.Args[i+1]
		}
	}
	raw, _ := os.ReadFile(input)
	var request nativeRequest
	_ = json.Unmarshal(raw, &request)
	iterations := request.SimOptions.Iterations
	var gear struct {
		Items []struct {
			ID int `json:"id"`
		} `json:"items"`
	}
	_ = json.Unmarshal(request.Raid.Parties[0].Players[0].Equipment, &gear)
	chest := gear.Items[chestIndex].ID
	if marker := os.Getenv("NEEDSIM_TEST_RUNS"); marker != "" {
		file, _ := os.OpenFile(marker, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
		if file != nil {
			fmt.Fprintln(file, chest)
			file.Close()
		}
	}
	if mode == "comparison_slow" {
		time.Sleep(200 * time.Millisecond)
	}
	if (mode == "candidate_error" && chest == 12618) || (mode == "baseline_error" && chest == 11604) {
		os.Exit(42)
	}
	average := 500
	if (mode == "comparison" || mode == "comparison_slow" || mode == "candidate_error") && chest == 12618 {
		average = 550
	}
	for _, item := range gear.Items {
		if item.ID == 900010 && mode == "comparison" {
			average = 560
		}
	}
	data := fmt.Sprintf(`{"iterationsDone":%d,"error":null,"raidMetrics":{"dps":{"avg":%d,"stdev":20},"parties":[{"players":[{"name":%q,"dps":{"avg":%d,"stdev":20}}]}]}}`, iterations, average, request.Raid.Parties[0].Players[0].Name, average)
	switch mode {
	case "embedded_error":
		data = strings.Replace(data, `"error":null`, `"error":{"message":"test initialization error"}`, 1)
	case "partial":
		data = strings.Replace(data, fmt.Sprintf(`"iterationsDone":%d`, iterations), fmt.Sprintf(`"iterationsDone":%d`, iterations-1), 1)
	case "bad_json":
		data = "{"
	case "missing_metrics":
		data = strings.Replace(data, `"dps":{"avg":500,"stdev":20}`, `"dps":{}`, 2)
	case "flood":
		fmt.Print(strings.Repeat("x", 128*1024))
	}
	if err := os.WriteFile(output, []byte(data), 0600); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	os.Exit(0)
}

func helperRunner(t *testing.T) *Runner {
	t.Helper()
	t.Setenv("GORACE", "atexit_sleep_ms=0")
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	lock, err := engine.Pinned()
	if err != nil {
		t.Fatal(err)
	}
	return &Runner{manifest: &engine.Manifest{BinaryPath: executable, Revision: lock.Revision, Target: runtime.GOOS + "/" + runtime.GOARCH, BinarySHA256: "test-process"}, timeout: 3 * time.Second, active: make(chan struct{}, 1)}
}

func TestProcessFailuresAndRecovery(t *testing.T) {
	for mode, code := range map[string]string{"exit": "engine_process_failed", "missing": "engine_result_invalid", "embedded_error": "engine_result_invalid", "partial": "engine_result_invalid", "bad_json": "engine_result_invalid", "missing_metrics": "engine_result_invalid"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("NEEDSIM_TEST_ENGINE", mode)
			runner := helperRunner(t)
			if _, err := runner.Run(context.Background(), fixtureJob(t)); err == nil || err.Code != code {
				t.Fatalf("want %s, got %+v", code, err)
			}
			t.Setenv("NEEDSIM_TEST_ENGINE", "success")
			result, err := runner.Run(context.Background(), fixtureJob(t))
			if err != nil || result.DPS != 500 || result.Uncertainty.StandardError != 2 {
				t.Fatalf("worker did not recover: %+v %+v", result, err)
			}
			if result.Uncertainty.ConfidenceInterval.Lower != 496.08 || result.Uncertainty.ConfidenceInterval.Upper != 503.92 {
				t.Fatalf("incorrect confidence interval: %+v", result.Uncertainty)
			}
			for _, path := range []string{result.Artifacts.Input, result.Artifacts.Result, result.Artifacts.Job, result.Artifacts.Log} {
				if _, err := os.Stat(path); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestDeadlineKillsProcessAndReleasesWorker(t *testing.T) {
	t.Setenv("NEEDSIM_TEST_ENGINE", "sleep")
	runner := helperRunner(t)
	runner.timeout = 50 * time.Millisecond
	started := time.Now()
	if _, err := runner.Run(context.Background(), fixtureJob(t)); err == nil || err.Code != "simulation_timeout" {
		t.Fatalf("want timeout, got %+v", err)
	}
	if time.Since(started) > 3*time.Second {
		t.Fatal("deadline did not bound process lifetime")
	}
	t.Setenv("NEEDSIM_TEST_ENGINE", "success")
	runner.timeout = 3 * time.Second
	if _, err := runner.Run(context.Background(), fixtureJob(t)); err != nil {
		t.Fatalf("worker stuck after timeout: %+v", err)
	}
}

func TestCancellationAndBusyWorker(t *testing.T) {
	t.Setenv("NEEDSIM_TEST_ENGINE", "sleep")
	marker := filepath.Join(t.TempDir(), "started")
	t.Setenv("NEEDSIM_TEST_STARTED", marker)
	runner := helperRunner(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan string, 1)
	job := fixtureJob(t)
	go func() {
		_, err := runner.Run(ctx, job)
		if err == nil {
			done <- "success"
		} else {
			done <- err.Code
		}
	}()
	deadline := time.After(2 * time.Second)
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		if _, err := os.Stat(marker); err == nil {
			break
		}
		select {
		case <-ticker.C:
		case <-deadline:
			t.Fatal("test engine did not start")
		}
	}
	if _, err := runner.Run(context.Background(), job); err == nil || err.Code != "worker_busy" {
		t.Fatalf("want worker_busy, got %+v", err)
	}
	cancel()
	select {
	case code := <-done:
		if code != "simulation_canceled" {
			t.Fatalf("want cancellation, got %s", code)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("canceled process did not exit")
	}
}

func TestMissingInstallationAndBoundedLogs(t *testing.T) {
	if _, err := New(context.Background(), Config{CacheDir: t.TempDir()}); err == nil || err.Code != "worker_unavailable" {
		t.Fatalf("missing worker marked ready: %+v", err)
	}
	t.Setenv("NEEDSIM_TEST_ENGINE", "flood")
	result, err := helperRunner(t).Run(context.Background(), fixtureJob(t))
	if err != nil {
		t.Fatal(err)
	}
	data, fileErr := os.ReadFile(result.Artifacts.Log)
	if fileErr != nil {
		t.Fatal(fileErr)
	}
	if len(data) > maxLogBytes+64 || strings.Count(string(data), "[engine log truncated]") != 1 {
		t.Fatal("process log was not bounded")
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := helperRunner(t).Run(canceled, fixtureJob(t)); err == nil || err.Code != "simulation_canceled" {
		t.Fatalf("canceled context started work: %+v", err)
	}
}

func TestResultRequiresMetricsAndAllowsExplicitZero(t *testing.T) {
	expected, err := validateJob(fixtureJob(t))
	if err != nil {
		t.Fatal(err)
	}
	result := `{"iterationsDone":100,"error":null,"raidMetrics":{"dps":{"avg":0,"stdev":0},"parties":[{"players":[{"name":"NeedSim Fury reference","dps":{"avg":0,"stdev":0}}]}]}}`
	if _, err := readResult([]byte(result), expected); err != nil {
		t.Fatalf("explicit zero DPS rejected: %v", err)
	}
	if _, err := readResult([]byte(strings.ReplaceAll(result, `"dps":{"avg":0,"stdev":0}`, `"dps":{}`)), expected); err == nil {
		t.Fatal("missing metrics became zero DPS")
	}
}

func FuzzWorkerJob(f *testing.F) {
	data, err := os.ReadFile("fixtures/warrior-fury.v1.json")
	if err != nil {
		f.Fatal(err)
	}
	f.Add(data)
	f.Add([]byte(`{"worker_version":1}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		job, err := ReadJob(bytes.NewReader(data))
		if err == nil {
			if _, err := validateJob(job); err != nil {
				t.Fatal(err)
			}
		}
	})
}
