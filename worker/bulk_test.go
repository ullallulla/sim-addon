package worker

import (
	"bytes"
	"context"
	"encoding/json"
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

func TestBulkHitCapFilters(t *testing.T) {
	runner := realEngineRunner(t)
	if !runner.Info().BulkAvailable {
		t.Skip("bulk binary not built")
	}

	// 1. Warrior ExampleExport (1% melee hit, 8% melee cap vs lvl 63 boss, 17% spell cap):
	// verify melee and spell caps differ and 0-match estimates warn + fail ValidateBulk cleanly.
	warriorExport, err := protocol.ReadRequest(bytes.NewReader(fixtures.ExampleExport))
	if err != nil {
		t.Fatalf("ReadRequest warrior: %v", err)
	}
	meleeEst, estErr := runner.EstimateBulk(context.Background(), &BulkRequest{
		Export:             warriorExport,
		Settings:           ExportSettings{Rotation: "fury", Preset: "unbuffed-v1"},
		Items:              []BulkItemChoice{{ItemID: 12640}, {ItemID: 12618}},
		RequireMeleeHitCap: true,
	})
	if estErr != nil {
		t.Fatalf("EstimateBulk melee hit cap failed: %v", estErr)
	}
	if meleeEst.UnfilteredCombinations != 4 || meleeEst.Combinations != 0 {
		t.Fatalf("expected 0/4 low-hit warrior combinations to meet 8%% melee cap, got %+v", meleeEst)
	}
	if meleeEst.HitCap == nil || !meleeEst.HitCap.RequireMelee || meleeEst.HitCap.RequireSpell {
		t.Fatalf("unexpected melee hit cap summary: %+v", meleeEst.HitCap)
	}
	if math.Abs(meleeEst.HitCap.MeleeCapMinPct-8.0) > 1e-4 || math.Abs(meleeEst.HitCap.SpellCapPct-17.0) > 1e-4 {
		t.Fatalf("expected 8.0%% melee cap and 17.0%% spell cap vs lvl 63 boss, got %+v", meleeEst.HitCap)
	}
	if meleeEst.HitCap.BestMeleeHitPct <= meleeEst.HitCap.BaselineMeleeHitPct {
		t.Fatalf("expected Lionheart Helm (+2%% hit) to raise BestMeleeHitPct above baseline, got %+v", meleeEst.HitCap)
	}
	if len(meleeEst.Warnings) == 0 {
		t.Fatalf("expected warning when 0 combinations meet melee hit cap, got %+v", meleeEst)
	}
	if _, valErr := runner.ValidateBulk(context.Background(), &BulkRequest{
		Export:             warriorExport,
		Settings:           ExportSettings{Rotation: "fury", Preset: "unbuffed-v1"},
		Items:              []BulkItemChoice{{ItemID: 12618}},
		RequireSpellHitCap: true,
	}); valErr == nil || valErr.Code != "no_legal_placement" {
		t.Fatalf("expected no_legal_placement when 0 combinations meet spell hit cap, got %v", valErr)
	}

	// Strict partial filtering for melee hit cap: Warrior baseline has 1.0% melee hit, Lionheart Helm (12640)
	// raises it to 3.0%. Against a level 56 target (3.0% melee cap, 0% spell cap), exactly 1 of 2 combinations passes.
	lvl56Target := json.RawMessage(`{"level":56,"stats":[0,0,0,0,0,0,0,0,0,0,0,0,0,0,320,0,0,0,0,0,0,0,0,0,0,0,0,3731]}`)
	partialMeleeReq := &BulkRequest{
		Export: warriorExport,
		Settings: ExportSettings{
			Rotation: "fury",
			Preset:   "unbuffed-v1",
			Options: &RunOptions{
				Iterations: 50,
				Encounter:  &EncounterOptions{Targets: []json.RawMessage{lvl56Target}},
			},
		},
		Items:              []BulkItemChoice{{ItemID: 12640}},
		RequireMeleeHitCap: true,
		TopResults:         5,
	}
	partialMeleeEst, estErr := runner.EstimateBulk(context.Background(), partialMeleeReq)
	if estErr != nil {
		t.Fatalf("EstimateBulk partial melee hit cap failed: %v", estErr)
	}
	if partialMeleeEst.UnfilteredCombinations != 2 || partialMeleeEst.Combinations != 1 {
		t.Fatalf("expected 1/2 warrior combos to meet 3.0%% melee cap (Lionheart only), got %+v", partialMeleeEst)
	}
	partialMeleeRes, runErr := runner.RunBulk(context.Background(), partialMeleeReq, nil)
	if runErr != nil {
		t.Fatalf("RunBulk partial melee hit cap failed: %v", runErr)
	}
	if partialMeleeRes.Combinations != 1 || partialMeleeRes.UnfilteredCombinations != 2 || len(partialMeleeRes.TopResults) != 1 {
		t.Fatalf("expected 1/2 filtered melee result, got combos=%d unfiltered=%d top=%d",
			partialMeleeRes.Combinations, partialMeleeRes.UnfilteredCombinations, len(partialMeleeRes.TopResults))
	}
	if partialMeleeRes.TopResults[0].IsBaseline {
		t.Fatal("expected under-cap baseline to be excluded from ranked melee-hit-capped results")
	}
	if partialMeleeRes.TopResults[0].Gear[0].ItemID != 12640 {
		t.Fatalf("expected Lionheart Helm (12640) in head slot, got %+v", partialMeleeRes.TopResults[0].Gear[0])
	}

	// 2. Rogue export (has Precision + melee hit gear + weapon skill): verify melee hit cap vs lvl 63 boss,
	// and confirm spell hit cap (17%) rejects all combinations independently.
	rogueRaw, readErr := os.ReadFile("../fixtures/rogue-export.v1.json")
	if readErr != nil {
		t.Fatalf("read rogue fixture: %v", readErr)
	}
	rogueExport, protoErr := protocol.ReadRequest(bytes.NewReader(rogueRaw))
	if protoErr != nil {
		t.Fatalf("ReadRequest rogue: %v", protoErr)
	}
	// Add a zero-hit chest/head replacement (12618 is plate, use leather chest 14637 or cloak 13340 or ring)
	// Search catalog for a leather chest without hit to pair against Rogue's equipped chest.
	rogueChests, searchErr := runner.SearchItems(ItemSearchFilter{Class: "ROGUE", Rotation: "assassination", Slot: "chest", Limit: 30, Faction: rogueExport.Character.Faction})
	if searchErr != nil || len(rogueChests) == 0 {
		t.Fatalf("SearchItems rogue chest failed: %v %d", searchErr, len(rogueChests))
	}
	// Pick a non-equipped chest candidate to create 2 combinations, and also test excluding a hit slot if needed.
	var altChestID int
	equippedChestID := rogueExport.Character.Equipment[protocol.Chest].Item.ID
	for _, it := range rogueChests {
		if it.ItemID != equippedChestID && !it.HasRandomSuffix {
			altChestID = it.ItemID
			break
		}
	}
	if altChestID == 0 {
		t.Fatal("could not find an alternate rogue chest")
	}
	rogueMeleeReq := &BulkRequest{
		Export: rogueExport,
		Settings: ExportSettings{
			Rotation: "assassination",
			Preset:   "assassination-reference-v1",
			Options:  &RunOptions{Iterations: 50},
		},
		Items:              []BulkItemChoice{{ItemID: altChestID}},
		RequireMeleeHitCap: true,
		TopResults:         5,
	}
	rogueMeleeEst, estErr := runner.EstimateBulk(context.Background(), rogueMeleeReq)
	if estErr != nil {
		t.Fatalf("EstimateBulk rogue melee hit cap failed: %v", estErr)
	}
	t.Logf("Rogue melee hit cap (lvl 63): %d/%d kept (baseline %.1f%%/%.1f%%, best %.1f%%)",
		rogueMeleeEst.Combinations, rogueMeleeEst.UnfilteredCombinations,
		rogueMeleeEst.HitCap.BaselineMeleeHitPct, rogueMeleeEst.HitCap.BaselineMeleeCapPct, rogueMeleeEst.HitCap.BestMeleeHitPct)
	if rogueMeleeEst.Combinations <= 0 {
		t.Fatalf("expected Rogue export to have melee-hit-capped combinations vs lvl 63 boss, got %+v", rogueMeleeEst.HitCap)
	}
	rogueRes, runErr := runner.RunBulk(context.Background(), rogueMeleeReq, nil)
	if runErr != nil {
		t.Fatalf("RunBulk rogue melee hit cap failed: %v", runErr)
	}
	if rogueRes.Combinations != rogueMeleeEst.Combinations || rogueRes.UnfilteredCombinations != rogueMeleeEst.UnfilteredCombinations {
		t.Fatalf("RunBulk counts (%d/%d) != EstimateBulk (%d/%d)",
			rogueRes.Combinations, rogueRes.UnfilteredCombinations, rogueMeleeEst.Combinations, rogueMeleeEst.UnfilteredCombinations)
	}
	if len(rogueRes.TopResults) == 0 {
		t.Fatal("expected at least 1 melee-hit-capped Rogue loadout")
	}
	for _, lo := range rogueRes.TopResults {
		if lo.HitStats == nil {
			t.Fatalf("expected hit_stats on Rogue loadout #%d", lo.Rank)
		}
		if lo.HitStats.MeleeHitPct+1e-4 < lo.HitStats.MeleeCapPct {
			t.Fatalf("Rogue loadout #%d melee hit %.2f%% is below cap %.2f%%", lo.Rank, lo.HitStats.MeleeHitPct, lo.HitStats.MeleeCapPct)
		}
	}
	if !strings.Contains(strings.Join(rogueRes.Assumptions, " "), "melee hit cap") {
		t.Fatalf("expected melee hit cap assumption on Rogue result, got %v", rogueRes.Assumptions)
	}

	// Same Rogue request with RequireSpellHitCap=true should keep 0 (spell cap is 17%).
	rogueSpellReq := *rogueMeleeReq
	rogueSpellReq.RequireMeleeHitCap = false
	rogueSpellReq.RequireSpellHitCap = true
	rogueSpellEst, estErr := runner.EstimateBulk(context.Background(), &rogueSpellReq)
	if estErr != nil {
		t.Fatalf("EstimateBulk rogue spell hit cap failed: %v", estErr)
	}
	if rogueSpellEst.Combinations != 0 {
		t.Fatalf("expected 0 Rogue combinations to meet 17%% spell hit cap, got %+v", rogueSpellEst)
	}

	// 3. Shadow Priest export (has Shadow Focus +10% Shadow hit): verify spell hit cap uses Shadow school hit
	// against the 17.0% level-63 boss cap, and verify melee hit cap (8%) is checked independently.
	priestRaw, readErr := os.ReadFile("../fixtures/priest-export.v1.json")
	if readErr != nil {
		t.Fatalf("read priest fixture: %v", readErr)
	}
	priestExport, protoErr := protocol.ReadRequest(bytes.NewReader(priestRaw))
	if protoErr != nil {
		t.Fatalf("ReadRequest priest: %v", protoErr)
	}
	priestChests, searchErr := runner.SearchItems(ItemSearchFilter{Class: "PRIEST", Rotation: "shadow", Slot: "chest", Limit: 20, Faction: priestExport.Character.Faction})
	if searchErr != nil || len(priestChests) == 0 {
		t.Fatalf("SearchItems priest chest failed: %v %d", searchErr, len(priestChests))
	}
	var altPriestChestID int
	equippedPriestChestID := priestExport.Character.Equipment[protocol.Chest].Item.ID
	for _, it := range priestChests {
		if it.ItemID != equippedPriestChestID && !it.HasRandomSuffix {
			altPriestChestID = it.ItemID
			break
		}
	}
	if altPriestChestID == 0 {
		t.Fatal("could not find an alternate priest chest")
	}
	priestSpellReq := &BulkRequest{
		Export: priestExport,
		Settings: ExportSettings{
			Rotation: "shadow",
			Preset:   "unbuffed-v1",
			Options:  &RunOptions{Iterations: 50},
		},
		Items:              []BulkItemChoice{{ItemID: altPriestChestID}},
		RequireSpellHitCap: true,
		TopResults:         5,
	}
	priestSpellEst, estErr := runner.EstimateBulk(context.Background(), priestSpellReq)
	if estErr != nil {
		t.Fatalf("EstimateBulk priest spell hit cap failed: %v", estErr)
	}
	t.Logf("Shadow Priest spell hit cap (lvl 63): %d/%d kept (baseline %.1f%%/%.1f%%, best %.1f%%)",
		priestSpellEst.Combinations, priestSpellEst.UnfilteredCombinations,
		priestSpellEst.HitCap.BaselineSpellHitPct, priestSpellEst.HitCap.BaselineSpellCapPct, priestSpellEst.HitCap.BestSpellHitPct)
	if math.Abs(priestSpellEst.HitCap.SpellCapPct-17.0) > 1e-4 {
		t.Fatalf("expected 17.0%% spell cap vs lvl 63 boss, got %.2f%%", priestSpellEst.HitCap.SpellCapPct)
	}
	if priestSpellEst.HitCap.BaselineSpellHitPct < 5.0 {
		t.Fatalf("expected Shadow Priest spell hit to include Shadow Focus (+5%%), got %.1f%%", priestSpellEst.HitCap.BaselineSpellHitPct)
	}

	// Strict partial filtering for spell hit cap: Shadow Priest baseline has 5.0% Shadow hit; adding a +2% spell hit
	// chest (Bloodvine Vest 19682) raises it to 7.0%. Against a level 62 target (6.0% spell cap), exactly 1 of 2 passes.
	lvl62Target := json.RawMessage(`{"level":62,"stats":[0,0,0,0,0,0,0,0,0,0,0,0,0,0,320,0,0,0,0,0,0,0,0,0,0,0,0,3731]}`)
	partialSpellReq := &BulkRequest{
		Export: priestExport,
		Settings: ExportSettings{
			Rotation: "shadow",
			Preset:   "unbuffed-v1",
			Options: &RunOptions{
				Iterations: 50,
				Encounter:  &EncounterOptions{Targets: []json.RawMessage{lvl62Target}},
			},
		},
		Items:              []BulkItemChoice{{ItemID: 19682}},
		RequireSpellHitCap: true,
		TopResults:         5,
	}
	partialSpellEst, estErr := runner.EstimateBulk(context.Background(), partialSpellReq)
	if estErr != nil {
		t.Fatalf("EstimateBulk partial spell hit cap failed: %v", estErr)
	}
	if partialSpellEst.UnfilteredCombinations != 2 || partialSpellEst.Combinations != 1 {
		t.Fatalf("expected 1/2 Shadow Priest combos to meet 6.0%% spell cap (Bloodvine Vest only), got %+v", partialSpellEst)
	}
	partialSpellRes, runErr := runner.RunBulk(context.Background(), partialSpellReq, nil)
	if runErr != nil {
		t.Fatalf("RunBulk partial spell hit cap failed: %v", runErr)
	}
	if partialSpellRes.Combinations != 1 || partialSpellRes.UnfilteredCombinations != 2 || len(partialSpellRes.TopResults) != 1 {
		t.Fatalf("expected 1/2 filtered spell result, got combos=%d unfiltered=%d top=%d",
			partialSpellRes.Combinations, partialSpellRes.UnfilteredCombinations, len(partialSpellRes.TopResults))
	}
	if partialSpellRes.TopResults[0].IsBaseline {
		t.Fatal("expected under-cap baseline to be excluded from ranked spell-hit-capped results")
	}
	if partialSpellRes.TopResults[0].Gear[4].ItemID != 19682 {
		t.Fatalf("expected Bloodvine Vest (19682) in chest slot, got %+v", partialSpellRes.TopResults[0].Gear[4])
	}

	// Against a level-62 target (6% spell cap, 6% melee cap), test Mage with both toggles independently:
	// spell hit cap passes and RunBulk succeeds, while melee hit cap (6%) rejects Mage (0% melee hit).
	mageRaw, readErr := os.ReadFile("../fixtures/mage-export.v1.json")
	if readErr != nil {
		t.Fatalf("read mage fixture: %v", readErr)
	}
	mageExport, protoErr := protocol.ReadRequest(bytes.NewReader(mageRaw))
	if protoErr != nil {
		t.Fatalf("ReadRequest mage: %v", protoErr)
	}
	lvl60Target := json.RawMessage(`{"level":60,"stats":[0,0,0,0,0,0,0,0,0,0,0,0,0,0,320,0,0,0,0,0,0,0,0,0,0,0,0,3731]}`)
	mageSpellLvl60Req := &BulkRequest{
		Export: mageExport,
		Settings: ExportSettings{
			Rotation: "arcane",
			Preset:   "unbuffed-v1",
			Options: &RunOptions{
				Iterations: 50,
				Encounter:  &EncounterOptions{Targets: []json.RawMessage{lvl60Target}},
			},
		},
		Items:              []BulkItemChoice{{ItemID: 14152}},
		RequireSpellHitCap: true,
		TopResults:         5,
	}
	mageSpellRes, runErr := runner.RunBulk(context.Background(), mageSpellLvl60Req, nil)
	if runErr != nil {
		t.Fatalf("RunBulk mage spell hit cap (lvl 60) failed: %v", runErr)
	}
	if len(mageSpellRes.TopResults) == 0 {
		t.Fatal("expected spell-hit-capped Mage loadouts vs lvl 60 target")
	}
	for _, lo := range mageSpellRes.TopResults {
		if lo.HitStats == nil || lo.HitStats.SpellHitPct+1e-4 < lo.HitStats.SpellCapPct {
			t.Fatalf("expected every Mage loadout to meet spell hit cap, got %+v", lo.HitStats)
		}
	}
	if !strings.Contains(strings.Join(mageSpellRes.Assumptions, " "), "spell hit cap") {
		t.Fatalf("expected spell hit cap assumption, got %v", mageSpellRes.Assumptions)
	}

	// Same Shadow Priest level-62 request with RequireMeleeHitCap=true checks melee hit cap (6.0%)
	// instead of Shadow spell hit (7.0% with Shadow Focus + Bloodvine), yielding 0 combinations.
	partialSpellAsMelee := *partialSpellReq
	partialSpellAsMelee.RequireSpellHitCap = false
	partialSpellAsMelee.RequireMeleeHitCap = true
	partialSpellAsMeleeEst, estErr := runner.EstimateBulk(context.Background(), &partialSpellAsMelee)
	if estErr != nil {
		t.Fatalf("EstimateBulk priest melee hit cap failed: %v", estErr)
	}
	if partialSpellAsMeleeEst.Combinations != 0 {
		t.Fatalf("expected 0 Shadow Priest combinations to meet 6.0%% melee hit cap, got %+v", partialSpellAsMeleeEst)
	}

	// Same Mage request with RequireMeleeHitCap=true against a level 63 boss (8.0% melee cap, 17.0% spell cap):
	// Mage's gear hit rating (~5.9%) is below both 8% melee cap and 17% spell cap, while at level 60 (4% spell cap) it passes spell cap.
	mageMeleeLvl60Req := *mageSpellLvl60Req
	mageMeleeLvl60Req.RequireSpellHitCap = false
	mageMeleeLvl60Req.RequireMeleeHitCap = true
	mageMeleeEst, estErr := runner.EstimateBulk(context.Background(), &mageMeleeLvl60Req)
	if estErr != nil {
		t.Fatalf("EstimateBulk mage melee hit cap failed: %v", estErr)
	}
	if mageMeleeEst.HitCap == nil || !mageMeleeEst.HitCap.RequireMelee || mageMeleeEst.HitCap.RequireSpell {
		t.Fatalf("unexpected mage melee hit cap summary: %+v", mageMeleeEst.HitCap)
	}
	if math.Abs(mageMeleeEst.HitCap.MeleeCapMinPct-5.0) > 1e-4 || math.Abs(mageMeleeEst.HitCap.SpellCapPct-4.0) > 1e-4 {
		t.Fatalf("expected 5%% melee cap and 4%% spell cap vs lvl 60 target, got %+v", mageMeleeEst.HitCap)
	}
}

func TestBulkEquippedEnchantOverrides(t *testing.T) {
	runner := realEngineRunner(t)
	if !runner.Info().BulkAvailable {
		t.Skip("bulk binary not built")
	}
	export, err := protocol.ReadRequest(bytes.NewReader(fixtures.ExampleExport))
	if err != nil {
		t.Fatalf("ReadRequest: %v", err)
	}
	equippedChest := export.Character.Equipment[protocol.Chest].Item
	if equippedChest == nil || equippedChest.ID == 0 {
		t.Fatal("expected equipped chest in example export")
	}
	chestEnchants, err := runner.ItemEnchants("WARRIOR", equippedChest.ID)
	if err != nil || len(chestEnchants) < 2 {
		t.Fatalf("ItemEnchants chest: %v (%d)", err, len(chestEnchants))
	}
	origChestEnchant := 0
	if equippedChest.EnchantID != nil {
		origChestEnchant = *equippedChest.EnchantID
	}
	var newChestEnchant int
	for _, e := range chestEnchants {
		if e.EffectID != origChestEnchant {
			newChestEnchant = e.EffectID
			break
		}
	}
	if newChestEnchant == 0 {
		t.Fatal("could not pick a different chest enchant")
	}

	// 1. Validation: unknown slot, negative enchant ID, mismatched enchant, no-op override.
	if _, err := runner.EstimateBulk(context.Background(), &BulkRequest{
		Export:                   export,
		Settings:                 ExportSettings{Rotation: "fury", Preset: "unbuffed-v1"},
		EquippedEnchantOverrides: map[string]int{"not_a_slot": newChestEnchant},
	}); err == nil || err.Code != "invalid_bulk_request" {
		t.Fatalf("expected invalid_bulk_request for unknown slot, got %v", err)
	}
	if _, err := runner.EstimateBulk(context.Background(), &BulkRequest{
		Export:                   export,
		Settings:                 ExportSettings{Rotation: "fury", Preset: "unbuffed-v1"},
		EquippedEnchantOverrides: map[string]int{"chest": -1},
	}); err == nil || err.Code != "invalid_bulk_request" {
		t.Fatalf("expected invalid_bulk_request for negative enchant, got %v", err)
	}
	if _, err := runner.EstimateBulk(context.Background(), &BulkRequest{
		Export:                   export,
		Settings:                 ExportSettings{Rotation: "fury", Preset: "unbuffed-v1"},
		EquippedEnchantOverrides: map[string]int{"chest": 9999999},
	}); err == nil || err.Code != "invalid_candidate" {
		t.Fatalf("expected invalid_candidate for unknown enchant, got %v", err)
	}
	if _, err := runner.EstimateBulk(context.Background(), &BulkRequest{
		Export:                   export,
		Settings:                 ExportSettings{Rotation: "fury", Preset: "unbuffed-v1"},
		EquippedEnchantOverrides: map[string]int{"chest": origChestEnchant},
	}); err == nil || err.Code != "invalid_bulk_request" {
		t.Fatalf("expected invalid_bulk_request for no-op enchant override alone, got %v", err)
	}

	// 2. Changing ONLY an equipped item's enchant (0 added items, 0 excluded items):
	// EstimateBulk returns 1 combination, RunBulk keeps original baseline enchant and tests the new enchant.
	soloReq := &BulkRequest{
		Export: export,
		Settings: ExportSettings{
			Rotation: "fury",
			Preset:   "unbuffed-v1",
			Options:  &RunOptions{Iterations: 50},
		},
		EquippedEnchantOverrides: map[string]int{"chest": newChestEnchant},
		TopResults:               5,
	}
	soloEst, estErr := runner.EstimateBulk(context.Background(), soloReq)
	if estErr != nil || soloEst.Combinations != 1 {
		t.Fatalf("expected 1 combination for solo equipped enchant override, got %+v %v", soloEst, estErr)
	}
	soloRes, runErr := runner.RunBulk(context.Background(), soloReq, nil)
	if runErr != nil {
		t.Fatalf("RunBulk solo equipped enchant override failed: %v", runErr)
	}
	if soloRes.Combinations != 1 || len(soloRes.TopResults) != 1 {
		t.Fatalf("expected 1 combination and 1 top result, got combos=%d top=%d", soloRes.Combinations, len(soloRes.TopResults))
	}
	if soloRes.BaselineGear[chestIndex].ItemID != equippedChest.ID || soloRes.BaselineGear[chestIndex].EnchantID != origChestEnchant {
		t.Fatalf("expected baseline chest to keep exported enchant %d, got %+v", origChestEnchant, soloRes.BaselineGear[chestIndex])
	}
	top := soloRes.TopResults[0]
	if top.IsBaseline {
		t.Fatal("expected overridden equipped enchant loadout not to be marked as baseline")
	}
	if top.Gear[chestIndex].ItemID != equippedChest.ID || top.Gear[chestIndex].EnchantID != newChestEnchant {
		t.Fatalf("expected top chest to wear overridden enchant %d, got %+v", newChestEnchant, top.Gear[chestIndex])
	}
	if len(top.Changes) != 1 || top.Changes[0].Slot != "chest" || top.Changes[0].Old.EnchantID != origChestEnchant || top.Changes[0].New.EnchantID != newChestEnchant {
		t.Fatalf("expected single chest enchant change %d->%d, got %+v", origChestEnchant, newChestEnchant, top.Changes)
	}

	// 3. Removing an enchant from an enchanted equipped item (override to 0 = No enchant).
	inspected, inspErr := runner.InspectExport(export)
	if inspErr != nil {
		t.Fatalf("InspectExport: %v", inspErr)
	}
	var enchantedSlot string
	var enchantedSlotIdx int
	var enchantedOrigID int
	for i, eq := range inspected.Equipment {
		if eq.Status == "equipped" && eq.ItemID > 0 && eq.EnchantID > 0 {
			enchantedSlot = eq.Slot
			enchantedSlotIdx = i
			enchantedOrigID = eq.EnchantID
			break
		}
	}
	if enchantedSlot != "" {
		removeRes, remErr := runner.RunBulk(context.Background(), &BulkRequest{
			Export: export,
			Settings: ExportSettings{
				Rotation: "fury",
				Preset:   "unbuffed-v1",
				Options:  &RunOptions{Iterations: 50},
			},
			EquippedEnchantOverrides: map[string]int{enchantedSlot: 0},
			TopResults:               5,
		}, nil)
		if remErr != nil {
			t.Fatalf("RunBulk remove equipped enchant failed: %v", remErr)
		}
		if removeRes.BaselineGear[enchantedSlotIdx].EnchantID != enchantedOrigID {
			t.Fatalf("expected baseline %s to retain enchant %d, got %+v", enchantedSlot, enchantedOrigID, removeRes.BaselineGear[enchantedSlotIdx])
		}
		if removeRes.TopResults[0].Gear[enchantedSlotIdx].EnchantID != 0 {
			t.Fatalf("expected candidate %s to have enchant removed (0), got %+v", enchantedSlot, removeRes.TopResults[0].Gear[enchantedSlotIdx])
		}
	}

	// 4. Combining equipped enchant override with an added candidate in the same slot:
	// equipped chest gets newChestEnchant, added chest 12618 keeps its own explicit enchant (0), baseline keeps origChestEnchant.
	comboRes, comboErr := runner.RunBulk(context.Background(), &BulkRequest{
		Export: export,
		Settings: ExportSettings{
			Rotation: "fury",
			Preset:   "unbuffed-v1",
			Options:  &RunOptions{Iterations: 50},
		},
		Items:                    []BulkItemChoice{{ItemID: 12618, EnchantID: 0}},
		EquippedEnchantOverrides: map[string]int{"chest": newChestEnchant},
		TopResults:               5,
	}, nil)
	if comboErr != nil {
		t.Fatalf("RunBulk combined override + added item failed: %v", comboErr)
	}
	if comboRes.Combinations != 2 || len(comboRes.TopResults) != 2 {
		t.Fatalf("expected 2 combinations/results, got combos=%d top=%d", comboRes.Combinations, len(comboRes.TopResults))
	}
	var sawOverriddenEquipped, sawAddedUnenchanted bool
	for _, lo := range comboRes.TopResults {
		ch := lo.Gear[chestIndex]
		if ch.ItemID == equippedChest.ID && ch.EnchantID == newChestEnchant {
			sawOverriddenEquipped = true
		}
		if ch.ItemID == 12618 && ch.EnchantID == 0 {
			sawAddedUnenchanted = true
		}
	}
	if !sawOverriddenEquipped || !sawAddedUnenchanted {
		t.Fatalf("expected both overridden equipped chest (%d ench %d) and unenchanted 12618 in results, got %+v", equippedChest.ID, newChestEnchant, comboRes.TopResults)
	}

	// 5. Hit-cap filtering respects equipped enchant overrides:
	// On Mage, applying Presence of Sight (+1% spell hit) on equipped head raises BestSpellHitPct above baseline.
	mageRaw, readErr := os.ReadFile("../fixtures/mage-export.v1.json")
	if readErr != nil {
		t.Fatalf("read mage fixture: %v", readErr)
	}
	mageExport, protoErr := protocol.ReadRequest(bytes.NewReader(mageRaw))
	if protoErr != nil {
		t.Fatalf("ReadRequest mage: %v", protoErr)
	}
	mageHead := mageExport.Character.Equipment[protocol.Head].Item
	if mageHead == nil || mageHead.ID == 0 {
		t.Fatal("expected equipped head in mage fixture")
	}
	mageHeadEnchants, enchErr := runner.ItemEnchants("MAGE", mageHead.ID)
	if enchErr != nil {
		t.Fatalf("ItemEnchants mage head: %v", enchErr)
	}
	var spellHitEnchantID int
	for _, e := range mageHeadEnchants {
		if strings.Contains(strings.ToLower(e.Name), "presence of sight") {
			spellHitEnchantID = e.EffectID
			break
		}
	}
	if spellHitEnchantID == 0 {
		t.Fatalf("expected Presence of Sight enchant in Mage head enchants, got %d enchants", len(mageHeadEnchants))
	}
	origMageHeadEnch := 0
	if mageHead.EnchantID != nil {
		origMageHeadEnch = *mageHead.EnchantID
	}
	// Toggle between Presence of Sight and 0 so we verify hit cap stats reflect the override regardless of baseline enchant.
	overrideMageHeadEnch := spellHitEnchantID
	expectHigher := true
	if origMageHeadEnch == spellHitEnchantID {
		overrideMageHeadEnch = 0
		expectHigher = false
	}
	mageHitEst, hitErr := runner.EstimateBulk(context.Background(), &BulkRequest{
		Export:                   mageExport,
		Settings:                 ExportSettings{Rotation: "arcane", Preset: "unbuffed-v1"},
		EquippedEnchantOverrides: map[string]int{"head": overrideMageHeadEnch},
		RequireSpellHitCap:       true,
	})
	if hitErr != nil {
		t.Fatalf("EstimateBulk mage head enchant hit check failed: %v", hitErr)
	}
	if mageHitEst.HitCap == nil {
		t.Fatal("expected HitCap summary for mage head enchant override")
	}
	if expectHigher && mageHitEst.HitCap.BestSpellHitPct <= mageHitEst.HitCap.BaselineSpellHitPct+0.5 {
		t.Fatalf("expected Presence of Sight (%d) on equipped head to raise BestSpellHitPct (%.2f%%) above baseline (%.2f%%)",
			overrideMageHeadEnch, mageHitEst.HitCap.BestSpellHitPct, mageHitEst.HitCap.BaselineSpellHitPct)
	}
	if !expectHigher && mageHitEst.HitCap.BestSpellHitPct >= mageHitEst.HitCap.BaselineSpellHitPct-0.5 {
		t.Fatalf("expected removing Presence of Sight on equipped head to lower BestSpellHitPct (%.2f%%) below baseline (%.2f%%)",
			mageHitEst.HitCap.BestSpellHitPct, mageHitEst.HitCap.BaselineSpellHitPct)
	}

	// 6. Paired weapon swap preserves an overridden enchant on an equipped weapon when placed in the other hand.
	mhItem := export.Character.Equipment[protocol.MainHand].Item
	ohItem := export.Character.Equipment[protocol.OffHand].Item
	if mhItem != nil && mhItem.ID > 0 && ohItem != nil && ohItem.ID > 0 && mhItem.ID != ohItem.ID {
		mhEnchants, _ := runner.ItemEnchants("WARRIOR", mhItem.ID)
		weapons, _ := runner.SearchItems(ItemSearchFilter{Class: "WARRIOR", Rotation: "fury", Slot: "weapon", Limit: 25, Faction: export.Character.Faction})
		var extraOneHandID int
		for _, w := range weapons {
			if w.HandType == "OneHand" && w.ItemID != mhItem.ID && w.ItemID != ohItem.ID && !w.HasRandomSuffix {
				extraOneHandID = w.ItemID
				break
			}
		}
		if len(mhEnchants) > 0 && extraOneHandID != 0 {
			mhOverride := mhEnchants[0].EffectID
			swapRes, swapErr := runner.RunBulk(context.Background(), &BulkRequest{
				Export: export,
				Settings: ExportSettings{
					Rotation: "fury",
					Preset:   "unbuffed-v1",
					Options:  &RunOptions{Iterations: 25},
				},
				Items:                    []BulkItemChoice{{ItemID: extraOneHandID, EnchantID: 0}},
				EquippedEnchantOverrides: map[string]int{"main_hand": mhOverride},
				TopResults:               10,
			}, nil)
			if swapErr != nil {
				t.Fatalf("RunBulk weapon swap with overridden MH enchant failed: %v", swapErr)
			}
			const mhIdx, ohIdx = 14, 15
			var sawMHInOffHandWithOverride bool
			for _, lo := range swapRes.TopResults {
				if lo.Gear[ohIdx].ItemID == mhItem.ID {
					if lo.Gear[ohIdx].EnchantID != mhOverride {
						t.Fatalf("equipped MH %d moved to OH with enchant %d, expected override %d", mhItem.ID, lo.Gear[ohIdx].EnchantID, mhOverride)
					}
					sawMHInOffHandWithOverride = true
				}
				if lo.Gear[mhIdx].ItemID == mhItem.ID && lo.Gear[mhIdx].EnchantID != mhOverride {
					t.Fatalf("equipped MH %d in MH had enchant %d, expected override %d", mhItem.ID, lo.Gear[mhIdx].EnchantID, mhOverride)
				}
			}
			if !sawMHInOffHandWithOverride {
				t.Fatalf("expected at least one swapped loadout placing equipped MH %d in OH", mhItem.ID)
			}
		}
	}
}

func TestBulkEnvironmentSetsGOGC(t *testing.T) {
	t.Setenv("GOGC", "")
	// Unset GOGC in process env for this test.
	os.Unsetenv("GOGC")
	env := bulkEnvironmentWithThreads(8)
	var gotProcs, gotGOGC string
	for _, entry := range env {
		if k, v, ok := strings.Cut(entry, "="); ok {
			if strings.EqualFold(k, "GOMAXPROCS") {
				gotProcs = v
			}
			if strings.EqualFold(k, "GOGC") {
				gotGOGC = v
			}
		}
	}
	if gotProcs != "8" || gotGOGC != "400" {
		t.Fatalf("expected GOMAXPROCS=8 and GOGC=400, got GOMAXPROCS=%q GOGC=%q", gotProcs, gotGOGC)
	}

	t.Setenv("GOGC", "200")
	env2 := bulkEnvironmentWithThreads(4)
	gotGOGC = ""
	for _, entry := range env2 {
		if k, v, ok := strings.Cut(entry, "="); ok && strings.EqualFold(k, "GOGC") {
			gotGOGC = v
		}
	}
	if gotGOGC != "200" {
		t.Fatalf("expected explicit user GOGC=200 to be preserved, got %q", gotGOGC)
	}
}

func TestBulkLimitEnforcedDirectlyInRunBulk(t *testing.T) {
	runner := realEngineRunner(t)
	if !runner.Info().BulkAvailable {
		t.Skip("bulk binary not built")
	}
	export, err := protocol.ReadRequest(bytes.NewReader(fixtures.ExampleExport))
	if err != nil {
		t.Fatalf("ReadRequest: %v", err)
	}
	capped, capErr := New(context.Background(), Config{
		CacheDir:            filepath.Join("..", ".cache", "engines"),
		ArtifactsDir:        t.TempDir(),
		BulkMaxCombinations: 1,
	})
	if capErr != nil {
		t.Fatal(capErr)
	}
	_, runErr := capped.RunBulk(context.Background(), &BulkRequest{
		Export:   export,
		Settings: ExportSettings{Rotation: "fury", Preset: "unbuffed-v1"},
		Items:    []BulkItemChoice{{ItemID: 12618}},
	}, nil)
	if runErr == nil || runErr.Code != "bulk_limit_exceeded" {
		t.Fatalf("expected bulk_limit_exceeded from RunBulk directly, got %v", runErr)
	}
}

func TestBulkLargePoolEarlyScreenAndDominancePruning(t *testing.T) {
	runner := realEngineRunner(t)
	if !runner.Info().BulkAvailable {
		t.Skip("bulk binary not built")
	}
	export, err := protocol.ReadRequest(bytes.NewReader(fixtures.ExampleExport))
	if err != nil {
		t.Fatalf("ReadRequest: %v", err)
	}

	// Build a >500-combination pool across 9 non-paired armor/accessory slots,
	// including a plain chest added both unenchanted and with a pure-stat enchant
	// so strict dominance pruning is guaranteed to trigger while keeping >= 150
	// combinations to exercise the uncapped 60 -> 250 early screening wave in low.
	slots := []string{"head", "neck", "shoulder", "back", "wrist", "hands", "waist", "legs", "feet"}
	equippedBySlot := map[string]int{}
	for _, slot := range exportSlots {
		if eq := export.Character.Equipment[slot]; eq.Status == "equipped" && eq.Item != nil {
			equippedBySlot[string(slot)] = eq.Item.ID
		}
	}
	var items []BulkItemChoice
	for _, slot := range slots {
		found, searchErr := runner.SearchItems(ItemSearchFilter{
			Class:    "WARRIOR",
			Rotation: "fury",
			Slot:     slot,
			Limit:    10,
			Faction:  export.Character.Faction,
		})
		if searchErr != nil {
			t.Fatalf("SearchItems(%s): %v", slot, searchErr)
		}
		for _, cand := range found {
			if cand.ItemID != equippedBySlot[slot] && !cand.HasRandomSuffix {
				items = append(items, BulkItemChoice{ItemID: cand.ItemID})
				break
			}
		}
	}
	// Add plain-stat chest 12618 both bare and with a pure-stat chest enchant.
	chestEnchants, enchErr := runner.ItemEnchants("WARRIOR", 12618)
	if enchErr != nil || len(chestEnchants) == 0 {
		t.Fatalf("ItemEnchants(12618): %v", enchErr)
	}
	statEnchantID := 0
	for _, e := range chestEnchants {
		if strings.Contains(strings.ToLower(e.Name), "stats") || strings.Contains(strings.ToLower(e.Name), "health") {
			statEnchantID = e.EffectID
			break
		}
	}
	if statEnchantID == 0 {
		statEnchantID = chestEnchants[0].EffectID
	}
	items = append(items,
		BulkItemChoice{ItemID: 12618, EnchantID: 0},
		BulkItemChoice{ItemID: 12618, EnchantID: statEnchantID},
	)

	req := &BulkRequest{
		Export: export,
		Settings: ExportSettings{
			Rotation: "fury",
			Preset:   "unbuffed-v1",
			Options:  &RunOptions{Iterations: 600},
		},
		Items:      items,
		TopResults: 5,
	}

	est, estErr := runner.EstimateBulk(context.Background(), req)
	if estErr != nil {
		t.Fatalf("EstimateBulk failed: %v", estErr)
	}
	if est.DominatedPruned <= 0 {
		t.Fatalf("expected strict dominance pruning on >500 combinations, got estimate %+v", est)
	}
	if est.Combinations < 150 {
		t.Fatalf("expected >=150 surviving combinations to exercise early screen wave, got %d", est.Combinations)
	}

	res, runErr := runner.RunBulk(context.Background(), req, nil)
	if runErr != nil {
		t.Fatalf("RunBulk failed: %v", runErr)
	}
	if res.Combinations != est.Combinations {
		t.Fatalf("RunBulk combinations (%d) != EstimateBulk (%d)", res.Combinations, est.Combinations)
	}
	if len(res.Stages) != 3 || res.Stages[0].Stage != "low" || res.Stages[0].Iterations != 250 || res.Stages[2].Iterations != 600 {
		t.Fatalf("unexpected stages: %+v", res.Stages)
	}
	sawPruneNote := false
	for _, a := range res.Assumptions {
		if strings.Contains(a, "strictly stat-dominated") {
			sawPruneNote = true
		}
	}
	if !sawPruneNote {
		t.Fatalf("expected assumption note explaining skipped dominated combinations, got %v", res.Assumptions)
	}
	t.Logf("Large pool test: %d raw -> %d after dominance prune (skipped %d), low=%.2fs medium=%.2fs high=%.2fs, best=%.2f DPS",
		est.RawCombinations, res.Combinations, est.DominatedPruned,
		res.Stages[0].DurationSeconds, res.Stages[1].DurationSeconds, res.Stages[2].DurationSeconds,
		res.TopResults[0].DPS)
}
