package worker

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"needsim/worker/engine"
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
	for _, id := range []int{3, 4, 5} {
		if _, err := catalog.ordinaryChest(id); err == nil {
			t.Fatalf("restricted item %d accepted", id)
		}
	}
	if !catalog.chestEnchants[1891] || catalog.chestEnchants[2] || catalog.chestEnchants[3] {
		t.Fatal("incorrect enchant restrictions")
	}
	for _, id := range []int{3, 7} {
		if catalog.enchants[id][0].supportedFor(warriorClassID) {
			t.Fatalf("unsupported enchant %d was accepted for export conversion", id)
		}
	}
	// A two-hand enchant is supported as a kind but fits only two-handers.
	if two := catalog.enchants[4][0]; !two.supportedFor(warriorClassID) || two.fits(catalogItem{WeaponType: "WeaponTypeSword", HandType: "HandTypeOneHand"}) || !two.fits(catalogItem{WeaponType: "WeaponTypeSword", HandType: "HandTypeTwoHand"}) {
		t.Fatal("a two-hand enchant must fit two-handers only")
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

func TestEffectNotesSeparateModeledUnmodeledAndUnknown(t *testing.T) {
	effect := catalogItem{ID: 1, Name: "proc", HasEffects: true}
	plain := catalogItem{ID: 2, Name: "plain"}
	set := catalogItem{ID: 3, Name: "set", HasSet: true}
	known := &itemCatalog{modeledItems: map[int]bool{1: true}}
	if known.effectNote(effect, "candidate") != nil || known.effectNote(plain, "candidate") != nil {
		t.Fatal("modeled or plain items must not be flagged")
	}
	if note := known.effectNote(catalogItem{ID: 9, Name: "x", HasEffects: true}, "candidate"); note == nil || note.Status != EffectNotSimulated {
		t.Fatalf("unmodeled effect not flagged: %+v", note)
	}
	if note := known.effectNote(set, "displaced"); note == nil || note.Status != SetUnverified || note.Role != "displaced" {
		t.Fatalf("unverified set not flagged: %+v", note)
	}
	if note := (&itemCatalog{}).effectNote(effect, "candidate"); note == nil || note.Status != EffectUnknown {
		t.Fatalf("missing list must report unknown: %+v", note)
	}
}

func TestParseRegisteredEffects(t *testing.T) {
	items, enchants, err := engine.ParseRegisteredEffects(strings.NewReader("# header\n\n# items\n744 Flask\n810 Hammer\n\n# enchants\n1900 Crusader\n"))
	if err != nil || !items[744] || !items[810] || !enchants[1900] || items[1900] {
		t.Fatalf("parse failed: %v %v %v", items, enchants, err)
	}
	for _, bad := range []string{"", "# items\nabc x\n", "744 before section\n"} {
		if _, _, err := engine.ParseRegisteredEffects(strings.NewReader(bad)); err == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
}

func TestEffectEnchantsAreAcceptedAndLabeled(t *testing.T) {
	runner := helperRunner(t)
	database, err := schema.Database(nil, runner.manifest.Revision)
	if err != nil {
		t.Fatal(err)
	}
	data := `{"items":[],"enchants":[
	 {"effectId":10,"type":"ItemTypeWeapon"},
	 {"effectId":11,"type":"ItemTypeWeapon","procKind":"EnchantProcKindCombat"},
	 {"effectId":12,"type":"ItemTypeWeapon","enchantEffects":[{"buffId":123}]},
	 {"effectId":13,"type":"ItemTypeWeapon","classAllowlist":["ClassWarlock"],"procKind":"EnchantProcKindCombat"}
	]}`
	if err := protojson.Unmarshal([]byte(data), database.Interface()); err != nil {
		t.Fatal(err)
	}
	catalog := &itemCatalog{items: map[int]catalogItem{}, chestEnchants: map[int]bool{}}
	if err := catalog.add(database); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[int][2]bool{10: {true, false}, 11: {true, true}, 12: {true, true}, 13: {false, true}} {
		if got := [2]bool{catalog.enchants[id][0].supportedFor(warriorClassID), catalog.enchants[id][0].HasEffects}; got != want {
			t.Fatalf("enchant %d: supported/effects %v, want %v", id, got, want)
		}
	}
	weapon := catalogItem{ID: 1, Name: "Sword", Type: "ItemTypeWeapon"}
	if catalog.enchantNote(weapon, 10, "displaced") != nil || catalog.enchantNote(weapon, 0, "displaced") != nil {
		t.Fatal("stat-only or absent enchants must not be flagged")
	}
	if note := catalog.enchantNote(weapon, 11, "displaced"); note == nil || note.Status != EffectUnknown || note.EnchantID != 11 {
		t.Fatalf("a missing list must report unknown: %+v", note)
	}
	catalog.modeledEnchants = map[int]bool{12: true}
	if note := catalog.enchantNote(weapon, 11, "displaced"); note == nil || note.Status != EffectNotSimulated {
		t.Fatalf("unmodeled proc enchant not flagged: %+v", note)
	}
	if catalog.enchantNote(weapon, 12, "displaced") != nil {
		t.Fatal("a simulated enchant must not be flagged")
	}
}

func TestEnchantClassRestrictionsApplyPerClass(t *testing.T) {
	enchant := catalogEnchant{Supported: true, Classes: []int{9}}
	if enchant.supportedFor(warriorClassID) || !enchant.supportedFor(9) {
		t.Fatal("a Warlock-only enchant must be usable by Warlocks and not Warriors")
	}
	if !(catalogEnchant{Supported: true}).supportedFor(warriorClassID) || (catalogEnchant{Classes: []int{1}}).supportedFor(1) {
		t.Fatal("an unrestricted enchant is usable by every class; an unsupported kind by none")
	}
}

// Each enchant kind follows the engine's own fit rule (enchantRowAppliesToItem).
func TestEnchantKindsFitItemsLikeTheEngine(t *testing.T) {
	sword := catalogItem{WeaponType: "WeaponTypeSword", HandType: "HandTypeOneHand"}
	twoHandedAxe := catalogItem{WeaponType: "WeaponTypeAxe", HandType: "HandTypeTwoHand"}
	staff := catalogItem{WeaponType: "WeaponTypeStaff", HandType: "HandTypeTwoHand"}
	shield := catalogItem{WeaponType: "WeaponTypeShield", HandType: "HandTypeOffHand"}
	frill := catalogItem{WeaponType: "WeaponTypeOffHand", HandType: "HandTypeOffHand"}
	bow := catalogItem{RangedType: "RangedWeaponTypeBow"}
	thrown := catalogItem{RangedType: "RangedWeaponTypeThrown"}
	wand := catalogItem{RangedType: "RangedWeaponTypeWand"}
	chest := catalogItem{ArmorType: "ArmorTypeMail"}
	for _, tt := range []struct {
		name string
		e    catalogEnchant
		item catalogItem
		fit  bool
	}{
		{"plain on a sword", catalogEnchant{Kind: "EnchantTypeNormal"}, sword, true},
		{"unset kind is plain", catalogEnchant{}, sword, true},
		{"plain on a shield", catalogEnchant{Kind: "EnchantTypeNormal"}, shield, false},
		{"plain on an off-hand item", catalogEnchant{}, frill, false},
		{"two-hand on a two-hander", catalogEnchant{Kind: "EnchantTypeTwoHand"}, twoHandedAxe, true},
		{"two-hand on a one-hander", catalogEnchant{Kind: "EnchantTypeTwoHand"}, sword, false},
		{"staff on a staff", catalogEnchant{Kind: "EnchantTypeStaff"}, staff, true},
		{"staff on an axe", catalogEnchant{Kind: "EnchantTypeStaff"}, twoHandedAxe, false},
		{"shield on a shield", catalogEnchant{Kind: "EnchantTypeShield"}, shield, true},
		{"shield on a sword", catalogEnchant{Kind: "EnchantTypeShield"}, sword, false},
		{"off-hand on an off-hand item", catalogEnchant{Kind: "EnchantTypeOffHand"}, frill, true},
		{"kit on armor", catalogEnchant{Kind: "EnchantTypeKit"}, chest, true},
		{"scope on a bow", catalogEnchant{Primary: "ItemTypeRanged"}, bow, true},
		{"scope on a thrown weapon", catalogEnchant{Primary: "ItemTypeRanged"}, thrown, false},
		{"plain on a bow", catalogEnchant{Primary: "ItemTypeWeapon"}, bow, false},
		{"plain on a wand", catalogEnchant{Primary: "ItemTypeWeapon"}, wand, true},
	} {
		if got := tt.e.fits(tt.item); got != tt.fit {
			t.Errorf("%s: fits %v, want %v", tt.name, got, tt.fit)
		}
	}
}

// Every item the pinned engine can simulate has a quality in the generated table, so no result shows an uncoloured
// name for lack of data; and a comparison's items carry it.
func TestEveryCatalogItemHasAQuality(t *testing.T) {
	cache := os.Getenv("NEEDSIM_ENGINE_CACHE")
	if cache == "" {
		t.Skip("set NEEDSIM_ENGINE_CACHE to read the pinned item database")
	}
	runner, failure := New(context.Background(), Config{CacheDir: cache})
	if failure != nil {
		t.Fatal(failure)
	}
	catalog, failure := runner.loadCatalog()
	if failure != nil {
		t.Fatal(failure)
	}
	var missing []int
	for id, item := range catalog.items {
		if item.Quality == "" {
			missing = append(missing, id)
		}
	}
	if len(missing) > 0 {
		sort.Ints(missing)
		t.Fatalf("%d of %d items have no quality, first %v", len(missing), len(catalog.items), missing[:min(len(missing), 10)])
	}
	comparison, failure := runner.ComparisonFromExport(exportRequest(t), ExportSettings{Rotation: "fury", Preset: "unbuffed-v1"})
	if failure != nil {
		t.Fatal(failure)
	}
	prepared, failure := runner.preparePlacements(comparison)
	if failure != nil {
		t.Fatal(failure)
	}
	if prepared.candidate.Quality == "" || len(prepared.variants) == 0 || prepared.variants[0].replaces[0].Quality == "" {
		t.Fatalf("a comparison's items carry no quality: %+v", prepared.candidate)
	}
}
