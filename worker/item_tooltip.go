package worker

import (
	"fmt"
	"math"
	"sort"
	"strings"

	"needsim/protocol"
	itemdata "needsim/worker/items"
)

// TooltipSpan is one styled text segment inside a tooltip row.
type TooltipSpan struct {
	Text  string `json:"text,omitempty"`
	Class string `json:"class,omitempty"`
}

// TooltipRow is one horizontal line inside a WoW-style item tooltip.
// Right, when non-empty, is right-aligned opposite Left (e.g. Slot / Armor Type or Damage / Speed).
type TooltipRow struct {
	Left  []TooltipSpan `json:"left,omitempty"`
	Right []TooltipSpan `json:"right,omitempty"`
	Space bool          `json:"space,omitempty"`
}

// ItemTooltip is a structured, safe representation of an item tooltip rendered by the dashboard.
type ItemTooltip struct {
	ItemID  int          `json:"item_id"`
	Name    string       `json:"name"`
	Quality string       `json:"quality,omitempty"`
	Icon    string       `json:"icon,omitempty"`
	IconURL string       `json:"icon_url,omitempty"`
	Source  string       `json:"source"`
	Rows    []TooltipRow `json:"rows"`
}

var qualityToClass = map[string]string{
	"poor":      "q0",
	"common":    "q1",
	"uncommon":  "q2",
	"rare":      "q3",
	"epic":      "q4",
	"legendary": "q5",
	"artifact":  "q6",
	"heirloom":  "q7",
}

// QualityClass maps a quality name ("rare") to its WoW tooltip CSS class ("q3").
func QualityClass(quality string) string {
	if cls := qualityToClass[quality]; cls != "" {
		return cls
	}
	return "q1"
}

var tooltipSlotLabels = map[string]string{
	"ItemTypeHead":     "Head",
	"ItemTypeNeck":     "Neck",
	"ItemTypeShoulder": "Shoulder",
	"ItemTypeBack":     "Back",
	"ItemTypeChest":    "Chest",
	"ItemTypeWrist":    "Wrist",
	"ItemTypeHands":    "Hands",
	"ItemTypeWaist":    "Waist",
	"ItemTypeLegs":     "Legs",
	"ItemTypeFeet":     "Feet",
	"ItemTypeFinger":   "Finger",
	"ItemTypeTrinket":  "Trinket",
	"ItemTypeRanged":   "Ranged",
}

var tooltipHandLabels = map[string]string{
	"HandTypeMainHand": "Main Hand",
	"HandTypeOneHand":  "One-Hand",
	"HandTypeOffHand":  "Off Hand",
	"HandTypeTwoHand":  "Two-Hand",
}

var tooltipWeaponLabels = map[string]string{
	"WeaponTypeAxe":     "Axe",
	"WeaponTypeDagger":  "Dagger",
	"WeaponTypeFist":    "Fist Weapon",
	"WeaponTypeMace":    "Mace",
	"WeaponTypeOffHand": "Held In Off-hand",
	"WeaponTypePolearm": "Polearm",
	"WeaponTypeShield":  "Shield",
	"WeaponTypeStaff":   "Staff",
	"WeaponTypeSword":   "Sword",
}

var tooltipRangedLabels = map[string]string{
	"RangedWeaponTypeBow":      "Bow",
	"RangedWeaponTypeCrossbow": "Crossbow",
	"RangedWeaponTypeGun":      "Gun",
	"RangedWeaponTypeIdol":     "Idol",
	"RangedWeaponTypeLibram":   "Libram",
	"RangedWeaponTypeThrown":   "Thrown",
	"RangedWeaponTypeTotem":    "Totem",
	"RangedWeaponTypeWand":     "Wand",
}

var tooltipClassNames = map[int]string{
	1:  "Warrior",
	2:  "Paladin",
	3:  "Hunter",
	4:  "Rogue",
	5:  "Priest",
	7:  "Shaman",
	8:  "Mage",
	9:  "Warlock",
	11: "Druid",
}

var consumableTypeLabels = map[int]string{
	consumablePotion:      "Potion",
	consumableFlask:       "Flask",
	consumableFood:        "Food & Drink",
	consumableScroll:      "Scroll",
	consumableExplosive:   "Explosive",
	consumableImbue:       "Weapon Enhancement",
	consumableOther:       "Consumable",
	consumableDevice:      "Device",
	consumableElixir:      "Elixir",
	consumableConjured:    "Conjured Item",
	consumableWeaponImbue: "Weapon Poison",
}

