package worker

import (
	"bytes"
	"context"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"needsim/fixtures"
	"needsim/protocol"
)

func TestBulkEstimateAndValidation(t *testing.T) {
	runner := realEngineRunner(t)
	if !runner.Info().BulkAvailable {
		t.Skip("bulk binary not built")
	}
	export, err := protocol.ReadRequest(bytes.NewReader(fixtures.ExampleExport))
	if err != nil {
		t.Fatalf("ReadRequest: %v", err)
	}

	// Empty items rejected
	if _, err := runner.EstimateBulk(context.Background(), &BulkRequest{
		Export:   export,
		Settings: ExportSettings{Rotation: "fury", Preset: "unbuffed-v1"},
	}); err == nil || err.Code != "invalid_bulk_request" {
		t.Fatalf("expected invalid_bulk_request for empty items, got %v", err)
	}

	// Find a couple of valid Warrior items across different slots from the catalog
	chests, _ := runner.SearchItems(ItemSearchFilter{Class: "WARRIOR", Rotation: "fury", Slot: "chest", Query: "12618", Faction: export.Character.Faction})
	rings, _ := runner.SearchItems(ItemSearchFilter{Class: "WARRIOR", Rotation: "fury", Slot: "finger", Limit: 5, Faction: export.Character.Faction})
	if len(chests) == 0 || len(rings) < 2 {
		t.Fatalf("expected catalog items for test: chests=%d rings=%d", len(chests), len(rings))
	}

	// Add 1 chest + 1 ring => 2 chests * C(3,2) rings = 6 combinations (including baseline)
	est, err := runner.EstimateBulk(context.Background(), &BulkRequest{
		Export:   export,
		Settings: ExportSettings{Rotation: "fury", Preset: "unbuffed-v1"},
		Items: []BulkItemChoice{
			{ItemID: chests[0].ItemID},
			{ItemID: rings[0].ItemID},
		},
	})
	if err != nil {
		t.Fatalf("EstimateBulk failed: %v", err)
	}
	if est.Combinations < 2 || est.OverLimit {
		t.Fatalf("unexpected estimate: %+v", est)
	}

	// Freezing finger1 should reduce combinations compared to unfrozen
	frozenEst, err := runner.EstimateBulk(context.Background(), &BulkRequest{
		Export:   export,
		Settings: ExportSettings{Rotation: "fury", Preset: "unbuffed-v1"},
		Items: []BulkItemChoice{
			{ItemID: chests[0].ItemID},
			{ItemID: rings[0].ItemID},
		},
		Freeze: BulkFreeze{FingerSlot: "finger1"},
	})
	if err != nil {
		t.Fatalf("EstimateBulk frozen failed: %v", err)
	}
	if frozenEst.Combinations >= est.Combinations {
		t.Fatalf("expected freezing finger1 to reduce combinations: frozen=%d unfrozen=%d", frozenEst.Combinations, est.Combinations)
	}

	// Combination cap enforcement
	capped, capErr := New(context.Background(), Config{
		CacheDir:            filepath.Join("..", ".cache", "engines"),
		ArtifactsDir:        t.TempDir(),
		BulkMaxCombinations: 1,
	})
	if capErr != nil {
		t.Fatal(capErr)
	}
	if _, err := capped.ValidateBulk(context.Background(), &BulkRequest{
		Export:   export,
		Settings: ExportSettings{Rotation: "fury", Preset: "unbuffed-v1"},
		Items:    []BulkItemChoice{{ItemID: chests[0].ItemID}, {ItemID: rings[0].ItemID}},
	}); err == nil || err.Code != "bulk_limit_exceeded" {
		t.Fatalf("expected bulk_limit_exceeded, got %v", err)
	}
}

