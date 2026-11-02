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

type fakeUpdates struct{ checked int }

func (f *fakeUpdates) Status() httpapi.UpdateStatus {
	return httpapi.UpdateStatus{Configured: true, Current: "1.0.0", Available: "1.1.0"}
}
func (f *fakeUpdates) CheckNow(context.Context) httpapi.UpdateStatus {
	f.checked++
	return f.Status()
}

func TestStatusReportsVersionEngineAndUpdates(t *testing.T) {
	updates := &fakeUpdates{}
	handler := httpapi.NewHandler("1.0.0", httpapi.Options{Update: updates, WorkerError: &protocol.Error{Code: "worker_unavailable", Message: "no engine"}})
	get := httptest.NewRecorder()
	handler.ServeHTTP(get, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:7331/api/v1/status", nil))
	var status httpapi.Status
	if err := json.Unmarshal(get.Body.Bytes(), &status); err != nil || status.Version != "1.0.0" || status.Engine.Ready || status.Update == nil || status.Update.Available != "1.1.0" {
		t.Fatalf("%d %s", get.Code, get.Body.String())
	}
	post := httptest.NewRecorder()
	handler.ServeHTTP(post, httptest.NewRequest(http.MethodPost, "http://127.0.0.1:7331/api/v1/update/check", nil))
	if post.Code != http.StatusOK || updates.checked != 1 {
		t.Fatalf("%d %s", post.Code, post.Body.String())
	}
	cross := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:7331/api/v1/update/check", nil)
	cross.Header.Set("Origin", "http://evil.example")
	blocked := httptest.NewRecorder()
	handler.ServeHTTP(blocked, cross)
	if blocked.Code != http.StatusForbidden || updates.checked != 1 {
		t.Fatalf("a cross-origin check must be refused: %d", blocked.Code)
	}
	none := httptest.NewRecorder()
	httpapi.NewHandler("1.0.0", httpapi.Options{}).ServeHTTP(none, httptest.NewRequest(http.MethodPost, "http://127.0.0.1:7331/api/v1/update/check", nil))
	if none.Code != http.StatusNotFound {
		t.Fatalf("with checks off: %d", none.Code)
	}
}

func TestNetworkAccessNeedsTheTokenAndAnAllowedHost(t *testing.T) {
	handler := httpapi.NewHandler("1.0.0", httpapi.Options{AccessToken: "secret-token-of-enough-length-12345", AllowedHosts: []string{"homeserver"}})
	do := func(method, target string, mutate func(*http.Request)) *httptest.ResponseRecorder {
		request := httptest.NewRequest(method, target, nil)
		if mutate != nil {
			mutate(request)
		}
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		return response
	}
	if r := do(http.MethodGet, "http://192.168.1.10:7331/healthz", nil); r.Code != http.StatusUnauthorized {
		t.Fatalf("without the token: %d", r.Code)
	}
	if r := do(http.MethodGet, "http://192.168.1.10:7331/healthz", func(q *http.Request) { q.Header.Set("Authorization", "Bearer wrong") }); r.Code != http.StatusUnauthorized {
		t.Fatalf("a wrong token: %d", r.Code)
	}
	if r := do(http.MethodGet, "http://192.168.1.10:7331/healthz", func(q *http.Request) { q.Header.Set("Authorization", "Bearer secret-token-of-enough-length-12345") }); r.Code != http.StatusOK {
		t.Fatalf("a bearer token: %d", r.Code)
	}
	// The link sets a cookie and moves to a clean URL; the cookie then works.
	link := do(http.MethodGet, "http://192.168.1.10:7331/?token=secret-token-of-enough-length-12345", nil)
	cookies := link.Result().Cookies()
	if link.Code != http.StatusSeeOther || link.Header().Get("Location") != "/" || len(cookies) != 1 || !cookies[0].HttpOnly || cookies[0].SameSite != http.SameSiteStrictMode {
		t.Fatalf("the link: %d %v", link.Code, cookies)
	}
	if r := do(http.MethodGet, "http://192.168.1.10:7331/healthz", func(q *http.Request) { q.AddCookie(cookies[0]) }); r.Code != http.StatusOK {
		t.Fatalf("the cookie: %d", r.Code)
	}
	if r := do(http.MethodGet, "http://192.168.1.10:7331/?token=wrong", nil); r.Code != http.StatusUnauthorized {
		t.Fatalf("a wrong link: %d", r.Code)
	}
	// A page request without the token gets an explanation, not JSON.
	if r := do(http.MethodGet, "http://192.168.1.10:7331/", func(q *http.Request) { q.Header.Set("Accept", "text/html") }); r.Code != http.StatusUnauthorized || !strings.Contains(r.Body.String(), "access link") {
		t.Fatalf("the page: %d %s", r.Code, r.Body.String())
	}
	// Hosts: private IPs and allowed names pass the host check; public IPs and other names do not, token or not.
	bearer := func(q *http.Request) { q.Header.Set("Authorization", "Bearer secret-token-of-enough-length-12345") }
	for host, want := range map[string]int{"homeserver:7331": 200, "HOMESERVER:7331": 200, "10.1.2.3:7331": 200, "evil.example:7331": 403, "8.8.8.8:7331": 403, "localhost:7331": 200} {
		if r := do(http.MethodGet, "http://"+host+"/healthz", bearer); r.Code != want {
			t.Errorf("host %s: %d, want %d", host, r.Code, want)
		}
	}
	// A page on another origin cannot use the cookie.
	if r := do(http.MethodPost, "http://192.168.1.10:7331/api/v1/update/check", func(q *http.Request) { bearer(q); q.Header.Set("Origin", "http://evil.example") }); r.Code != http.StatusForbidden {
		t.Fatalf("cross origin: %d", r.Code)
	}
}

func TestNoTokenAndLoopbackKeepTheOldBehavior(t *testing.T) {
	handler := httpapi.NewHandler("1.0.0", httpapi.Options{})
	for host, want := range map[string]int{"127.0.0.1:7331": 200, "192.168.1.10:7331": 200, "evil.example:7331": 403} {
		r := httptest.NewRecorder()
		handler.ServeHTTP(r, httptest.NewRequest(http.MethodGet, "http://"+host+"/healthz", nil))
		if r.Code != want {
			t.Errorf("%s: %d, want %d", host, r.Code, want)
		}
	}
}
