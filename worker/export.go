package worker

import (
	"embed"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"needsim/protocol"
	"needsim/worker/classes"
	"needsim/worker/talents"
)

const AdapterVersion = 1

// bloodthirstSpellID is the Fury capstone the validated rotation depends on.
const bloodthirstSpellID = 23881

// ExportSettings is deliberately explicit: a missing choice cannot select a build.
type ExportSettings struct {
	Rotation string `json:"rotation"`
	Preset   string `json:"preset"`
	// Options are the optional fight and buff assumptions; nil keeps the preset's.
	Options *RunOptions `json:"options,omitempty"`
}

// talentMappings holds one generated mapping per class (scripts/talent-mapping).
//
//go:embed mapping/*.v1.json
var talentMappings embed.FS

func loadTalentMapping(class, revision string) (*talents.Mapping, *protocol.Error) {
	data, err := talentMappings.ReadFile("mapping/" + strings.ToLower(class) + ".v1.json")
	var mapping talents.Mapping
	if err != nil || json.Unmarshal(data, &mapping) != nil || mapping.Revision != revision || len(mapping.Trees) != 3 {
		return nil, problem("worker_unavailable", titleCase(class)+" talent mapping is missing or does not match the engine revision.")
	}
	return &mapping, nil
}

var exportSlots = []protocol.Slot{protocol.Head, protocol.Neck, protocol.Shoulder, protocol.Back,
	protocol.Chest, protocol.Wrist, protocol.Hands, protocol.Waist, protocol.Legs, protocol.Feet,
	protocol.Finger1, protocol.Finger2, protocol.Trinket1, protocol.Trinket2, protocol.MainHand, protocol.OffHand, protocol.Ranged}
var exportTypes = []string{"Head", "Neck", "Shoulder", "Back", "Chest", "Wrist", "Hands", "Waist", "Legs", "Feet", "Finger", "Finger", "Trinket", "Trinket", "Weapon", "Weapon", "Ranged"}

// Sets on this exact upstream reference gear have been exercised by the pinned
// native fixture. Other set pieces are accepted, but their bonuses are reported
// as unverified.
var referenceItems = map[int]bool{12620: true, 18404: true, 12625: true, 10148: true, 11604: true, 16735: true, 21998: true, 21994: true, 12619: true, 21995: true, 18821: true, 15855: true, 10659: true, 10779: true, 12774: true, 17016: true, 16996: true}

// jewelcraftingSkillLine is the client's SkillLine for Jewelcrafting (from the official
// exporter addon's table); the engine's Profession enum has no such value.
const jewelcraftingSkillLine = 755

var professions = map[int]string{164: "Blacksmithing", 165: "Leatherworking", 171: "Alchemy", 182: "Herbalism", 186: "Mining", 197: "Tailoring", 202: "Engineering", 333: "Enchanting", 393: "Skinning", 773: "Inscription"}

// WeaponSkillLineIDs lists the client SkillLine IDs the adapter understands, sorted.
// The addon reads the same list (NS.WEAPON_SKILL_IDS); a contract test keeps them equal.
func WeaponSkillLineIDs() []int {
	ids := make([]int, 0, len(skills))
	for id := range skills {
		ids = append(ids, id)
	}
	sort.Ints(ids)
	return ids
}

var skills = map[int]string{43: "Swords", 44: "Axes", 45: "Bows", 46: "Guns", 54: "Maces", 55: "TwoHandedSwords", 136: "Staves", 160: "TwoHandedMaces", 172: "TwoHandedAxes", 173: "Daggers", 176: "Thrown", 226: "Crossbows", 229: "Polearms", 473: "FistWeapons"}

