package worker

import (
	"fmt"
	"sort"

	"needsim/protocol"
)

// ConsumablesChoice is a set of consumables a person chose on the dashboard, in the engine's ConsumesSpec field names.
// When a run option carries one it replaces the preset's consumables outright; an empty one means none. Its IDs are
// checked against the pinned engine database and the character when the export is converted.
type ConsumablesChoice struct {
	FlaskID         int   `json:"flaskId,omitempty"`
	FoodID          int   `json:"foodId,omitempty"`
	ConjuredID      int   `json:"conjuredId,omitempty"`
	ExplosiveID     int   `json:"explosiveId,omitempty"`
	MHImbueID       int   `json:"mhImbueId,omitempty"`
	OHImbueID       int   `json:"ohImbueId,omitempty"`
	MHWeaponImbueID int   `json:"mhWeaponImbueId,omitempty"`
	OHWeaponImbueID int   `json:"ohWeaponImbueId,omitempty"`
	OffensivePotID  int   `json:"offensivePotId,omitempty"`
	ResourcePotID   int   `json:"resourcePotId,omitempty"`
	DefensivePotID  int   `json:"defensivePotId,omitempty"`
	ElixirIDs       []int `json:"elixirIds,omitempty"`
	ExtraIDs        []int `json:"extraIds,omitempty"`
}

// maxListedConsumables bounds the elixir and extra lists; upstream's fullest reference set has nine elixirs.
const maxListedConsumables = 16

// The engine's ConsumableType and PotionClass values (proto/common.proto) the slots are defined by.
const (
	consumableUnknown     = 0
	consumablePotion      = 1
	consumableFlask       = 2
	consumableFood        = 3
	consumableScroll      = 4
	consumableExplosive   = 5
	consumableImbue       = 6
	consumableOther       = 7
	consumableDevice      = 10
	consumableElixir      = 11
	consumableConjured    = 12
	consumableWeaponImbue = 13

	potionResource  = 1
	potionDefensive = 2
	potionOffensive = 3
)

// ConsumableSlot is one place a consumable can go: one item, or several for elixirs and extras. Kinds are the
// engine's ConsumableType values it accepts; PotionClass, when set, is the potion class a potion slot needs.
type ConsumableSlot struct {
	Field       string `json:"field"`
	Label       string `json:"label"`
	Multiple    bool   `json:"multiple"`
	kinds       []int
	potionClass int
}

// consumableSlots follows ConsumesSpec, in the order the dashboard lists them. The kinds were read off upstream's
// own reference sets: an elixir slot also takes the few "other" items upstream files as elixirs, and extras take
// scrolls, explosives such as sapper charges, jujus, devices and the foods with an on-use effect.
var consumableSlots = []ConsumableSlot{
	{Field: "flaskId", Label: "Flask", kinds: []int{consumableFlask}},
	{Field: "elixirIds", Label: "Elixirs", Multiple: true, kinds: []int{consumableElixir, consumableOther, consumableUnknown}},
	{Field: "foodId", Label: "Food", kinds: []int{consumableFood}},
	{Field: "mhImbueId", Label: "Main-hand stone or oil", kinds: []int{consumableImbue}},
	{Field: "ohImbueId", Label: "Off-hand stone or oil", kinds: []int{consumableImbue}},
	{Field: "mhWeaponImbueId", Label: "Main-hand poison or imbue", kinds: []int{consumableWeaponImbue}},
	{Field: "ohWeaponImbueId", Label: "Off-hand poison or imbue", kinds: []int{consumableWeaponImbue}},
	{Field: "offensivePotId", Label: "Damage potion", kinds: []int{consumablePotion}, potionClass: potionOffensive},
	{Field: "resourcePotId", Label: "Mana, rage or energy potion", kinds: []int{consumablePotion}, potionClass: potionResource},
	{Field: "defensivePotId", Label: "Defensive potion", kinds: []int{consumablePotion}, potionClass: potionDefensive},
	{Field: "conjuredId", Label: "Rune, healthstone or mana gem", kinds: []int{consumableConjured}},
	{Field: "explosiveId", Label: "Explosive", kinds: []int{consumableExplosive}},
	{Field: "extraIds", Label: "Extras: scrolls, jujus, sapper charges and other on-use items", Multiple: true,
		kinds: []int{consumableScroll, consumableExplosive, consumableOther, consumableUnknown, consumableDevice, consumableFood}},
}

type catalogConsumable struct {
	ID             int
	Name           string
	Type           int
	Classes        []int
	Profession     string // the engine's Profession name, "" when none is needed
	ProfessionRank int
	PotionClasses  []int
	OnUse          bool
	Level          int // the level it requires, or its item level (the engine's lvl)
	Stats          []float64
	PseudoStats    []float64
}

