package httpapi_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"needsim/fixtures"
	"needsim/protocol"
	"needsim/service/httpapi"
	"needsim/worker"
)

type bulkTestSimulator struct {
	dashboardSimulator
	progressFn func(func(worker.BulkProgress))
}

func (s *bulkTestSimulator) SearchItems(f worker.ItemSearchFilter) ([]worker.CatalogItemView, *protocol.Error) {
	return []worker.CatalogItemView{{ItemID: 12618, Name: "Enchanted Thorium Breastplate", Quality: "rare", Slot: f.Slot, ItemLevel: 62}}, nil
}

func (s *bulkTestSimulator) ItemEnchants(string, int) ([]worker.CatalogEnchantView, *protocol.Error) {
	return []worker.CatalogEnchantView{{EffectID: 1891, Name: "+4 All Stats"}}, nil
}

func (s *bulkTestSimulator) InspectExport(req *protocol.Request) (*worker.ExportInspection, *protocol.Error) {
	return &worker.ExportInspection{
		Class:   req.Character.Class,
		Faction: req.Character.Faction,
		Level:   req.Character.Level,
		Equipment: []worker.InspectedItem{
			{Slot: "chest", Status: "equipped", ItemID: 11604, Name: "Dark Iron Plate"},
		},
	}, nil
}

func (s *bulkTestSimulator) EstimateBulk(context.Context, *worker.BulkRequest) (*worker.BulkEstimate, *protocol.Error) {
	return &worker.BulkEstimate{Combinations: 6, RawCombinations: 6, MaxCombinations: 500000, WarnCombinations: 10000}, nil
}

func (s *bulkTestSimulator) ValidateBulk(ctx context.Context, req *worker.BulkRequest) (*worker.BulkEstimate, *protocol.Error) {
	return s.EstimateBulk(ctx, req)
}

func (s *bulkTestSimulator) RunBulk(ctx context.Context, req *worker.BulkRequest, onProgress func(worker.BulkProgress)) (*worker.BulkResult, *protocol.Error) {
	if s.progressFn != nil {
		s.progressFn(onProgress)
	}
	pct := 5.0
	return &worker.BulkResult{
		Status:       "complete",
		BulkID:       "bulk-test-1",
		RequestID:    req.Export.RequestID,
		Rotation:     req.Settings.Rotation,
		Preset:       req.Settings.Preset,
		Combinations: 6,
		BaselineDPS:  600,
		TopResults: []worker.BulkRankedLoadout{{
			Rank: 1,
			DPS:  630,
			Difference: worker.DPSDifference{
				Absolute:   30,
				Percentage: &pct,
				Outcome:    "upgrade",
			},
			Changes:     []worker.BulkSlotChange{{Slot: "chest", New: &worker.BulkSlotItem{Slot: "chest", ItemID: 12618, Name: "Enchanted Thorium Breastplate"}}},
			Gear:        []worker.BulkSlotItem{},
			EffectNotes: []worker.EffectNote{},
		}},
	}, nil
}

