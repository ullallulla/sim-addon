package worker

import (
	"sort"
	"strconv"
	"strings"

	"needsim/protocol"
	"needsim/worker/classes"
)

// ItemSearchFilter restricts catalog search to items a character can equip in one slot.
type ItemSearchFilter struct {
	Class    string
	Rotation string
	Slot     string
	Query    string
	Faction  string
	Limit    int
}

type SuffixOption struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

type CatalogItemView struct {
	ItemID             int            `json:"item_id"`
	Name               string         `json:"name"`
	Quality            string         `json:"quality,omitempty"`
	Slot               string         `json:"slot"`
	Type               string         `json:"type"`
	ArmorType          string         `json:"armor_type,omitempty"`
	WeaponType         string         `json:"weapon_type,omitempty"`
	HandType           string         `json:"hand_type,omitempty"`
	RangedType         string         `json:"ranged_type,omitempty"`
	ItemLevel          int            `json:"item_level,omitempty"`
	Phase              int            `json:"phase,omitempty"`
	SetName            string         `json:"set_name,omitempty"`
	Unique             bool           `json:"unique,omitempty"`
	LimitCategory      int            `json:"limit_category,omitempty"`
	RequiredProfession string         `json:"required_profession,omitempty"`
	Faction            string         `json:"faction,omitempty"`
	HasRandomSuffix    bool           `json:"has_random_suffix,omitempty"`
	Suffixes           []SuffixOption `json:"suffixes,omitempty"`
	EffectStatus       string         `json:"effect_status,omitempty"`
}

type CatalogEnchantView struct {
	EffectID     int    `json:"effect_id"`
	Name         string `json:"name"`
	Kind         string `json:"kind,omitempty"`
	EffectStatus string `json:"effect_status,omitempty"`
}

type InspectedItem struct {
	Slot             string `json:"slot"`
	Status           string `json:"status"`
	ItemID           int    `json:"item_id,omitempty"`
	Name             string `json:"name,omitempty"`
	Quality          string `json:"quality,omitempty"`
	ItemLevel        int    `json:"item_level,omitempty"`
	EnchantID        int    `json:"enchant_id,omitempty"`
	EnchantName      string `json:"enchant_name,omitempty"`
	RandomSuffixID   int    `json:"random_suffix_id,omitempty"`
	RandomSuffixName string `json:"random_suffix_name,omitempty"`
	HandType         string `json:"hand_type,omitempty"`
	WeaponType       string `json:"weapon_type,omitempty"`
	EffectStatus     string `json:"effect_status,omitempty"`
}

type InspectedBagItem struct {
	Item             CatalogItemView `json:"item"`
	EnchantID        int             `json:"enchant_id,omitempty"`
	EnchantName      string          `json:"enchant_name,omitempty"`
	RandomSuffixID   int             `json:"random_suffix_id,omitempty"`
	RandomSuffixName string          `json:"random_suffix_name,omitempty"`
	Equippable       bool            `json:"equippable"`
	Reason           string          `json:"reason,omitempty"`
}

type ExportInspection struct {
	TriggerType  string                `json:"trigger_type,omitempty"`
	Class        string                `json:"class"`
	Faction      string                `json:"faction"`
	Level        int                   `json:"level"`
	CharacterID  string                `json:"character_id"`
	CapturedAt   string                `json:"captured_at"`
	Professions  []protocol.Profession `json:"professions"`
	WeaponSkills []string              `json:"weapon_skills"`
	Equipment    []InspectedItem       `json:"equipment"`
	BagItems     []InspectedBagItem    `json:"bag_items,omitempty"`
	Candidate    *CatalogItemView      `json:"candidate,omitempty"`
}

var addonClassToEngine = map[string]string{
	"WARRIOR": "ClassWarrior",
	"PALADIN": "ClassPaladin",
	"HUNTER":  "ClassHunter",
	"ROGUE":   "ClassRogue",
	"PRIEST":  "ClassPriest",
	"SHAMAN":  "ClassShaman",
	"MAGE":    "ClassMage",
	"WARLOCK": "ClassWarlock",
	"DRUID":   "ClassDruid",
}

