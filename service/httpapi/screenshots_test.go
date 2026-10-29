package httpapi_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"needsim/screenshots"
	"needsim/service/httpapi"
)

func TestScreenshotEndpointDisabledAndOriginProtection(t *testing.T) {
	handler := httpapi.NewHandler("test", httpapi.Options{})
	for _, test := range []struct {
		method, origin string
		status         int
	}{
		{"GET", "", 200}, {"POST", "", 405}, {"GET", "https://example.org", 403},
	} {
		request := httptest.NewRequest(test.method, "http://127.0.0.1:7331/api/v1/screenshots", nil)
		request.Header.Set("Origin", test.origin)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != test.status {
			t.Fatalf("%s %s: %d %s", test.method, test.origin, response.Code, response.Body.String())
		}
		if test.status == http.StatusOK {
			var status screenshots.Status
			if err := json.Unmarshal(response.Body.Bytes(), &status); err != nil || status.State != "disabled" || status.Latest != nil {
				t.Fatalf("disabled status: %s %v", response.Body.String(), err)
			}
		}
	}
}

func TestScreenshotFolderToHTTPDoesNotCreateSimulationJobs(t *testing.T) {
	directory := t.TempDir()
	receiver, err := screenshots.New(t.Context(), screenshots.Config{Directory: directory})
	if err != nil {
		t.Fatal(err)
	}
	defer receiver.Close()
	worker := &simulatorStub{}
	handler := httpapi.NewHandler("test", httpapi.Options{Context: t.Context(), Screenshots: receiver, Worker: worker})
	readStatus := func() screenshots.Status {
		t.Helper()
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest("GET", "http://127.0.0.1:7331/api/v1/screenshots", nil))
		var status screenshots.Status
		if err := json.Unmarshal(response.Body.Bytes(), &status); err != nil || response.Code != http.StatusOK {
			t.Fatalf("screenshot status: %s %v", response.Body.String(), err)
		}
		return status
	}
	data, err := os.ReadFile("../../screenshots/testdata/needsim-test.jpg")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"test.jpg", "duplicate.jpg"} {
		if err := os.WriteFile(filepath.Join(directory, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	deadline := time.Now().Add(8 * time.Second)
	for {
		status := readStatus()
		if status.Pending == 0 && status.Received == 1 && status.Duplicates == 1 {
			if status.Latest.Payload != screenshots.TestPayload || status.Directory != directory {
				t.Fatalf("wrong receipt: %+v", status)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("receipt not published: %+v", status)
		}
		time.Sleep(10 * time.Millisecond)
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest("GET", "http://127.0.0.1:7331/api/v1/comparison-jobs/latest", nil))
	if !bytes.Contains(response.Body.Bytes(), []byte(`"job":null`)) || worker.calls != 0 {
		t.Fatalf("screenshot started a simulation: %s, calls=%d", response.Body.String(), worker.calls)
	}
}
