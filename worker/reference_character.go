package worker

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"sort"
	"strings"

	"needsim/protocol"
	"needsim/worker/classes"
	"needsim/worker/engine"
	"needsim/worker/talents"
)

// BuilderRace describes one supported playable race for the character builder.
type BuilderRace struct {
	ID      int    `json:"id"`
	Name    string `json:"name"`
	Faction string `json:"faction"`
}

// BuilderProfession describes one supported primary profession.
type BuilderProfession struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

// BuilderItemOption describes a selectable item or spell option (arrows, quivers, passives).
type BuilderItemOption struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

// BuilderPetOption describes one Hunter pet family choice.
type BuilderPetOption struct {
	Family string `json:"family"`
	Label  string `json:"label"`
}

// BuilderHunterOptions lists the engine-supported Hunter ammunition, quivers, pets, and training passives.
type BuilderHunterOptions struct {
	Arrows            []BuilderItemOption `json:"arrows"`
	Quivers           []BuilderItemOption `json:"quivers"`
	PetFamilies       []BuilderPetOption  `json:"pet_families"`
	AttackSpeedSpells []BuilderItemOption `json:"attack_speed_spells"`
}

// BuilderClass lists one playable class, its allowed races, and its verified rotations.
type BuilderClass struct {
	Class     string   `json:"class"`
	Label     string   `json:"label"`
	RaceIDs   []int    `json:"race_ids"`
	Rotations []string `json:"rotations"`
}

// ReferenceSpecSummary describes one upstream reference spec template for the character builder.
type ReferenceSpecSummary struct {
	Rotation           string  `json:"rotation"`
	Label              string  `json:"label"`
	Class              string  `json:"class"`
	Tank               bool    `json:"tank,omitempty"`
	RaceID             int     `json:"race_id"`
	Faction            string  `json:"faction"`
	Talents            string  `json:"talents"`
	TreePoints         [3]int  `json:"tree_points"`
	Professions        []int   `json:"professions"`
	EquippedCount      int     `json:"equipped_count"`
	BattleShoutRank7   *bool   `json:"battle_shout_rank_7,omitempty"`
	HunterAmmoItemID   *int    `json:"hunter_ammo_item_id,omitempty"`
	HunterQuiverItemID *int    `json:"hunter_quiver_item_id,omitempty"`
	HunterPetFamily    *string `json:"hunter_pet_family,omitempty"`
}

// CharacterBuilderData is everything the dashboard needs to load upstream reference specs
// or build a custom level-60 character without pasting an in-game export.
type CharacterBuilderData struct {
	Classes     []BuilderClass         `json:"classes"`
	Races       []BuilderRace          `json:"races"`
	Professions []BuilderProfession    `json:"professions"`
	Hunter      BuilderHunterOptions   `json:"hunter"`
	Specs       []ReferenceSpecSummary `json:"specs"`
}

// BuilderHunterInput carries Hunter-specific character options for the builder.
type BuilderHunterInput struct {
	AmmoItemID         *int    `json:"ammo_item_id,omitempty"`
	QuiverItemID       *int    `json:"quiver_item_id,omitempty"`
	PetFamily          *string `json:"pet_family,omitempty"`
	CobraReflexes      *bool   `json:"cobra_reflexes,omitempty"`
	AttackSpeedSpellID *int    `json:"attack_speed_spell_id,omitempty"`
}

// BuilderCandidateInput optionally attaches a dropped catalog item to compare in Loot Roll Compare.
type BuilderCandidateInput struct {
	ItemID         int `json:"item_id"`
	RandomSuffixID int `json:"random_suffix_id,omitempty"`
}