var slotToItemType = map[string]string{
	"head":      "ItemTypeHead",
	"neck":      "ItemTypeNeck",
	"shoulder":  "ItemTypeShoulder",
	"back":      "ItemTypeBack",
	"chest":     "ItemTypeChest",
	"wrist":     "ItemTypeWrist",
	"hands":     "ItemTypeHands",
	"waist":     "ItemTypeWaist",
	"legs":      "ItemTypeLegs",
	"feet":      "ItemTypeFeet",
	"finger":    "ItemTypeFinger",
	"finger1":   "ItemTypeFinger",
	"finger2":   "ItemTypeFinger",
	"trinket":   "ItemTypeTrinket",
	"trinket1":  "ItemTypeTrinket",
	"trinket2":  "ItemTypeTrinket",
	"main_hand": "ItemTypeWeapon",
	"off_hand":  "ItemTypeWeapon",
	"weapon":    "ItemTypeWeapon",
	"ranged":    "ItemTypeRanged",
}

func itemTypeToSlot(item catalogItem) string {
	switch item.Type {
	case "ItemTypeHead":
		return "head"
	case "ItemTypeNeck":
		return "neck"
	case "ItemTypeShoulder":
		return "shoulder"
	case "ItemTypeBack":
		return "back"
	case "ItemTypeChest":
		return "chest"
	case "ItemTypeWrist":
		return "wrist"
	case "ItemTypeHands":
		return "hands"
	case "ItemTypeWaist":
		return "waist"
	case "ItemTypeLegs":
		return "legs"
	case "ItemTypeFeet":
		return "feet"
	case "ItemTypeFinger":
		return "finger"
	case "ItemTypeTrinket":
		return "trinket"
	case "ItemTypeRanged":
		return "ranged"
	case "ItemTypeWeapon":
		if item.HandType == "HandTypeOffHand" {
			return "off_hand"
		}
		if item.HandType == "HandTypeMainHand" || item.HandType == "HandTypeTwoHand" {
			return "main_hand"
		}
		return "weapon"
	default:
		return ""
	}
}

func factionName(code int) string {
	switch code {
	case 1:
		return "alliance"
	case 2:
		return "horde"
	default:
		return ""
	}
}

func (c *itemCatalog) enchantNameFor(item catalogItem, effectID int) string {
	if effectID == 0 {
		return ""
	}
	for _, e := range c.enchants[effectID] {
		if e.Types[item.Type] && e.fits(item) && e.Name != "" {
			return e.Name
		}
	}
	for _, e := range c.enchants[effectID] {
		if e.Name != "" {
			return e.Name
		}
	}
	return ""
}

func (c *itemCatalog) itemView(item catalogItem) CatalogItemView {
	view := CatalogItemView{
		ItemID:             item.ID,
		Name:               item.Name,
		Quality:            item.Quality,
		Slot:               itemTypeToSlot(item),
		Type:               item.Type,
		ItemLevel:          item.ItemLevel,
		Phase:              item.Phase,
		SetName:            item.SetName,
		Unique:             item.Unique,
		LimitCategory:      item.LimitCategory,
		Faction:            factionName(item.Faction),
		HasRandomSuffix:    item.HasRandomSuffix,
	}
	if item.ArmorType != "" && item.ArmorType != "ArmorTypeUnknown" {
		view.ArmorType = strings.TrimPrefix(item.ArmorType, "ArmorType")
	}
	if item.WeaponType != "" && item.WeaponType != "WeaponTypeUnknown" {
		view.WeaponType = strings.TrimPrefix(item.WeaponType, "WeaponType")
	}
	if item.HandType != "" && item.HandType != "HandTypeUnknown" {
		view.HandType = strings.TrimPrefix(item.HandType, "HandType")
	}
	if item.RangedType != "" && item.RangedType != "RangedWeaponTypeUnknown" {
		view.RangedType = strings.TrimPrefix(item.RangedType, "RangedWeaponType")
	}
	if item.RequiredProfession != "" && item.RequiredProfession != "ProfessionUnknown" {
		view.RequiredProfession = item.RequiredProfession
	}
	if len(item.RandomSuffixOptions) > 0 {
		suffixes := make([]SuffixOption, 0, len(item.RandomSuffixOptions))
		for _, id := range item.RandomSuffixOptions {
			name := c.suffixNames[id]
			if name == "" {
				name = "Suffix #" + strconv.Itoa(id)
			}
			suffixes = append(suffixes, SuffixOption{ID: id, Name: name})
		}
		view.Suffixes = suffixes
	}
	if note := c.effectNote(item, "candidate"); note != nil {
		view.EffectStatus = note.Status
	}
	return view
}

