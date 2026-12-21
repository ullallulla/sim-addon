package worker

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"google.golang.org/protobuf/reflect/protoreflect"

	"needsim/protocol"
	"needsim/worker/engine"
	itemdata "needsim/worker/items"
	"needsim/worker/schema"
)

type catalogItemEffect struct {
	BuffName   string
	DurationMS int
	CooldownMS int
	IsOnUse    bool
	IsProc     bool
	PPM        float64
	Stats      map[int]float64
}

type catalogItem struct {
	ID              int
	Name            string
	ItemLevel       int
	Phase           int
	SetName         string
	Type            string
	ArmorType       string
	Classes         []int
	HasScaling      bool
	HasSet          bool
	HasEffects      bool
	HasRandomSuffix bool
	// RandomSuffixOptions are the suffix IDs the engine database allows on the item.
	RandomSuffixOptions []int
	WeaponType          string
	HandType            string
	RangedType          string
	WeaponSpeed         float64
	WeaponDamageMin     float64
	WeaponDamageMax     float64
	WeaponDPS           float64
	Stats               map[int]float64
	PseudoStats         []float64
	HP5                 int
	Effects             []catalogItemEffect
	Unique              bool
	LimitCategory       int
	RequiredProfession  string
	Faction             int
	// Quality is the item's quality ("epic"), from the generated table in worker/items; "" when it is unknown.
	Quality string
}

type catalogEnchant struct {
	EffectID int
	Name     string
	Types    map[string]bool
	// Classes is the enchant's class allowlist; empty means every class.
	Classes []int
	// Kind is the engine's enchant kind (EnchantTypeNormal, TwoHand, Staff, Shield,
	// OffHand, Kit) and Primary the item type it is listed under; fits applies the
	// engine's own rule for them to a particular item.
	Kind    string
	Primary string
	// Supported means the adapter can represent the enchant regardless of
	// class: no profession requirement. Whether it fits an item is a separate
	// question (fits), and so is the class (supportedFor).
	Supported bool
	// HasEffects marks an enchant whose benefit needs an engine handler (a
	// proc or effect list) rather than plain stats.
	HasEffects bool
}

// int32List reads a repeated integer field.
func int32List(list protoreflect.List) []int {
	values := make([]int, list.Len())
	for i := range values {
		values[i] = int(list.Get(i).Int())
	}
	return values
}

type itemCatalog struct {
	// suffixNames names the engine's random suffixes by ID, for notes.
	suffixNames   map[int]string
	items         map[int]catalogItem
	chestEnchants map[int]bool
	enchants      map[int][]catalogEnchant
	// consumables are the engine's consumables by item ID, for the dashboard's consumables chooser.
	consumables map[int]catalogConsumable
	// modeledItems lists items the engine registers an effect for. It is nil
	// when the engine build did not record the list, which means "unknown".
	modeledItems    map[int]bool
	modeledEnchants map[int]bool
}

func (r *Runner) loadCatalog() (*itemCatalog, *protocol.Error) {
	r.catalogOnce.Do(func() {
		catalog := &itemCatalog{items: make(map[int]catalogItem), chestEnchants: make(map[int]bool)}
		for _, relative := range []string{"assets/database/db.bin", "assets/database/leftover_db.bin"} {
			path := filepath.Join(r.manifest.SourcePath, filepath.FromSlash(relative))
			file, err := os.Open(path)
			if err != nil {
				r.catalogError = problem("worker_unavailable", "Cannot read pinned item database: "+err.Error())
				return
			}
			data, err := io.ReadAll(io.LimitReader(file, 32*1024*1024+1))
			file.Close()
			if err != nil || len(data) > 32*1024*1024 {
				r.catalogError = problem("worker_unavailable", "Item database is unreadable or exceeds 32 MiB.")
				return
			}
			digest := sha256.Sum256(data)
			if hex.EncodeToString(digest[:]) != r.manifest.InputSHA256[relative] {
				r.catalogError = problem("worker_unavailable", "Pinned item database checksum mismatch.")
				return
			}
			database, err := schema.Database(data, r.manifest.Revision)
			if err != nil {
				r.catalogError = problem("worker_unavailable", "Invalid pinned item database: "+shortMessage(err.Error()))
				return
			}
			if err := catalog.add(database); err != nil {
				r.catalogError = problem("worker_unavailable", err.Error())
				return
			}
		}
		// Best effort: a missing list reports effect support as unknown.
		if file, err := os.Open(filepath.Join(filepath.Dir(r.manifest.SourcePath), engine.RegisteredEffectsFile)); err == nil {
			if items, enchants, err := engine.ParseRegisteredEffects(file); err == nil {
				catalog.modeledItems, catalog.modeledEnchants = items, enchants
			}
			file.Close()
		}
		r.catalog = catalog
	})
	return r.catalog, r.catalogError
}