// ItemTooltip synthesizes a WoW-style tooltip from the pinned simulation catalog for offline or fallback use.
func (r *Runner) ItemTooltip(itemID, enchantID, randomSuffixID int) (*ItemTooltip, *protocol.Error) {
	if itemID <= 0 {
		return nil, problem("invalid_query", "Specify a positive item_id.")
	}
	catalog, err := r.loadCatalog()
	if err != nil {
		return nil, err
	}
	if item, ok := catalog.items[itemID]; ok {
		return catalog.buildItemTooltip(item, enchantID, randomSuffixID), nil
	}
	if cons, ok := catalog.consumables[itemID]; ok {
		return catalog.buildConsumableTooltip(cons), nil
	}
	return nil, problem("not_found", fmt.Sprintf("Item %d is not in the pinned simulator database.", itemID))
}

func (c *itemCatalog) buildItemTooltip(item catalogItem, enchantID, randomSuffixID int) *ItemTooltip {
	name := item.Name
	if randomSuffixID != 0 {
		if suf := c.suffixNames[randomSuffixID]; suf != "" {
			name += " " + suf
		}
	}
	tip := &ItemTooltip{
		ItemID:  item.ID,
		Name:    name,
		Quality: item.Quality,
		Icon:    itemdata.Icon(item.ID),
		IconURL: fmt.Sprintf("/api/v1/items/%d/icon", item.ID),
		Source:  "catalog",
	}
	addLine := func(class, text string) {
		if text == "" {
			return
		}
		tip.Rows = append(tip.Rows, TooltipRow{Left: []TooltipSpan{{Text: text, Class: class}}})
	}
	addSplit := func(left, right string) {
		row := TooltipRow{}
		if left != "" {
			row.Left = []TooltipSpan{{Text: left}}
		}
		if right != "" {
			row.Right = []TooltipSpan{{Text: right}}
		}
		if len(row.Left) > 0 || len(row.Right) > 0 {
			tip.Rows = append(tip.Rows, row)
		}
	}

	addLine(QualityClass(item.Quality)+" bold", name)
	if item.ItemLevel > 0 {
		addLine("q", fmt.Sprintf("Item Level %d", item.ItemLevel))
	}
	if item.Unique {
		addLine("", "Unique")
	}

	// Slot + Subclass row.
	slotLeft, slotRight := "", ""
	switch item.Type {
	case "ItemTypeWeapon":
		if item.WeaponType == "WeaponTypeShield" {
			slotLeft, slotRight = "Off Hand", "Shield"
		} else if item.WeaponType == "WeaponTypeOffHand" {
			slotLeft = "Held In Off-hand"
		} else {
			slotLeft = tooltipHandLabels[item.HandType]
			if slotLeft == "" {
				slotLeft = "Weapon"
			}
			slotRight = tooltipWeaponLabels[item.WeaponType]
		}
	case "ItemTypeRanged":
		if item.RangedType == "RangedWeaponTypeIdol" || item.RangedType == "RangedWeaponTypeLibram" || item.RangedType == "RangedWeaponTypeTotem" {
			slotLeft, slotRight = "Relic", tooltipRangedLabels[item.RangedType]
		} else {
			slotLeft = "Ranged"
			slotRight = tooltipRangedLabels[item.RangedType]
		}
	default:
		slotLeft = tooltipSlotLabels[item.Type]
		if item.ArmorType != "" && item.ArmorType != "ArmorTypeUnknown" && item.Type != "ItemTypeBack" {
			slotRight = strings.TrimPrefix(item.ArmorType, "ArmorType")
		}
	}
	addSplit(slotLeft, slotRight)

	// Weapon damage & speed.
	if item.WeaponDamageMax > 0 && item.WeaponSpeed > 0 {
		dmg := fmt.Sprintf("%d - %d Damage", int(math.Round(item.WeaponDamageMin)), int(math.Round(item.WeaponDamageMax)))
		spd := fmt.Sprintf("Speed %.2f", item.WeaponSpeed)
		addSplit(dmg, spd)
		dps := item.WeaponDPS
		if dps <= 0 {
			dps = (item.WeaponDamageMin + item.WeaponDamageMax) / (2 * item.WeaponSpeed)
		}
		addLine("", fmt.Sprintf("(%.1f damage per second)", dps))
	}

	// Armor (base + bonus armor).
	if armor := item.Stats[27] + item.Stats[28] + item.Stats[38]; armor > 0 {
		addLine("", fmt.Sprintf("%d Armor", int(math.Round(armor))))
	}

	// Primary stats (Strength, Agility, Stamina, Intellect, Spirit) and resistances in white.
	for _, entry := range primaryStatOrder {
		if val := item.Stats[entry.id]; val != 0 {
			addLine("", fmt.Sprintf("%+d %s", int(math.Round(val)), entry.label))
		}
	}

	// Applied enchant in green.
	if enchantID > 0 {
		if enchName := c.enchantNameFor(item, enchantID); enchName != "" {
			addLine("q2", enchName)
		}
	}

	// Secondary stats in green "Equip: ..." form.
	equipLines := formatSecondaryStats(item.Stats, item.PseudoStats, item.HP5)
	for _, line := range equipLines {
		addLine("q2", line)
	}

	// Effects (On-Use / Proc).
	for _, eff := range item.Effects {
		if text := formatEffectLine(eff); text != "" {
			addLine("q2", text)
		}
	}

	// Class restriction.
	if len(item.Classes) > 0 {
		names := make([]string, 0, len(item.Classes))
		for _, cid := range item.Classes {
			if n := tooltipClassNames[cid]; n != "" {
				names = append(names, n)
			}
		}
		if len(names) > 0 {
			addLine("", "Classes: "+strings.Join(names, ", "))
		}
	}

	// Required profession.
	if item.RequiredProfession != "" && item.RequiredProfession != "ProfessionUnknown" {
		addLine("", fmt.Sprintf("Requires %s (300)", item.RequiredProfession))
	}

	// Set name.
	if item.SetName != "" {
		tip.Rows = append(tip.Rows, TooltipRow{
			Left:  []TooltipSpan{{Text: item.SetName, Class: "q"}},
			Space: true,
		})
	}
	return tip
}

