package httpapi_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"needsim/protocol"
	"needsim/service/httpapi"
)

func TestHealth(t *testing.T) {
	request := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:7331/healthz", nil)
	response := httptest.NewRecorder()
	httpapi.NewHandler("test-version", httpapi.Options{}).ServeHTTP(response, request)
	var health httpapi.Health
	if err := json.Unmarshal(response.Body.Bytes(), &health); err != nil {
		t.Fatal(err)
	}
	if response.Code != http.StatusOK || health.Status != "ok" || health.Version != "test-version" || health.SimulationAvailable {
		t.Fatalf("unexpected health: %d %+v", response.Code, health)
	}
}

func TestValidationEndpoint(t *testing.T) {
	fixture, err := os.ReadFile("../../fixtures/warrior-request.v1.json")
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name, method, path, body, mediaType, host, origin string
		status                                            int
		code                                              string
	}{
		{"valid", "POST", "/api/v1/validate", string(fixture), "application/json", "", "", 200, ""},
		{"JSON charset", "POST", "/api/v1/validate", string(fixture), "application/json; charset=utf-8", "", "", 200, ""},
		{"same browser origin", "POST", "/api/v1/validate", string(fixture), "application/json", "", "http://127.0.0.1:7331", 200, ""},
		{"unsupported version", "POST", "/api/v1/validate", `{"protocol_version":2}`, "application/json", "", "", 422, "unsupported_protocol_version"},
		{"incomplete snapshot", "POST", "/api/v1/validate", strings.Replace(string(fixture), `"complete": true`, `"complete": false`, 1), "application/json", "", "", 422, "incomplete_snapshot"},
		{"invalid JSON", "POST", "/api/v1/validate", "{", "application/json", "", "", 400, "invalid_json"},
		{"too large", "POST", "/api/v1/validate", strings.Repeat(" ", protocol.MaxRequestBytes+1), "application/json", "", "", 413, "request_too_large"},
		{"surrounding whitespace", "POST", "/api/v1/validate", "\r\n\t  " + string(fixture) + "  \n\r\n", "application/json", "", "", 200, ""},
		{"truncated export", "POST", "/api/v1/validate", string(fixture)[:len(fixture)/2], "application/json", "", "", 400, "invalid_json"},
		{"two documents", "POST", "/api/v1/validate", string(fixture) + string(fixture), "application/json", "", "", 400, "invalid_json"},
		{"empty body", "POST", "/api/v1/validate", "", "application/json", "", "", 400, "invalid_json"},
		{"missing content type", "POST", "/api/v1/validate", string(fixture), "", "", "", 415, "unsupported_media_type"},
		{"wrong content type", "POST", "/api/v1/validate", string(fixture), "text/plain", "", "", 415, "unsupported_media_type"},
		{"wrong validation method", "GET", "/api/v1/validate", "", "", "", "", 405, "method_not_allowed"},
		{"wrong health method", "POST", "/healthz", "", "", "", "", 405, "method_not_allowed"},
		{"unknown endpoint", "GET", "/missing", "", "", "", "", 404, "not_found"},
		{"nonlocal host", "POST", "/api/v1/validate", string(fixture), "application/json", "example.com:7331", "", 403, "forbidden"},
		{"external browser origin", "POST", "/api/v1/validate", string(fixture), "application/json", "", "https://example.com", 403, "forbidden"},
		{"null browser origin", "POST", "/api/v1/validate", string(fixture), "application/json", "", "null", 403, "forbidden"},
		{"different local origin", "POST", "/api/v1/validate", string(fixture), "application/json", "", "http://127.0.0.1:9999", 403, "forbidden"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			request := httptest.NewRequest(tt.method, "http://127.0.0.1:7331"+tt.path, strings.NewReader(tt.body))
			if tt.host != "" {
				request.Host = tt.host
			}
			if tt.origin != "" {
				request.Header.Set("Origin", tt.origin)
			}
			if tt.mediaType != "" {
				request.Header.Set("Content-Type", tt.mediaType)
			}
			response := httptest.NewRecorder()
			httpapi.NewHandler("test", httpapi.Options{}).ServeHTTP(response, request)
			if response.Code != tt.status {
				t.Fatalf("want %d, got %d: %s", tt.status, response.Code, response.Body.String())
			}
			if !strings.HasPrefix(response.Header().Get("Content-Type"), "application/json") {
				t.Fatal("response is not JSON")
			}
			if tt.code != "" {
				var result protocol.ErrorResponse
				if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
					t.Fatal(err)
				}
				if result.Error == nil || result.Error.Code != tt.code {
					t.Fatalf("want %s, got %s", tt.code, response.Body.String())
				}
			} else {
				var result protocol.ValidationResult
				if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
					t.Fatal(err)
				}
				if !result.Valid || result.RequestID != "fixture-need-001" || result.SimulationAvailable {
					t.Fatalf("unexpected result: %+v", result)
				}
			}
		})
	}
}

func TestLocalHostVariants(t *testing.T) {
	for _, host := range []string{"localhost:7331", "127.0.0.1:7331", "[::1]:7331"} {
		t.Run(host, func(t *testing.T) {
			request := httptest.NewRequest("GET", "http://"+host+"/healthz", nil)
			response := httptest.NewRecorder()
			httpapi.NewHandler("test", httpapi.Options{}).ServeHTTP(response, request)
			if response.Code != 200 {
				t.Fatalf("local host rejected: %d", response.Code)
			}
		})
	}
}