func (c *itemCatalog) add(database protoreflect.Message) error {
	if c.enchants == nil {
		c.enchants = make(map[int][]catalogEnchant)
	}
	items := database.Get(database.Descriptor().Fields().ByName("items")).List()
	for i := 0; i < items.Len(); i++ {
		item := items.Get(i).Message()
		id := int(intField(item, "id"))
		if id <= 0 {
			return fmt.Errorf("Pinned database contains an invalid item ID.")
		}
		// The native loader appends leftovers after the main database and keeps
		// the first row for a repeated item ID.
		if _, exists := c.items[id]; exists {
			continue
		}
		fields := item.Descriptor().Fields()
		scaling := item.Get(fields.ByName("scaling_options")).Map()
		classes := classList(item)
		setName := item.Get(fields.ByName("set_name")).String()
		ilvl := int(intField(item, "ilvl"))
		hasScaling := scaling.Has(protoreflect.ValueOfInt32(0).MapKey())
		var stats map[int]float64
		var dmgMin, dmgMax, dps float64
		var hp5 int
		if hasScaling {
			if scaled := scaling.Get(protoreflect.ValueOfInt32(0).MapKey()).Message(); scaled.IsValid() {
				if scaledIlvl := int(intField(scaled, "ilvl")); scaledIlvl > 0 {
					ilvl = scaledIlvl
				}
				dmgMin = floatField(scaled, "weapon_damage_min")
				dmgMax = floatField(scaled, "weapon_damage_max")
				dps = floatField(scaled, "unrounded_dps")
				hp5 = int(intField(scaled, "hp5"))
				stats = statMapField(scaled, "stats")
			}
		}
		c.items[id] = catalogItem{ID: id, Name: item.Get(fields.ByName("name")).String(),
			ItemLevel: ilvl, Phase: int(intField(item, "phase")), SetName: setName,
			Quality: itemdata.Quality(id), Type: enumField(item, "type"),
			ArmorType: enumField(item, "armor_type"), Classes: classes,
			WeaponType: enumField(item, "weapon_type"), HandType: enumField(item, "hand_type"), RangedType: enumField(item, "ranged_weapon_type"),
			WeaponSpeed: floatField(item, "weapon_speed"), WeaponDamageMin: dmgMin, WeaponDamageMax: dmgMax, WeaponDPS: dps,
			Stats: stats, PseudoStats: floatListField(item, "pseudo_stats"), HP5: hp5, Effects: itemEffectList(item, "item_effects"),
			Unique: item.Get(fields.ByName("unique")).Bool(), LimitCategory: int(intField(item, "limit_category")),
			RequiredProfession: enumField(item, "required_profession"), Faction: int(intField(item, "faction_restriction")),
			HasSet:          intField(item, "set_id") != 0 || setName != "",
			HasEffects:      item.Get(fields.ByName("item_effects")).List().Len() != 0,
			HasRandomSuffix: item.Get(fields.ByName("random_suffix_options")).List().Len() != 0, RandomSuffixOptions: int32List(item.Get(fields.ByName("random_suffix_options")).List()),
			HasScaling: hasScaling}
	}
	if c.suffixNames == nil {
		c.suffixNames = map[int]string{}
	}
	suffixes := database.Get(database.Descriptor().Fields().ByName("random_suffixes")).List()
	for i := 0; i < suffixes.Len(); i++ {
		suffix := suffixes.Get(i).Message()
		c.suffixNames[int(intField(suffix, "id"))] = suffix.Get(suffix.Descriptor().Fields().ByName("name")).String()
	}
	if c.consumables == nil {
		c.consumables = make(map[int]catalogConsumable)
	}
	consumables := database.Get(database.Descriptor().Fields().ByName("consumables")).List()
	for i := 0; i < consumables.Len(); i++ {
		consumable := consumables.Get(i).Message()
		id := int(intField(consumable, "id"))
		if _, exists := c.consumables[id]; exists || id <= 0 {
			continue // as for items, the first row for an ID wins
		}
		fields := consumable.Descriptor().Fields()
		profession := enumField(consumable, "required_profession")
		if intField(consumable, "required_profession") == 0 {
			profession = ""
		}
		classes := consumable.Get(fields.ByName("potion_classes")).List()
		potionClasses := make([]int, classes.Len())
		for j := range potionClasses {
			potionClasses[j] = int(classes.Get(j).Enum())
		}
		stats, pseudoStats := unitStatsFields(consumable, "unit_stats")
		c.consumables[id] = catalogConsumable{ID: id, Name: consumable.Get(fields.ByName("name")).String(), Type: int(intField(consumable, "type")),
			Classes: classList(consumable), Profession: profession, ProfessionRank: int(intField(consumable, "req_prof_rank")),
			PotionClasses: potionClasses, OnUse: consumable.Get(fields.ByName("item_effects")).List().Len() != 0, Level: int(intField(consumable, "lvl")),
			Stats: stats, PseudoStats: pseudoStats}
	}
	enchants := database.Get(database.Descriptor().Fields().ByName("enchants")).List()
	for i := 0; i < enchants.Len(); i++ {
		enchant := enchants.Get(i).Message()
		allowed := allowsWarrior(classList(enchant)) && intField(enchant, "required_profession") == 0
		noProfession := intField(enchant, "required_profession") == 0
		chest := enumField(enchant, "type") == "ItemTypeChest"
		extra := enchant.Get(enchant.Descriptor().Fields().ByName("extra_types")).List()
		types := map[string]bool{enumField(enchant, "type"): true}
		for j := 0; j < extra.Len(); j++ {
			field := enchant.Descriptor().Fields().ByName("extra_types")
			if value := field.Enum().Values().ByNumber(extra.Get(j).Enum()); value != nil {
				types[string(value.Name())] = true
			}
			if extra.Get(j).Enum() == 5 {
				chest = true
			}
		}
		if allowed && chest {
			c.chestEnchants[int(intField(enchant, "effect_id"))] = true
		}
		id := int(intField(enchant, "effect_id"))
		kind := enumField(enchant, "enchant_type")
		name := enchant.Get(enchant.Descriptor().Fields().ByName("name")).String()
		c.enchants[id] = append(c.enchants[id], catalogEnchant{EffectID: id, Name: name, Types: types, Classes: classList(enchant),
			Kind: kind, Primary: enumField(enchant, "type"), Supported: noProfession,
			HasEffects: intField(enchant, "proc_kind") != 0 ||
				enchant.Get(enchant.Descriptor().Fields().ByName("enchant_effects")).List().Len() != 0})
	}
	return nil
}