func TestBulkRunEndToEnd(t *testing.T) {
	runner := realEngineRunner(t)
	if !runner.Info().BulkAvailable {
		t.Skip("bulk binary not built")
	}
	export, err := protocol.ReadRequest(bytes.NewReader(fixtures.ExampleExport))
	if err != nil {
		t.Fatalf("ReadRequest: %v", err)
	}
	enchants, err := runner.ItemEnchants("WARRIOR", 12618)
	if err != nil || len(enchants) == 0 {
		t.Fatalf("ItemEnchants: %v (%d)", err, len(enchants))
	}

	var mu sync.Mutex
	var progressEvents []BulkProgress
	result, runErr := runner.RunBulk(context.Background(), &BulkRequest{
		Export:   export,
		Settings: ExportSettings{Rotation: "fury", Preset: "unbuffed-v1"},
		Items: []BulkItemChoice{
			{ItemID: 12618, EnchantID: enchants[0].EffectID},
		},
		TopResults: 5,
	}, func(p BulkProgress) {
		mu.Lock()
		progressEvents = append(progressEvents, p)
		mu.Unlock()
	})
	if runErr != nil {
		t.Fatalf("RunBulk failed: %v", runErr)
	}
	if result.Status != "complete" || result.BaselineDPS <= 0 || len(result.TopResults) == 0 {
		t.Fatalf("unexpected bulk result: status=%s baseline=%.2f top=%d", result.Status, result.BaselineDPS, len(result.TopResults))
	}
	if result.Combinations < 2 {
		t.Fatalf("expected at least 2 combinations, got %d", result.Combinations)
	}
	if len(progressEvents) == 0 {
		t.Fatal("expected at least one live progress event")
	}
	// Verify descending DPS order
	for i := 1; i < len(result.TopResults); i++ {
		if result.TopResults[i].DPS > result.TopResults[i-1].DPS+1e-6 {
			t.Fatalf("results not sorted by DPS desc: rank %d (%.2f) > rank %d (%.2f)",
				i+1, result.TopResults[i].DPS, i, result.TopResults[i-1].DPS)
		}
	}
	// Verify candidate item kept its explicitly chosen enchant in the result
	foundEnchanted := false
	for _, res := range result.TopResults {
		if len(res.Gear) > chestIndex && res.Gear[chestIndex].ItemID == 12618 && res.Gear[chestIndex].EnchantID == enchants[0].EffectID {
			foundEnchanted = true
		}
	}
	if !foundEnchanted {
		t.Fatalf("expected item 12618 to keep selected enchant %d in top results", enchants[0].EffectID)
	}
	// Verify artifacts saved on disk
	if _, statErr := os.Stat(result.Artifacts.Summary); statErr != nil {
		t.Fatalf("summary artifact missing: %v", statErr)
	}
}

func TestBulkTankAllowsRunAndAddsDPSOnlyNote(t *testing.T) {
	runner := realEngineRunner(t)
	if !runner.Info().BulkAvailable {
		t.Skip("bulk binary not built")
	}
	data, err := os.ReadFile(filepath.Join("..", "fixtures", "protection-export.v1.json"))
	if err != nil {
		t.Fatalf("read protection fixture: %v", err)
	}
	export, readErr := protocol.ReadRequest(bytes.NewReader(data))
	if readErr != nil {
		t.Fatalf("ReadRequest: %v", readErr)
	}
	prepared, prepErr := runner.prepareBulk(&BulkRequest{
		Export:   export,
		Settings: ExportSettings{Rotation: "protection", Preset: "unbuffed-v1"},
		Items:    []BulkItemChoice{{ItemID: 12618}},
	})
	if prepErr != nil {
		t.Fatalf("prepareBulk tank failed: %v", prepErr)
	}
	if !prepared.spec.Tank {
		t.Fatal("expected tank spec flag")
	}
	foundNote := false
	for _, a := range prepared.assumptions {
		if strings.Contains(a, "DPS only") {
			foundNote = true
		}
	}
	if !foundNote {
		t.Fatalf("expected DPS-only tank assumption note, got %v", prepared.assumptions)
	}
}

func TestBulkCancellation(t *testing.T) {
	runner := realEngineRunner(t)
	if !runner.Info().BulkAvailable {
		t.Skip("bulk binary not built")
	}
	export, err := protocol.ReadRequest(bytes.NewReader(fixtures.ExampleExport))
	if err != nil {
		t.Fatalf("ReadRequest: %v", err)
	}
	rings, _ := runner.SearchItems(ItemSearchFilter{Class: "WARRIOR", Rotation: "fury", Slot: "finger", Limit: 5, Faction: export.Character.Faction})
	items := []BulkItemChoice{{ItemID: 12618}}
	for _, r := range rings[:min(3, len(rings))] {
		items = append(items, BulkItemChoice{ItemID: r.ItemID})
	}
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	_, runErr := runner.RunBulk(ctx, &BulkRequest{
		Export:   export,
		Settings: ExportSettings{Rotation: "fury", Preset: "unbuffed-v1"},
		Items:    items,
	}, nil)
	if runErr == nil || (runErr.Code != "simulation_timeout" && runErr.Code != "simulation_canceled") {
		t.Fatalf("expected timeout or cancellation error, got %v", runErr)
	}
}