// ConvertExport produces a baseline only. It neither queues work nor substitutes
// the request's candidate; comparisons are built by ComparisonFromExport.
func (r *Runner) ConvertExport(request *protocol.Request, settings ExportSettings) (*Job, *protocol.Error) {
	if request == nil {
		return nil, problem("invalid_request", "An addon export is required.")
	}
	if err := request.Validate(); err != nil {
		return nil, err
	}
	c := request.Character
	spec, specFailure := resolveSpec(c.Class, settings.Rotation)
	if specFailure != nil {
		return nil, specFailure
	}
	options, optionsFailure := settings.Options.Normalize(r.manifest.Revision)
	if optionsFailure != nil {
		return nil, optionsFailure
	}
	selected, presetKnown := spec.preset(settings.Preset)
	if !presetKnown {
		return nil, problem("unsupported_export_settings", "Select preset "+strings.Join(spec.presetNames(), " or ")+" explicitly for "+spec.Key()+".")
	}
	if c.Level != 60 {
		return nil, problem("unsupported_character", "Export conversion supports level-60 characters only.")
	}
	capabilities, capabilityErr := classes.Load()
	class, known := classes.Class{}, false
	if capabilityErr == nil {
		class, known = capabilities.ByEngineName(spec.EngineClass)
	}
	if !known {
		return nil, problem("worker_unavailable", "Class equip rules are unavailable.")
	}
	if request.Client.Interface != 16001 || !strings.HasPrefix(request.Client.Version, "1.60.") {
		return nil, problem("unsupported_client", "Only the observed Forever 1.60.x / 16001 family can be converted; live acceptance remains pending.")
	}
	races := map[int]string{1: "Human", 2: "Orc", 3: "Dwarf", 4: "NightElf", 5: "Undead", 6: "Tauren", 7: "Gnome", 8: "Troll"}
	race := races[c.RaceID]
	alliance := c.RaceID == 1 || c.RaceID == 3 || c.RaceID == 4 || c.RaceID == 7
	if race == "" || alliance != (c.Faction == "alliance") {
		return nil, exportProblem("character.race_id", "Unsupported race or inconsistent faction.")
	}
	if spec.CheckCharacter != nil {
		if failure := spec.CheckCharacter(c); failure != nil {
			return nil, failure
		}
	}
	talentString, err := convertTalents(c.Talents, r.manifest.Revision, spec)
	if err != nil {
		return nil, err
	}
	catalog, err := r.loadCatalog()
	if err != nil {
		return nil, err
	}
	items := make([]map[string]int, len(exportSlots))
	used, limits := map[int]bool{}, map[int]bool{}
	requiredSkills := map[string]bool{}
	for index, slot := range exportSlots {
		items[index] = map[string]int{}
		entry := c.Equipment[slot]
		if entry.Status == "empty" {
			continue
		}
		row, exists := catalog.items[entry.Item.ID]
		path := "character.equipment." + string(slot)
		if !exists || row.Type != "ItemType"+exportTypes[index] || !allowsClass(row.Classes, class.ID) || !row.HasScaling {
			return nil, exportProblem(path, "Unknown item, incorrect slot, class restriction, or missing level-60 scaling.")
		}
		if !class.CanWearArmor(row.ArmorType) {
			return nil, exportProblem(path, "The class cannot wear this armor type.")
		}
		// Reference items with suffix tables were exercised by the pinned native fixture.
		if (row.Faction == 1 && c.Faction != "alliance") || (row.Faction == 2 && c.Faction != "horde") {
			return nil, exportProblem(path, "Item faction restriction is not satisfied.")
		}
		if row.RequiredProfession != "" && row.RequiredProfession != "ProfessionUnknown" {
			met := false
			for _, profession := range c.Professions {
				if professions[profession.ID] == row.RequiredProfession && profession.Rank == 300 {
					met = true
				}
			}
			if !met {
				return nil, exportProblem(path, "Reference profession item requires its primary profession at rank 300.")
			}
		}
		if (row.Unique && used[row.ID]) || (row.LimitCategory != 0 && limits[row.LimitCategory]) {
			return nil, exportProblem(path, "Duplicate unique item or limit category.")
		}
		used[row.ID], limits[row.LimitCategory] = true, true
		itemSpec, err := convertItem(*entry.Item, path)
		if err != nil {
			return nil, err
		}
		if failure := checkSuffix(row, itemSpec["randomSuffix"], path); failure != nil {
			return nil, failure
		}
		if itemSpec["enchant"] != 0 {
			allowed := false
			for _, enchant := range catalog.enchants[itemSpec["enchant"]] {
				if enchant.Types[row.Type] && enchant.fits(row) {
					if !enchant.supportedFor(class.ID) {
						return nil, exportProblem(path, "Enchant requires unsupported slot rules, a class or profession restriction, or an unsupported enchant kind.")
					}
					allowed = true
				}
			}
			if !allowed {
				return nil, exportProblem(path, "Unknown enchant, or one that does not fit this slot.")
			}
		}
		if slot == protocol.MainHand || slot == protocol.OffHand {
			// What the weapons are is the game's rule, not the rotation's: the
			// APL runs with whatever the character wields.
			twoHanded := row.HandType == "HandTypeTwoHand"
			if slot == protocol.OffHand && twoHanded {
				return nil, exportProblem(path, "A two-handed weapon cannot be held in the off hand.")
			}
			if !class.CanWieldWeapon(row.WeaponType, twoHanded) {
				return nil, exportProblem(path, "The class cannot wield this weapon type.")
			}
			if slot == protocol.OffHand && row.HandType != "HandTypeOffHand" && !capabilities.SpecCanDualWield(spec.EngineSpec) {
				return nil, exportProblem(path, "The specialization cannot dual wield.")
			}
			if (slot == protocol.MainHand && row.HandType == "HandTypeOffHand") || (slot == protocol.OffHand && row.HandType == "HandTypeMainHand") {
				return nil, exportProblem(path, "Weapon cannot be equipped in that hand.")
			}
			if skill := capabilities.WeaponSkill(row.WeaponType, twoHanded); skill != "" {
				requiredSkills[skill] = true
			} else if !wornNotWielded(row.WeaponType) {
				// An off-hand holdable (an orb, a tome) or a shield is worn, not wielded: it has no weapon skill.
				return nil, exportProblem(path, "Unsupported weapon type.")
			}
		}
		if slot == protocol.Ranged {
			if !class.CanUseRanged(row.RangedType) {
				return nil, exportProblem(path, "The class cannot use this ranged weapon type.")
			}
			skill := capabilities.RangedSkill(row.RangedType)
			if skill == "" && !isRelic(row.RangedType) {
				return nil, exportProblem(path, "Unsupported ranged weapon type.")
			}
			// The client's skill line ID for Wands is not known yet, so the rank cannot be asked for; the
			// engine's full-skill default applies and the result says so (wandAssumption).
			if skill != "" && skill != "Wands" {
				requiredSkills[skill] = true
			}
		}
		items[index] = itemSpec
	}
	if main := c.Equipment[protocol.MainHand]; main.Status == "equipped" && c.Equipment[protocol.OffHand].Status == "equipped" {
		if mainRow := catalog.items[main.Item.ID]; mainRow.HandType == "HandTypeTwoHand" {
			return nil, exportProblem("character.equipment.off_hand", "A two-handed weapon leaves the off hand empty.")
		}
	}
	for _, slot := range []protocol.Slot{protocol.Shirt, protocol.Tabard} {
		if c.Equipment[slot].Status != "empty" {
			return nil, exportProblem("character.equipment."+string(slot), "Cosmetic slots must be explicitly empty until their effects can be verified.")
		}
	}
	weaponSkills := []map[string]any{}
	sortedSkills := append([]protocol.WeaponSkill(nil), c.WeaponSkills...)
	sort.Slice(sortedSkills, func(i, j int) bool { return sortedSkills[i].ID < sortedSkills[j].ID })
	for _, value := range sortedSkills {
		name := skills[value.ID]
		if name == "" || value.Rank < 1 || value.Rank > 300 {
			return nil, exportProblem("character.weapon_skills", "Unknown skill or base rank outside 1–300; bonuses must not be included.")
		}
		delete(requiredSkills, name)
		weaponSkills = append(weaponSkills, map[string]any{"skill": "WeaponSkill" + name, "value": value.Rank})
	}
	if len(requiredSkills) != 0 {
		return nil, exportProblem("character.weapon_skills", "Explicit base weapon skill is required for every equipped weapon; missing skills cannot default to 300.")
	}
	if len(c.Professions) > 2 {
		return nil, exportProblem("character.professions", "At most two primary professions are supported.")
	}
	var template Job
	if json.Unmarshal([]byte(spec.Template()), &template) != nil {
		return nil, problem("worker_unavailable", "Invalid embedded preset.")
	}
	var input map[string]any
	if json.Unmarshal(template.Input, &input) != nil {
		return nil, problem("worker_unavailable", "Invalid preset input.")
	}
	presetPlayer := input["raid"].(map[string]any)["parties"].([]any)[0].(map[string]any)["players"].([]any)[0].(map[string]any)
	player := map[string]any{"apiVersion": presetPlayer["apiVersion"], "class": spec.EngineClass, "distanceFromTarget": 0,
		"rotation": presetPlayer["rotation"]}
	if distance, ok := presetPlayer["distanceFromTarget"]; ok {
		// A Hunter's reference starts 12 yards out, as upstream's tests do.
		player["distanceFromTarget"] = distance
	}
	if delay, ok := presetPlayer["channelClipDelayMs"]; ok {
		// Upstream's tests clip channelled spells after 50 ms; it only matters for casters.
		player["channelClipDelayMs"] = delay
	}
	if reaction, ok := presetPlayer["reactionTimeMs"]; ok {
		// Upstream's own tests set a 100 ms reaction time; a template that records one keeps it.
		player["reactionTimeMs"] = reaction
	}
	if reactionMax, ok := presetPlayer["reactionTimeMaxMs"]; ok {
		// A template may record a reaction time range instead (the Hunter melee build's 150 to 350 ms, since engine
		// f6ef2e6): reactionTimeMs is then its low end and this its high end.
		player["reactionTimeMaxMs"] = reactionMax
	}
	templateRaid := input["raid"].(map[string]any)
	input["raid"] = map[string]any{"parties": []any{map[string]any{"players": []any{player}}}}
	if tanks, ok := templateRaid["tanks"]; ok {
		// A tank's raid names it as the tank, which is who the boss hits.
		input["raid"].(map[string]any)["tanks"] = tanks
	}
	nativeProfessions := 0
	for _, profession := range c.Professions {
		if profession.ID == jewelcraftingSkillLine && profession.Rank >= 1 && profession.Rank <= 300 {
			// The engine has no Jewelcrafting (its profession enum reserves the slot), so
			// it cannot affect a simulation and is left out of the native fields.
			continue
		}
		name := professions[profession.ID]
		if name == "" || profession.Rank < 1 || profession.Rank > 300 {
			return nil, exportProblem("character.professions", "Unknown primary profession or rank outside 1–300.")
		}
		nativeProfessions++
		player[fmt.Sprintf("profession%d", nativeProfessions)], player[fmt.Sprintf("prof%dRank", nativeProfessions)] = name, profession.Rank
	}
	if selected.Consumables {
		player["consumables"] = presetPlayer["consumables"]
		if consumablesNeedEngineering(spec, presetPlayer) {
			engineering := false
			for _, profession := range c.Professions {
				if profession.ID == 202 && profession.Rank == 300 {
					engineering = true
				}
			}
			if !engineering {
				return nil, exportProblem("character.professions", "The reference consumables require Engineering 300; select a preset without consumables otherwise.")
			}
		}
	}
	if options != nil && options.Consumables != nil {
		// Consumables chosen on the dashboard replace the preset's, checked against the database and this character.
		chosen, failure := options.Consumables.native(catalog, class.ID, c.Professions)
		if failure != nil {
			return nil, failure
		}
		player["consumables"] = chosen
	}
	player["name"], player["race"], player["talentsString"] = c.ID, "Race"+race, talentString
	player["equipment"], player["weaponSkills"] = map[string]any{"items": items}, weaponSkills
	player[spec.PlayerField] = spec.BuildOptions(c)
	options.apply(input)
	data, marshalErr := json.Marshal(input)
	if marshalErr != nil {
		return nil, problem("invalid_native_input", marshalErr.Error())
	}
	job := &Job{WorkerVersion: Version, RequestID: request.RequestID, EngineRevision: r.manifest.Revision, CharacterLevel: 60, Input: data}
	validated, err := validateJob(job)
	if err != nil {
		return nil, err
	}
	return &validated.job, nil
}