func classCapabilitiesFor(className, rotation string) (classes.Class, *classes.Capabilities, bool, *protocol.Error) {
	engineClass := addonClassToEngine[strings.ToUpper(strings.TrimSpace(className))]
	if engineClass == "" {
		return classes.Class{}, nil, false, problem("invalid_query", "Specify a known class (for example WARRIOR, MAGE, ROGUE).")
	}
	caps, err := classes.Load()
	if err != nil {
		return classes.Class{}, nil, false, problem("worker_unavailable", "Class equip rules are unavailable.")
	}
	class, ok := caps.ByEngineName(engineClass)
	if !ok {
		return classes.Class{}, nil, false, problem("worker_unavailable", "Class equip rules are unavailable.")
	}
	canDualWield := false
	if rotation != "" {
		if spec, failure := resolveSpec(strings.ToUpper(strings.TrimSpace(className)), rotation); failure == nil {
			canDualWield = caps.SpecCanDualWield(spec.EngineSpec)
		}
	} else {
		// Without a specific rotation, allow dual-wield if any spec of this class can dual wield.
		for _, spec := range specs {
			if spec.Class == strings.ToUpper(strings.TrimSpace(className)) && caps.SpecCanDualWield(spec.EngineSpec) {
				canDualWield = true
				break
			}
		}
	}
	return class, caps, canDualWield, nil
}

// canEquipInCatalog checks whether class can legally equip item in the requested slot.
func canEquipInCatalog(item catalogItem, class classes.Class, caps *classes.Capabilities, canDualWield bool, slot string) bool {
	if !item.HasScaling || !allowsClass(item.Classes, class.ID) {
		return false
	}
	switch item.Type {
	case "ItemTypeWeapon":
		twoHanded := item.HandType == "HandTypeTwoHand"
		if !class.CanWieldWeapon(item.WeaponType, twoHanded) {
			return false
		}
		if caps.WeaponSkill(item.WeaponType, twoHanded) == "" && !wornNotWielded(item.WeaponType) {
			return false
		}
		switch slot {
		case "main_hand":
			return item.HandType != "HandTypeOffHand"
		case "off_hand":
			if twoHanded || item.HandType == "HandTypeMainHand" {
				return false
			}
			if item.HandType == "HandTypeOffHand" {
				return true
			}
			return canDualWield
		default: // "weapon"
			return true
		}
	case "ItemTypeRanged":
		if !class.CanUseRanged(item.RangedType) {
			return false
		}
		return caps.RangedSkill(item.RangedType) != "" || isRelic(item.RangedType)
	default:
		return class.CanWearArmor(item.ArmorType)
	}
}

// SearchItems returns class-usable catalog items matching slot and optional query/faction.
func (r *Runner) SearchItems(filter ItemSearchFilter) ([]CatalogItemView, *protocol.Error) {
	catalog, err := r.loadCatalog()
	if err != nil {
		return nil, err
	}
	class, caps, canDualWield, classErr := classCapabilitiesFor(filter.Class, filter.Rotation)
	if classErr != nil {
		return nil, classErr
	}
	slot := strings.ToLower(strings.TrimSpace(filter.Slot))
	wantType, ok := slotToItemType[slot]
	if !ok {
		return nil, problem("invalid_query", "Specify a valid equipment slot.")
	}
	faction := strings.ToLower(strings.TrimSpace(filter.Faction))
	if faction != "" && faction != "alliance" && faction != "horde" {
		return nil, problem("invalid_query", "faction must be alliance or horde when given.")
	}
	limit := filter.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 100 {
		limit = 100
	}
	query := strings.ToLower(strings.TrimSpace(filter.Query))
	queryID, _ := strconv.Atoi(query)

	matches := make([]catalogItem, 0, limit)
	for _, item := range catalog.items {
		if item.Type != wantType {
			continue
		}
		if !canEquipInCatalog(item, class, caps, canDualWield, slot) {
			continue
		}
		if faction != "" && ((item.Faction == 1 && faction != "alliance") || (item.Faction == 2 && faction != "horde")) {
			continue
		}
		if query != "" {
			if queryID > 0 && item.ID == queryID {
				// exact ID match
			} else if !strings.Contains(strings.ToLower(item.Name), query) && !strings.Contains(strings.ToLower(item.SetName), query) {
				continue
			}
		}
		matches = append(matches, item)
	}
	sort.Slice(matches, func(i, j int) bool {
		if queryID > 0 {
			iExact, jExact := matches[i].ID == queryID, matches[j].ID == queryID
			if iExact != jExact {
				return iExact
			}
		}
		if query != "" {
			iPrefix := strings.HasPrefix(strings.ToLower(matches[i].Name), query)
			jPrefix := strings.HasPrefix(strings.ToLower(matches[j].Name), query)
			if iPrefix != jPrefix {
				return iPrefix
			}
		}
		if matches[i].ItemLevel != matches[j].ItemLevel {
			return matches[i].ItemLevel > matches[j].ItemLevel
		}
		if matches[i].Name != matches[j].Name {
			return matches[i].Name < matches[j].Name
		}
		return matches[i].ID < matches[j].ID
	})
	if len(matches) > limit {
		matches = matches[:limit]
	}
	views := make([]CatalogItemView, len(matches))
	for i, item := range matches {
		views[i] = catalog.itemView(item)
	}
	return views, nil
}

