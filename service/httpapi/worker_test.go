package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"needsim/protocol"
	"needsim/service/httpapi"
	"needsim/worker"
)

type simulatorStub struct {
	info    worker.Info
	failure *protocol.Error
	calls   int
}

func (s *simulatorStub) Info() worker.Info { return s.info }
func (s *simulatorStub) ComparisonFromExport(request *protocol.Request, _ worker.ExportSettings) (*worker.PlacementComparison, *protocol.Error) {
	return &worker.PlacementComparison{ComparisonVersion: 2, RequestID: request.RequestID}, nil
}
func (s *simulatorStub) ComparePlacements(ctx context.Context, request *worker.PlacementComparison) (*worker.PlacementResult, *protocol.Error) {
	s.calls++
	if ctx.Err() != nil {
		return nil, &protocol.Error{Code: "simulation_canceled", Message: "Canceled."}
	}
	if s.failure != nil {
		return nil, s.failure
	}
	return &worker.PlacementResult{Status: "complete", ComparisonVersion: 2, RequestID: request.RequestID,
		Baseline: &worker.Result{Status: "complete"}, Variants: []worker.PlacementVariant{{Placement: "chest", Result: &worker.Result{Status: "complete"}}}}, nil
}
func (s *simulatorStub) Compare(ctx context.Context, request *worker.Comparison) (*worker.ComparisonResult, *protocol.Error) {
	s.calls++
	if ctx.Err() != nil {
		return nil, &protocol.Error{Code: "simulation_canceled", Message: "Canceled."}
	}
	if s.failure != nil {
		return nil, s.failure
	}
	return &worker.ComparisonResult{Status: "complete", ComparisonVersion: 1, RequestID: request.RequestID}, nil
}
func (s *simulatorStub) Run(ctx context.Context, job *worker.Job) (*worker.Result, *protocol.Error) {
	s.calls++
	if ctx.Err() != nil {
		return nil, &protocol.Error{Code: "simulation_canceled", Message: "Canceled."}
	}
	if s.failure != nil {
		return nil, s.failure
	}
	return &worker.Result{Status: "complete", WorkerVersion: 1, RequestID: job.RequestID, Iterations: 100, DPS: 500, EngineRevision: job.EngineRevision}, nil
}

func nativeFixture(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile("../../worker/fixtures/warrior-fury.v1.json")
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestConnectedWorkerHealthAndInformation(t *testing.T) {
	stub := &simulatorStub{info: worker.Info{WorkerVersion: 1, EngineRevision: "test-revision", CharacterLevel: 60}}
	handler := httpapi.NewHandler("test", httpapi.Options{Worker: stub})
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest("GET", "http://127.0.0.1:7331/healthz", nil))
	var health httpapi.Health
	if err := json.Unmarshal(response.Body.Bytes(), &health); err != nil {
		t.Fatal(err)
	}
	if response.Code != 200 || !health.SimulationAvailable || health.Worker == nil || health.Worker.EngineRevision != "test-revision" {
		t.Fatalf("incorrect readiness: %s", response.Body.String())
	}
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest("GET", "http://127.0.0.1:7331/api/v1/worker", nil))
	var info worker.Info
	if err := json.Unmarshal(response.Body.Bytes(), &info); err != nil {
		t.Fatal(err)
	}
	if response.Code != 200 || info.EngineRevision != "test-revision" {
		t.Fatalf("incorrect worker info: %s", response.Body.String())
	}
}

func TestSimulationEndpoint(t *testing.T) {
	fixture := nativeFixture(t)
	tests := []struct {
		name, method, body, mediaType, origin string
		failure                               *protocol.Error
		status                                int
		code                                  string
		calls                                 int
	}{
		{"valid", "POST", fixture, "application/json", "", nil, 200, "", 1},
		{"wrong method", "GET", "", "", "", nil, 405, "method_not_allowed", 0},
		{"wrong media type", "POST", fixture, "text/plain", "", nil, 415, "unsupported_media_type", 0},
		{"malformed JSON", "POST", "{", "application/json", "", nil, 400, "invalid_json", 0},
		{"unknown version", "POST", strings.Replace(fixture, `"worker_version": 1`, `"worker_version": 2`, 1), "application/json", "", nil, 422, "unsupported_worker_version", 0},
		{"unknown native field", "POST", strings.Replace(fixture, `"simOptions": {`, `"simOptions": {"typo":true,`, 1), "application/json", "", nil, 422, "invalid_native_input", 0},
		{"external origin", "POST", fixture, "application/json", "https://example.com", nil, 403, "forbidden", 0},
		{"busy", "POST", fixture, "application/json", "", &protocol.Error{Code: "worker_busy", Message: "Busy."}, 503, "worker_busy", 1},
		{"timeout", "POST", fixture, "application/json", "", &protocol.Error{Code: "simulation_timeout", Message: "Timeout."}, 504, "simulation_timeout", 1},
		{"process failure", "POST", fixture, "application/json", "", &protocol.Error{Code: "engine_process_failed", Message: "Failed."}, 502, "engine_process_failed", 1},
		{"invalid result", "POST", fixture, "application/json", "", &protocol.Error{Code: "engine_result_invalid", Message: "Invalid."}, 502, "engine_result_invalid", 1},
		{"disk failure", "POST", fixture, "application/json", "", &protocol.Error{Code: "worker_io_error", Message: "Disk error."}, 500, "worker_io_error", 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stub := &simulatorStub{failure: tt.failure}
			request := httptest.NewRequest(tt.method, "http://127.0.0.1:7331/api/v1/simulate", strings.NewReader(tt.body))
			request.Header.Set("Content-Type", tt.mediaType)
			if tt.origin != "" {
				request.Header.Set("Origin", tt.origin)
			}
			response := httptest.NewRecorder()
			httpapi.NewHandler("test", httpapi.Options{Worker: stub}).ServeHTTP(response, request)
			if response.Code != tt.status || stub.calls != tt.calls {
				t.Fatalf("status %d, calls %d: %s", response.Code, stub.calls, response.Body.String())
			}
			if tt.code != "" {
				var failure protocol.ErrorResponse
				if err := json.Unmarshal(response.Body.Bytes(), &failure); err != nil {
					t.Fatal(err)
				}
				if failure.Error == nil || failure.Error.Code != tt.code {
					t.Fatalf("wrong error: %s", response.Body.String())
				}
			} else {
				var result worker.Result
				if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
					t.Fatal(err)
				}
				if result.Status != "complete" || result.RequestID != "warrior-fury-reference-v1" {
					t.Fatalf("bad result: %+v", result)
				}
			}
			if tt.code == "worker_busy" && response.Header().Get("Retry-After") == "" {
				t.Fatal("busy response has no retry hint")
			}
		})
	}
}

