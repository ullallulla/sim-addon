package items

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"needsim/worker/engine"
)

// The committed table is for the pinned engine: a bump that forgets to regenerate it fails here.
func TestTableIsForThePinnedRevision(t *testing.T) {
	lock, err := engine.Pinned()
	if err != nil {
		t.Fatal(err)
	}
	revision, err := Revision()
	if err != nil || revision != lock.Revision {
		t.Fatalf("table revision %q (%v), pinned %q: run go run ./scripts/item-quality", revision, err, lock.Revision)
	}
	// Known items from the pinned database: the chest comparison's Dark Iron Plate and Enchanted Thorium Breastplate
	// (both rare), Might of Cenarius (epic) and Thunderfury (legendary).
	for id, want := range map[int]string{11604: "rare", 12618: "rare", 21189: "epic", 19019: "legendary"} {
		if got := Quality(id); got != want {
			t.Errorf("item %d: quality %q, want %q", id, got, want)
		}
	}
	if Quality(999999999) != "" {
		t.Error("an unknown item must have no quality")
	}
}

// Regenerating from the pinned source gives the committed table byte for byte, so nothing in it was edited by hand.
func TestTableIsWhatTheGeneratorWritesFromThePinnedSource(t *testing.T) {
	cache := os.Getenv("NEEDSIM_ENGINE_CACHE")
	if cache == "" {
		t.Skip("set NEEDSIM_ENGINE_CACHE to regenerate the item quality table from the pinned source")
	}
	lock, err := engine.Pinned()
	if err != nil {
		t.Fatal(err)
	}
	data, err := Generate(filepath.Join(cache, "forever", lock.Revision, "source"), lock.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(data, tableFile) {
		t.Fatal("worker/items/quality.v1.json differs from what the pinned source gives: run go run ./scripts/item-quality")
	}
}