// ItemEnchants returns supported enchants that fit itemID for className.
func (r *Runner) ItemEnchants(className string, itemID int) ([]CatalogEnchantView, *protocol.Error) {
	catalog, err := r.loadCatalog()
	if err != nil {
		return nil, err
	}
	class, _, _, classErr := classCapabilitiesFor(className, "")
	if classErr != nil {
		return nil, classErr
	}
	item, exists := catalog.items[itemID]
	if !exists {
		return nil, problem("invalid_candidate", "The simulator does not know this item ID.")
	}
	seen := map[int]bool{}
	var views []CatalogEnchantView
	for effectID, rows := range catalog.enchants {
		if seen[effectID] {
			continue
		}
		for _, enchant := range rows {
			if !enchant.Types[item.Type] || !enchant.fits(item) || !enchant.supportedFor(class.ID) {
				continue
			}
			seen[effectID] = true
			status := ""
			if note := catalog.enchantNote(item, effectID, "candidate"); note != nil {
				status = note.Status
			}
			name := enchant.Name
			if name == "" {
				name = "Enchant #" + strconv.Itoa(effectID)
			}
			views = append(views, CatalogEnchantView{
				EffectID:     effectID,
				Name:         name,
				Kind:         strings.TrimPrefix(enchant.Kind, "EnchantType"),
				EffectStatus: status,
			})
			break
		}
	}
	sort.Slice(views, func(i, j int) bool {
		if views[i].Name != views[j].Name {
			return views[i].Name < views[j].Name
		}
		return views[i].EffectID < views[j].EffectID
	})
	if views == nil {
		views = []CatalogEnchantView{}
	}
	return views, nil
}