func TestBulkExcludeEquippedSlots(t *testing.T) {
	runner := realEngineRunner(t)
	if !runner.Info().BulkAvailable {
		t.Skip("bulk binary not built")
	}
	export, err := protocol.ReadRequest(bytes.NewReader(fixtures.ExampleExport))
	if err != nil {
		t.Fatalf("ReadRequest: %v", err)
	}

	// Unknown slot rejected
	if _, err := runner.EstimateBulk(context.Background(), &BulkRequest{
		Export:                export,
		Settings:              ExportSettings{Rotation: "fury", Preset: "unbuffed-v1"},
		ExcludedEquippedSlots: []string{"not_a_slot"},
	}); err == nil || err.Code != "invalid_bulk_request" {
		t.Fatalf("expected invalid_bulk_request for unknown excluded slot, got %v", err)
	}

	// Conflicting freeze + exclude rejected
	if _, err := runner.EstimateBulk(context.Background(), &BulkRequest{
		Export:                export,
		Settings:              ExportSettings{Rotation: "fury", Preset: "unbuffed-v1"},
		Items:                 []BulkItemChoice{{ItemID: 12618}},
		ExcludedEquippedSlots: []string{"finger1"},
		Freeze:                BulkFreeze{FingerSlot: "finger1"},
	}); err == nil || err.Code != "invalid_bulk_request" {
		t.Fatalf("expected invalid_bulk_request for freeze+exclude conflict, got %v", err)
	}

	// Excluding equipped chest with 1 added chest => 1 combination (instead of 2)
	estWithEq, err := runner.EstimateBulk(context.Background(), &BulkRequest{
		Export:   export,
		Settings: ExportSettings{Rotation: "fury", Preset: "unbuffed-v1"},
		Items:    []BulkItemChoice{{ItemID: 12618}},
	})
	if err != nil || estWithEq.Combinations != 2 {
		t.Fatalf("expected 2 combinations with equipped chest included, got %+v %v", estWithEq, err)
	}
	estExcluded, err := runner.EstimateBulk(context.Background(), &BulkRequest{
		Export:                export,
		Settings:              ExportSettings{Rotation: "fury", Preset: "unbuffed-v1"},
		Items:                 []BulkItemChoice{{ItemID: 12618}},
		ExcludedEquippedSlots: []string{"chest"},
	})
	if err != nil || estExcluded.Combinations != 1 {
		t.Fatalf("expected 1 combination with equipped chest excluded, got %+v %v", estExcluded, err)
	}

	// Excluding 1 equipped ring with 0 added rings is allowed since engine 16b2294 (single-ring combination)
	singleRingEst, err := runner.EstimateBulk(context.Background(), &BulkRequest{
		Export:                export,
		Settings:              ExportSettings{Rotation: "fury", Preset: "unbuffed-v1"},
		Items:                 []BulkItemChoice{{ItemID: 12618}},
		ExcludedEquippedSlots: []string{"finger1"},
	})
	if err != nil || singleRingEst.Combinations != 2 {
		t.Fatalf("expected 2 combinations (1 single-ring slot x 2 chests) when only 1 ring remains, got %+v %v", singleRingEst, err)
	}

	// Excluding 1 equipped ring with 1 added ring => 1 ring pair (instead of 3)
	rings, _ := runner.SearchItems(ItemSearchFilter{Class: "WARRIOR", Rotation: "fury", Slot: "finger", Limit: 5, Faction: export.Character.Faction})
	if len(rings) == 0 {
		t.Fatal("expected warrior rings in catalog")
	}
	ringEst, err := runner.EstimateBulk(context.Background(), &BulkRequest{
		Export:                export,
		Settings:              ExportSettings{Rotation: "fury", Preset: "unbuffed-v1"},
		Items:                 []BulkItemChoice{{ItemID: rings[0].ItemID}},
		ExcludedEquippedSlots: []string{"finger1"},
	})
	if err != nil || ringEst.Combinations != 1 {
		t.Fatalf("expected 1 combination with finger1 excluded and 1 ring added, got %+v %v", ringEst, err)
	}

	// Excluding both equipped weapons on a dual-wielder with only 1 one-hand weapon added is rejected cleanly
	weapons, _ := runner.SearchItems(ItemSearchFilter{Class: "WARRIOR", Rotation: "fury", Slot: "weapon", Limit: 20, Faction: export.Character.Faction})
	var oneHandID int
	for _, w := range weapons {
		if w.HandType == "OneHand" || w.HandType == "MainHand" {
			oneHandID = w.ItemID
			break
		}
	}
	if oneHandID != 0 {
		if _, err := runner.EstimateBulk(context.Background(), &BulkRequest{
			Export:                export,
			Settings:              ExportSettings{Rotation: "fury", Preset: "unbuffed-v1"},
			Items:                 []BulkItemChoice{{ItemID: oneHandID}},
			ExcludedEquippedSlots: []string{"main_hand", "off_hand"},
		}); err == nil || err.Code != "invalid_bulk_request" {
			t.Fatalf("expected invalid_bulk_request when dual-wielder has only 1 one-hand weapon, got %v", err)
		}
	}

	// Excluding equipped chest with 0 added items is allowed (1 combination with empty chest)
	emptySlotEst, err := runner.EstimateBulk(context.Background(), &BulkRequest{
		Export:                export,
		Settings:              ExportSettings{Rotation: "fury", Preset: "unbuffed-v1"},
		ExcludedEquippedSlots: []string{"chest"},
	})
	if err != nil || emptySlotEst.Combinations != 1 {
		t.Fatalf("expected 1 combination when excluding equipped chest alone, got %+v %v", emptySlotEst, err)
	}

	// End-to-end RunBulk with equipped chest excluded: baseline keeps equipped chest (11604),
	// top results contain ONLY the added chest (12618) and never the excluded equipped chest.
	result, runErr := runner.RunBulk(context.Background(), &BulkRequest{
		Export:                export,
		Settings:              ExportSettings{Rotation: "fury", Preset: "unbuffed-v1"},
		Items:                 []BulkItemChoice{{ItemID: 12618}},
		ExcludedEquippedSlots: []string{"chest"},
		TopResults:            5,
	}, nil)
	if runErr != nil {
		t.Fatalf("RunBulk with excluded chest failed: %v", runErr)
	}
	if result.Combinations != 1 || len(result.TopResults) != 1 {
		t.Fatalf("expected 1 combination and 1 top result, got combos=%d top=%d", result.Combinations, len(result.TopResults))
	}
	if len(result.BaselineGear) <= chestIndex || result.BaselineGear[chestIndex].ItemID != 11604 {
		t.Fatalf("expected baseline gear to retain equipped chest 11604, got %+v", result.BaselineGear)
	}
	top := result.TopResults[0]
	if len(top.Gear) <= chestIndex || top.Gear[chestIndex].ItemID != 12618 || top.Gear[chestIndex].EnchantID != 0 {
		t.Fatalf("expected top result to wear unenchanted 12618 (not excluded 11604), got %+v", top.Gear[chestIndex])
	}
	if top.IsBaseline {
		t.Fatal("expected top result not to be baseline when equipped chest was excluded")
	}
}

