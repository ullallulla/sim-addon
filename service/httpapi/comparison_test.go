package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"needsim/protocol"
	"needsim/service/httpapi"
	"needsim/worker"
)

func TestComparisonEndpoint(t *testing.T) {
	data, err := os.ReadFile("../../worker/fixtures/warrior-chest.v1.json")
	if err != nil {
		t.Fatal(err)
	}
	fixture := string(data)
	for _, tt := range []struct {
		name, method, body, media, origin, host string
		failure                                 *protocol.Error
		status                                  int
		code                                    string
		calls                                   int
	}{
		{"valid", "POST", fixture, "application/json", "", "127.0.0.1:7331", nil, 200, "", 1},
		{"method", "GET", "", "", "", "127.0.0.1:7331", nil, 405, "method_not_allowed", 0},
		{"media", "POST", fixture, "text/plain", "", "127.0.0.1:7331", nil, 415, "unsupported_media_type", 0},
		{"malformed", "POST", "{", "application/json", "", "127.0.0.1:7331", nil, 400, "invalid_json", 0},
		{"oversized", "POST", strings.Repeat(" ", protocol.MaxRequestBytes+1), "application/json", "", "127.0.0.1:7331", nil, 413, "request_too_large", 0},
		{"version", "POST", strings.Replace(fixture, `"comparison_version": 1`, `"comparison_version": 2`, 1), "application/json", "", "127.0.0.1:7331", nil, 422, "unsupported_comparison_version", 0},
		{"slot", "POST", strings.Replace(fixture, `"slot": "chest"`, `"slot": "head"`, 1), "application/json", "", "127.0.0.1:7331", nil, 422, "invalid_armor_candidate", 0},
		{"external origin", "POST", fixture, "application/json", "https://example.com", "127.0.0.1:7331", nil, 403, "forbidden", 0},
		{"external host", "POST", fixture, "application/json", "", "example.com", nil, 403, "forbidden", 0},
		{"busy", "POST", fixture, "application/json", "", "127.0.0.1:7331", &protocol.Error{Code: "worker_busy"}, 503, "worker_busy", 1},
		{"timeout", "POST", fixture, "application/json", "", "127.0.0.1:7331", &protocol.Error{Code: "simulation_timeout"}, 504, "simulation_timeout", 1},
		{"candidate failed", "POST", fixture, "application/json", "", "127.0.0.1:7331", &protocol.Error{Code: "engine_process_failed"}, 502, "engine_process_failed", 1},
		{"bad comparison result", "POST", fixture, "application/json", "", "127.0.0.1:7331", &protocol.Error{Code: "comparison_result_invalid"}, 502, "comparison_result_invalid", 1},
		{"unsupported item", "POST", fixture, "application/json", "", "127.0.0.1:7331", &protocol.Error{Code: "unsupported_armor_candidate"}, 422, "unsupported_armor_candidate", 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			stub := &simulatorStub{failure: tt.failure}
			request := httptest.NewRequest(tt.method, "http://"+tt.host+"/api/v1/compare", strings.NewReader(tt.body))
			request.Header.Set("Content-Type", tt.media)
			if tt.origin != "" {
				request.Header.Set("Origin", tt.origin)
			}
			response := httptest.NewRecorder()
			httpapi.NewHandler("test", httpapi.Options{Worker: stub}).ServeHTTP(response, request)
			if response.Code != tt.status || stub.calls != tt.calls {
				t.Fatalf("status %d calls %d: %s", response.Code, stub.calls, response.Body.String())
			}
			if tt.code != "" {
				var failure protocol.ErrorResponse
				if err := json.Unmarshal(response.Body.Bytes(), &failure); err != nil {
					t.Fatal(err)
				}
				if failure.Error == nil || failure.Error.Code != tt.code {
					t.Fatal(response.Body.String())
				}
			} else {
				var result worker.ComparisonResult
				if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
					t.Fatal(err)
				}
				if result.Status != "complete" || result.RequestID != "warrior-chest-reference-v1" {
					t.Fatal(response.Body.String())
				}
			}
			if tt.code == "worker_busy" && response.Header().Get("Retry-After") == "" {
				t.Fatal("no retry hint")
			}
		})
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	request := httptest.NewRequest("POST", "http://127.0.0.1:7331/api/v1/compare", strings.NewReader(fixture)).WithContext(ctx)
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	httpapi.NewHandler("test", httpapi.Options{Worker: &simulatorStub{}}).ServeHTTP(response, request)
	if response.Code != 408 {
		t.Fatal("cancellation context not propagated")
	}
}
