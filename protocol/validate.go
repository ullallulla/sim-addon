package protocol

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

var identifier = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)
var equipLocation = regexp.MustCompile(`^INVTYPE_[A-Z0-9_]+$`)

// Forever 1.60.1 colours links by quality name: |cnIQ2:|Hitem:...
var itemLink = regexp.MustCompile(`^(?:item:|(?:\|c[0-9A-Fa-f]{8}|\|cn[A-Za-z0-9_]+:)?\|Hitem:)([1-9][0-9]*)(?::|$)`)

// Validate checks export integrity/completeness. Engine capabilities (including
// level, supported effects, talents, and legal equipment) are a later layer.
func (r *Request) Validate() *Error {
	if r.ProtocolVersion != Version {
		return &Error{Code: "unsupported_protocol_version", Message: "Only protocol version 1 is supported."}
	}
	var issues []Issue
	add := func(path, message string) { issues = append(issues, Issue{Path: path, Message: message}) }
	text := func(path, value string, max int) {
		if strings.TrimSpace(value) == "" || utf8.RuneCountInString(value) > max {
			add(path, fmt.Sprintf("Must contain between 1 and %d characters.", max))
		}
	}
	for _, pair := range []struct{ path, value string }{
		{"request_id", r.RequestID}, {"session_id", r.SessionID}, {"character.id", r.Character.ID},
	} {
		if !identifier.MatchString(pair.value) {
			add(pair.path, "Use 1–128 ASCII letters, digits, dots, underscores, colons, or hyphens; start with a letter or digit.")
		}
	}
	text("addon_version", r.AddonVersion, 64)
	if r.Client.Product != "wow_forever" {
		add("client.product", "Expected wow_forever.")
	}
	text("client.version", r.Client.Version, 64)
	if r.Client.Build <= 0 {
		add("client.build", "Must be a positive integer.")
	}
	if r.Client.Interface <= 0 {
		add("client.interface", "Must be a positive integer.")
	}
	if _, err := time.Parse(time.RFC3339Nano, r.CapturedAt); err != nil {
		add("captured_at", "Must be an RFC 3339 timestamp with a timezone.")
	}
	if r.Trigger.Type != "sim" && r.Trigger.Type != "need" && r.Trigger.Type != "bags" {
		add("trigger.type", "Expected sim, bags, or need (for a legacy saved export).")
	}
	if r.Trigger.RollID == nil || *r.Trigger.RollID < 0 {
		add("trigger.roll_id", "Must be an explicit non-negative integer.")
	}
	if r.Snapshot.MissingFields == nil {
		add("snapshot.missing_fields", "Required array; use [] when nothing is missing.")
	}
	if r.Snapshot.UnsupportedFeatures == nil {
		add("snapshot.unsupported_features", "Required array; use [] when nothing is unsupported.")
	}
	for _, list := range []struct {
		path   string
		values []string
	}{{"snapshot.missing_fields", r.Snapshot.MissingFields}, {"snapshot.unsupported_features", r.Snapshot.UnsupportedFeatures}} {
		if len(list.values) > 128 {
			add(list.path, "At most 128 entries are allowed.")
		}
		for i, value := range list.values {
			text(fmt.Sprintf("%s[%d]", list.path, i), value, 256)
		}
	}
	if !validClass(r.Character.Class) {
		add("character.class", "Must be a Forever class token, such as WARRIOR.")
	}
	if r.Character.RaceID <= 0 {
		add("character.race_id", "Must be a positive integer.")
	}
	if r.Character.Faction != "alliance" && r.Character.Faction != "horde" {
		add("character.faction", "Expected alliance or horde.")
	}
	if r.Character.Level < 1 || r.Character.Level > 255 {
		add("character.level", "Must be an integer between 1 and 255.")
	}
	knownSlots := make(map[Slot]bool)
	unavailable := false
	for _, slot := range Slots() {
		knownSlots[slot] = true
		path := "character.equipment." + string(slot)
		entry, exists := r.Character.Equipment[slot]
		if !exists {
			add(path, "Required slot; use status empty for an unequipped slot.")
			continue
		}
		switch entry.Status {
		case "equipped":
			if entry.Item == nil {
				add(path+".item", "An equipped slot requires an item.")
			} else {
				issues = append(issues, validateItem(path+".item", *entry.Item)...)
			}
			if entry.Reason != "" {
				add(path+".reason", "Only unavailable slots may have a reason.")
			}
		case "empty", "unavailable":
			if entry.Item != nil {
				add(path+".item", "Empty or unavailable slots must omit item.")
			}
			if entry.Status == "unavailable" {
				unavailable = true
				text(path+".reason", entry.Reason, 256)
			} else if entry.Reason != "" {
				add(path+".reason", "An empty slot must omit reason.")
			}
		default:
			add(path+".status", "Expected equipped, empty, or unavailable.")
		}
	}
	for _, slot := range sortedKeys(r.Character.Equipment) {
		if !knownSlots[slot] {
			add("character.equipment."+string(slot), "Unknown equipment slot.")
		}
	}
	if len(r.Character.BagItems) > 200 {
		add("character.bag_items", "At most 200 bag items are allowed.")
	}
	for i, item := range r.Character.BagItems {
		issues = append(issues, validateItem(fmt.Sprintf("character.bag_items[%d]", i), item)...)
	}
	if r.Character.Talents == nil {
		add("character.talents", "Required array; use [] for a character with no purchased talents.")
	}
	if len(r.Character.Talents) > 512 {
		add("character.talents", "At most 512 selections are allowed.")
	}
	nodes := make(map[[2]int]bool)
	for i, talent := range r.Character.Talents {
		path := fmt.Sprintf("character.talents[%d]", i)
		if (talent.DefinitionID != nil && *talent.DefinitionID <= 0) || (talent.Kind != "" && talent.Kind != "class" && talent.Kind != "legacy") {
			add(path, "Optional kind must be class or legacy; definition_id must be positive when supplied.")
		}
		if talent.TreeID <= 0 || talent.NodeID <= 0 || talent.SpellID <= 0 || talent.Rank <= 0 {
			add(path, "Tree, node, spell IDs and purchased rank must be positive integers.")
		}
		key := [2]int{talent.TreeID, talent.NodeID}
		if nodes[key] {
			add(path, "Duplicate talent node in the same tree.")
		}
		nodes[key] = true
	}
	if r.Character.Professions == nil {
		add("character.professions", "Required array; use [] for none.")
	}
	if len(r.Character.Professions) > 16 {
		add("character.professions", "At most 16 professions are allowed.")
	}
	professionIDs := make(map[int]bool)
	for i, profession := range r.Character.Professions {
		path := fmt.Sprintf("character.professions[%d]", i)
		if profession.ID <= 0 || profession.Rank <= 0 || professionIDs[profession.ID] {
			add(path, "Must have a unique positive profession ID and positive rank.")
		}
		professionIDs[profession.ID] = true
	}
	if r.Character.WeaponSkills == nil {
		add("character.weapon_skills", "Required array; use [] for none.")
	}
	if len(r.Character.WeaponSkills) > 64 {
		add("character.weapon_skills", "At most 64 skills are allowed.")
	}
	skillIDs := make(map[int]bool)
	for i, skill := range r.Character.WeaponSkills {
		path := fmt.Sprintf("character.weapon_skills[%d]", i)
		if skill.ID <= 0 || skill.Rank <= 0 || skillIDs[skill.ID] {
			add(path, "Must have a unique positive weapon skill ID and positive rank.")
		}
		skillIDs[skill.ID] = true
	}
	hasCandidate := r.Candidate.Item.ID != 0 || r.Candidate.Item.Link != "" || r.Candidate.EquipLocation != ""
	if r.Trigger.Type != "bags" || hasCandidate {
		issues = append(issues, validateItem("candidate.item", r.Candidate.Item)...)
	}
	if r.Character.Warrior != nil && r.Character.Warrior.HasBattleShoutRank7 == nil {
		add("character.warrior.has_battle_shout_rank_7", "Must be an explicit boolean.")
	}
	if h := r.Character.Hunter; h != nil {
		if h.AmmoItemID == nil || *h.AmmoItemID < 0 {
			add("character.hunter.ammo_item_id", "Must be an item ID, or 0 for no ammunition.")
		}
		if len(h.BagItemIDs) != 4 {
			add("character.hunter.bag_item_ids", "Must list the four bag slots, 0 for an empty one.")
		}
		for i, id := range h.BagItemIDs {
			if id < 0 {
				add(fmt.Sprintf("character.hunter.bag_item_ids[%d]", i), "Must be an item ID, or 0.")
			}
		}
		if training := h.PetTraining; training != nil {
			if training.CobraReflexes == nil {
				add("character.hunter.pet_training.cobra_reflexes", "Must be an explicit boolean.")
			}
			if training.PetAggression == nil || *training.PetAggression < 0 || *training.PetAggression > 5 {
				add("character.hunter.pet_training.pet_aggression", "Must be a rank from 0 to 5.")
			}
			if training.AttackSpeedSpellID == nil || *training.AttackSpeedSpellID < 0 {
				add("character.hunter.pet_training.attack_speed_spell_id", "Must be a spell ID, or 0 for none.")
			}
		}
		if h.PetFamily == nil || len(*h.PetFamily) > 64 {
			add("character.hunter.pet_family", "Must be a family name of at most 64 characters, or \"\" for no pet.")
		}
	}
	if r.Trigger.Type != "bags" || hasCandidate {
		if !equipLocation.MatchString(r.Candidate.EquipLocation) || len(r.Candidate.EquipLocation) > 64 {
			add("candidate.equip_location", "Expected an equipment location token such as INVTYPE_CHEST.")
		}
	}
	if len(issues) > 0 {
		return &Error{Code: "invalid_request", Message: "Request does not satisfy the v1 export contract.", Issues: issues}
	}
	if !r.Snapshot.Complete || len(r.Snapshot.MissingFields) > 0 || unavailable {
		return &Error{Code: "incomplete_snapshot", Message: "A complete snapshot with no missing data or unavailable equipment is required."}
	}
	if len(r.Snapshot.UnsupportedFeatures) > 0 {
		return &Error{Code: "unsupported_features", Message: "Snapshot contains features the exporter marked unsupported."}
	}
	return nil
}