func intField(message protoreflect.Message, name protoreflect.Name) int64 {
	field := message.Descriptor().Fields().ByName(name)
	if field == nil {
		return 0
	}
	if field.Kind() == protoreflect.EnumKind {
		return int64(message.Get(field).Enum())
	}
	return message.Get(field).Int()
}

func floatField(message protoreflect.Message, name protoreflect.Name) float64 {
	field := message.Descriptor().Fields().ByName(name)
	if field == nil {
		return 0
	}
	return message.Get(field).Float()
}

func floatListField(message protoreflect.Message, name protoreflect.Name) []float64 {
	field := message.Descriptor().Fields().ByName(name)
	if field == nil {
		return nil
	}
	list := message.Get(field).List()
	if list.Len() == 0 {
		return nil
	}
	out := make([]float64, list.Len())
	for i := range out {
		out[i] = list.Get(i).Float()
	}
	return out
}

func unitStatsFields(message protoreflect.Message, name protoreflect.Name) (stats, pseudoStats []float64) {
	field := message.Descriptor().Fields().ByName(name)
	if field == nil || !message.Has(field) {
		return nil, nil
	}
	us := message.Get(field).Message()
	return floatListField(us, "stats"), floatListField(us, "pseudo_stats")
}

func statMapField(message protoreflect.Message, name protoreflect.Name) map[int]float64 {
	field := message.Descriptor().Fields().ByName(name)
	if field == nil {
		return nil
	}
	m := message.Get(field).Map()
	if m.Len() == 0 {
		return nil
	}
	out := make(map[int]float64, m.Len())
	m.Range(func(k protoreflect.MapKey, v protoreflect.Value) bool {
		if val := v.Float(); val != 0 {
			out[int(k.Int())] = val
		}
		return true
	})
	return out
}

