package httpapi_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"needsim/protocol"
	"needsim/service/httpapi"
)

func getStoredExport(t *testing.T, base, id string) (int, httpapi.StoredExport, *protocol.Error) {
	t.Helper()
	response, err := http.Get(base + "/api/v1/comparison-jobs/" + id + "/export")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	data, _ := io.ReadAll(response.Body)
	var stored httpapi.StoredExport
	if response.StatusCode == http.StatusOK {
		if err := json.Unmarshal(data, &stored); err != nil {
			t.Fatalf("%v: %s", err, data)
		}
		return response.StatusCode, stored, nil
	}
	var envelope protocol.ErrorResponse
	if err := json.Unmarshal(data, &envelope); err != nil || envelope.Error == nil {
		t.Fatalf("status %d without an error envelope: %s", response.StatusCode, data)
	}
	return response.StatusCode, stored, envelope.Error
}

func historyEntries(t *testing.T, base string) []httpapi.HistoryEntry {
	t.Helper()
	response, err := http.Get(base + "/api/v1/comparison-jobs?limit=20")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var history struct{ Jobs []httpapi.HistoryEntry }
	if err := json.NewDecoder(response.Body).Decode(&history); err != nil {
		t.Fatal(err)
	}
	return history.Jobs
}

// The dashboard's Load: an imported comparison hands back its export and settings; sending that export again with the
// same settings shows the earlier comparison, with other settings it runs as a new one, and a fixture run has nothing
// to load.
func TestAStoredExportLoadsAndRunsAgainWithOtherSettings(t *testing.T) {
	server := dashboardServer(t, pinnedSimulator(t))
	options := `{"duration_seconds":120,"debuffs":["sunderArmor"]}`
	first := postImport(t, server.URL, importQuery+"&options="+url.QueryEscape(options), exportBody(t, nil))
	if first.status != 202 {
		t.Fatalf("first import: %d %+v", first.status, first.failure)
	}
	waitTerminal(t, server.URL)

	status, stored, failure := getStoredExport(t, server.URL, first.response.Job.ID)
	if status != 200 || stored.Rotation != "fury" || stored.Preset != "fury-reference-v1" || stored.Options == nil ||
		stored.Options.DurationSeconds != 120 || strings.Join(stored.Options.Debuffs, ",") != "sunderArmor" || len(stored.Export) == 0 {
		t.Fatalf("stored export: %d %+v %+v", status, stored, failure)
	}
	var parsed map[string]any
	if err := json.Unmarshal(stored.Export, &parsed); err != nil || parsed["request_id"] == nil {
		t.Fatalf("the stored export is not an export: %v %s", err, stored.Export)
	}

	// The loaded export with its own settings is the same import: the earlier comparison, nothing new.
	same := postImport(t, server.URL, importQuery+"&options="+url.QueryEscape(options), stored.Export)
	if same.status != 200 || !same.response.Duplicate || same.response.Job.ID != first.response.Job.ID {
		t.Fatalf("the loaded export with unchanged settings must be a duplicate: %d %+v", same.status, same.failure)
	}
	// With another rotation's preset or other options it is a new comparison, kept beside the first.
	rerun := postImport(t, server.URL, importQuery+"&options="+url.QueryEscape(`{"duration_seconds":180}`), stored.Export)
	if rerun.status != 202 || rerun.response.Duplicate || rerun.response.Job.ID == first.response.Job.ID {
		t.Fatalf("the loaded export with other settings must run again: %d %+v", rerun.status, rerun.failure)
	}
	waitTerminal(t, server.URL)
	// Another export under the same session and request IDs is still refused.
	changed := postImport(t, server.URL, importQuery, exportBody(t, func(e map[string]any) { e["captured_at"] = "2026-11-01T10:00:00Z" }))
	if changed.status != 409 || changed.failure.Code != "import_conflict" {
		t.Fatalf("a different export under the same IDs must conflict: %d %+v", changed.status, changed.failure)
	}

	fixture := submitDashboardJob(t, server.URL)
	waitTerminal(t, server.URL)
	loadable := map[string]bool{}
	for _, entry := range historyEntries(t, server.URL) {
		loadable[entry.ID] = entry.Loadable
	}
	if !loadable[first.response.Job.ID] || !loadable[rerun.response.Job.ID] || loadable[fixture.ID] || len(loadable) != 3 {
		t.Fatalf("history loadable flags: %v", loadable)
	}
	if status, _, failure := getStoredExport(t, server.URL, fixture.ID); status != 404 || failure.Code != "export_not_kept" {
		t.Fatalf("a fixture run has no export: %d %+v", status, failure)
	}
	if status, _, failure := getStoredExport(t, server.URL, "missing"); status != 404 || failure.Code != "job_not_found" {
		t.Fatalf("an unknown comparison: %d %+v", status, failure)
	}
}