// InspectExport resolves a validated addon export's 17 equipment slots and optional
// candidate item against the pinned item catalog, without queueing a simulation.
func (r *Runner) InspectExport(request *protocol.Request) (*ExportInspection, *protocol.Error) {
	if request == nil {
		return nil, problem("invalid_request", "An addon export is required.")
	}
	if err := request.Validate(); err != nil {
		return nil, err
	}
	catalog, err := r.loadCatalog()
	if err != nil {
		return nil, err
	}
	c := request.Character
	inspection := &ExportInspection{
		TriggerType: request.Trigger.Type,
		Class:       c.Class,
		Faction:     c.Faction,
		Level:       c.Level,
		CharacterID: c.ID,
		CapturedAt:  request.CapturedAt,
		Professions: append([]protocol.Profession(nil), c.Professions...),
		Equipment:   make([]InspectedItem, 0, len(exportSlots)),
	}
	charSkills := map[string]bool{}
	for _, ws := range c.WeaponSkills {
		if name := skills[ws.ID]; name != "" {
			inspection.WeaponSkills = append(inspection.WeaponSkills, name)
			charSkills[name] = true
		}
	}
	sort.Strings(inspection.WeaponSkills)
	charProfs := map[string]bool{}
	for _, p := range c.Professions {
		if p.Rank == 300 {
			if name := professions[p.ID]; name != "" {
				charProfs[name] = true
			}
		}
	}
	class, caps, canDualWield, classErr := classCapabilitiesFor(c.Class, "")
	for _, slot := range exportSlots {
		entry := c.Equipment[slot]
		inspected := InspectedItem{Slot: string(slot), Status: entry.Status}
		if entry.Status == "equipped" && entry.Item != nil {
			inspected.ItemID = entry.Item.ID
			spec, _ := convertItem(*entry.Item, "character.equipment."+string(slot))
			inspected.EnchantID = spec["enchant"]
			inspected.RandomSuffixID = spec["randomSuffix"]
			if row, ok := catalog.items[entry.Item.ID]; ok {
				inspected.Name = row.Name
				inspected.Quality = row.Quality
				inspected.ItemLevel = row.ItemLevel
				inspected.HandType = strings.TrimPrefix(row.HandType, "HandType")
				inspected.WeaponType = strings.TrimPrefix(row.WeaponType, "WeaponType")
				inspected.EnchantName = catalog.enchantNameFor(row, inspected.EnchantID)
				if inspected.RandomSuffixID != 0 {
					inspected.RandomSuffixName = catalog.suffixNames[inspected.RandomSuffixID]
				}
				if note := catalog.effectNote(row, "equipped"); note != nil {
					inspected.EffectStatus = note.Status
				}
			} else {
				inspected.Name = "Item #" + strconv.Itoa(entry.Item.ID)
			}
		}
		inspection.Equipment = append(inspection.Equipment, inspected)
	}
	if request.Candidate.Item.ID > 0 {
		if row, ok := catalog.items[request.Candidate.Item.ID]; ok {
			view := catalog.itemView(row)
			inspection.Candidate = &view
		}
	}
	if len(c.BagItems) > 0 && classErr == nil {
		inspection.BagItems = make([]InspectedBagItem, 0, len(c.BagItems))
		for idx, bagItem := range c.BagItems {
			row, ok := catalog.items[bagItem.ID]
			if !ok {
				inspection.BagItems = append(inspection.BagItems, InspectedBagItem{
					Item:       CatalogItemView{ItemID: bagItem.ID, Name: "Item #" + strconv.Itoa(bagItem.ID)},
					Equippable: false,
					Reason:     "Not in the pinned simulator item database.",
				})
				continue
			}
			if itemTypeToSlot(row) == "" {
				continue // skip non-combat items if any slipped through
			}
			spec, convErr := convertItem(bagItem, "character.bag_items["+strconv.Itoa(idx)+"]")
			enchantID, suffixID := spec["enchant"], spec["randomSuffix"]
			entry := InspectedBagItem{
				Item:             catalog.itemView(row),
				EnchantID:        enchantID,
				EnchantName:      catalog.enchantNameFor(row, enchantID),
				RandomSuffixID:   suffixID,
				RandomSuffixName: catalog.suffixNames[suffixID],
				Equippable:       true,
			}
			if convErr != nil {
				reason := convErr.Message
				if len(convErr.Issues) > 0 && convErr.Issues[0].Message != "" {
					reason = convErr.Issues[0].Message
				}
				entry.Equippable, entry.Reason = false, reason
			}
			if entry.Equippable {
				switch {
				case !row.HasScaling:
					entry.Equippable, entry.Reason = false, "Missing level-60 scaling data."
				case !allowsClass(row.Classes, class.ID):
					entry.Equippable, entry.Reason = false, "Restricted to another class."
				case (row.Faction == 1 && c.Faction != "alliance") || (row.Faction == 2 && c.Faction != "horde"):
					entry.Equippable, entry.Reason = false, "Restricted to the other faction."
				case row.RequiredProfession != "" && row.RequiredProfession != "ProfessionUnknown" && !charProfs[row.RequiredProfession]:
					entry.Equippable, entry.Reason = false, "Requires " + row.RequiredProfession + " 300."
				case !canEquipInCatalog(row, class, caps, canDualWield, itemTypeToSlot(row)):
					entry.Equippable, entry.Reason = false, "This class cannot equip this item type."
				case row.Type == "ItemTypeWeapon":
					twoHanded := row.HandType == "HandTypeTwoHand"
					if skill := caps.WeaponSkill(row.WeaponType, twoHanded); skill != "" && !charSkills[skill] {
						entry.Equippable, entry.Reason = false, "Missing base weapon skill: " + skill + "."
					}
				case row.Type == "ItemTypeRanged":
					if skill := caps.RangedSkill(row.RangedType); skill != "" && skill != "Wands" && !charSkills[skill] {
						entry.Equippable, entry.Reason = false, "Missing base weapon skill: " + skill + "."
					}
				}
			}
			if entry.Equippable && (suffixID != 0 || row.HasRandomSuffix) {
				if failure := checkSuffix(row, suffixID, "bag_item"); failure != nil {
					reason := failure.Message
					if len(failure.Issues) > 0 && failure.Issues[0].Message != "" {
						reason = failure.Issues[0].Message
					}
					entry.Equippable, entry.Reason = false, reason
				}
			}
			if entry.Equippable && enchantID != 0 {
				allowed := false
				for _, e := range catalog.enchants[enchantID] {
					if e.Types[row.Type] && e.fits(row) && e.supportedFor(class.ID) {
						allowed = true
						break
					}
				}
				if !allowed {
					// Preserve item, drop unsupported enchant cleanly rather than discarding the item? No: be honest!
					entry.Equippable, entry.Reason = false, "Carries an unsupported enchant (#" + strconv.Itoa(enchantID) + ")."
				}
			}
			inspection.BagItems = append(inspection.BagItems, entry)
		}
	}
	return inspection, nil
}
