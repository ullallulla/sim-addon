package httpapi_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

// The example export is a real addon export: it imports, and its comparison and History row say it is the example.
func TestTheExampleExportImportsAndIsMarked(t *testing.T) {
	server := dashboardServer(t, fastSimulator())
	response, err := http.Get(server.URL + "/api/v1/example-export")
	if err != nil {
		t.Fatal(err)
	}
	var example struct{ Export json.RawMessage }
	if err := json.NewDecoder(response.Body).Decode(&example); err != nil || len(example.Export) == 0 {
		t.Fatalf("example export: %v", err)
	}
	response.Body.Close()
	accepted := postImport(t, server.URL, importQuery, example.Export)
	if accepted.status != 202 || accepted.response.Job.Import == nil || !accepted.response.Job.Import.Example {
		t.Fatalf("the example must import and be marked: %d %+v", accepted.status, accepted.failure)
	}
	waitTerminal(t, server.URL)
	other := postImport(t, server.URL, importQuery, exportBody(t, withRequestID("not-the-example")))
	if other.status != 202 || other.response.Job.Import.Example {
		t.Fatalf("another export must not be marked: %d", other.status)
	}
	waitTerminal(t, server.URL)
	marked := map[string]bool{}
	for _, entry := range historyEntries(t, server.URL) {
		marked[entry.ID] = entry.Example
	}
	if !marked[accepted.response.Job.ID] || marked[other.response.Job.ID] {
		t.Fatalf("history example flags: %v", marked)
	}
	page, err := http.Get(server.URL + "/guide")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(page.Body)
	page.Body.Close()
	if page.StatusCode != 200 || !strings.HasPrefix(page.Header.Get("Content-Type"), "text/html") || !bytes.Contains(body, []byte("<h1>")) {
		t.Fatalf("guide: %d %s", page.StatusCode, page.Header.Get("Content-Type"))
	}
}