func (c *itemCatalog) buildConsumableTooltip(cons catalogConsumable) *ItemTooltip {
	quality := itemdata.Quality(cons.ID)
	if quality == "" {
		quality = "common"
	}
	tip := &ItemTooltip{
		ItemID:  cons.ID,
		Name:    cons.Name,
		Quality: quality,
		Icon:    itemdata.Icon(cons.ID),
		IconURL: fmt.Sprintf("/api/v1/items/%d/icon", cons.ID),
		Source:  "catalog",
	}
	tip.Rows = append(tip.Rows, TooltipRow{Left: []TooltipSpan{{Text: cons.Name, Class: QualityClass(quality) + " bold"}}})
	if label := consumableTypeLabels[cons.Type]; label != "" {
		tip.Rows = append(tip.Rows, TooltipRow{Left: []TooltipSpan{{Text: label}}})
	}
	if cons.Level > 0 {
		tip.Rows = append(tip.Rows, TooltipRow{Left: []TooltipSpan{{Text: fmt.Sprintf("Requires Level %d", cons.Level)}}})
	}
	if cons.Profession != "" {
		rank := ""
		if cons.ProfessionRank > 0 {
			rank = fmt.Sprintf(" (%d)", cons.ProfessionRank)
		}
		tip.Rows = append(tip.Rows, TooltipRow{Left: []TooltipSpan{{Text: fmt.Sprintf("Requires %s%s", cons.Profession, rank)}}})
	}
	statMap := map[int]float64{}
	for idx, val := range cons.Stats {
		if val != 0 {
			statMap[idx] = val
		}
	}
	for _, entry := range primaryStatOrder {
		if val := statMap[entry.id]; val != 0 {
			tip.Rows = append(tip.Rows, TooltipRow{Left: []TooltipSpan{{Text: fmt.Sprintf("Use: Increases %s by %d.", entry.label, int(math.Round(val))), Class: "q2"}}})
		}
	}
	for _, line := range formatSecondaryStats(statMap, cons.PseudoStats, 0) {
		tip.Rows = append(tip.Rows, TooltipRow{Left: []TooltipSpan{{Text: strings.Replace(line, "Equip:", "Use:", 1), Class: "q2"}}})
	}
	return tip
}

type statLabel struct {
	id    int
	label string
}

var primaryStatOrder = []statLabel{
	{0, "Strength"},
	{1, "Agility"},
	{2, "Stamina"},
	{3, "Intellect"},
	{13, "Spirit"},
	{32, "Arcane Resistance"},
	{33, "Fire Resistance"},
	{34, "Frost Resistance"},
	{35, "Nature Resistance"},
	{36, "Shadow Resistance"},
}