// CharacterBuildRequest specifies a reference or custom character to synthesize as a v1 export.
type CharacterBuildRequest struct {
	Class            string                 `json:"class"`
	Rotation         string                 `json:"rotation"`
	RaceID           int                    `json:"race_id,omitempty"`
	Professions      []int                  `json:"professions,omitempty"`
	ProfessionsSet   bool                   `json:"professions_set,omitempty"`
	Talents          string                 `json:"talents,omitempty"`
	GearMode         string                 `json:"gear_mode,omitempty"` // "reference" (default) or "empty"
	BattleShoutRank7 *bool                  `json:"battle_shout_rank_7,omitempty"`
	Hunter           *BuilderHunterInput    `json:"hunter,omitempty"`
	Candidate        *BuilderCandidateInput `json:"candidate,omitempty"`
}

// CharacterBuildResponse is the synthesized v1 export and matching rotation/preset defaults.
type CharacterBuildResponse struct {
	Export   *protocol.Request `json:"export"`
	Rotation string            `json:"rotation"`
	Preset   string            `json:"preset"`
	Warnings []string          `json:"warnings,omitempty"`
}

const maxCharacterBuildBytes = 32 * 1024

var builderRaces = []BuilderRace{
	{ID: 1, Name: "Human", Faction: "alliance"},
	{ID: 3, Name: "Dwarf", Faction: "alliance"},
	{ID: 4, Name: "Night Elf", Faction: "alliance"},
	{ID: 7, Name: "Gnome", Faction: "alliance"},
	{ID: 2, Name: "Orc", Faction: "horde"},
	{ID: 5, Name: "Undead", Faction: "horde"},
	{ID: 6, Name: "Tauren", Faction: "horde"},
	{ID: 8, Name: "Troll", Faction: "horde"},
}

var engineRaceToID = map[string]int{
	"RaceHuman":    1,
	"RaceOrc":      2,
	"RaceDwarf":    3,
	"RaceNightElf": 4,
	"RaceUndead":   5,
	"RaceTauren":   6,
	"RaceGnome":    7,
	"RaceTroll":    8,
}

// classAllowedRaces matches Forever's upstream CLASS_RACES restricted to the 8 races
// supported by the export adapter (Human, Dwarf, Night Elf, Gnome, Orc, Undead, Tauren, Troll).
var classAllowedRaces = map[string][]int{
	"DRUID":   {4, 6},
	"HUNTER":  {1, 3, 4, 2, 6, 8},
	"MAGE":    {1, 7, 2, 5, 8},
	"PALADIN": {1, 3, 5},
	"PRIEST":  {1, 3, 4, 7, 5, 8},
	"ROGUE":   {1, 3, 4, 7, 2, 5, 8},
	"SHAMAN":  {3, 2, 6, 8},
	"WARLOCK": {1, 7, 2, 5, 8},
	"WARRIOR": {1, 3, 4, 7, 2, 5, 6, 8},
}

var builderClassOrder = []string{
	"DRUID", "HUNTER", "MAGE", "PALADIN", "PRIEST", "ROGUE", "SHAMAN", "WARLOCK", "WARRIOR",
}

func raceByID(id int) (BuilderRace, bool) {
	for _, r := range builderRaces {
		if r.ID == id {
			return r, true
		}
	}
	return BuilderRace{}, false
}

func professionIDByName(name string) int {
	for id, profName := range professions {
		if profName == name {
			return id
		}
	}
	return 0
}