func TestBulkEndpointsProgressAndHistory(t *testing.T) {
	sim := &bulkTestSimulator{
		progressFn: func(emit func(worker.BulkProgress)) {
			emit(worker.BulkProgress{Stage: "low", CompletedSims: 2, TotalSims: 6, CompletedIterations: 200, TotalIterations: 600})
			time.Sleep(20 * time.Millisecond)
			emit(worker.BulkProgress{Stage: "high", CompletedSims: 6, TotalSims: 6, CompletedIterations: 6000, TotalIterations: 6000})
		},
	}
	server := httptest.NewServer(httpapi.NewHandler("test", httpapi.Options{Worker: sim}))
	defer server.Close()

	// 1. Catalog items
	resp, err := http.Get(server.URL + "/api/v1/catalog/items?class=WARRIOR&slot=chest&q=thorium")
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("catalog items failed: %v %d", err, resp.StatusCode)
	}
	var itemsBody struct {
		Items []worker.CatalogItemView `json:"items"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&itemsBody); err != nil || len(itemsBody.Items) != 1 {
		t.Fatalf("unexpected catalog items body: %+v %v", itemsBody, err)
	}
	resp.Body.Close()

	// 2. Enchants
	resp, err = http.Get(server.URL + "/api/v1/catalog/enchants?class=WARRIOR&item_id=12618")
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("catalog enchants failed: %v %d", err, resp.StatusCode)
	}
	resp.Body.Close()

	// 3. Export inspect
	resp, err = http.Post(server.URL+"/api/v1/export/inspect", "application/json", bytes.NewReader(fixtures.ExampleExport))
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("export inspect failed: %v %d", err, resp.StatusCode)
	}
	resp.Body.Close()

	// 4. Estimate & Submit bulk job
	export, readErr := protocol.ReadRequest(bytes.NewReader(fixtures.ExampleExport))
	if readErr != nil {
		t.Fatal(readErr)
	}
	reqPayload, _ := json.Marshal(worker.BulkRequest{
		Export:                   export,
		Settings:                 worker.ExportSettings{Rotation: "fury", Preset: "unbuffed-v1"},
		Items:                    []worker.BulkItemChoice{{ItemID: 12618}},
		ExcludedEquippedSlots:    []string{"chest"},
		EquippedEnchantOverrides: map[string]int{"head": 2583, "hands": 0},
		RequireMeleeHitCap:       true,
		RequireSpellHitCap:       true,
	})
	resp, err = http.Post(server.URL+"/api/v1/bulk/estimate", "application/json", bytes.NewReader(reqPayload))
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("bulk estimate failed: %v %d", err, resp.StatusCode)
	}
	resp.Body.Close()

	resp, err = http.Post(server.URL+"/api/v1/bulk-jobs", "application/json", bytes.NewReader(reqPayload))
	if err != nil || resp.StatusCode != http.StatusAccepted {
		t.Fatalf("bulk submit failed: %v %d", err, resp.StatusCode)
	}
	var accepted httpapi.ComparisonJob
	if err := json.NewDecoder(resp.Body).Decode(&accepted); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if accepted.Kind != "bulk" || accepted.BulkMeta == nil || accepted.BulkMeta.Combinations != 6 || !accepted.BulkMeta.RequireMeleeHitCap || !accepted.BulkMeta.RequireSpellHitCap {
		t.Fatalf("unexpected accepted bulk job: %+v", accepted)
	}

	// Stream SSE events until complete
	sseResp, err := http.Get(server.URL + "/api/v1/comparison-jobs/" + accepted.ID + "/events")
	if err != nil || sseResp.StatusCode != 200 {
		t.Fatalf("sse stream failed: %v", err)
	}
	defer sseResp.Body.Close()
	scanner := bufio.NewScanner(sseResp.Body)
	var sawComplete bool
	var eventName string
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "event: ") {
			eventName = strings.TrimPrefix(line, "event: ")
		} else if strings.HasPrefix(line, "data: ") && eventName == "job" {
			var j httpapi.ComparisonJob
			if json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &j) == nil && j.State == "complete" && j.Bulk != nil {
				sawComplete = true
			}
		}
	}
	if !sawComplete {
		t.Fatal("never saw completed bulk job on SSE stream")
	}

	// History & export reload
	histResp, err := http.Get(server.URL + "/api/v1/comparison-jobs")
	if err != nil || histResp.StatusCode != 200 {
		t.Fatalf("history failed: %v", err)
	}
	var hist struct {
		Jobs []httpapi.HistoryEntry `json:"jobs"`
	}
	if err := json.NewDecoder(histResp.Body).Decode(&hist); err != nil {
		t.Fatal(err)
	}
	histResp.Body.Close()
	if len(hist.Jobs) != 1 || hist.Jobs[0].Kind != "bulk" || hist.Jobs[0].BulkCombinations != 6 || hist.Jobs[0].BulkBestDelta == nil || *hist.Jobs[0].BulkBestDelta != 30 {
		t.Fatalf("unexpected bulk history entry: %+v", hist.Jobs)
	}

	expResp, err := http.Get(server.URL + "/api/v1/comparison-jobs/" + accepted.ID + "/export")
	if err != nil || expResp.StatusCode != 200 {
		t.Fatalf("export reload failed: %v %d", err, expResp.StatusCode)
	}
	var stored httpapi.StoredExport
	if err := json.NewDecoder(expResp.Body).Decode(&stored); err != nil {
		t.Fatal(err)
	}
	expResp.Body.Close()
	if stored.Kind != "bulk" || len(stored.BulkRequest) == 0 || len(stored.Export) == 0 {
		t.Fatalf("expected bulk_request and export for reload: %+v", stored)
	}
	var reloaded worker.BulkRequest
	if err := json.Unmarshal(stored.BulkRequest, &reloaded); err != nil {
		t.Fatalf("decode stored bulk_request: %v", err)
	}
	if len(reloaded.ExcludedEquippedSlots) != 1 || reloaded.ExcludedEquippedSlots[0] != "chest" {
		t.Fatalf("expected excluded_equipped_slots to round-trip, got %+v", reloaded.ExcludedEquippedSlots)
	}
	if len(reloaded.EquippedEnchantOverrides) != 2 || reloaded.EquippedEnchantOverrides["head"] != 2583 || reloaded.EquippedEnchantOverrides["hands"] != 0 {
		t.Fatalf("expected equipped_enchant_overrides to round-trip (including 0), got %+v", reloaded.EquippedEnchantOverrides)
	}
	if !reloaded.RequireMeleeHitCap || !reloaded.RequireSpellHitCap {
		t.Fatalf("expected hit cap flags to round-trip, got melee=%v spell=%v", reloaded.RequireMeleeHitCap, reloaded.RequireSpellHitCap)
	}
}