func formatSecondaryStats(stats map[int]float64, pseudo []float64, hp5 int) []string {
	var lines []string
	// Handle merged Attack Power + Ranged AP neatly when equal.
	ap, rap := stats[14], stats[15]
	if ap > 0 && rap == ap {
		lines = append(lines, fmt.Sprintf("Equip: +%d Attack Power.", int(math.Round(ap))))
	} else {
		if ap > 0 {
			lines = append(lines, fmt.Sprintf("Equip: +%d Attack Power.", int(math.Round(ap))))
		}
		if rap > 0 {
			lines = append(lines, fmt.Sprintf("Equip: +%d ranged Attack Power.", int(math.Round(rap))))
		}
	}
	if fap := stats[16]; fap > 0 {
		lines = append(lines, fmt.Sprintf("Equip: +%d Attack Power in Cat, Bear, and Dire Bear forms only.", int(math.Round(fap))))
	}
	if sp := stats[5]; sp > 0 {
		lines = append(lines, fmt.Sprintf("Equip: Increases damage and healing done by magical spells and effects by up to %d.", int(math.Round(sp))))
	}
	if heal := stats[4]; heal > 0 && heal != stats[5] {
		lines = append(lines, fmt.Sprintf("Equip: Increases healing done by spells and effects by up to %d.", int(math.Round(heal))))
	}
	for _, school := range []statLabel{
		{6, "Arcane"}, {7, "Fire"}, {8, "Frost"}, {9, "Holy"}, {10, "Nature"}, {11, "Shadow"},
	} {
		if val := stats[school.id]; val > 0 {
			lines = append(lines, fmt.Sprintf("Equip: Increases damage done by %s spells and effects by up to %d.", school.label, int(math.Round(val))))
		}
	}
	if v := stats[17]; v > 0 {
		lines = append(lines, fmt.Sprintf("Equip: Improves your chance to hit by %d rating.", int(math.Round(v))))
	}
	if v := stats[18]; v > 0 {
		lines = append(lines, fmt.Sprintf("Equip: Improves your chance to get a critical strike by %d rating.", int(math.Round(v))))
	}
	if v := stats[19]; v > 0 {
		lines = append(lines, fmt.Sprintf("Equip: Increases attack and casting speed by %d rating.", int(math.Round(v))))
	}
	if v := stats[21]; v > 0 {
		lines = append(lines, fmt.Sprintf("Equip: Increases your expertise rating by %d.", int(math.Round(v))))
	}
	if v := stats[20]; v > 0 {
		lines = append(lines, fmt.Sprintf("Equip: Your attacks ignore %d of your opponent's armor.", int(math.Round(v))))
	}
	if v := stats[12]; v > 0 {
		lines = append(lines, fmt.Sprintf("Equip: Decreases the magical resistances of your spell targets by %d.", int(math.Round(v))))
	}
	if v := stats[22]; v > 0 {
		lines = append(lines, fmt.Sprintf("Equip: Increased Defense +%d.", int(math.Round(v))))
	}
	if v := stats[25]; v > 0 {
		lines = append(lines, fmt.Sprintf("Equip: Increases your chance to dodge an attack by %d rating.", int(math.Round(v))))
	}
	if v := stats[26]; v > 0 {
		lines = append(lines, fmt.Sprintf("Equip: Increases your chance to parry an attack by %d rating.", int(math.Round(v))))
	}
	if v := stats[23]; v > 0 {
		lines = append(lines, fmt.Sprintf("Equip: Increases your chance to block attacks with a shield by %d rating.", int(math.Round(v))))
	}
	if v := stats[24]; v > 0 {
		lines = append(lines, fmt.Sprintf("Equip: Increases the block value of your shield by %d.", int(math.Round(v))))
	}
	if v := stats[31]; v > 0 {
		lines = append(lines, fmt.Sprintf("Equip: Restores %d mana per 5 sec.", int(math.Round(v))))
	}
	if hp5 > 0 {
		lines = append(lines, fmt.Sprintf("Equip: Restores %d health per 5 sec.", hp5))
	}

	// Pseudo-stats (percentage-based hit/crit/dodge/parry/block/haste).
	pseudoAt := func(idx int) float64 {
		if idx < len(pseudo) {
			return pseudo[idx]
		}
		return 0
	}
	meleeCrit, rangedCrit := pseudoAt(14), pseudoAt(25)
	if meleeCrit > 0 && rangedCrit == meleeCrit {
		lines = append(lines, fmt.Sprintf("Equip: Improves your chance to get a critical strike with melee and ranged attacks by %s%%.", trimFloat(meleeCrit)))
	} else {
		if meleeCrit > 0 {
			lines = append(lines, fmt.Sprintf("Equip: Improves your chance to get a melee critical strike by %s%%.", trimFloat(meleeCrit)))
		}
		if rangedCrit > 0 {
			lines = append(lines, fmt.Sprintf("Equip: Improves your chance to get a ranged critical strike by %s%%.", trimFloat(rangedCrit)))
		}
	}
	if v := pseudoAt(15); v > 0 {
		lines = append(lines, fmt.Sprintf("Equip: Improves your chance to get a critical strike with spells by %s%%.", trimFloat(v)))
	}
	meleeHit, rangedHit := pseudoAt(12), pseudoAt(24)
	if meleeHit > 0 && rangedHit == meleeHit {
		lines = append(lines, fmt.Sprintf("Equip: Improves your chance to hit by %s%%.", trimFloat(meleeHit)))
	} else {
		if meleeHit > 0 {
			lines = append(lines, fmt.Sprintf("Equip: Improves your chance to hit with melee attacks by %s%%.", trimFloat(meleeHit)))
		}
		if rangedHit > 0 {
			lines = append(lines, fmt.Sprintf("Equip: Improves your chance to hit with ranged attacks by %s%%.", trimFloat(rangedHit)))
		}
	}
	if v := pseudoAt(13); v > 0 {
		lines = append(lines, fmt.Sprintf("Equip: Improves your chance to hit with spells by %s%%.", trimFloat(v)))
	}
	if v := pseudoAt(4); v > 0 {
		lines = append(lines, fmt.Sprintf("Equip: Increases your chance to dodge an attack by %s%%.", trimFloat(v)))
	}
	if v := pseudoAt(5); v > 0 {
		lines = append(lines, fmt.Sprintf("Equip: Increases your chance to parry an attack by %s%%.", trimFloat(v)))
	}
	if v := pseudoAt(16); v > 0 {
		lines = append(lines, fmt.Sprintf("Equip: Increases your chance to block attacks with a shield by %s%%.", trimFloat(v)))
	}
	if v := pseudoAt(20); v > 0 {
		lines = append(lines, fmt.Sprintf("Equip: Increases your melee attack speed by %s%%.", trimFloat(v)))
	}
	if v := pseudoAt(22); v > 0 {
		lines = append(lines, fmt.Sprintf("Equip: Increases your spell casting speed by %s%%.", trimFloat(v)))
	}
	return lines
}