// accepts says whether a slot takes the consumable. A food in the extras needs an on-use effect: eating it is the
// food slot's job.
func (s ConsumableSlot) accepts(c catalogConsumable) bool {
	kindOK := false
	for _, kind := range s.kinds {
		if c.Type == kind {
			kindOK = true
		}
	}
	if !kindOK {
		return false
	}
	if s.Field == "extraIds" && c.Type == consumableFood && !c.OnUse {
		return false
	}
	// An "other" item is an elixir only when the engine gives it a potion class (Juju Might, Cerebral Cortex
	// Compound); holiday foods and drinks filed as "other" are not.
	if s.Field == "elixirIds" && c.Type != consumableElixir && len(c.PotionClasses) == 0 {
		return false
	}
	if s.potionClass != 0 {
		for _, class := range c.PotionClasses {
			if class == s.potionClass {
				return true
			}
		}
		return false
	}
	return true
}

// ConsumableOption is one consumable the dashboard offers: the slots it fits, the classes that may use it (engine
// class numbers; none means every class) and the profession it needs.
type ConsumableOption struct {
	ID             int      `json:"id"`
	Name           string   `json:"name"`
	Slots          []string `json:"slots"`
	Classes        []int    `json:"classes,omitempty"`
	Profession     string   `json:"profession,omitempty"`
	ProfessionRank int      `json:"profession_rank,omitempty"`
	// Level orders a slot's list, strongest first: the level the item requires, or its item level.
	Level int `json:"level,omitempty"`
	// Common lists the slots upstream's own reference setups put the item in; the dashboard lists those by default
	// and the rest of the 400-odd consumables only when asked.
	Common []string `json:"common,omitempty"`
}

// ConsumableChoices lists the pinned engine's consumables by the slots they fit, for the dashboard's chooser.
func (r *Runner) ConsumableChoices() ([]ConsumableSlot, []ConsumableOption, *protocol.Error) {
	catalog, failure := r.loadCatalog()
	if failure != nil {
		return nil, nil, failure
	}
	common := referenceConsumableSlots()
	options := make([]ConsumableOption, 0, len(catalog.consumables))
	for _, c := range catalog.consumables {
		option := ConsumableOption{ID: c.ID, Name: c.Name, Classes: c.Classes, Profession: c.Profession, ProfessionRank: c.ProfessionRank, Level: c.Level, Common: common[c.ID]}
		for _, slot := range consumableSlots {
			if slot.accepts(c) {
				option.Slots = append(option.Slots, slot.Field)
			}
		}
		if len(option.Slots) > 0 && c.Name != "" {
			options = append(options, option)
		}
	}
	sort.Slice(options, func(i, j int) bool {
		if options[i].Name != options[j].Name {
			return options[i].Name < options[j].Name
		}
		return options[i].ID < options[j].ID
	})
	return append([]ConsumableSlot(nil), consumableSlots...), options, nil
}

// fields lists the choice slot by slot: the field name and its IDs, single slots holding at most one.
func (c *ConsumablesChoice) fields() map[string][]int {
	single := func(id int) []int {
		if id == 0 {
			return nil
		}
		return []int{id}
	}
	return map[string][]int{
		"flaskId": single(c.FlaskID), "foodId": single(c.FoodID), "conjuredId": single(c.ConjuredID), "explosiveId": single(c.ExplosiveID),
		"mhImbueId": single(c.MHImbueID), "ohImbueId": single(c.OHImbueID), "mhWeaponImbueId": single(c.MHWeaponImbueID),
		"ohWeaponImbueId": single(c.OHWeaponImbueID), "offensivePotId": single(c.OffensivePotID), "resourcePotId": single(c.ResourcePotID),
		"defensivePotId": single(c.DefensivePotID), "elixirIds": c.ElixirIDs, "extraIds": c.ExtraIDs,
	}
}

// normalize checks the choice's shape (no database is needed): positive IDs, bounded lists, sorted and unique lists,
// so the same choice always fingerprints the same.
func (c *ConsumablesChoice) normalize() (*ConsumablesChoice, *protocol.Error) {
	if c == nil {
		return nil, nil
	}
	out := *c
	bad := func(message string) *protocol.Error {
		return &protocol.Error{Code: "unsupported_export_settings", Message: message}
	}
	for field, ids := range c.fields() {
		for _, id := range ids {
			if id <= 0 {
				return nil, bad(fmt.Sprintf("Consumable %d in %s is not an item ID.", id, field))
			}
		}
	}
	clean := func(ids []int) ([]int, *protocol.Error) {
		if len(ids) > maxListedConsumables {
			return nil, bad(fmt.Sprintf("At most %d elixirs or extras can be chosen.", maxListedConsumables))
		}
		seen := map[int]bool{}
		var kept []int
		for _, id := range ids {
			if !seen[id] {
				seen[id] = true
				kept = append(kept, id)
			}
		}
		sort.Ints(kept)
		return kept, nil
	}
	var failure *protocol.Error
	if out.ElixirIDs, failure = clean(c.ElixirIDs); failure != nil {
		return nil, failure
	}
	if out.ExtraIDs, failure = clean(c.ExtraIDs); failure != nil {
		return nil, failure
	}
	return &out, nil
}

