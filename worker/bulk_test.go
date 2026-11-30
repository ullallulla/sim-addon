package worker

import (
	"bytes"
	"context"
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

	// Excluding 1 equipped ring with 0 added rings returns a clear ring error
	if _, err := runner.EstimateBulk(context.Background(), &BulkRequest{
		Export:                export,
		Settings:              ExportSettings{Rotation: "fury", Preset: "unbuffed-v1"},
		Items:                 []BulkItemChoice{{ItemID: 12618}},
		ExcludedEquippedSlots: []string{"finger1"},
	}); err == nil || err.Code != "invalid_bulk_request" || !strings.Contains(strings.ToLower(err.Message), "ring") {
		t.Fatalf("expected clear ring error when only 1 ring remains, got %v", err)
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