func itemEffectList(message protoreflect.Message, name protoreflect.Name) []catalogItemEffect {
	field := message.Descriptor().Fields().ByName(name)
	if field == nil {
		return nil
	}
	list := message.Get(field).List()
	if list.Len() == 0 {
		return nil
	}
	out := make([]catalogItemEffect, 0, list.Len())
	for i := 0; i < list.Len(); i++ {
		eff := list.Get(i).Message()
		ef := eff.Descriptor().Fields()
		ce := catalogItemEffect{
			DurationMS: int(intField(eff, "effect_duration_ms")),
		}
		if f := ef.ByName("buff_name"); f != nil {
			ce.BuffName = eff.Get(f).String()
		}
		if f := ef.ByName("on_use"); f != nil && eff.Has(f) {
			ce.IsOnUse = true
			ce.CooldownMS = int(intField(eff.Get(f).Message(), "cooldown_ms"))
		}
		if f := ef.ByName("proc"); f != nil && eff.Has(f) {
			ce.IsProc = true
			ce.PPM = floatField(eff.Get(f).Message(), "ppm")
		}
		if f := ef.ByName("scaling_options"); f != nil {
			sc := eff.Get(f).Map()
			if sc.Has(protoreflect.ValueOfInt32(0).MapKey()) {
				if scaled := sc.Get(protoreflect.ValueOfInt32(0).MapKey()).Message(); scaled.IsValid() {
					ce.Stats = statMapField(scaled, "stats")
				}
			}
		}
		out = append(out, ce)
	}
	return out
}

func enumField(message protoreflect.Message, name protoreflect.Name) string {
	field := message.Descriptor().Fields().ByName(name)
	value := field.Enum().Values().ByNumber(message.Get(field).Enum())
	if value == nil {
		return ""
	}
	return string(value.Name())
}

func classList(message protoreflect.Message) []int {
	list := message.Get(message.Descriptor().Fields().ByName("class_allowlist")).List()
	classes := make([]int, list.Len())
	for i := range classes {
		classes[i] = int(list.Get(i).Enum())
	}
	return classes
}

// warriorClassID is the engine's Class value for Warrior; the legacy chest
// comparison (version 1) is Warrior-only.
const warriorClassID = 1

func allowsWarrior(classes []int) bool { return allowsClass(classes, warriorClassID) }

// allowsClass reports whether an allowlist (empty means everyone) names a class.
func allowsClass(allowlist []int, class int) bool {
	if len(allowlist) == 0 {
		return true
	}
	for _, allowed := range allowlist {
		if allowed == class {
			return true
		}
	}
	return false
}

// fits is the engine's own rule for whether an enchant applies to an item
// (sim/core/database.go, enchantRowAppliesToItem): two-hand enchants need a
// two-hander, staff enchants a staff, shield and off-hand enchants exactly shields
// and off-hand items, and ranged enchants a bow, crossbow or gun (while any other
// enchant needs the item to have no ranged type, or a wand). An unset kind is
// a plain enchant. Slot eligibility is checked separately through Types.
func (e catalogEnchant) fits(item catalogItem) bool {
	if e.Kind == "EnchantTypeTwoHand" && item.HandType != "HandTypeTwoHand" {
		return false
	}
	if e.Kind == "EnchantTypeStaff" && item.WeaponType != "WeaponTypeStaff" {
		return false
	}
	if (e.Kind == "EnchantTypeShield") != (item.WeaponType == "WeaponTypeShield") {
		return false
	}
	if (e.Kind == "EnchantTypeOffHand") != (item.WeaponType == "WeaponTypeOffHand") {
		return false
	}
	unknownRanged := item.RangedType == "" || item.RangedType == "RangedWeaponTypeUnknown"
	if e.Primary == "ItemTypeRanged" {
		return item.RangedType == "RangedWeaponTypeBow" || item.RangedType == "RangedWeaponTypeCrossbow" || item.RangedType == "RangedWeaponTypeGun"
	}
	return unknownRanged || item.RangedType == "RangedWeaponTypeWand"
}

// supportedFor reports whether the adapter can represent the enchant for a class.
func (e catalogEnchant) supportedFor(class int) bool {
	return e.Supported && allowsClass(e.Classes, class)
}

