package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"needsim/protocol"
	"needsim/service/httpapi"
	"needsim/worker"
)

type baselineTestSimulator struct {
	*dashboardSimulator
}

func (s *baselineTestSimulator) Run(ctx context.Context, job *worker.Job) (*worker.Result, *protocol.Error) {
	return &worker.Result{
		Status:         "complete",
		WorkerVersion:  worker.Version,
		RequestID:      job.RequestID,
		RunID:          "run-baseline-1",
		EngineRevision: "test-rev",
		CharacterLevel: 60,
		Iterations:     1000,
		DPS:            712.5,
		DPSStdev:       24.0,
		Uncertainty: worker.Uncertainty{
			Method:             "normal_approximation",
			StandardError:      0.76,
			ConfidenceLevel:    0.95,
			ConfidenceInterval: worker.Interval{Lower: 711.0, Upper: 714.0},
		},
		Abilities: []worker.Ability{
			{Kind: "spell", Name: "Frostbolt", DPS: 680.0, Casts: 24.5},
		},
		ElapsedMS: 120,
	}, nil
}

func TestCharacterBuilderEndpoints(t *testing.T) {
	handler := httpapi.NewHandler("dev", httpapi.Options{DisableRemoteItems: true})

	// Metadata works without a built engine.
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:7331/api/v1/character-builder", nil))
	if res.Code != http.StatusOK {
		t.Fatalf("expected 200 for GET /api/v1/character-builder, got %d: %s", res.Code, res.Body.String())
	}
	var meta worker.CharacterBuilderData
	if err := json.Unmarshal(res.Body.Bytes(), &meta); err != nil {
		t.Fatal(err)
	}
	if len(meta.Classes) != 9 || len(meta.Specs) < 20 || len(meta.Races) != 8 {
		t.Fatalf("unexpected character builder metadata: classes=%d specs=%d races=%d", len(meta.Classes), len(meta.Specs), len(meta.Races))
	}

	// Build export works offline too (no candidate).
	reqBody := bytes.NewBufferString(`{"class":"MAGE","rotation":"arcane","race_id":7,"gear_mode":"reference"}`)
	postReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:7331/api/v1/character-builder/export", reqBody)
	postReq.Header.Set("Content-Type", "application/json")
	postRes := httptest.NewRecorder()
	handler.ServeHTTP(postRes, postReq)
	if postRes.Code != http.StatusOK {
		t.Fatalf("expected 200 for POST /api/v1/character-builder/export, got %d: %s", postRes.Code, postRes.Body.String())
	}
	var built worker.CharacterBuildResponse
	if err := json.Unmarshal(postRes.Body.Bytes(), &built); err != nil {
		t.Fatal(err)
	}
	if built.Export == nil || built.Export.Character.Class != "MAGE" || built.Export.Character.RaceID != 7 || built.Rotation != "arcane" {
		t.Fatalf("unexpected built character: %+v", built)
	}
	if valErr := built.Export.Validate(); valErr != nil {
		t.Fatalf("built export failed validation: %v", valErr)
	}
}

func TestSimulateExportQueuesBaselineJobAndHistory(t *testing.T) {
	sim := &baselineTestSimulator{dashboardSimulator: fastSimulator()}
	server := httptest.NewServer(httpapi.NewHandler("dev", httpapi.Options{Worker: sim, DisableRemoteItems: true}))
	defer server.Close()

	// Build a reference Mage export via the API.
	buildRes, err := http.Post(server.URL+"/api/v1/character-builder/export", "application/json",
		bytes.NewBufferString(`{"class":"MAGE","rotation":"frost","race_id":5}`))
	if err != nil {
		t.Fatal(err)
	}
	defer buildRes.Body.Close()
	if buildRes.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 from character-builder/export, got %d", buildRes.StatusCode)
	}
	var built worker.CharacterBuildResponse
	if err := json.NewDecoder(buildRes.Body).Decode(&built); err != nil {
		t.Fatal(err)
	}
	exportJSON, err := json.Marshal(built.Export)
	if err != nil {
		t.Fatal(err)
	}

	// Queue a baseline simulation job (no candidate drop).
	simRes, err := http.Post(server.URL+"/api/v1/simulate-export?rotation="+built.Rotation+"&preset="+built.Preset,
		"application/json", bytes.NewReader(exportJSON))
	if err != nil {
		t.Fatal(err)
	}
	defer simRes.Body.Close()
	if simRes.StatusCode != http.StatusAccepted {
		t.Fatalf("expected 202 from simulate-export, got %d", simRes.StatusCode)
	}
	var accepted httpapi.ImportResponse
	if err := json.NewDecoder(simRes.Body).Decode(&accepted); err != nil {
		t.Fatal(err)
	}
	if accepted.Job.Kind != "baseline" {
		t.Fatalf("expected job kind baseline, got %q", accepted.Job.Kind)
	}

	final := waitTerminal(t, server.URL)
	if final.State != "complete" || final.Baseline == nil || final.Baseline.Result == nil || final.Baseline.Result.DPS <= 0 {
		t.Fatalf("expected completed baseline job, got %+v", final)
	}

	entries := historyEntries(t, server.URL)
	if len(entries) == 0 || entries[0].Kind != "baseline" || entries[0].BaselineDPS == nil || !entries[0].Loadable {
		t.Fatalf("expected loadable baseline history entry, got %+v", entries)
	}
}