func validateItem(path string, item Item) []Issue {
	var issues []Issue
	if item.ID <= 0 {
		issues = append(issues, Issue{Path: path + ".id", Message: "Must be a positive integer."})
	}
	match := itemLink.FindStringSubmatch(item.Link)
	if len(match) != 2 || utf8.RuneCountInString(item.Link) > 2048 {
		issues = append(issues, Issue{Path: path + ".link", Message: "Must be an item: string or WoW item hyperlink of at most 2048 characters."})
	} else if id, err := strconv.Atoi(match[1]); err != nil || id != item.ID {
		issues = append(issues, Issue{Path: path + ".link", Message: "Item ID in the link must match id."})
	}
	if item.EnchantID != nil && *item.EnchantID < 0 {
		issues = append(issues, Issue{Path: path + ".enchant_id", Message: "Must be a non-negative integer when supplied."})
	}
	return issues
}

func validClass(value string) bool {
	switch value {
	case "WARRIOR", "PALADIN", "HUNTER", "ROGUE", "PRIEST", "SHAMAN", "MAGE", "WARLOCK", "DRUID":
		return true
	}
	return false
}

func sortedKeys[K ~string, V any](object map[K]V) []K {
	keys := make([]K, 0, len(object))
	for key := range object {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	return keys
}

func joinPath(parent, child string) string {
	if parent == "" {
		return child
	}
	return parent + "." + child
}