func exportProblem(path, message string) *protocol.Error {
	return &protocol.Error{Code: "unsupported_export", Message: "The exported character cannot be converted without losing information.", Issues: []protocol.Issue{{Path: path, Message: message}}}
}

func convertTalents(selections []protocol.Talent, revision string, spec specDefinition) (string, *protocol.Error) {
	mapping, failure := loadTalentMapping(spec.Class, revision)
	if failure != nil {
		return "", failure
	}
	ranks := make([][]int, len(mapping.Trees))
	for i, tree := range mapping.Trees {
		ranks[i] = make([]int, len(tree))
	}
	total := 0
	for _, selection := range selections {
		if selection.Kind != "class" {
			return "", exportProblem("character.talents", "Legacy selections and talents without an explicit source are unsupported by this pinned mapping.")
		}
		found := false
		for treeIndex, tree := range mapping.Trees {
			for index, node := range tree {
				if selection.DefinitionID == nil || node.DefinitionID != *selection.DefinitionID {
					continue
				}
				if found || ranks[treeIndex][index] != 0 || selection.SpellID != node.SpellID || selection.Rank < 1 || selection.Rank > node.MaxRank {
					return "", exportProblem("character.talents", "Duplicate talent, spell/definition mismatch, or invalid purchased rank.")
				}
				ranks[treeIndex][index], found = selection.Rank, true
			}
		}
		if !found {
			return "", exportProblem("character.talents", "Unknown numeric talent definition; no default build will be substituted.")
		}
		total += selection.Rank
	}
	if total > 51 {
		return "", exportProblem("character.talents", "Talent point total exceeds the level-60 budget.")
	}
	parts := make([]string, len(mapping.Trees))
	for treeIndex, tree := range mapping.Trees {
		for index, node := range tree {
			rank := ranks[treeIndex][index]
			if rank != 0 {
				lower := 0
				for i, other := range tree {
					if other.Row < node.Row {
						lower += ranks[treeIndex][i]
					}
				}
				if lower < node.Row*5 {
					return "", exportProblem("character.talents", "Talent selection does not satisfy tier requirements.")
				}
				if node.Prerequisite != nil {
					met := false
					for i, other := range tree {
						if other.Row == node.Prerequisite.Row && other.Column == node.Prerequisite.Column && ranks[treeIndex][i] == other.MaxRank {
							met = true
						}
					}
					if !met {
						return "", exportProblem("character.talents", "Talent prerequisite is not fully purchased.")
					}
				}
			}
			parts[treeIndex] += strconv.Itoa(rank)
		}
		parts[treeIndex] = strings.TrimRight(parts[treeIndex], "0")
	}
	return strings.TrimRight(strings.Join(parts, "-"), "-"), nil
}

