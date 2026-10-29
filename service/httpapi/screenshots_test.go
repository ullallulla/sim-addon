package httpapi_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/makiuchi-d/gozxing"
	"github.com/makiuchi-d/gozxing/qrcode"
	"needsim/protocol"
	"needsim/screenshots"
	"needsim/service/httpapi"
	"needsim/transport"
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

func snapshotPNG(t *testing.T, payload string) []byte {
	t.Helper()
	matrix, err := qrcode.NewQRCodeWriter().EncodeWithoutHint(payload, gozxing.BarcodeFormat_QR_CODE, 480, 480)
	if err != nil {
		t.Fatal(err)
	}
	img := image.NewGray(image.Rect(0, 0, matrix.GetWidth(), matrix.GetHeight()))
	for y := range matrix.GetHeight() {
		for x := range matrix.GetWidth() {
			value := uint8(255)
			if matrix.Get(x, y) {
				value = 0
			}
			img.SetGray(x, y, color.Gray{Y: value})
		}
	}
	var data bytes.Buffer
	if err := png.Encode(&data, img); err != nil {
		t.Fatal(err)
	}
	return data.Bytes()
}

func TestMultipartSnapshotAPIAndNoSimulation(t *testing.T) {
	directory := t.TempDir()
	receiver, err := screenshots.New(t.Context(), screenshots.Config{Directory: directory})
	if err != nil {
		t.Fatal(err)
	}
	defer receiver.Close()
	stub := &simulatorStub{}
	handler := httpapi.NewHandler("test", httpapi.Options{Context: t.Context(), Screenshots: receiver, Worker: stub})
	get := func() *transport.Snapshot {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest("GET", "http://127.0.0.1:7331/api/v1/snapshots/latest", nil))
		var body struct {
			Snapshot *transport.Snapshot `json:"snapshot"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil || response.Code != 200 {
			t.Fatalf("snapshot endpoint: %s %v", response.Body.String(), err)
		}
		return body.Snapshot
	}
	if get() != nil {
		t.Fatal("unexpected initial snapshot")
	}
	data, err := os.ReadFile("../../fixtures/warrior-export.v1.json")
	if err != nil {
		t.Fatal(err)
	}
	var request protocol.Request
	if err := json.Unmarshal(data, &request); err != nil {
		t.Fatal(err)
	}
	frames, err := transport.Split(data, request.SessionID, request.RequestID)
	if err != nil {
		t.Fatal(err)
	}
	for index, frame := range frames {
		if err := os.WriteFile(filepath.Join(directory, fmt.Sprintf("frame-%02d.png", index)), snapshotPNG(t, frame), 0600); err != nil {
			t.Fatal(err)
		}
	}
	deadline := time.Now().Add(8 * time.Second)
	for get() == nil {
		if time.Now().After(deadline) {
			t.Fatal("no multipart snapshot received")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if snapshot := get(); snapshot.State != "complete" || snapshot.RequestID != request.RequestID || stub.calls != 0 {
		t.Fatalf("unexpected snapshot or sim call: %+v", snapshot)
	}
	for _, test := range []struct {
		method, origin string
		status         int
	}{{"POST", "", 405}, {"GET", "https://example.org", 403}} {
		request := httptest.NewRequest(test.method, "http://127.0.0.1:7331/api/v1/snapshots/latest", nil)
		request.Header.Set("Origin", test.origin)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != test.status {
			t.Fatalf("snapshot origin/method: %d", response.Code)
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