func TestBulkThreeStagePrecisionFunnel(t *testing.T) {
	runner := realEngineRunner(t)
	if !runner.Info().BulkAvailable {
		t.Skip("bulk binary not built")
	}
	export, err := protocol.ReadRequest(bytes.NewReader(fixtures.ExampleExport))
	if err != nil {
		t.Fatalf("ReadRequest: %v", err)
	}
	// Pick 5 distinct non-weapon slots with 1 extra item each => 2^5 = 32 combinations.
	// With top_results=5 (highTarget=10), 32 > 20 triggers all 3 stages: low -> medium -> high.
	extraItems := []BulkItemChoice{
		{ItemID: 12640},  // head
		{ItemID: 275736}, // neck
		{ItemID: 226867}, // shoulder
		{ItemID: 272415}, // back
		{ItemID: 12618},  // chest
	}
	req := &BulkRequest{
		Export: export,
		Settings: ExportSettings{
			Rotation: "fury",
			Preset:   "unbuffed-v1",
			Options:  &RunOptions{Iterations: 1500},
		},
		Items:      extraItems,
		TopResults: 5,
	}

	est, estErr := runner.EstimateBulk(context.Background(), req)
	if estErr != nil {
		t.Fatalf("EstimateBulk failed: %v", estErr)
	}
	if est.Combinations != 32 {
		t.Fatalf("expected 32 combinations, got %d", est.Combinations)
	}
	if len(est.Stages) != 3 || est.Stages[0].Stage != "low" || est.Stages[1].Stage != "medium" || est.Stages[2].Stage != "high" {
		t.Fatalf("expected 3-stage plan low->medium->high, got %+v", est.Stages)
	}

	var mu sync.Mutex
	seenStages := map[string]bool{}
	var progressCount int
	res, runErr := runner.RunBulk(context.Background(), req, func(p BulkProgress) {
		mu.Lock()
		progressCount++
		seenStages[p.Stage] = true
		mu.Unlock()
	})
	if runErr != nil {
		t.Fatalf("RunBulk failed: %v", runErr)
	}
	if progressCount == 0 || !seenStages["low"] || !seenStages["medium"] || !seenStages["high"] {
		t.Fatalf("expected live progress for low, medium, and high stages; got count=%d stages=%v", progressCount, seenStages)
	}
	if len(res.Stages) != 3 {
		t.Fatalf("expected 3 completed stages, got %+v", res.Stages)
	}
	if res.Stages[0].Stage != "low" || res.Stages[1].Stage != "medium" || res.Stages[2].Stage != "high" {
		t.Fatalf("unexpected completed stage order: %+v", res.Stages)
	}
	if res.Stages[0].InputGearSets != 32 {
		t.Fatalf("low stage should evaluate all 32 sets, got %d", res.Stages[0].InputGearSets)
	}
	if res.Stages[0].Survivors != res.Stages[1].InputGearSets || res.Stages[1].Survivors != res.Stages[2].InputGearSets {
		t.Fatalf("stage survivor counts must chain into next stage inputs: %+v", res.Stages)
	}
	if !(res.Stages[0].InputGearSets > res.Stages[1].InputGearSets && res.Stages[1].InputGearSets > res.Stages[2].InputGearSets) {
		t.Fatalf("stage gear set counts should narrow at each stage: %+v", res.Stages)
	}
	if !(res.Stages[0].Iterations < res.Stages[1].Iterations && res.Stages[1].Iterations < res.Stages[2].Iterations) {
		t.Fatalf("stage iterations must strictly increase: %+v", res.Stages)
	}
	if res.Stages[2].Iterations != 1500 {
		t.Fatalf("expected high stage to respect custom Options.Iterations=1500, got %d", res.Stages[2].Iterations)
	}

	// Verify the 3-stage funnel picks the exact same #1 loadout as a single-stage high run
	// (top_results=25 gives highTarget=38 >= 32, so all 32 run directly at 1500 iterations).
	fullReq := *req
	fullReq.TopResults = 25
	fullRes, fullErr := runner.RunBulk(context.Background(), &fullReq, nil)
	if fullErr != nil {
		t.Fatalf("exhaustive single-stage RunBulk failed: %v", fullErr)
	}
	if len(fullRes.Stages) != 1 || fullRes.Stages[0].Stage != "high" {
		t.Fatalf("expected single high stage for exhaustive reference, got %+v", fullRes.Stages)
	}
	if len(res.TopResults) < 5 || len(fullRes.TopResults) < 5 {
		t.Fatalf("expected at least 5 results: staged=%d full=%d", len(res.TopResults), len(fullRes.TopResults))
	}
	if math.Abs(res.TopResults[0].DPS-fullRes.TopResults[0].DPS) > 1e-6 {
		t.Fatalf("staged #1 DPS (%.6f) != exhaustive #1 DPS (%.6f)", res.TopResults[0].DPS, fullRes.TopResults[0].DPS)
	}
	if len(res.TopResults[0].Gear) != len(fullRes.TopResults[0].Gear) {
		t.Fatalf("gear length mismatch")
	}
	for i := range res.TopResults[0].Gear {
		if res.TopResults[0].Gear[i].ItemID != fullRes.TopResults[0].Gear[i].ItemID {
			t.Fatalf("staged #1 gear differs at slot %s: got %d, want %d",
				res.TopResults[0].Gear[i].Slot, res.TopResults[0].Gear[i].ItemID, fullRes.TopResults[0].Gear[i].ItemID)
		}
	}
}