func templateProfessions(player map[string]any) []int {
	var ids []int
	for _, key := range []string{"profession1", "profession2"} {
		name, _ := player[key].(string)
		if id := professionIDByName(name); id > 0 && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	return ids
}

func templateHunterDefaults(player map[string]any) (ammoID, quiverID int, petFamily string, cobra bool, speedSpellID int) {
	block, _ := player["hunter"].(map[string]any)
	opts, _ := block["options"].(map[string]any)
	classOpts, _ := opts["classOptions"].(map[string]any)
	if classOpts == nil {
		return 18042, 18714, "", false, 0
	}
	if ammoName, _ := classOpts["ammo"].(string); ammoName != "" && ammoName != "AmmoNone" {
		for id, name := range arrowsByItemID {
			if name == ammoName {
				ammoID = id
				break
			}
		}
	}
	if quiverName, _ := classOpts["quiverBonus"].(string); quiverName != "" && quiverName != "QuiverNone" {
		for _, q := range quiversByItemID {
			if q.Name == quiverName {
				quiverID = q.ID
				break
			}
		}
	}
	if petName, _ := classOpts["petType"].(string); petName != "" && petName != "PetNone" {
		for family, engineName := range petFamilies {
			if engineName == petName {
				petFamily = family
				break
			}
		}
	}
	cobra, _ = classOpts["cobraReflexes"].(bool)
	if speedName, _ := classOpts["petAttackSpeed"].(string); speedName != "" {
		for _, spell := range petAttackSpeedSpells {
			if spell.Name == speedName {
				speedSpellID = spell.ID
				break
			}
		}
	}
	return ammoID, quiverID, petFamily, cobra, speedSpellID
}

func templateBattleShoutRank7(spec specDefinition, player map[string]any) bool {
	block, _ := player[spec.PlayerField].(map[string]any)
	opts, _ := block["options"].(map[string]any)
	classOpts, _ := opts["classOptions"].(map[string]any)
	if classOpts == nil {
		return false
	}
	v, _ := classOpts["hasBattleShoutRank7"].(bool)
	return v
}

func templateEquippedCount(player map[string]any) int {
	equip, _ := player["equipment"].(map[string]any)
	rawItems, _ := equip["items"].([]any)
	count := 0
	for _, raw := range rawItems {
		if m, ok := raw.(map[string]any); ok && jsonInt(m, "id") > 0 {
			count++
		}
	}
	return count
}

// CharacterBuilderMetadata returns all classes, allowed races, professions, Hunter options,
// and upstream reference specs from the embedded templates. It needs no built engine binary.
func CharacterBuilderMetadata() (*CharacterBuilderData, *protocol.Error) {
	profs := make([]BuilderProfession, 0, len(professions))
	for id, name := range professions {
		profs = append(profs, BuilderProfession{ID: id, Name: name})
	}
	sort.Slice(profs, func(i, j int) bool { return profs[i].Name < profs[j].Name })

	arrows := make([]BuilderItemOption, 0, len(arrowNames))
	for _, arrowName := range arrowNames {
		for id, name := range arrowsByItemID {
			if name == arrowName {
				arrows = append(arrows, BuilderItemOption{ID: id, Name: words(name)})
				break
			}
		}
	}
	quivers := make([]BuilderItemOption, 0, len(quiversByItemID))
	for _, q := range quiversByItemID {
		quivers = append(quivers, BuilderItemOption{ID: q.ID, Name: words(q.Name)})
	}
	pets := make([]BuilderPetOption, 0, len(petFamilies))
	for family, engineName := range petFamilies {
		pets = append(pets, BuilderPetOption{Family: family, Label: words(engineName)})
	}
	sort.Slice(pets, func(i, j int) bool { return pets[i].Label < pets[j].Label })

	speedSpells := make([]BuilderItemOption, 0, len(petAttackSpeedSpells))
	for _, s := range petAttackSpeedSpells {
		speedSpells = append(speedSpells, BuilderItemOption{ID: s.ID, Name: words(s.Name)})
	}

	rotationsByClass := map[string][]string{}
	specsOut := make([]ReferenceSpecSummary, 0, len(specs))
	for _, group := range rotationMenu {
		for _, entry := range group.rotations {
			spec, found := menuSpec(entry.name)
			if !found {
				continue
			}
			player, err := templatePlayer(spec)
			if err != nil {
				return nil, problem("worker_unavailable", "Invalid embedded template for "+spec.Key()+": "+err.Error())
			}
			raceName, _ := player["race"].(string)
			raceID := engineRaceToID[raceName]
			if raceID == 0 {
				raceID = classAllowedRaces[spec.Class][0]
			}
			race, _ := raceByID(raceID)
			rawTalents, _ := player["talentsString"].(string)
			canonical, _ := canonicalizeTalentString(rawTalents)
			summary := ReferenceSpecSummary{
				Rotation:      spec.Name,
				Label:         entry.label,
				Class:         spec.Class,
				Tank:          spec.Tank,
				RaceID:        race.ID,
				Faction:       race.Faction,
				Talents:       canonical,
				TreePoints:    talentStringTreePoints(canonical),
				Professions:   templateProfessions(player),
				EquippedCount: templateEquippedCount(player),
			}
			if spec.Class == "WARRIOR" {
				bs7 := templateBattleShoutRank7(spec, player)
				summary.BattleShoutRank7 = &bs7
			}
			if spec.Class == "HUNTER" {
				ammoID, quiverID, petFam, _, _ := templateHunterDefaults(player)
				summary.HunterAmmoItemID = &ammoID
				summary.HunterQuiverItemID = &quiverID
				summary.HunterPetFamily = &petFam
			}
			specsOut = append(specsOut, summary)
			rotationsByClass[spec.Class] = append(rotationsByClass[spec.Class], spec.Name)
		}
	}

	classesOut := make([]BuilderClass, 0, len(builderClassOrder))
	for _, cls := range builderClassOrder {
		allowed := append([]int(nil), classAllowedRaces[cls]...)
		classesOut = append(classesOut, BuilderClass{
			Class:     cls,
			Label:     titleCase(cls),
			RaceIDs:   allowed,
			Rotations: rotationsByClass[cls],
		})
	}

	return &CharacterBuilderData{
		Classes:     classesOut,
		Races:       append([]BuilderRace(nil), builderRaces...),
		Professions: profs,
		Hunter: BuilderHunterOptions{
			Arrows:            arrows,
			Quivers:           quivers,
			PetFamilies:       pets,
			AttackSpeedSpells: speedSpells,
		},
		Specs: specsOut,
	}, nil
}

// ReadCharacterBuildRequest strictly decodes one CharacterBuildRequest JSON body.
func ReadCharacterBuildRequest(reader io.Reader) (*CharacterBuildRequest, *protocol.Error) {
	data, err := io.ReadAll(io.LimitReader(reader, maxCharacterBuildBytes+1))
	if err != nil {
		return nil, problem("invalid_json", "Could not read character builder request: "+err.Error())
	}
	if len(data) > maxCharacterBuildBytes {
		return nil, problem("request_too_large", "Character builder request is too large.")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var req CharacterBuildRequest
	if err := decoder.Decode(&req); err != nil {
		return nil, problem("invalid_json", "Invalid character builder JSON: "+shortMessage(err.Error()))
	}
	if decoder.More() {
		return nil, problem("invalid_json", "Unexpected trailing JSON data.")
	}
	return &req, nil
}

// BuildCharacterExport synthesizes a valid protocol v1 export from an upstream reference spec
// and optional manual overrides (race, professions, talents, gear mode, class options, candidate).
// It works without the engine binary when no catalog-dependent validation is needed, and performs
// catalog checks (faction/profession gear compatibility, enchant fit, candidate equip location)
// when the runner's catalog is available.
func (r *Runner) BuildCharacterExport(req *CharacterBuildRequest) (*CharacterBuildResponse, *protocol.Error) {
	var catalog *itemCatalog
	if r != nil {
		var err *protocol.Error
		catalog, err = r.loadCatalog()
		if err != nil {
			return nil, err
		}
	}
	return buildCharacterExportWithCatalog(req, catalog)
}

// BuildCharacterExportOffline synthesizes a valid protocol v1 export without loading the engine catalog
// (for tests or services started with -no-engine). Candidate items require a catalog and are refused offline.
func BuildCharacterExportOffline(req *CharacterBuildRequest) (*CharacterBuildResponse, *protocol.Error) {
	return buildCharacterExportWithCatalog(req, nil)
}

func buildCharacterExportWithCatalog(req *CharacterBuildRequest, catalog *itemCatalog) (*CharacterBuildResponse, *protocol.Error) {
	if req == nil {
		return nil, problem("invalid_request", "A character builder request is required.")
	}
	cls := strings.ToUpper(strings.TrimSpace(req.Class))
	rot := strings.TrimSpace(req.Rotation)
	if cls == "" && rot != "" {
		if spec, ok := menuSpec(rot); ok {
			cls = spec.Class
		}
	}
	if rot == "" && cls != "" {
		for _, group := range rotationMenu {
			for _, entry := range group.rotations {
				if spec, ok := menuSpec(entry.name); ok && spec.Class == cls {
					rot = spec.Name
					break
				}
			}
			if rot != "" {
				break
			}
		}
	}
	spec, specErr := resolveSpec(cls, rot)
	if specErr != nil {
		return nil, specErr
	}
	player, err := templatePlayer(spec)
	if err != nil {
		return nil, problem("worker_unavailable", "Invalid embedded template for "+spec.Key()+": "+err.Error())
	}

	// Race and faction
	raceID := req.RaceID
	if raceID == 0 {
		if raceName, _ := player["race"].(string); raceName != "" {
			raceID = engineRaceToID[raceName]
		}
		if raceID == 0 {
			raceID = classAllowedRaces[spec.Class][0]
		}
	}
	race, raceOK := raceByID(raceID)
	if !raceOK || !slices.Contains(classAllowedRaces[spec.Class], raceID) {
		return nil, problem("unsupported_character", fmt.Sprintf("Race ID %d is not a supported race for %s.", raceID, titleCase(spec.Class)))
	}

	// Professions (rank 300)
	var profIDs []int
	if req.ProfessionsSet || len(req.Professions) > 0 {
		if len(req.Professions) > 2 {
			return nil, problem("unsupported_export", "At most two primary professions are supported.")
		}
		for _, id := range req.Professions {
			if id == 0 {
				continue
			}
			if professions[id] == "" {
				return nil, problem("unsupported_export", fmt.Sprintf("Unknown profession ID %d.", id))
			}
			if slices.Contains(profIDs, id) {
				return nil, problem("unsupported_export", "Duplicate profession selected.")
			}
			profIDs = append(profIDs, id)
		}
	} else {
		profIDs = templateProfessions(player)
	}
	charProfs := make([]protocol.Profession, 0, len(profIDs))
	profNames := map[string]bool{}
	for _, id := range profIDs {
		charProfs = append(charProfs, protocol.Profession{ID: id, Rank: 300})
		profNames[professions[id]] = true
	}

	// Talents: validate and expand into protocol.Talent selections
	lock, lockErr := engine.Pinned()
	if lockErr != nil {
		return nil, problem("worker_unavailable", lockErr.Error())
	}
	rawTalents := strings.TrimSpace(req.Talents)
	if rawTalents == "" {
		rawTalents, _ = player["talentsString"].(string)
	}
	canonicalTalents, talentErr := convertTalentString(rawTalents, lock.Revision, spec)
	if talentErr != nil {
		return nil, talentErr
	}
	mapping, mapErr := loadTalentMapping(spec.Class, lock.Revision)
	if mapErr != nil {
		return nil, mapErr
	}
	talentSelections := expandTalentStringToProtocol(canonicalTalents, mapping)

	// Gear mode
	gearMode := strings.ToLower(strings.TrimSpace(req.GearMode))
	if gearMode == "" {
		gearMode = "reference"
	}
	if gearMode != "reference" && gearMode != "empty" {
		return nil, problem("invalid_request", "gear_mode must be reference or empty.")
	}

	caps, capErr := classes.Load()
	var classCaps classes.Class
	hasCaps := false
	if capErr == nil {
		classCaps, hasCaps = caps.ByEngineName(spec.EngineClass)
	}

	equipment := make(map[protocol.Slot]protocol.EquipmentEntry, len(protocol.Slots()))
	for _, slot := range protocol.Slots() {
		equipment[slot] = protocol.EquipmentEntry{Status: "empty"}
	}
	var warnings []string

	if gearMode == "reference" {
		equipBlock, _ := player["equipment"].(map[string]any)
		rawItems, _ := equipBlock["items"].([]any)
		for idx, slot := range exportSlots {
			if idx >= len(rawItems) {
				break
			}
			entryMap, ok := rawItems[idx].(map[string]any)
			if !ok {
				continue
			}
			itemID := jsonInt(entryMap, "id")
			if itemID <= 0 {
				continue
			}
			enchant := jsonInt(entryMap, "enchant")
			suffix := jsonInt(entryMap, "randomSuffix")
			if catalog != nil {
				row, exists := catalog.items[itemID]
				if !exists {
					warnings = append(warnings, fmt.Sprintf("Skipped reference %s item #%d (not in engine catalog).", slot, itemID))
					continue
				}
				if (row.Faction == 1 && race.Faction != "alliance") || (row.Faction == 2 && race.Faction != "horde") {
					warnings = append(warnings, fmt.Sprintf("Left %s empty: reference item %s is restricted to the opposite faction.", slot, row.Name))
					continue
				}
				if row.RequiredProfession != "" && row.RequiredProfession != "ProfessionUnknown" && !profNames[row.RequiredProfession] {
					warnings = append(warnings, fmt.Sprintf("Left %s empty: reference item %s requires %s 300.", slot, row.Name, row.RequiredProfession))
					continue
				}
				if suffix != 0 && !slices.Contains(row.RandomSuffixOptions, suffix) {
					suffix = 0
				}
				if suffix == 0 && row.HasRandomSuffix && !referenceItems[row.ID] && len(row.RandomSuffixOptions) > 0 {
					suffix = row.RandomSuffixOptions[0]
				}
				if enchant != 0 && hasCaps {
					allowed := false
					for _, ench := range catalog.enchants[enchant] {
						if ench.Types[row.Type] && ench.fits(row) && ench.supportedFor(classCaps.ID) {
							allowed = true
							break
						}
					}
					if !allowed {
						warnings = append(warnings, fmt.Sprintf("Cleared enchant #%d on reference %s (%s) because it is not supported for this setup.", enchant, slot, row.Name))
						enchant = 0
					}
				}
			}
			eVal, sVal := enchant, suffix
			equipment[slot] = protocol.EquipmentEntry{
				Status: "equipped",
				Item: &protocol.Item{
					ID:             itemID,
					Link:           fmt.Sprintf("item:%d:%d:0:0:0:0:%d:0:60", itemID, enchant, suffix),
					EnchantID:      &eVal,
					RandomSuffixID: &sVal,
				},
			}
		}
	}

	// Weapon skills: all known skills at 300 (matches level-60 cap).
	skillIDs := WeaponSkillLineIDs()
	weaponSkills := make([]protocol.WeaponSkill, len(skillIDs))
	for i, id := range skillIDs {
		weaponSkills[i] = protocol.WeaponSkill{ID: id, Rank: 300}
	}

	char := protocol.Character{
		ID:           fmt.Sprintf("%s-%s-%s", titleCase(spec.Class), spec.Name, strings.ReplaceAll(race.Name, " ", "")),
		Class:        spec.Class,
		RaceID:       race.ID,
		Faction:      race.Faction,
		Level:        60,
		Equipment:    equipment,
		Talents:      talentSelections,
		Professions:  charProfs,
		WeaponSkills: weaponSkills,
	}

	// Class-specific required options
	if spec.Class == "WARRIOR" {
		bs7 := templateBattleShoutRank7(spec, player)
		if req.BattleShoutRank7 != nil {
			bs7 = *req.BattleShoutRank7
		}
		char.Warrior = &protocol.WarriorOptions{HasBattleShoutRank7: &bs7}
	}
	if spec.Class == "HUNTER" {
		ammoID, quiverID, petFamily, cobra, speedSpellID := templateHunterDefaults(player)
		if req.Hunter != nil {
			if req.Hunter.AmmoItemID != nil {
				ammoID = *req.Hunter.AmmoItemID
			}
			if req.Hunter.QuiverItemID != nil {
				quiverID = *req.Hunter.QuiverItemID
			}
			if req.Hunter.PetFamily != nil {
				petFamily = strings.ToLower(strings.TrimSpace(*req.Hunter.PetFamily))
			}
			if req.Hunter.CobraReflexes != nil {
				cobra = *req.Hunter.CobraReflexes
			}
			if req.Hunter.AttackSpeedSpellID != nil {
				speedSpellID = *req.Hunter.AttackSpeedSpellID
			}
		}
		if ammoID != 0 && arrowsByItemID[ammoID] == "" {
			return nil, problem("invalid_request", fmt.Sprintf("Unknown Hunter arrow item ID %d.", ammoID))
		}
		if quiverID != 0 {
			knownQuiver := false
			for _, q := range quiversByItemID {
				if q.ID == quiverID {
					knownQuiver = true
					break
				}
			}
			if !knownQuiver {
				return nil, problem("invalid_request", fmt.Sprintf("Unknown Hunter quiver item ID %d.", quiverID))
			}
		}
		if petFamily != "" {
			if _, ok := petFamilies[petFamily]; !ok {
				return nil, problem("invalid_request", fmt.Sprintf("Unknown Hunter pet family %q.", petFamily))
			}
		}
		if speedSpellID != 0 {
			knownSpeed := false
			for _, s := range petAttackSpeedSpells {
				if s.ID == speedSpellID {
					knownSpeed = true
					break
				}
			}
			if !knownSpeed {
				return nil, problem("invalid_request", fmt.Sprintf("Unknown Hunter pet attack speed spell ID %d.", speedSpellID))
			}
		}
		aVal, pVal := ammoID, petFamily
		hunterOpts := &protocol.HunterOptions{
			AmmoItemID: &aVal,
			BagItemIDs: []int{quiverID, 0, 0, 0},
			PetFamily:  &pVal,
		}
		if petFamily != "" {
			cVal, aggVal, sVal := cobra, 0, speedSpellID
			hunterOpts.PetTraining = &protocol.PetTraining{
				CobraReflexes:      &cVal,
				PetAggression:      &aggVal,
				AttackSpeedSpellID: &sVal,
			}
		}
		char.Hunter = hunterOpts
	}

	zero := int64(0)
	trigger := protocol.Trigger{Type: "bags", RollID: &zero}
	var candidate protocol.Candidate
	if req.Candidate != nil && req.Candidate.ItemID > 0 {
		if catalog == nil {
			return nil, problem("worker_unavailable", "Item catalog is unavailable; start the service with a built engine to pick a dropped item.")
		}
		row, exists := catalog.items[req.Candidate.ItemID]
		if !exists || !row.HasScaling {
			return nil, problem("unsupported_candidate", fmt.Sprintf("Unknown item ID %d.", req.Candidate.ItemID))
		}
		equipLoc := equipLocationForCatalogItem(row)
		if equipLoc == "" || !importLocations[equipLoc] {
			return nil, problem("unsupported_candidate", fmt.Sprintf("%s cannot be compared in Loot Roll Compare; use Gear Optimizer to test this slot.", row.Name))
		}
		suffix := req.Candidate.RandomSuffixID
		if failure := checkSuffix(row, suffix, "candidate.item"); failure != nil {
			return nil, failure
		}
		z, sVal := 0, suffix
		trigger = protocol.Trigger{Type: "sim", RollID: &zero}
		candidate = protocol.Candidate{
			Item: protocol.Item{
				ID:             row.ID,
				Link:           fmt.Sprintf("item:%d:0:0:0:0:0:%d:0:60", row.ID, suffix),
				EnchantID:      &z,
				RandomSuffixID: &sVal,
			},
			EquipLocation: equipLoc,
		}
	}

	export := &protocol.Request{
		ProtocolVersion: protocol.Version,
		SessionID:       "needsim-builder",
		AddonVersion:    "builder-v1",
		Client: protocol.Client{
			Product:   "wow_forever",
			Version:   "1.60.1",
			Build:     69893,
			Interface: 16001,
		},
		CapturedAt: "2026-01-01T00:00:00Z",
		Trigger:    trigger,
		Snapshot: protocol.Snapshot{
			Complete:            true,
			MissingFields:       []string{},
			UnsupportedFeatures: []string{},
		},
		Character: char,
		Candidate: candidate,
	}

	// Deterministic RequestID from the character + candidate so identical builds share one
	// import identity while any change produces a fresh RequestID without import_conflict.
	idSeed, _ := json.Marshal(struct {
		Character protocol.Character
		Candidate protocol.Candidate
		Trigger   protocol.Trigger
		Rotation  string
	}{char, candidate, trigger, spec.Name})
	sum := sha256.Sum256(idSeed)
	export.RequestID = fmt.Sprintf("builder-%s-%s-%s", strings.ToLower(spec.Class), spec.Name, hex.EncodeToString(sum[:6]))

	if valErr := export.Validate(); valErr != nil {
		return nil, valErr
	}

	// Choose the best default preset: reference consumables if Engineering isn't required or is selected, else unbuffed.
	needsEng := consumablesNeedEngineering(spec, player)
	hasEng := profNames["Engineering"]
	presetName := ""
	for _, p := range spec.Presets {
		if p.Consumables && (!needsEng || hasEng) {
			presetName = p.Name
			break
		}
	}
	if presetName == "" {
		for _, p := range spec.Presets {
			if !p.Consumables {
				presetName = p.Name
				break
			}
		}
	}
	if presetName == "" && len(spec.Presets) > 0 {
		presetName = spec.Presets[0].Name
	}

	return &CharacterBuildResponse{
		Export:   export,
		Rotation: spec.Name,
		Preset:   presetName,
		Warnings: warnings,
	}, nil
}

func expandTalentStringToProtocol(canonical string, mapping *talents.Mapping) []protocol.Talent {
	parts := strings.Split(canonical, "-")
	out := make([]protocol.Talent, 0, 24)
	for t := 0; t < len(parts) && t < len(mapping.Trees); t++ {
		tree := mapping.Trees[t]
		part := parts[t]
		for i := 0; i < len(part) && i < len(tree); i++ {
			rank := int(part[i] - '0')
			if rank <= 0 {
				continue
			}
			node := tree[i]
			defID := node.DefinitionID
			out = append(out, protocol.Talent{
				Kind:         "class",
				DefinitionID: &defID,
				TreeID:       1001 + t,
				NodeID:       200000 + node.DefinitionID,
				SpellID:      node.SpellID,
				Rank:         rank,
			})
		}
	}
	return out
}

func equipLocationForCatalogItem(item catalogItem) string {
	switch item.Type {
	case "ItemTypeChest":
		return "INVTYPE_CHEST"
	case "ItemTypeFinger":
		return "INVTYPE_FINGER"
	case "ItemTypeTrinket":
		return "INVTYPE_TRINKET"
	case "ItemTypeWeapon":
		if item.WeaponType == "WeaponTypeShield" {
			return "INVTYPE_SHIELD"
		}
		if item.WeaponType == "WeaponTypeOffHand" {
			return "INVTYPE_HOLDABLE"
		}
		switch item.HandType {
		case "HandTypeTwoHand":
			return "INVTYPE_2HWEAPON"
		case "HandTypeMainHand":
			return "INVTYPE_WEAPONMAINHAND"
		case "HandTypeOffHand":
			return "INVTYPE_WEAPONOFFHAND"
		default:
			return "INVTYPE_WEAPON"
		}
	case "ItemTypeRanged":
		if isRelic(item.RangedType) {
			return "INVTYPE_RELIC"
		}
		if item.RangedType == "RangedWeaponTypeThrown" {
			return "INVTYPE_THROWN"
		}
		if item.RangedType == "RangedWeaponTypeWand" || item.RangedType == "RangedWeaponTypeGun" || item.RangedType == "RangedWeaponTypeCrossbow" {
			return "INVTYPE_RANGEDRIGHT"
		}
		return "INVTYPE_RANGED"
	}
	return ""
}