// native checks the choice against the pinned database and the character (class, professions) and returns it as
// the player's consumables. Every refusal names the item and why.
func (c *ConsumablesChoice) native(catalog *itemCatalog, classID int, characterProfessions []protocol.Profession) (map[string]any, *protocol.Error) {
	refuse := func(message string) *protocol.Error {
		return &protocol.Error{Code: "unsupported_export_settings", Message: message, Issues: []protocol.Issue{{Path: "options.consumables", Message: message}}}
	}
	has := map[string]int{}
	for _, profession := range characterProfessions {
		if name := professions[profession.ID]; name != "" {
			has[name] = profession.Rank
		}
	}
	native := map[string]any{}
	for _, slot := range consumableSlots {
		ids := c.fields()[slot.Field]
		for _, id := range ids {
			item, known := catalog.consumables[id]
			switch {
			case !known:
				return nil, refuse(fmt.Sprintf("The simulator does not know consumable %d.", id))
			case !slot.accepts(item):
				return nil, refuse(fmt.Sprintf("%s does not go in the %s slot.", item.Name, slot.Label))
			case !allowsClass(item.Classes, classID):
				return nil, refuse(fmt.Sprintf("%s cannot be used by this class.", item.Name))
			case item.Profession != "" && has[item.Profession] < item.ProfessionRank:
				return nil, refuse(fmt.Sprintf("%s needs %s %d, which the character does not have.", item.Name, item.Profession, item.ProfessionRank))
			}
		}
		switch {
		case len(ids) == 0:
		case slot.Multiple:
			list := make([]any, len(ids))
			for i, id := range ids {
				list[i] = id
			}
			native[slot.Field] = list
		default:
			native[slot.Field] = ids[0]
		}
	}
	return native, nil
}

// choiceFrom reads a template's native consumables back into a choice, for the menu: the reference set the
// dashboard ticks when Reference consumables is chosen. Fields outside the slots (the potion lists the engine fills
// itself) are left out.
func choiceFrom(native map[string]any) *ConsumablesChoice {
	if native == nil {
		return &ConsumablesChoice{}
	}
	number := func(field string) int {
		switch value := native[field].(type) {
		case float64:
			return int(value)
		case int:
			return value
		}
		return 0
	}
	list := func(field string) []int {
		values, _ := native[field].([]any)
		var ids []int
		for _, value := range values {
			if id, ok := value.(float64); ok {
				ids = append(ids, int(id))
			}
		}
		sort.Ints(ids)
		return ids
	}
	return &ConsumablesChoice{FlaskID: number("flaskId"), FoodID: number("foodId"), ConjuredID: number("conjuredId"), ExplosiveID: number("explosiveId"),
		MHImbueID: number("mhImbueId"), OHImbueID: number("ohImbueId"), MHWeaponImbueID: number("mhWeaponImbueId"), OHWeaponImbueID: number("ohWeaponImbueId"),
		OffensivePotID: number("offensivePotId"), ResourcePotID: number("resourcePotId"), DefensivePotID: number("defensivePotId"),
		ElixirIDs: list("elixirIds"), ExtraIDs: list("extraIds")}
}

// count is how many consumables the choice holds, for the result's note.
func (c *ConsumablesChoice) count() int {
	total := 0
	for _, ids := range c.fields() {
		total += len(ids)
	}
	return total
}

// consumablesNote says, with every result that used them, that the consumables were chosen on the dashboard and are
// not a set upstream's recorded results cover.
func consumablesNote(chosen *ConsumablesChoice) string {
	if chosen.count() == 0 {
		return "No consumables were used: they were all turned off on the dashboard."
	}
	return fmt.Sprintf("The consumables were chosen on the dashboard (%d), not the rotation's reference set, so this setup is not checked against upstream's recorded results.", chosen.count())
}

// extraCommonConsumables adds consumables that upstream's website UI presets use (such as Elemental Sharpening Stone
// in DPS Warrior, Rogue, and Protection Warrior BiS) even when the Go test suite's reference fixtures use pre-raid
// stones instead.
var extraCommonConsumables = map[int][]string{
	18262: {"mhImbueId", "ohImbueId"}, // Elemental Sharpening Stone
}

// referenceConsumableSlots maps each consumable upstream's reference setups use to the slots they put it in, read
// from every verified rotation's template: the curated short list the dashboard leads with.
func referenceConsumableSlots() map[int][]string {
	slots := map[int][]string{}
	add := func(id int, field string) {
		for _, existing := range slots[id] {
			if existing == field {
				return
			}
		}
		slots[id] = append(slots[id], field)
	}
	for _, spec := range specs {
		if !spec.Verified || spec.GearPlannerOnly() {
			continue
		}
		player, err := templatePlayer(spec)
		if err != nil {
			continue
		}
		native, _ := player["consumables"].(map[string]any)
		for field, ids := range choiceFrom(native).fields() {
			for _, id := range ids {
				add(id, field)
			}
		}
	}
	for id, fields := range extraCommonConsumables {
		for _, field := range fields {
			add(id, field)
		}
	}
	for id := range slots {
		sort.Strings(slots[id])
	}
	return slots
}
