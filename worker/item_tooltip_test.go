package worker

import (
	"context"
	"strings"
	"testing"
)

func TestItemTooltipFromPinnedCatalog(t *testing.T) {
	runner, err := New(context.Background(), Config{CacheDir: "../.cache/engines"})
	if err != nil {
		t.Skipf("pinned engine unavailable: %v", err)
	}

	// Blackhand's Breadth (trinket with crit pseudo-stat and on-use effect).
	tip, perr := runner.ItemTooltip(13965, 0, 0)
	if perr != nil {
		t.Fatalf("ItemTooltip(13965): %v", perr)
	}
	if tip.Name != "Blackhand's Breadth" || tip.Quality != "rare" || tip.Icon != "inv_misc_armorkit_09" || tip.Source != "catalog" {
		t.Fatalf("unexpected header: %+v", tip)
	}
	joined := flattenTooltip(tip)
	for _, want := range []string{"Blackhand's Breadth", "Item Level 63", "Unique", "Trinket", "critical strike", "Use:"} {
		if !strings.Contains(joined, want) {
			t.Errorf("tooltip for 13965 missing %q in:\n%s", want, joined)
		}
	}

	// Enchanted Thorium Breastplate (plate chest with armor + stats + enchant).
	chest, perr := runner.ItemTooltip(12618, 1891, 0)
	if perr != nil {
		t.Fatalf("ItemTooltip(12618): %v", perr)
	}
	chestText := flattenTooltip(chest)
	for _, want := range []string{"Enchanted Thorium Breastplate", "Item Level 63", "Chest", "Plate", "Armor", "+12 Strength", "+26 Stamina"} {
		if !strings.Contains(chestText, want) {
			t.Errorf("tooltip for 12618 missing %q in:\n%s", want, chestText)
		}
	}

	// Thunderfury (legendary weapon with damage, speed, DPS, proc).
	tf, perr := runner.ItemTooltip(19019, 0, 0)
	if perr != nil {
		t.Fatalf("ItemTooltip(19019): %v", perr)
	}
	tfText := flattenTooltip(tf)
	for _, want := range []string{"Thunderfury", "One-Hand", "Sword", "Damage", "Speed 1.90", "damage per second"} {
		if !strings.Contains(tfText, want) {
			t.Errorf("tooltip for 19019 missing %q in:\n%s", want, tfText)
		}
	}

	// Consumable (Minor Healing Potion).
	pot, perr := runner.ItemTooltip(118, 0, 0)
	if perr != nil {
		t.Fatalf("ItemTooltip(118): %v", perr)
	}
	if pot.Name != "Minor Healing Potion" || pot.Icon != "inv_potion_49" {
		t.Fatalf("unexpected consumable tooltip: %+v", pot)
	}
}

func flattenTooltip(tip *ItemTooltip) string {
	var b strings.Builder
	for _, row := range tip.Rows {
		for _, s := range row.Left {
			b.WriteString(s.Text)
		}
		if len(row.Right) > 0 {
			b.WriteString(" | ")
			for _, s := range row.Right {
				b.WriteString(s.Text)
			}
		}
		b.WriteByte('\n')
	}
	return b.String()
}