// Forever 1.60.1 (build 70790) colours links by quality name (|cnIQ2:) and
// writes zero fields as empty, e.g. |cnIQ2:|Hitem:6201::::::::10:1491:::::::::|h[Lithe Boots]|h|r.
var fullExportLink = regexp.MustCompile(`^(?:item:([0-9A-Za-z:\-]+)|(?:\|c[0-9a-fA-F]{8}|\|cn[A-Za-z0-9_]+:)?\|Hitem:([0-9A-Za-z:\-]+)\|h[^\r\n]*\|h(?:\|r)?)$`)

// Mainline-family item string fields after the ID (0-based): 1 enchant, 2-5 gems,
// 6 suffix, 7 unique ID, 8 link level, 9 viewer specialization, 10 modifiers mask,
// 11 item context, 12 bonus ID count, 13 modifier count, 14-16 relics, 17 crafter
// GUID, 18 extra enchant. Positions past 12 hold only while both counts are zero,
// which the zero check enforces.
const (
	linkItemContext = 11
	linkCrafterGUID = 17
)

var crafterGUID = regexp.MustCompile(`^Player-[0-9]+-[0-9A-Fa-f]+$`)

func convertItem(item protocol.Item, path string) (map[string]int, *protocol.Error) {
	match := fullExportLink.FindStringSubmatch(item.Link)
	if match == nil {
		return nil, exportProblem(path, "Unrecognized full item link.")
	}
	payload := match[1]
	if payload == "" {
		payload = match[2]
	}
	fields := strings.Split(payload, ":")
	if len(fields) < 7 || len(fields) > 32 {
		return nil, exportProblem(path, "A full link with explicit enchant and random suffix fields is required.")
	}
	values := make([]int, len(fields))
	for i, value := range fields {
		// The client writes a zero field as empty. The fields must still be
		// present (len >= 7 above), so a bare item:ID cannot pass as unenchanted.
		if value == "" {
			continue
		}
		// A crafted item names its maker; who crafted it does not change stats.
		if i == linkCrafterGUID && crafterGUID.MatchString(value) {
			continue
		}
		number, err := strconv.ParseInt(value, 10, 32)
		if err != nil {
			return nil, exportProblem(path, "Invalid numeric item link field.")
		}
		values[i] = int(number)
		// Field 9 is the viewer's specialization ID (1491 on a live Forever
		// Warrior) and field 11 the item's source context (11 and 75 seen live);
		// neither changes item stats.
		if i == linkItemContext && number >= 0 {
			continue
		}
		if i != 0 && i != 1 && i != 6 && i != 7 && i != 8 && i != 9 && number != 0 {
			return nil, exportProblem(path, "Gems, bonus IDs, and item upgrade/effect variants are unsupported.")
		}
	}
	if values[0] != item.ID || values[1] < 0 || (len(values) > 8 && values[8] != 0 && values[8] != 60) {
		return nil, exportProblem(path, "Item link identity, enchant, or scaling level is invalid.")
	}
	if item.EnchantID != nil && *item.EnchantID != values[1] || item.RandomSuffixID != nil && *item.RandomSuffixID != values[6] {
		return nil, exportProblem(path, "Parsed item metadata disagrees with the full link.")
	}
	if values[6] < 0 {
		return nil, exportProblem(path, "A negative random suffix is not an engine suffix ID; the link's suffix cannot be matched.")
	}
	spec := map[string]int{"id": item.ID, "enchant": values[1]}
	if values[6] != 0 {
		spec["randomSuffix"] = values[6]
	}
	return spec, nil
}

// checkSuffix applies the one rule a random suffix needs: it must be one the engine
// database allows on this item. The engine panics on an unknown suffix and would
// quietly simulate the plain item for a missing one, so neither reaches it. The link's
// number is read as the engine's own ID, as the official exporter sends it; that is
// unverified against a real Forever link and every use of it is labelled so.
func checkSuffix(row catalogItem, suffix int, path string) *protocol.Error {
	switch {
	case suffix != 0 && !slices.Contains(row.RandomSuffixOptions, suffix):
		return exportProblem(path, "The link's random suffix is not one the engine database allows on this item (its value is read as the engine's own suffix ID).")
	case suffix == 0 && row.HasRandomSuffix && !referenceItems[row.ID]:
		return exportProblem(path, "This item has random suffixes but its link carries none, so its stats would be left out.")
	}
	return nil
}
