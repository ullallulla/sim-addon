package worker

import (
	"bytes"
	"context"
	"path/filepath"
	"testing"

	"needsim/fixtures"
	"needsim/protocol"
)

func realEngineRunner(t *testing.T) *Runner {
	t.Helper()
	runner, err := New(context.Background(), Config{CacheDir: filepath.Join("..", ".cache", "engines"), ArtifactsDir: t.TempDir()})
	if err != nil {
		t.Skipf("pinned engine unavailable: %v", err)
	}
	return runner
}

func TestCatalogSearchAndEnchants(t *testing.T) {
	runner := realEngineRunner(t)

	// Search Warrior chest armor by name
	chests, err := runner.SearchItems(ItemSearchFilter{Class: "WARRIOR", Rotation: "fury", Slot: "chest", Query: "Thorium", Faction: "horde"})
	if err != nil {
		t.Fatalf("SearchItems chest failed: %v", err)
	}
	foundThorium := false
	for _, item := range chests {
		if item.ItemID == 12618 {
			foundThorium = true
			if item.ItemLevel <= 0 || item.Slot != "chest" {
				t.Fatalf("unexpected chest view: %+v", item)
			}
		}
	}
	if !foundThorium {
		t.Fatalf("expected Enchanted Thorium Breastplate (12618) in Warrior chest search, got %d items", len(chests))
	}

	// Exact item ID lookup works without specifying a slot (used when restoring Gear Optimizer history).
	byID, err := runner.SearchItems(ItemSearchFilter{Class: "WARRIOR", Query: "12618", Limit: 5})
	if err != nil {
		t.Fatalf("SearchItems by exact ID without slot failed: %v", err)
	}
	if len(byID) == 0 || byID[0].ItemID != 12618 || byID[0].Slot != "chest" {
		t.Fatalf("expected item 12618 first in slotless ID lookup, got %+v", byID)
	}
	// Non-numeric search without a slot is still rejected.
	if _, err := runner.SearchItems(ItemSearchFilter{Class: "WARRIOR", Query: "Thorium"}); err == nil || err.Code != "invalid_query" {
		t.Fatalf("expected invalid_query for non-numeric slotless search, got %v", err)
	}

	// Mage should not see plate chest armor
	mageChests, err := runner.SearchItems(ItemSearchFilter{Class: "MAGE", Rotation: "arcane", Slot: "chest", Query: "12618"})
	if err != nil {
		t.Fatalf("SearchItems mage chest failed: %v", err)
	}
	if len(mageChests) != 0 {
		t.Fatalf("expected Mage to exclude plate chest 12618, got %+v", mageChests)
	}

	// Enchants for Warrior chest 12618
	enchants, err := runner.ItemEnchants("WARRIOR", 12618)
	if err != nil {
		t.Fatalf("ItemEnchants failed: %v", err)
	}
	if len(enchants) == 0 {
		t.Fatal("expected chest enchants for 12618")
	}
	for _, e := range enchants {
		if e.EffectID <= 0 || e.Name == "" {
			t.Fatalf("unexpected enchant view: %+v", e)
		}
	}

	// Forever neck enchants (e.g. Onyxia Tooth Pendant 18404)
	neckEnchants, err := runner.ItemEnchants("WARRIOR", 18404)
	if err != nil {
		t.Fatalf("ItemEnchants neck failed: %v", err)
	}
	if len(neckEnchants) == 0 {
		t.Fatal("expected neck enchants for 18404")
	}
	foundNeckStr := false
	for _, e := range neckEnchants {
		if e.EffectID == 856 {
			foundNeckStr = true
		}
	}
	if !foundNeckStr {
		t.Fatalf("expected Enchant Necklace - Strength (856) in neck enchants, got %+v", neckEnchants)
	}

	// Off-hand search for Mage should allow off-hand holdables, not 2H staves
	mageOH, err := runner.SearchItems(ItemSearchFilter{Class: "MAGE", Rotation: "arcane", Slot: "off_hand", Limit: 20})
	if err != nil {
		t.Fatalf("SearchItems mage off_hand failed: %v", err)
	}
	for _, item := range mageOH {
		if item.HandType == "TwoHand" || item.HandType == "MainHand" {
			t.Fatalf("mage off_hand returned illegal weapon hand type: %+v", item)
		}
	}

	// Export inspection resolves all 17 slots
	req, readErr := protocol.ReadRequest(bytes.NewReader(fixtures.ExampleExport))
	if readErr != nil {
		t.Fatalf("ReadRequest failed: %v", readErr)
	}
	inspected, err := runner.InspectExport(req)
	if err != nil {
		t.Fatalf("InspectExport failed: %v", err)
	}
	if inspected.Class != "WARRIOR" || len(inspected.Equipment) != 17 {
		t.Fatalf("unexpected inspection: class=%s slots=%d", inspected.Class, len(inspected.Equipment))
	}
	if inspected.Equipment[chestIndex].Name == "" || inspected.Equipment[chestIndex].ItemID == 0 {
		t.Fatalf("expected resolved chest item: %+v", inspected.Equipment[chestIndex])
	}
	if inspected.Candidate == nil || inspected.Candidate.ItemID == 0 {
		t.Fatalf("expected resolved candidate in inspection: %+v", inspected.Candidate)
	}

	// Bag export inspection resolves equippable items (with enchants) and flags unusable items
	enchantID := 1891
	req.Trigger.Type = "bags"
	req.Candidate = protocol.Candidate{}
	req.Character.BagItems = []protocol.Item{
		{ID: 12618, Link: "item:12618:1891:0:0:0:0:0:0:60", EnchantID: &enchantID},
		{ID: 9999999, Link: "item:9999999"},
	}
	bagInspected, err := runner.InspectExport(req)
	if err != nil {
		t.Fatalf("InspectExport bags failed: %v", err)
	}
	if bagInspected.TriggerType != "bags" || len(bagInspected.BagItems) != 2 {
		t.Fatalf("unexpected bag inspection: trigger=%s items=%+v", bagInspected.TriggerType, bagInspected.BagItems)
	}
	if !bagInspected.BagItems[0].Equippable || bagInspected.BagItems[0].EnchantID != 1891 || bagInspected.BagItems[0].EnchantName == "" {
		t.Fatalf("expected equippable enchanted chest in bag: %+v", bagInspected.BagItems[0])
	}
	if bagInspected.BagItems[1].Equippable || bagInspected.BagItems[1].Reason == "" {
		t.Fatalf("expected unknown item to be marked unequippable with reason: %+v", bagInspected.BagItems[1])
	}
}