func TestMissingWorkerAndClientCancellation(t *testing.T) {
	handler := httpapi.NewHandler("test", httpapi.Options{WorkerError: &protocol.Error{Code: "worker_unavailable", Message: "Missing engine."}})
	for _, path := range []string{"/api/v1/worker", "/api/v1/simulate", "/api/v1/compare"} {
		method := "GET"
		if path != "/api/v1/worker" {
			method = "POST"
		}
		request := httptest.NewRequest(method, "http://127.0.0.1:7331"+path, strings.NewReader(nativeFixture(t)))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != http.StatusServiceUnavailable {
			t.Fatalf("missing worker accepted a job: %s", response.Body.String())
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	stub := &simulatorStub{}
	request := httptest.NewRequest("POST", "http://127.0.0.1:7331/api/v1/simulate", strings.NewReader(nativeFixture(t))).WithContext(ctx)
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	httpapi.NewHandler("test", httpapi.Options{Worker: stub}).ServeHTTP(response, request)
	if response.Code != 408 || stub.calls != 1 {
		t.Fatalf("client context was not propagated: %d %s", response.Code, response.Body.String())
	}
}

func (s *simulatorStub) ConsumableChoices() ([]worker.ConsumableSlot, []worker.ConsumableOption, *protocol.Error) {
	return []worker.ConsumableSlot{{Field: "flaskId", Label: "Flask"}}, []worker.ConsumableOption{{ID: 13512, Name: "Flask of Supreme Power", Slots: []string{"flaskId"}}}, nil
}

func (s *simulatorStub) SearchItems(worker.ItemSearchFilter) ([]worker.CatalogItemView, *protocol.Error) {
	return []worker.CatalogItemView{}, nil
}

func (s *simulatorStub) ItemEnchants(string, int) ([]worker.CatalogEnchantView, *protocol.Error) {
	return []worker.CatalogEnchantView{}, nil
}

func (s *simulatorStub) ItemTooltip(itemID, _, _ int) (*worker.ItemTooltip, *protocol.Error) {
	return &worker.ItemTooltip{
		ItemID: itemID, Name: "Stub Item", Quality: "rare", Source: "catalog",
		Rows: []worker.TooltipRow{{Left: []worker.TooltipSpan{{Text: "Stub Item", Class: "q3 bold"}}}},
	}, nil
}

func (s *simulatorStub) InspectExport(*protocol.Request) (*worker.ExportInspection, *protocol.Error) {
	return &worker.ExportInspection{}, nil
}

func (s *simulatorStub) EstimateBulk(context.Context, *worker.BulkRequest) (*worker.BulkEstimate, *protocol.Error) {
	return &worker.BulkEstimate{Combinations: 2, MaxCombinations: worker.DefaultBulkMaxCombinations}, nil
}

func (s *simulatorStub) ValidateBulk(context.Context, *worker.BulkRequest) (*worker.BulkEstimate, *protocol.Error) {
	return &worker.BulkEstimate{Combinations: 2, MaxCombinations: worker.DefaultBulkMaxCombinations}, nil
}

func (s *simulatorStub) RunBulk(context.Context, *worker.BulkRequest, func(worker.BulkProgress)) (*worker.BulkResult, *protocol.Error) {
	return &worker.BulkResult{Status: "complete", TopResults: []worker.BulkRankedLoadout{{Rank: 1, DPS: 500}}}, nil
}

func (s *simulatorStub) BaselineFromExport(request *protocol.Request, _ worker.ExportSettings) (*worker.BaselineJob, *protocol.Error) {
	return &worker.BaselineJob{
		Job: &worker.Job{WorkerVersion: worker.Version, RequestID: request.RequestID, CharacterLevel: 60},
	}, nil
}

func (s *simulatorStub) BuildCharacterExport(req *worker.CharacterBuildRequest) (*worker.CharacterBuildResponse, *protocol.Error) {
	return worker.BuildCharacterExportOffline(req)
}