func (c *itemCatalog) ordinaryChest(id int) (catalogItem, *protocol.Error) {
	item, exists := c.items[id]
	if !exists {
		return catalogItem{}, problem("invalid_armor_candidate", fmt.Sprintf("The simulator does not know item %d, so it cannot be compared (it may be new in this game version).", id))
	}
	if !allowsWarrior(item.Classes) || item.Type != "ItemTypeChest" || item.ArmorType != "ArmorTypePlate" {
		return catalogItem{}, problem("invalid_armor_candidate", "This comparison requires Warrior-compatible plate chest armor.")
	}
	if item.HasRandomSuffix || item.RequiredProfession != "" && item.RequiredProfession != "ProfessionUnknown" || item.Faction != 0 || !item.HasScaling {
		return catalogItem{}, problem("unsupported_armor_candidate", "Random variants, profession/faction restrictions, and missing scaling data are outside this comparison's scope.")
	}
	return item, nil
}

// Effect support states reported with a comparison.
const (
	EffectNotSimulated = "not_simulated" // the engine has no handler: the result omits the effect
	EffectUnknown      = "unknown"       // the engine build did not record which effects it models
	SetUnverified      = "set_unverified"
	// SuffixUnverified marks a random suffix read from an item link as the engine's own
	// ID. It is checked against the item's allowed suffixes, but no real Forever link
	// has confirmed that the game's number is the engine's.
	SuffixUnverified = "suffix_unverified"
	// AmmoUnverified marks a Hunter's ranged weapon changing between arrow weapons (bow,
	// crossbow) and another kind: the engine applies the one ammunition the export reports
	// whatever the weapon (by design: a gun is taken to fire arrows too), so the result may credit
	// ammunition damage the new weapon would not really have.
	AmmoUnverified = "ammo_unverified"
)

// EffectNote explains why an item's contribution may be understated.
type EffectNote struct {
	ItemID int `json:"item_id"`
	// EnchantID is set when the note concerns the item's enchant, not the item.
	EnchantID int `json:"enchant_id,omitempty"`
	// RandomSuffixID is set when the note concerns the item's random suffix.
	RandomSuffixID int    `json:"random_suffix_id,omitempty"`
	Name           string `json:"name"`
	Role           string `json:"role"`
	Status         string `json:"status"`
}

// effectNote returns nil when everything the item does is simulated or
// there is nothing beyond its stats to simulate.
func (c *itemCatalog) effectNote(item catalogItem, role string) *EffectNote {
	status := ""
	switch {
	case item.HasEffects && c.modeledItems == nil:
		status = EffectUnknown
	case item.HasEffects && !c.modeledItems[item.ID]:
		status = EffectNotSimulated
	case item.HasSet && !referenceItems[item.ID]:
		// Set bonuses are not part of the effect list; no source says they are modeled.
		status = SetUnverified
	}
	if status == "" {
		return nil
	}
	return &EffectNote{ItemID: item.ID, Name: item.Name, Role: role, Status: status}
}

// suffixNote labels a random suffix taken from a link as unverified.
func (c *itemCatalog) suffixNote(item catalogItem, suffixID int, role string) *EffectNote {
	if suffixID == 0 {
		return nil
	}
	name := item.Name
	if suffix := c.suffixNames[suffixID]; suffix != "" {
		name += " " + suffix
	}
	return &EffectNote{ItemID: item.ID, RandomSuffixID: suffixID, Name: name, Role: role, Status: SuffixUnverified}
}

// enchantNote reports an enchant whose effect the engine does not simulate.
// The same enchant ID can exist on several slots, so any matching row with
// effects counts; stat-only enchants never need a handler.
func (c *itemCatalog) enchantNote(item catalogItem, enchantID int, role string) *EffectNote {
	if enchantID == 0 {
		return nil
	}
	effects := false
	for _, enchant := range c.enchants[enchantID] {
		effects = effects || enchant.Types[item.Type] && enchant.HasEffects
	}
	if !effects {
		return nil
	}
	status := EffectNotSimulated
	if c.modeledEnchants == nil {
		status = EffectUnknown
	} else if c.modeledEnchants[enchantID] {
		return nil
	}
	return &EffectNote{ItemID: item.ID, EnchantID: enchantID, Name: item.Name, Role: role, Status: status}
}
