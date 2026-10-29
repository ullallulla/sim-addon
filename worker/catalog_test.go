package worker

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"needsim/worker/schema"
)

func TestCatalogReadsPinnedMetadataAndKeepsFirstDuplicate(t *testing.T) {
	runner := helperRunner(t)
	database, err := schema.Database(nil, runner.manifest.Revision)
	if err != nil {
		t.Fatal(err)
	}
	data := `{"items":[
	 {"id":1,"name":"ordinary","type":"ItemTypeChest","armorType":"ArmorTypePlate","scalingOptions":{"0":{}}},
	 {"id":1,"name":"duplicate","type":"ItemTypeHead"},
	 {"id":2,"type":"ItemTypeChest","armorType":"ArmorTypePlate","scalingOptions":{"0":{}},"setId":10},
	 {"id":3,"type":"ItemTypeChest","armorType":"ArmorTypePlate","scalingOptions":{"0":{}},"classAllowlist":["ClassWarlock"]},
	 {"id":4,"type":"ItemTypeChest","armorType":"ArmorTypePlate","scalingOptions":{"1":{}}},
	 {"id":5,"type":"ItemTypeChest","armorType":"ArmorTypePlate","scalingOptions":{"0":{}},"randomSuffixOptions":[1]}
	],"enchants":[
	 {"effectId":1891,"type":"ItemTypeChest"},
	 {"effectId":2,"type":"ItemTypeWeapon"},
	 {"effectId":3,"type":"ItemTypeChest","classAllowlist":["ClassWarlock"]},
	 {"effectId":4,"type":"ItemTypeWeapon","enchantType":"EnchantTypeTwoHand"},
	 {"effectId":5,"type":"ItemTypeWeapon","procKind":"EnchantProcKindCombat"},
	 {"effectId":6,"type":"ItemTypeWeapon","enchantEffects":[{"buffId":123}]},
	 {"effectId":7,"type":"ItemTypeChest","requiredProfession":"Engineering"},
	 {"effectId":8,"type":"ItemTypeChest","extraTypes":["ItemTypeHead"],"enchantType":"EnchantTypeKit"}
	]}`
	if err := protojson.Unmarshal([]byte(data), database.Interface()); err != nil {
		t.Fatal(err)
	}
	catalog := &itemCatalog{items: map[int]catalogItem{}, chestEnchants: map[int]bool{}}
	if err := catalog.add(database); err != nil {
		t.Fatal(err)
	}
	item, failure := catalog.ordinaryChest(1)
	if failure != nil || item.Name != "ordinary" {
		t.Fatalf("first item metadata not preserved: %+v %v", item, failure)
	}
	for _, id := range []int{2, 3, 4, 5} {
		if _, err := catalog.ordinaryChest(id); err == nil {
			t.Fatalf("restricted item %d accepted", id)
		}
	}
	if !catalog.chestEnchants[1891] || catalog.chestEnchants[2] || catalog.chestEnchants[3] {
		t.Fatal("incorrect enchant restrictions")
	}
	for _, id := range []int{3, 4, 5, 6, 7} {
		if catalog.enchants[id][0].Supported {
			t.Fatalf("unsupported enchant %d was accepted for export conversion", id)
		}
	}
	if !catalog.enchants[1891][0].Supported || !catalog.enchants[8][0].Supported || !catalog.enchants[8][0].Types["ItemTypeHead"] {
		t.Fatal("compatible stat enchant slot metadata was lost")
	}
	// A corrupted or changed database must fail before comparisons can use it.
	runner.manifest.SourcePath = t.TempDir()
	runner.manifest.InputSHA256 = map[string]string{"assets/database/db.bin": "wrong-checksum"}
	path := filepath.Join(runner.manifest.SourcePath, "assets", "database", "db.bin")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	encoded, err := proto.Marshal(database.Interface())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, encoded, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.loadCatalog(); err == nil || err.Code != "worker_unavailable" {
		t.Fatal("changed catalog accepted")
	}
	// Already canceled work cannot load data or start a process.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := runner.Compare(ctx, comparisonRequest(t)); err == nil || err.Code != "simulation_canceled" {
		t.Fatal("cancellation ignored")
	}
}