func formatEffectLine(eff catalogItemEffect) string {
	var parts []string
	if len(eff.Stats) > 0 {
		ids := make([]int, 0, len(eff.Stats))
		for id := range eff.Stats {
			ids = append(ids, id)
		}
		sort.Ints(ids)
		for _, id := range ids {
			if label := statNameByID(id); label != "" {
				parts = append(parts, fmt.Sprintf("+%d %s", int(math.Round(eff.Stats[id])), label))
			}
		}
	}
	desc := strings.Join(parts, ", ")
	if desc == "" && eff.BuffName != "" {
		// Strip trailing " (12345)" spell ID tag from buff_name if present.
		desc = eff.BuffName
		if idx := strings.LastIndex(desc, " ("); idx > 0 && strings.HasSuffix(desc, ")") {
			desc = desc[:idx]
		}
	}
	if desc == "" {
		return ""
	}
	dur := ""
	if eff.DurationMS > 0 {
		dur = fmt.Sprintf(" for %s sec", trimFloat(float64(eff.DurationMS)/1000))
	}
	if eff.IsOnUse {
		cd := ""
		if eff.CooldownMS >= 60000 {
			cd = fmt.Sprintf(" (%s Min Cooldown)", trimFloat(float64(eff.CooldownMS)/60000))
		} else if eff.CooldownMS > 0 {
			cd = fmt.Sprintf(" (%s Sec Cooldown)", trimFloat(float64(eff.CooldownMS)/1000))
		}
		return fmt.Sprintf("Use: %s%s.%s", desc, dur, cd)
	}
	if eff.IsProc {
		return fmt.Sprintf("Equip: Chance on hit to grant %s%s.", desc, dur)
	}
	return ""
}

func statNameByID(id int) string {
	for _, s := range primaryStatOrder {
		if s.id == id {
			return s.label
		}
	}
	switch id {
	case 4:
		return "Healing Power"
	case 5:
		return "Spell Damage"
	case 14:
		return "Attack Power"
	case 15:
		return "Ranged Attack Power"
	case 17:
		return "Hit Rating"
	case 18:
		return "Crit Rating"
	case 19:
		return "Haste Rating"
	case 27, 28, 38:
		return "Armor"
	case 31:
		return "MP5"
	default:
		return ""
	}
}

func trimFloat(v float64) string {
	s := fmt.Sprintf("%.2f", v)
	s = strings.TrimRight(s, "0")
	s = strings.TrimRight(s, ".")
	return s
}
