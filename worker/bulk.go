package worker

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"needsim/protocol"
	"needsim/worker/classes"
	"needsim/worker/schema"
)

const (
	DefaultBulkTopResults = 10
	MaxBulkTopResults     = 25
	maxBulkItems          = 200
	maxBulkRequestBytes   = 512 * 1024
	maxBulkResultBytes    = 32 * 1024 * 1024
)

// BulkItemChoice is one candidate item the user added to the Gear Optimizer pool.
type BulkItemChoice struct {
	ItemID         int `json:"item_id"`
	EnchantID      int `json:"enchant_id,omitempty"`
	RandomSuffixID int `json:"random_suffix_id,omitempty"`
}

// BulkFreeze optionally locks one of the paired slots to its currently equipped item.
type BulkFreeze struct {
	FingerSlot  string `json:"finger_slot,omitempty"`  // "", "finger1", "finger2"
	TrinketSlot string `json:"trinket_slot,omitempty"` // "", "trinket1", "trinket2"
	WeaponSlot  string `json:"weapon_slot,omitempty"`  // "", "main_hand", "off_hand"
}

// BulkRequest is the input to EstimateBulk and RunBulk.
type BulkRequest struct {
	Export                   *protocol.Request `json:"export"`
	Settings                 ExportSettings    `json:"settings"`
	Items                    []BulkItemChoice  `json:"items"`
	ExcludedEquippedSlots    []string          `json:"excluded_equipped_slots,omitempty"`
	EquippedEnchantOverrides map[string]int    `json:"equipped_enchant_overrides,omitempty"`
	Freeze                   BulkFreeze        `json:"freeze,omitempty"`
	TopResults               int               `json:"top_results,omitempty"`
	RequireMeleeHitCap       bool              `json:"require_melee_hit_cap,omitempty"`
	RequireSpellHitCap       bool              `json:"require_spell_hit_cap,omitempty"`
}

// BulkHitStats records one loadout's effective melee and spell hit percentages
// alongside the encounter target's hit caps computed by the engine.
type BulkHitStats struct {
	MeleeHitPct float64 `json:"melee_hit_pct"`
	MeleeCapPct float64 `json:"melee_cap_pct"`
	SpellHitPct float64 `json:"spell_hit_pct"`
	SpellCapPct float64 `json:"spell_cap_pct"`
}

// BulkHitCapSummary summarizes hit cap thresholds and best available hit across
// an optimizer pool when melee and/or spell hit cap filtering is enabled.
type BulkHitCapSummary struct {
	RequireMelee        bool    `json:"require_melee,omitempty"`
	RequireSpell        bool    `json:"require_spell,omitempty"`
	MeleeCapMinPct      float64 `json:"melee_cap_min_pct"`
	MeleeCapMaxPct      float64 `json:"melee_cap_max_pct"`
	SpellCapPct         float64 `json:"spell_cap_pct"`
	BaselineMeleeHitPct float64 `json:"baseline_melee_hit_pct"`
	BaselineMeleeCapPct float64 `json:"baseline_melee_cap_pct"`
	BaselineSpellHitPct float64 `json:"baseline_spell_hit_pct"`
	BaselineSpellCapPct float64 `json:"baseline_spell_cap_pct"`
	BestMeleeHitPct     float64 `json:"best_melee_hit_pct"`
	BestSpellHitPct     float64 `json:"best_spell_hit_pct"`
}

// BulkProgress reports live multi-stage progress from needsim-bulk.
type BulkProgress struct {
	Stage               string             `json:"stage"`
	StageIndex          int                `json:"stage_index,omitempty"`
	TotalStages         int                `json:"total_stages,omitempty"`
	PlannedStages       []string           `json:"planned_stages,omitempty"`
	StageIterations     int                `json:"stage_iterations,omitempty"`
	CompletedStages     []BulkStageSummary `json:"completed_stages,omitempty"`
	CompletedSims       int                `json:"completed_sims"`
	TotalSims           int                `json:"total_sims"`
	CompletedIterations int                `json:"completed_iterations"`
	TotalIterations     int                `json:"total_iterations"`
	DPS                 float64            `json:"dps,omitempty"`
	ElapsedMS           int64              `json:"elapsed_ms"`
}

// BulkEstimate is the pre-flight combination count returned before running a bulk job.
type BulkEstimate struct {
	Combinations           int                `json:"combinations"`
	UnfilteredCombinations int                `json:"unfiltered_combinations,omitempty"`
	RawCombinations        int                `json:"raw_combinations"`
	MaxCombinations        int                `json:"max_combinations"`
	WarnCombinations       int                `json:"warn_combinations"`
	OverLimit              bool               `json:"over_limit"`
	HitCap                 *BulkHitCapSummary `json:"hit_cap,omitempty"`
	Warnings               []string           `json:"warnings,omitempty"`
	Stages                 []BulkStagePlan    `json:"stages,omitempty"`
}

// BulkSlotItem describes one resolved equipment slot in a baseline or ranked loadout.
type BulkSlotItem struct {
	Slot             string `json:"slot"`
	ItemID           int    `json:"item_id"`
	Name             string `json:"name"`
	Quality          string `json:"quality,omitempty"`
	EnchantID        int    `json:"enchant_id,omitempty"`
	EnchantName      string `json:"enchant_name,omitempty"`
	RandomSuffixID   int    `json:"random_suffix_id,omitempty"`
	RandomSuffixName string `json:"random_suffix_name,omitempty"`
}

// BulkSlotChange is one slot that differs between a ranked loadout and the baseline gear.
type BulkSlotChange struct {
	Slot string        `json:"slot"`
	Old  *BulkSlotItem `json:"old,omitempty"`
	New  *BulkSlotItem `json:"new,omitempty"`
}

// BulkStageSummary records one refinement stage completed by upstream sim/core/bulk.
type BulkStageSummary struct {
	Stage            string  `json:"stage"`
	InputGearSets    int     `json:"input_gear_sets"`
	Survivors        int     `json:"survivors"`
	Iterations       int     `json:"iterations"`
	DurationSeconds  float64 `json:"duration_seconds"`
	TargetErrorPct   float64 `json:"target_error_pct"`
	ObservedErrorPct float64 `json:"observed_error_pct"`
}

// BulkRankedLoadout is one top-ranked gear combination returned by RunBulk.
type BulkRankedLoadout struct {
	Rank              int              `json:"rank"`
	DPS               float64          `json:"dps"`
	DPSStdev          float64          `json:"dps_stdev"`
	Difference        DPSDifference    `json:"difference"`
	HitStats          *BulkHitStats    `json:"hit_stats,omitempty"`
	PairedErrorToNext float64          `json:"paired_error_to_next,omitempty"`
	TiedWithBest      bool             `json:"tied_with_best,omitempty"`
	IsBaseline        bool             `json:"is_baseline,omitempty"`
	Changes           []BulkSlotChange `json:"changes"`
	Gear              []BulkSlotItem   `json:"gear"`
	EffectNotes       []EffectNote     `json:"effect_notes"`
}

// BulkResult is the final stored result of a completed Gear Optimizer run.
type BulkResult struct {
	Status                 string              `json:"status"`
	BulkID                 string              `json:"bulk_id"`
	RequestID              string              `json:"request_id"`
	EngineRevision         string              `json:"engine_revision"`
	EngineSHA256           string              `json:"engine_sha256"`
	Rotation               string              `json:"rotation"`
	Preset                 string              `json:"preset"`
	Tank                   bool                `json:"tank,omitempty"`
	Assumptions            []string            `json:"assumptions,omitempty"`
	Combinations           int                 `json:"combinations"`
	UnfilteredCombinations int                 `json:"unfiltered_combinations,omitempty"`
	HitCap                 *BulkHitCapSummary  `json:"hit_cap,omitempty"`
	BaselineDPS            float64             `json:"baseline_dps"`
	BaselineStdev          float64             `json:"baseline_stdev"`
	BaselineHitStats       *BulkHitStats       `json:"baseline_hit_stats,omitempty"`
	BaselineGear           []BulkSlotItem      `json:"baseline_gear"`
	TopResults             []BulkRankedLoadout `json:"top_results"`
	Stages                 []BulkStageSummary  `json:"stages,omitempty"`
	ElapsedMS              int64               `json:"elapsed_ms"`
	Artifacts              ComparisonArtifacts `json:"artifacts"`
}

// ReadBulkRequest strictly decodes one JSON BulkRequest body.
func ReadBulkRequest(reader io.Reader) (*BulkRequest, *protocol.Error) {
	data, err := io.ReadAll(io.LimitReader(reader, maxBulkRequestBytes+1))
	if err != nil {
		return nil, problem("invalid_json", "Could not read bulk request: "+err.Error())
	}
	if len(data) > maxBulkRequestBytes {
		return nil, problem("request_too_large", fmt.Sprintf("Bulk request exceeds %d KiB.", maxBulkRequestBytes/1024))
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var req BulkRequest
	if err := decoder.Decode(&req); err != nil {
		return nil, problem("invalid_json", "Invalid bulk request JSON: "+shortMessage(err.Error()))
	}
	if decoder.More() {
		return nil, problem("invalid_json", "Unexpected trailing JSON data.")
	}
	return &req, nil
}

type preparedBulk struct {
	request          *BulkRequest
	spec             specDefinition
	class            classes.Class
	caps             *classes.Capabilities
	catalog          *itemCatalog
	baselineGear     []map[string]any
	excludedSlots    []int
	equippedEnchants map[int]int
	assumptions      []string
	countNative      []byte
	runNative        []byte
	topResults       int
	highIterations   int
}

func parseExcludedEquippedSlots(slots []string, freeze BulkFreeze) ([]int, map[int]bool, *protocol.Error) {
	if len(slots) == 0 {
		return nil, nil, nil
	}
	slotIndex := make(map[string]int, len(exportSlots))
	for i, s := range exportSlots {
		slotIndex[string(s)] = i
	}
	excludedSet := make(map[int]bool, len(slots))
	for _, raw := range slots {
		idx, ok := slotIndex[raw]
		if !ok {
			return nil, nil, problem("invalid_bulk_request", fmt.Sprintf("Unknown equipped slot %q in excluded_equipped_slots.", raw))
		}
		if (freeze.FingerSlot != "" && raw == freeze.FingerSlot) ||
			(freeze.TrinketSlot != "" && raw == freeze.TrinketSlot) ||
			(freeze.WeaponSlot != "" && raw == freeze.WeaponSlot) {
			return nil, nil, problem("invalid_bulk_request", fmt.Sprintf("Cannot both freeze and exclude equipped slot %s.", raw))
		}
		excludedSet[idx] = true
	}
	ordered := make([]int, 0, len(excludedSet))
	for i := range exportSlots {
		if excludedSet[i] {
			ordered = append(ordered, i)
		}
	}
	return ordered, excludedSet, nil
}

func parseEquippedEnchantOverrides(
	overrides map[string]int,
	baselineGear []map[string]any,
	excludedSet map[int]bool,
	catalog *itemCatalog,
	classID int,
) (map[int]int, *protocol.Error) {
	if len(overrides) == 0 {
		return nil, nil
	}
	slotIndex := make(map[string]int, len(exportSlots))
	for i, s := range exportSlots {
		slotIndex[string(s)] = i
	}
	parsed := make(map[int]int, len(overrides))
	for rawSlot, enchantID := range overrides {
		idx, ok := slotIndex[rawSlot]
		if !ok {
			return nil, problem("invalid_bulk_request", fmt.Sprintf("Unknown equipped slot %q in equipped_enchant_overrides.", rawSlot))
		}
		if enchantID < 0 || int64(enchantID) > math.MaxInt32 {
			return nil, problem("invalid_bulk_request", fmt.Sprintf("Enchant ID for equipped slot %s must be a non-negative 32-bit integer.", rawSlot))
		}
		if excludedSet[idx] {
			continue
		}
		if idx >= len(baselineGear) {
			return nil, problem("invalid_bulk_request", fmt.Sprintf("Equipped slot %s is empty and cannot have an enchant override.", rawSlot))
		}
		itemID := jsonInt(baselineGear[idx], "id")
		if itemID <= 0 {
			return nil, problem("invalid_bulk_request", fmt.Sprintf("Equipped slot %s is empty and cannot have an enchant override.", rawSlot))
		}
		currentEnchant := jsonInt(baselineGear[idx], "enchant")
		if enchantID == currentEnchant {
			continue
		}
		if enchantID != 0 {
			row, exists := catalog.items[itemID]
			if !exists {
				return nil, problem("invalid_candidate", fmt.Sprintf("The simulator does not know equipped item %d in slot %s.", itemID, rawSlot))
			}
			allowed := false
			for _, enchant := range catalog.enchants[enchantID] {
				if enchant.Types[row.Type] && enchant.fits(row) {
					if !enchant.supportedFor(classID) {
						return nil, problem("invalid_candidate", fmt.Sprintf("Enchant %d on %s is not supported for this class.", enchantID, row.Name))
					}
					allowed = true
					break
				}
			}
			if !allowed {
				return nil, problem("invalid_candidate", fmt.Sprintf("Enchant %d is unknown or does not fit %s.", enchantID, row.Name))
			}
		}
		parsed[idx] = enchantID
	}
	if len(parsed) == 0 {
		return nil, nil
	}
	return parsed, nil
}

func cloneBaseInputForCandidates(baseInput map[string]any, excludedSet map[int]bool, equippedEnchants map[int]int) map[string]any {
	if len(excludedSet) == 0 && len(equippedEnchants) == 0 {
		return baseInput
	}
	copyMap := func(src map[string]any) map[string]any {
		dst := make(map[string]any, len(src))
		for k, v := range src {
			dst[k] = v
		}
		return dst
	}
	out := copyMap(baseInput)
	raid := copyMap(out["raid"].(map[string]any))
	parties := append([]any(nil), raid["parties"].([]any)...)
	party := copyMap(parties[0].(map[string]any))
	players := append([]any(nil), party["players"].([]any)...)
	player := copyMap(players[0].(map[string]any))
	equip := copyMap(player["equipment"].(map[string]any))
	items := append([]any(nil), equip["items"].([]any)...)
	for idx, enchantID := range equippedEnchants {
		if idx >= 0 && idx < len(items) {
			if slotMap, ok := items[idx].(map[string]any); ok {
				copied := copyMap(slotMap)
				if enchantID == 0 {
					delete(copied, "enchant")
				} else {
					copied["enchant"] = enchantID
				}
				items[idx] = copied
			}
		}
	}
	for idx := range excludedSet {
		if idx >= 0 && idx < len(items) {
			items[idx] = map[string]any{}
		}
	}
	equip["items"] = items
	player["equipment"] = equip
	players[0] = player
	party["players"] = players
	parties[0] = party
	raid["parties"] = parties
	out["raid"] = raid
	return out
}

type bulkWeaponEntry struct {
	row           catalogItem
	randomSuffix  int
	fromEquipped  bool
	equippedSlot  string // "main_hand" or "off_hand" when fromEquipped
}

func hasValidDualWieldWeaponCombo(pool []bulkWeaponEntry, freezeWeapon string, mhEquipped, ohEquipped *bulkWeaponEntry) bool {
	matchesFrozen := func(entry bulkWeaponEntry, frozen *bulkWeaponEntry) bool {
		return frozen != nil && entry.row.ID == frozen.row.ID && entry.randomSuffix == frozen.randomSuffix
	}
	// Check 2H weapons first.
	if freezeWeapon != "off_hand" {
		for _, w := range pool {
			if w.row.HandType != "HandTypeTwoHand" {
				continue
			}
			if freezeWeapon == "main_hand" && !matchesFrozen(w, mhEquipped) {
				continue
			}
			return true
		}
	}
	// Check 1H/MH/OH pairs.
	for i := range pool {
		mh := pool[i]
		if mh.row.HandType == "HandTypeTwoHand" || mh.row.HandType == "HandTypeOffHand" {
			continue
		}
		if freezeWeapon == "main_hand" && !matchesFrozen(mh, mhEquipped) {
			continue
		}
		for j := range pool {
			if i == j {
				continue
			}
			oh := pool[j]
			if oh.row.HandType == "HandTypeTwoHand" || oh.row.HandType == "HandTypeMainHand" {
				continue
			}
			if freezeWeapon == "off_hand" && !matchesFrozen(oh, ohEquipped) {
				continue
			}
			if mh.row.ID == oh.row.ID && (mh.row.Unique || mh.row.LimitCategory != 0) {
				continue
			}
			if mh.row.LimitCategory != 0 && mh.row.LimitCategory == oh.row.LimitCategory {
				continue
			}
			return true
		}
	}
	return false
}

func freezeSlotCode(kind, value string) (int, *protocol.Error) {
	switch kind {
	case "finger":
		switch value {
		case "":
			return 0, nil
		case "finger1":
			return 10, nil
		case "finger2":
			return 11, nil
		default:
			return 0, problem("invalid_bulk_request", "freeze.finger_slot must be finger1 or finger2.")
		}
	case "trinket":
		switch value {
		case "":
			return 0, nil
		case "trinket1":
			return 12, nil
		case "trinket2":
			return 13, nil
		default:
			return 0, problem("invalid_bulk_request", "freeze.trinket_slot must be trinket1 or trinket2.")
		}
	case "weapon":
		switch value {
		case "":
			return 0, nil
		case "main_hand":
			return 14, nil
		case "off_hand":
			return 15, nil
		default:
			return 0, problem("invalid_bulk_request", "freeze.weapon_slot must be main_hand or off_hand.")
		}
	}
	return 0, nil
}

// PrepareBulk validates a BulkRequest and builds the normalized native protobuf
// payloads for both `needsim-bulk count` and `needsim-bulk run`.
func (r *Runner) prepareBulk(req *BulkRequest) (*preparedBulk, *protocol.Error) {
	if r.manifest.BulkBinaryPath == "" {
		return nil, problem("worker_unavailable", "Bulk simulator binary is missing. Run `needsim engine build` and restart the service.")
	}
	if req == nil || req.Export == nil {
		return nil, problem("invalid_bulk_request", "An addon export is required.")
	}
	excludedSlots, excludedSet, exclErr := parseExcludedEquippedSlots(req.ExcludedEquippedSlots, req.Freeze)
	if exclErr != nil {
		return nil, exclErr
	}
	if len(req.Items) == 0 && len(excludedSlots) == 0 && len(req.EquippedEnchantOverrides) == 0 {
		return nil, problem("invalid_bulk_request", "Select at least one additional item, change an equipped item's enchant, or uncheck an equipped item to compare against your equipped gear.")
	}
	if len(req.Items) > maxBulkItems {
		return nil, problem("invalid_bulk_request", fmt.Sprintf("At most %d additional items can be selected at once.", maxBulkItems))
	}
	topResults := req.TopResults
	if topResults == 0 {
		topResults = DefaultBulkTopResults
	}
	if topResults < 1 || topResults > MaxBulkTopResults {
		return nil, problem("invalid_bulk_request", fmt.Sprintf("top_results must be between 1 and %d.", MaxBulkTopResults))
	}

	settings := req.Settings
	if settings.Options != nil {
		normalized, failure := settings.Options.Normalize(r.manifest.Revision)
		if failure != nil {
			return nil, failure
		}
		settings.Options = normalized
	}

	job, err := r.ConvertExport(req.Export, settings)
	if err != nil {
		return nil, err
	}
	spec, specErr := resolveSpec(req.Export.Character.Class, settings.Rotation)
	if specErr != nil {
		return nil, specErr
	}
	caps, capErr := classes.Load()
	if capErr != nil {
		return nil, problem("worker_unavailable", "Class equip rules are unavailable.")
	}
	class, ok := caps.ByEngineName(spec.EngineClass)
	if !ok {
		return nil, problem("worker_unavailable", "Class equip rules are unavailable.")
	}
	catalog, err := r.loadCatalog()
	if err != nil {
		return nil, err
	}

	// Decode converted baseline native RaidSimRequest so we can adjust simOptions for bulk.
	decoder := json.NewDecoder(bytes.NewReader(job.Input))
	decoder.UseNumber()
	var baseInput map[string]any
	if decodeErr := decoder.Decode(&baseInput); decodeErr != nil {
		return nil, problem("worker_unavailable", "Converted baseline job could not be decoded.")
	}
	highIterations := bulkHighIterations(settings)
	if simOpts, ok := baseInput["simOptions"].(map[string]any); ok {
		// sim/core/bulk caps stage concurrency at 3 when isTest is true; leave isTest false
		// for bulk runs while keeping an explicit deterministic randomSeed and the resolved
		// high-precision iteration target.
		simOpts["isTest"] = false
		simOpts["saveAllValues"] = false
		simOpts["iterations"] = highIterations
	}

	// Extract baseline 17-slot equipment slice for post-run diffing & auditing.
	player := baseInput["raid"].(map[string]any)["parties"].([]any)[0].(map[string]any)["players"].([]any)[0].(map[string]any)
	rawEquip := player["equipment"].(map[string]any)["items"].([]any)
	baselineGear := make([]map[string]any, len(rawEquip))
	for i, v := range rawEquip {
		baselineGear[i] = v.(map[string]any)
	}
	activeExcluded := 0
	for _, idx := range excludedSlots {
		if idx < len(baselineGear) && jsonInt(baselineGear[idx], "id") > 0 {
			activeExcluded++
		}
	}
	equippedEnchants, enchErr := parseEquippedEnchantOverrides(req.EquippedEnchantOverrides, baselineGear, excludedSet, catalog, class.ID)
	if enchErr != nil {
		return nil, enchErr
	}
	if len(req.Items) == 0 && activeExcluded == 0 && len(equippedEnchants) == 0 {
		return nil, problem("invalid_bulk_request", "Select at least one additional item, change an equipped item's enchant, or uncheck an equipped item to compare against your equipped gear.")
	}

	// Build set of character's professions (rank 300).
	charProfs := map[string]bool{}
	for _, p := range req.Export.Character.Professions {
		if p.Rank == 300 {
			if name := professions[p.ID]; name != "" {
				charProfs[name] = true
			}
		}
	}
	canDualWield := caps.SpecCanDualWield(spec.EngineSpec)

	bulkItems := make([]map[string]any, 0, len(req.Items))
	var addedWeapons []bulkWeaponEntry
	for idx, choice := range req.Items {
		path := fmt.Sprintf("items[%d]", idx)
		if choice.ItemID <= 0 || int64(choice.ItemID) > math.MaxInt32 {
			return nil, exportProblem(path, "Item ID must be a positive 32-bit integer.")
		}
		row, exists := catalog.items[choice.ItemID]
		if !exists {
			return nil, problem("invalid_candidate", fmt.Sprintf("The simulator does not know item %d.", choice.ItemID))
		}
		if !row.HasScaling || !allowsClass(row.Classes, class.ID) {
			return nil, problem("invalid_candidate", fmt.Sprintf("%s is not usable by this class or lacks level-60 scaling.", row.Name))
		}
		if row.Type == "ItemTypeWeapon" {
			twoHanded := row.HandType == "HandTypeTwoHand"
			if !class.CanWieldWeapon(row.WeaponType, twoHanded) {
				return nil, problem("invalid_candidate", fmt.Sprintf("This class cannot wield %s.", row.Name))
			}
			if row.HandType == "HandTypeOffHand" || row.HandType == "HandTypeOneHand" || row.HandType == "HandTypeMainHand" || twoHanded || row.HandType == "HandTypeUnknown" {
				if skill := caps.WeaponSkill(row.WeaponType, twoHanded); skill == "" && !wornNotWielded(row.WeaponType) {
					return nil, problem("unsupported_candidate", fmt.Sprintf("%s has an unsupported weapon type.", row.Name))
				}
			}
			if !canDualWield && row.HandType == "HandTypeOffHand" && !wornNotWielded(row.WeaponType) {
				return nil, problem("candidate_not_equippable", fmt.Sprintf("This specialization cannot dual wield %s in the off hand.", row.Name))
			}
			addedWeapons = append(addedWeapons, bulkWeaponEntry{row: row, randomSuffix: choice.RandomSuffixID})
		} else if row.Type == "ItemTypeRanged" {
			if !class.CanUseRanged(row.RangedType) {
				return nil, problem("invalid_candidate", fmt.Sprintf("This class cannot use %s.", row.Name))
			}
			skill := caps.RangedSkill(row.RangedType)
			if skill == "" && !isRelic(row.RangedType) {
				return nil, problem("unsupported_candidate", fmt.Sprintf("%s has an unsupported ranged weapon type.", row.Name))
			}
		} else {
			if itemTypeToSlot(row) == "" {
				return nil, problem("unsupported_candidate", fmt.Sprintf("%s cannot be placed in an equipment slot.", row.Name))
			}
			if !class.CanWearArmor(row.ArmorType) {
				return nil, problem("invalid_candidate", fmt.Sprintf("This class cannot wear %s (%s).", row.Name, strings.TrimPrefix(row.ArmorType, "ArmorType")))
			}
		}
		if (row.Faction == 1 && req.Export.Character.Faction != "alliance") || (row.Faction == 2 && req.Export.Character.Faction != "horde") {
			return nil, problem("candidate_not_equippable", fmt.Sprintf("%s does not match the character's faction.", row.Name))
		}
		if row.RequiredProfession != "" && row.RequiredProfession != "ProfessionUnknown" && !charProfs[row.RequiredProfession] {
			return nil, problem("candidate_not_equippable", fmt.Sprintf("%s requires %s 300.", row.Name, row.RequiredProfession))
		}
		if failure := checkSuffix(row, choice.RandomSuffixID, path); failure != nil {
			failure.Code = "unsupported_candidate"
			return nil, failure
		}
		if choice.EnchantID != 0 {
			allowed := false
			for _, enchant := range catalog.enchants[choice.EnchantID] {
				if enchant.Types[row.Type] && enchant.fits(row) {
					if !enchant.supportedFor(class.ID) {
						return nil, problem("invalid_candidate", fmt.Sprintf("Enchant %d on %s is not supported for this class.", choice.EnchantID, row.Name))
					}
					allowed = true
					break
				}
			}
			if !allowed {
				return nil, problem("invalid_candidate", fmt.Sprintf("Enchant %d is unknown or does not fit %s.", choice.EnchantID, row.Name))
			}
		}
		specMap := map[string]any{"id": choice.ItemID}
		if choice.EnchantID != 0 {
			specMap["enchant"] = choice.EnchantID
		}
		if choice.RandomSuffixID != 0 {
			specMap["randomSuffix"] = choice.RandomSuffixID
		}
		bulkItems = append(bulkItems, specMap)
	}

	if canDualWield && len(addedWeapons) > 0 {
		var pool []bulkWeaponEntry
		var mhEquipped, ohEquipped *bulkWeaponEntry
		if !excludedSet[14] && len(baselineGear) > 14 {
			if id := jsonInt(baselineGear[14], "id"); id > 0 {
				if row, ok := catalog.items[id]; ok {
					entry := bulkWeaponEntry{row: row, randomSuffix: jsonInt(baselineGear[14], "randomSuffix"), fromEquipped: true, equippedSlot: "main_hand"}
					mhEquipped = &entry
					pool = append(pool, entry)
				}
			}
		}
		if !excludedSet[15] && len(baselineGear) > 15 {
			if id := jsonInt(baselineGear[15], "id"); id > 0 {
				if row, ok := catalog.items[id]; ok {
					entry := bulkWeaponEntry{row: row, randomSuffix: jsonInt(baselineGear[15], "randomSuffix"), fromEquipped: true, equippedSlot: "off_hand"}
					ohEquipped = &entry
					pool = append(pool, entry)
				}
			}
		}
		pool = append(pool, addedWeapons...)
		if !hasValidDualWieldWeaponCombo(pool, req.Freeze.WeaponSlot, mhEquipped, ohEquipped) {
			return nil, problem("invalid_bulk_request", "Selected weapons cannot form a valid weapon combination. Keep an equipped weapon checked, add a second one-hand/off-hand weapon, or add a two-hand weapon.")
		}
	}

	freezeRing, err := freezeSlotCode("finger", req.Freeze.FingerSlot)
	if err != nil {
		return nil, err
	}
	freezeTrinket, err := freezeSlotCode("trinket", req.Freeze.TrinketSlot)
	if err != nil {
		return nil, err
	}
	freezeWeapon, err := freezeSlotCode("weapon", req.Freeze.WeaponSlot)
	if err != nil {
		return nil, err
	}
	bulkSettings := map[string]any{"items": bulkItems}
	if freezeRing != 0 {
		bulkSettings["freezeRingSlot"] = freezeRing
	}
	if freezeTrinket != 0 {
		bulkSettings["freezeTrinketSlot"] = freezeTrinket
	}
	if freezeWeapon != 0 {
		bulkSettings["freezeWeaponSlot"] = freezeWeapon
	}

	countBaseInput := baseInput
	if !req.RequireMeleeHitCap && !req.RequireSpellHitCap {
		countBaseInput = cloneBaseInputForCandidates(baseInput, excludedSet, equippedEnchants)
	}
	countRaw, marshalErr := json.Marshal(map[string]any{
		"baseRequest":  countBaseInput,
		"bulkSettings": bulkSettings,
	})
	if marshalErr != nil {
		return nil, problem("worker_unavailable", "Could not encode bulk count request: "+marshalErr.Error())
	}
	countNative, normErr := schema.NormalizeMessage(countRaw, r.manifest.Revision, "BulkCombinationCountRequest")
	if normErr != nil {
		return nil, problem("invalid_bulk_request", "Invalid bulk count request: "+shortMessage(normErr.Error()))
	}

	runRaw, marshalErr := json.Marshal(map[string]any{
		"requestId":    req.Export.RequestID,
		"baseRequest":  baseInput,
		"topResults":   topResults,
		"bulkSettings": bulkSettings,
	})
	if marshalErr != nil {
		return nil, problem("worker_unavailable", "Could not encode bulk simulation request: "+marshalErr.Error())
	}
	runNative, normErr := schema.NormalizeMessage(runRaw, r.manifest.Revision, "BulkSimRequest")
	if normErr != nil {
		return nil, problem("invalid_bulk_request", "Invalid bulk simulation request: "+shortMessage(normErr.Error()))
	}

	var assumptions []string
	if spec.Tank {
		assumptions = append(assumptions, "Gear Optimizer ranks loadouts by DPS only. Threat (TPS) and damage taken (DTPS) are not optimized.")
	}
	if spec.Assumptions != nil {
		assumptions = append(assumptions, spec.Assumptions(req.Export.Character, settings.Options, catalog)...)
	}
	if settings.Options != nil {
		if note := settings.Options.Encounter.note(); note != "" {
			assumptions = append(assumptions, note)
		}
		if chosen := settings.Options.Consumables; chosen != nil {
			assumptions = append(assumptions, consumablesNote(chosen))
		}
		if note := customTalentsNote(settings.Options.Talents); note != "" {
			assumptions = append(assumptions, note)
		}
	}
	if note := legacyTalentsNote(req.Export.Character.Talents); note != "" {
		assumptions = append(assumptions, note)
	}
	if note := upstreamStatusNote(spec); note != "" {
		assumptions = append(assumptions, note)
	}

	return &preparedBulk{
		request:          req,
		spec:             spec,
		class:            class,
		caps:             caps,
		catalog:          catalog,
		baselineGear:     baselineGear,
		excludedSlots:    excludedSlots,
		equippedEnchants: equippedEnchants,
		assumptions:      assumptions,
		countNative:      countNative,
		runNative:        runNative,
		topResults:       topResults,
		highIterations:   highIterations,
	}, nil
}

// EstimateBulk computes the exact number of valid gear combinations without reserving
// the main simulation worker gate.
func (r *Runner) EstimateBulk(ctx context.Context, req *BulkRequest) (*BulkEstimate, *protocol.Error) {
	prepared, err := r.prepareBulk(req)
	if err != nil {
		return nil, err
	}
	return r.countPreparedBulk(ctx, prepared)
}

func (r *Runner) countPreparedBulk(ctx context.Context, prepared *preparedBulk) (*BulkEstimate, *protocol.Error) {
	requireMelee := prepared.request.RequireMeleeHitCap
	requireSpell := prepared.request.RequireSpellHitCap
	timeout := 10 * time.Second
	if requireMelee || requireSpell {
		timeout = 30 * time.Second
	}
	countCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	tmpFile, err := os.CreateTemp("", "needsim-bulk-count-*.json")
	if err != nil {
		return nil, problem("worker_io_error", err.Error())
	}
	tmpPath := tmpFile.Name()
	defer os.Remove(tmpPath)
	if _, err := tmpFile.Write(prepared.countNative); err != nil {
		tmpFile.Close()
		return nil, problem("worker_io_error", err.Error())
	}
	if err := tmpFile.Close(); err != nil {
		return nil, problem("worker_io_error", err.Error())
	}
	cmdArgs := []string{"count", "--infile", tmpPath}
	if requireMelee || requireSpell {
		if len(prepared.excludedSlots) > 0 {
			cmdArgs = append(cmdArgs, "--exclude-equipped-slots", joinSlotIndices(prepared.excludedSlots))
		}
		if len(prepared.equippedEnchants) > 0 {
			cmdArgs = append(cmdArgs, "--equipped-enchant-overrides", joinSlotEnchants(prepared.equippedEnchants))
		}
		if requireMelee {
			cmdArgs = append(cmdArgs, "--require-melee-hit-cap")
		}
		if requireSpell {
			cmdArgs = append(cmdArgs, "--require-spell-hit-cap")
		}
	}
	cmd := exec.CommandContext(countCtx, r.manifest.BulkBinaryPath, cmdArgs...)
	if requireMelee || requireSpell {
		cmd.Env = environmentWithThreads(r.bulkThreads)
	} else {
		cmd.Env = environmentWithThreads(r.threads)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		if countCtx.Err() != nil {
			return nil, contextError(countCtx.Err())
		}
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return nil, problem("engine_process_failed", "Could not count gear combinations: "+shortMessage(msg))
	}
	var raw struct {
		Combinations           int                    `json:"combinations"`
		UnfilteredCombinations int                    `json:"unfilteredCombinations"`
		RawCombinations        int                    `json:"rawCombinations"`
		HitCap                 *nativeHitCapSummary   `json:"hitCap"`
		Error                  *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &raw); err != nil {
		return nil, problem("engine_result_invalid", "Bulk counter returned invalid JSON: "+shortMessage(err.Error()))
	}
	if raw.Error != nil && raw.Error.Message != "" {
		msg := raw.Error.Message
		switch {
		case strings.Contains(msg, "grouped bulk slot 10"):
			msg = "Select at least 2 rings (equipped or added) so both ring slots can be filled, or uncheck both equipped rings to leave rings empty."
		case strings.Contains(msg, "grouped bulk slot 11"):
			msg = "Select at least 2 trinkets (equipped or added) so both trinket slots can be filled, or uncheck both equipped trinkets to leave trinkets empty."
		}
		return nil, problem("invalid_bulk_request", msg)
	}
	hitSummary := raw.HitCap.toPublic(requireMelee, requireSpell)
	est := &BulkEstimate{
		Combinations:           raw.Combinations,
		UnfilteredCombinations: raw.UnfilteredCombinations,
		RawCombinations:        raw.RawCombinations,
		MaxCombinations:        r.bulkMaxCombinations,
		WarnCombinations:       BulkWarnCombinations,
		OverLimit:              raw.Combinations > r.bulkMaxCombinations,
		HitCap:                 hitSummary,
		Stages:                 PlanBulkStages(raw.Combinations, prepared.topResults, prepared.highIterations),
	}
	if est.OverLimit {
		est.Warnings = append(est.Warnings, fmt.Sprintf("%d combinations exceed the limit of %d. Uncheck some items or freeze a slot.", raw.Combinations, r.bulkMaxCombinations))
	} else if raw.Combinations == 0 && (requireMelee || requireSpell) {
		est.Warnings = append(est.Warnings, bulkNoHitCapWarning(requireMelee, requireSpell, raw.UnfilteredCombinations, hitSummary))
	} else if raw.Combinations > BulkWarnCombinations {
		est.Warnings = append(est.Warnings, fmt.Sprintf("%d combinations will run 3-stage precision screening (low → medium → high) and may take a minute or more. Freeze a slot or uncheck items for a faster run.", raw.Combinations))
	}
	return est, nil
}

// ValidateBulk runs all pre-queue checks (including the combination count cap) without
// starting a simulation.
func (r *Runner) ValidateBulk(ctx context.Context, req *BulkRequest) (*BulkEstimate, *protocol.Error) {
	est, err := r.EstimateBulk(ctx, req)
	if err != nil {
		return nil, err
	}
	if est.OverLimit {
		return nil, problem("bulk_limit_exceeded", fmt.Sprintf("This selection produces %d gear combinations, which exceeds the limit of %d. Uncheck some items or freeze a slot.", est.Combinations, est.MaxCombinations))
	}
	if est.Combinations <= 0 {
		if req.RequireMeleeHitCap || req.RequireSpellHitCap {
			return nil, problem("no_legal_placement", bulkNoHitCapWarning(req.RequireMeleeHitCap, req.RequireSpellHitCap, est.UnfilteredCombinations, est.HitCap))
		}
		return nil, problem("no_legal_placement", "No valid gear combinations can be built from these items.")
	}
	return est, nil
}

// RunBulk executes a multi-slot bulk simulation through needsim-bulk, streaming live
// stage progress to onProgress and auditing every top loadout against NeedSim's catalog.
func (r *Runner) RunBulk(ctx context.Context, req *BulkRequest, onProgress func(BulkProgress)) (*BulkResult, *protocol.Error) {
	if err := ctx.Err(); err != nil {
		return nil, contextError(err)
	}
	prepared, err := r.prepareBulk(req)
	if err != nil {
		return nil, err
	}
	est, err := r.countPreparedBulk(ctx, prepared)
	if err != nil {
		return nil, err
	}
	if est.OverLimit {
		return nil, problem("bulk_limit_exceeded", fmt.Sprintf("This selection produces %d gear combinations, which exceeds the limit of %d.", est.Combinations, est.MaxCombinations))
	}
	if est.Combinations <= 0 {
		if req.RequireMeleeHitCap || req.RequireSpellHitCap {
			return nil, problem("no_legal_placement", bulkNoHitCapWarning(req.RequireMeleeHitCap, req.RequireSpellHitCap, est.UnfilteredCombinations, est.HitCap))
		}
		return nil, problem("no_legal_placement", "No valid gear combinations can be built from these items.")
	}
	if err := r.acquire(ctx); err != nil {
		return nil, err
	}
	defer func() { <-r.active }()
	r.pruneArtifacts()

	started := time.Now()
	runCtx, cancel := context.WithTimeout(ctx, r.bulkTimeout)
	defer cancel()

	base := filepath.Join(r.artifactRoot(), "bulk")
	if err := os.MkdirAll(base, 0700); err != nil {
		return nil, problem("worker_io_error", err.Error())
	}
	directory, fileErr := os.MkdirTemp(base, "bulk-")
	if fileErr != nil {
		return nil, problem("worker_io_error", fileErr.Error())
	}
	inputPath := filepath.Join(directory, "request.json")
	outputPath := filepath.Join(directory, "result.json")
	logPath := filepath.Join(directory, "engine.log")
	artifacts := ComparisonArtifacts{Request: inputPath, Summary: filepath.Join(directory, "summary.json")}
	if err := os.WriteFile(inputPath, prepared.runNative, 0600); err != nil {
		return nil, problem("worker_io_error", err.Error())
	}
	logFile, err2 := os.OpenFile(logPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err2 != nil {
		return nil, problem("worker_io_error", err2.Error())
	}
	boundedLog := &limitedLog{writer: logFile, remaining: maxLogBytes}

	cmdArgs := []string{"run", "--infile", inputPath, "--outfile", outputPath, "--abort-on-stdin-eof"}
	if len(prepared.excludedSlots) > 0 {
		cmdArgs = append(cmdArgs, "--exclude-equipped-slots", joinSlotIndices(prepared.excludedSlots))
	}
	if len(prepared.equippedEnchants) > 0 {
		cmdArgs = append(cmdArgs, "--equipped-enchant-overrides", joinSlotEnchants(prepared.equippedEnchants))
	}
	if req.RequireMeleeHitCap {
		cmdArgs = append(cmdArgs, "--require-melee-hit-cap")
	}
	if req.RequireSpellHitCap {
		cmdArgs = append(cmdArgs, "--require-spell-hit-cap")
	}
	cmd := exec.CommandContext(runCtx, r.manifest.BulkBinaryPath, cmdArgs...)
	cmd.Dir = directory
	cmd.Env = environmentWithThreads(r.bulkThreads)
	cmd.WaitDelay = 5 * time.Second
	cmd.Stderr = boundedLog

	stdinPipe, pipeErr := cmd.StdinPipe()
	if pipeErr != nil {
		logFile.Close()
		return nil, problem("worker_io_error", pipeErr.Error())
	}
	stdoutPipe, pipeErr := cmd.StdoutPipe()
	if pipeErr != nil {
		stdinPipe.Close()
		logFile.Close()
		return nil, problem("worker_io_error", pipeErr.Error())
	}
	if err := cmd.Start(); err != nil {
		stdinPipe.Close()
		logFile.Close()
		return nil, problem("engine_process_failed", "Could not start bulk simulator: "+shortMessage(err.Error()))
	}

	// Close stdin when runCtx is canceled so needsim-bulk triggers simsignals.Abort cleanly on both Linux and Windows.
	doneWatch := make(chan struct{})
	go func() {
		select {
		case <-runCtx.Done():
			_ = stdinPipe.Close()
		case <-doneWatch:
			_ = stdinPipe.Close()
		}
	}()

	scanner := bufio.NewScanner(stdoutPipe)
	scanner.Buffer(make([]byte, 0, 16*1024), 256*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || onProgress == nil {
			continue
		}
		var tick struct {
			Stage               string             `json:"stage"`
			StageIndex          int                `json:"stage_index"`
			TotalStages         int                `json:"total_stages"`
			PlannedStages       []string           `json:"planned_stages"`
			StageIterations     int                `json:"stage_iterations"`
			CompletedStages     []BulkStageSummary `json:"completed_stages"`
			CompletedSims       int                `json:"completed_sims"`
			TotalSims           int                `json:"total_sims"`
			CompletedIterations int                `json:"completed_iterations"`
			TotalIterations     int                `json:"total_iterations"`
			DPS                 float64            `json:"dps"`
		}
		if json.Unmarshal([]byte(line), &tick) == nil && tick.Stage != "" {
			onProgress(BulkProgress{
				Stage:               tick.Stage,
				StageIndex:          tick.StageIndex,
				TotalStages:         tick.TotalStages,
				PlannedStages:       tick.PlannedStages,
				StageIterations:     tick.StageIterations,
				CompletedStages:     tick.CompletedStages,
				CompletedSims:       tick.CompletedSims,
				TotalSims:           tick.TotalSims,
				CompletedIterations: tick.CompletedIterations,
				TotalIterations:     tick.TotalIterations,
				DPS:                 tick.DPS,
				ElapsedMS:           time.Since(started).Milliseconds(),
			})
		}
	}

	waitErr := cmd.Wait()
	close(doneWatch)
	closeErr := logFile.Close()
	if runCtx.Err() != nil {
		return nil, contextError(runCtx.Err())
	}
	if waitErr != nil {
		return nil, problem("engine_process_failed", "Bulk simulator process failed; see "+logPath+": "+shortMessage(waitErr.Error()))
	}
	if closeErr != nil {
		return nil, problem("worker_io_error", closeErr.Error())
	}

	file, openErr := os.Open(outputPath)
	if openErr != nil {
		return nil, problem("engine_result_invalid", "Bulk simulator did not write a result; see "+logPath)
	}
	data, readErr := io.ReadAll(io.LimitReader(file, maxBulkResultBytes+1))
	file.Close()
	if readErr != nil || int64(len(data)) > maxBulkResultBytes {
		return nil, problem("engine_result_invalid", fmt.Sprintf("Bulk result is unreadable or exceeds %d MiB.", maxBulkResultBytes>>20))
	}

	result, parseErr := r.parseBulkResult(data, prepared, est.Combinations, filepath.Base(directory), artifacts, time.Since(started).Milliseconds())
	if parseErr != nil {
		return nil, parseErr
	}
	if err := writeJSONFile(artifacts.Summary, result); err != nil {
		return nil, problem("worker_io_error", err.Error())
	}
	return result, nil
}

type nativeItemSpec struct {
	ID           int `json:"id"`
	Enchant      int `json:"enchant"`
	RandomSuffix int `json:"randomSuffix"`
}

type nativeHitStats struct {
	MeleeHitPct float64 `json:"meleeHitPct"`
	MeleeCapPct float64 `json:"meleeCapPct"`
	SpellHitPct float64 `json:"spellHitPct"`
	SpellCapPct float64 `json:"spellCapPct"`
}

func (h *nativeHitStats) toPublic() *BulkHitStats {
	if h == nil {
		return nil
	}
	return &BulkHitStats{
		MeleeHitPct: h.MeleeHitPct,
		MeleeCapPct: h.MeleeCapPct,
		SpellHitPct: h.SpellHitPct,
		SpellCapPct: h.SpellCapPct,
	}
}

type nativeHitCapSummary struct {
	MeleeCapMinPct      float64 `json:"meleeCapMinPct"`
	MeleeCapMaxPct      float64 `json:"meleeCapMaxPct"`
	SpellCapPct         float64 `json:"spellCapPct"`
	BaselineMeleeHitPct float64 `json:"baselineMeleeHitPct"`
	BaselineMeleeCapPct float64 `json:"baselineMeleeCapPct"`
	BaselineSpellHitPct float64 `json:"baselineSpellHitPct"`
	BaselineSpellCapPct float64 `json:"baselineSpellCapPct"`
	BestMeleeHitPct     float64 `json:"bestMeleeHitPct"`
	BestSpellHitPct     float64 `json:"bestSpellHitPct"`
}

func (s *nativeHitCapSummary) toPublic(requireMelee, requireSpell bool) *BulkHitCapSummary {
	if s == nil {
		return nil
	}
	return &BulkHitCapSummary{
		RequireMelee:        requireMelee,
		RequireSpell:        requireSpell,
		MeleeCapMinPct:      s.MeleeCapMinPct,
		MeleeCapMaxPct:      s.MeleeCapMaxPct,
		SpellCapPct:         s.SpellCapPct,
		BaselineMeleeHitPct: s.BaselineMeleeHitPct,
		BaselineMeleeCapPct: s.BaselineMeleeCapPct,
		BaselineSpellHitPct: s.BaselineSpellHitPct,
		BaselineSpellCapPct: s.BaselineSpellCapPct,
		BestMeleeHitPct:     s.BestMeleeHitPct,
		BestSpellHitPct:     s.BestSpellHitPct,
	}
}

func joinSlotIndices(slots []int) string {
	parts := make([]string, len(slots))
	for i, idx := range slots {
		parts[i] = strconv.Itoa(idx)
	}
	return strings.Join(parts, ",")
}

func joinSlotEnchants(overrides map[int]int) string {
	parts := make([]string, 0, len(overrides))
	for idx := range exportSlots {
		if ench, ok := overrides[idx]; ok {
			parts = append(parts, strconv.Itoa(idx)+"="+strconv.Itoa(ench))
		}
	}
	return strings.Join(parts, ",")
}

func formatBulkCapRange(minPct, maxPct float64) string {
	if math.Abs(maxPct-minPct) < 0.05 {
		return fmt.Sprintf("%.1f%%", minPct)
	}
	return fmt.Sprintf("%.1f%%–%.1f%%", minPct, maxPct)
}

func bulkNoHitCapWarning(requireMelee, requireSpell bool, unfiltered int, summary *BulkHitCapSummary) string {
	if summary == nil {
		return fmt.Sprintf("0 of %d gear combinations meet the required hit cap. Add hit gear/enchants, adjust talents, or uncheck a hit cap toggle.", unfiltered)
	}
	switch {
	case requireMelee && requireSpell:
		return fmt.Sprintf("0 of %d combinations meet both melee hit cap (%s; best %.1f%%) and spell hit cap (%.1f%%; best %.1f%%). Add hit gear/enchants, adjust talents, or uncheck a hit cap toggle.",
			unfiltered, formatBulkCapRange(summary.MeleeCapMinPct, summary.MeleeCapMaxPct), summary.BestMeleeHitPct, summary.SpellCapPct, summary.BestSpellHitPct)
	case requireMelee:
		return fmt.Sprintf("0 of %d combinations meet the melee hit cap (%s required; highest available is %.1f%%). Add melee hit gear/enchants, weapon skill, adjust talents, or uncheck melee hit cap.",
			unfiltered, formatBulkCapRange(summary.MeleeCapMinPct, summary.MeleeCapMaxPct), summary.BestMeleeHitPct)
	default:
		return fmt.Sprintf("0 of %d combinations meet the spell hit cap (%.1f%% required; highest available is %.1f%%). Add spell hit gear/enchants, adjust talents, or uncheck spell hit cap.",
			unfiltered, summary.SpellCapPct, summary.BestSpellHitPct)
	}
}

func bulkHitCapAssumption(requireMelee, requireSpell bool, kept, unfiltered int, summary *BulkHitCapSummary) string {
	if !requireMelee && !requireSpell {
		return ""
	}
	var reqs []string
	if requireMelee {
		if summary != nil {
			reqs = append(reqs, fmt.Sprintf("melee hit cap (%s)", formatBulkCapRange(summary.MeleeCapMinPct, summary.MeleeCapMaxPct)))
		} else {
			reqs = append(reqs, "melee hit cap")
		}
	}
	if requireSpell {
		if summary != nil {
			reqs = append(reqs, fmt.Sprintf("spell hit cap (%.1f%%)", summary.SpellCapPct))
		} else {
			reqs = append(reqs, "spell hit cap")
		}
	}
	if unfiltered > 0 {
		return fmt.Sprintf("Filtered to loadouts meeting %s: %d of %d combinations.", strings.Join(reqs, " and "), kept, unfiltered)
	}
	return fmt.Sprintf("Filtered to loadouts meeting %s.", strings.Join(reqs, " and "))
}

type nativeBulkGearResult struct {
	CandidateIndex int `json:"candidateIndex"`
	Gear           struct {
		Items []nativeItemSpec `json:"items"`
	} `json:"gear"`
	DPSMetrics struct {
		Avg   float64 `json:"avg"`
		Stdev float64 `json:"stdev"`
	} `json:"dpsMetrics"`
	HitStats                *nativeHitStats `json:"hitStats"`
	PairedErrorToNextResult float64         `json:"pairedErrorToNextResult"`
	PairedErrorToBaseline   float64         `json:"pairedErrorToBaseline"`
}

type nativeBulkSimResult struct {
	Baseline               *nativeBulkGearResult  `json:"baseline"`
	TopResults             []nativeBulkGearResult `json:"topResults"`
	UnfilteredCombinations int                    `json:"unfilteredCombinations"`
	HitCap                 *nativeHitCapSummary   `json:"hitCap"`
	Stages                 []struct {
		Stage            string  `json:"stage"`
		InputGearSets    int     `json:"inputGearSets"`
		Survivors        int     `json:"survivors"`
		Iterations       int     `json:"iterations"`
		DurationSeconds  float64 `json:"durationSeconds"`
		TargetErrorPct   float64 `json:"targetErrorPct"`
		ObservedErrorPct float64 `json:"observedErrorPct"`
	} `json:"stageMetrics"`
	Error *struct {
		Type    string `json:"type"`
		Message string `json:"message"`
	} `json:"error"`
}

func (r *Runner) parseBulkResult(data []byte, prepared *preparedBulk, combinations int, bulkID string, artifacts ComparisonArtifacts, elapsedMS int64) (*BulkResult, *protocol.Error) {
	var raw nativeBulkSimResult
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, problem("engine_result_invalid", "Invalid bulk result JSON: "+shortMessage(err.Error()))
	}
	if raw.Error != nil && raw.Error.Message != "" {
		if raw.Error.Type == "ErrorOutcomeAborted" {
			return nil, problem("simulation_canceled", "Bulk simulation was canceled.")
		}
		return nil, problem("engine_process_failed", raw.Error.Message)
	}
	if raw.Baseline == nil || !finite(raw.Baseline.DPSMetrics.Avg) || !finite(raw.Baseline.DPSMetrics.Stdev) {
		return nil, problem("engine_result_invalid", "Bulk result is missing baseline DPS metrics.")
	}

	catalog := prepared.catalog
	baselineSpecs := make([]nativeItemSpec, len(exportSlots))
	for i := 0; i < len(exportSlots) && i < len(prepared.baselineGear); i++ {
		baselineSpecs[i] = nativeItemSpec{
			ID:           jsonInt(prepared.baselineGear[i], "id"),
			Enchant:      jsonInt(prepared.baselineGear[i], "enchant"),
			RandomSuffix: jsonInt(prepared.baselineGear[i], "randomSuffix"),
		}
	}
	if len(raw.Baseline.Gear.Items) == len(exportSlots) {
		baselineSpecs = raw.Baseline.Gear.Items
	}
	baselineResolved := resolveGearSpecs(catalog, baselineSpecs)

	stages := make([]BulkStageSummary, 0, len(raw.Stages))
	finalIterations := 100
	for _, st := range raw.Stages {
		if st.Iterations > finalIterations {
			finalIterations = st.Iterations
		}
		stages = append(stages, BulkStageSummary{
			Stage:            strings.ToLower(strings.TrimPrefix(st.Stage, "BulkSimStage")),
			InputGearSets:    st.InputGearSets,
			Survivors:        st.Survivors,
			Iterations:       st.Iterations,
			DurationSeconds:  st.DurationSeconds,
			TargetErrorPct:   st.TargetErrorPct,
			ObservedErrorPct: st.ObservedErrorPct,
		})
	}

	topResults := make([]BulkRankedLoadout, 0, len(raw.TopResults))
	var bestDPS float64
	var cumulativePairedErr float64
	for i, cand := range raw.TopResults {
		if !finite(cand.DPSMetrics.Avg) || !finite(cand.DPSMetrics.Stdev) {
			return nil, problem("engine_result_invalid", "Bulk result contains non-finite DPS metrics.")
		}
		candSpecs := make([]nativeItemSpec, len(exportSlots))
		copy(candSpecs, cand.Gear.Items)
		resolved := resolveGearSpecs(catalog, candSpecs)
		changes, notes := diffAndAuditGear(catalog, prepared.spec.PlayerField, baselineSpecs, candSpecs, baselineResolved, resolved)
		isBaseline := len(changes) == 0

		diff, err := bulkDPSDifference(raw.Baseline.DPSMetrics.Avg, raw.Baseline.DPSMetrics.Stdev, cand.DPSMetrics.Avg, cand.DPSMetrics.Stdev, cand.PairedErrorToBaseline, finalIterations, isBaseline)
		if err != nil {
			return nil, err
		}
		if len(notes) > 0 {
			diff.Outcome = "unverified"
		}

		tiedWithBest := false
		if i == 0 {
			bestDPS = cand.DPSMetrics.Avg
			cumulativePairedErr = 0
		} else {
			prevErr := raw.TopResults[i-1].PairedErrorToNextResult
			if finite(prevErr) && prevErr > 0 {
				cumulativePairedErr += prevErr
			}
			gap := bestDPS - cand.DPSMetrics.Avg
			bound := cumulativePairedErr
			if bound <= 0 && cand.PairedErrorToBaseline > 0 && raw.TopResults[0].PairedErrorToBaseline > 0 {
				bound = raw.TopResults[0].PairedErrorToBaseline + cand.PairedErrorToBaseline
			}
			if bound > 0 && gap <= 1.96*bound {
				tiedWithBest = true
			}
		}

		if notes == nil {
			notes = []EffectNote{}
		}
		if changes == nil {
			changes = []BulkSlotChange{}
		}
		topResults = append(topResults, BulkRankedLoadout{
			Rank:              i + 1,
			DPS:               cand.DPSMetrics.Avg,
			DPSStdev:          cand.DPSMetrics.Stdev,
			Difference:        *diff,
			HitStats:          cand.HitStats.toPublic(),
			PairedErrorToNext: cand.PairedErrorToNextResult,
			TiedWithBest:      tiedWithBest,
			IsBaseline:        isBaseline,
			Changes:           changes,
			Gear:              resolved,
			EffectNotes:       notes,
		})
	}

	requireMelee := prepared.request.RequireMeleeHitCap
	requireSpell := prepared.request.RequireSpellHitCap
	hitCapSummary := raw.HitCap.toPublic(requireMelee, requireSpell)
	assumptions := append([]string(nil), prepared.assumptions...)
	if note := bulkHitCapAssumption(requireMelee, requireSpell, combinations, raw.UnfilteredCombinations, hitCapSummary); note != "" {
		assumptions = append(assumptions, note)
	}

	return &BulkResult{
		Status:                 "complete",
		BulkID:                 bulkID,
		RequestID:              prepared.request.Export.RequestID,
		EngineRevision:         r.manifest.Revision,
		EngineSHA256:           r.manifest.BinarySHA256,
		Rotation:               prepared.request.Settings.Rotation,
		Preset:                 prepared.request.Settings.Preset,
		Tank:                   prepared.spec.Tank,
		Assumptions:            assumptions,
		Combinations:           combinations,
		UnfilteredCombinations: raw.UnfilteredCombinations,
		HitCap:                 hitCapSummary,
		BaselineDPS:            raw.Baseline.DPSMetrics.Avg,
		BaselineStdev:          raw.Baseline.DPSMetrics.Stdev,
		BaselineHitStats:       raw.Baseline.HitStats.toPublic(),
		BaselineGear:           baselineResolved,
		TopResults:             topResults,
		Stages:                 stages,
		ElapsedMS:              elapsedMS,
		Artifacts:              artifacts,
	}, nil
}

func resolveGearSpecs(catalog *itemCatalog, specs []nativeItemSpec) []BulkSlotItem {
	out := make([]BulkSlotItem, len(exportSlots))
	for i, slot := range exportSlots {
		spec := nativeItemSpec{}
		if i < len(specs) {
			spec = specs[i]
		}
		entry := BulkSlotItem{Slot: string(slot), ItemID: spec.ID, EnchantID: spec.Enchant, RandomSuffixID: spec.RandomSuffix}
		if spec.ID > 0 {
			if row, ok := catalog.items[spec.ID]; ok {
				entry.Name = row.Name
				entry.Quality = row.Quality
				entry.EnchantName = catalog.enchantNameFor(row, spec.Enchant)
				if spec.RandomSuffix != 0 {
					entry.RandomSuffixName = catalog.suffixNames[spec.RandomSuffix]
				}
			} else {
				entry.Name = "Item #" + strconv.Itoa(spec.ID)
			}
		}
		out[i] = entry
	}
	return out
}

func diffAndAuditGear(catalog *itemCatalog, playerField string, baseSpecs, candSpecs []nativeItemSpec, baseResolved, candResolved []BulkSlotItem) ([]BulkSlotChange, []EffectNote) {
	var changes []BulkSlotChange
	var notes []EffectNote
	seenNotes := map[string]bool{}
	addNote := func(note *EffectNote) {
		if note == nil {
			return
		}
		key := fmt.Sprintf("%d:%d:%d:%s:%s", note.ItemID, note.EnchantID, note.RandomSuffixID, note.Role, note.Status)
		if !seenNotes[key] {
			seenNotes[key] = true
			notes = append(notes, *note)
		}
	}
	for i, slot := range exportSlots {
		b, c := baseSpecs[i], candSpecs[i]
		if b == c {
			continue
		}
		change := BulkSlotChange{Slot: string(slot)}
		if b.ID > 0 {
			cp := baseResolved[i]
			change.Old = &cp
			if row, ok := catalog.items[b.ID]; ok {
				if b.ID != c.ID {
					addNote(catalog.effectNote(row, "displaced"))
				}
				if b.Enchant != c.Enchant || b.ID != c.ID {
					addNote(catalog.enchantNote(row, b.Enchant, "displaced"))
				}
				if b.RandomSuffix != c.RandomSuffix || b.ID != c.ID {
					addNote(catalog.suffixNote(row, b.RandomSuffix, "displaced"))
				}
			}
		}
		if c.ID > 0 {
			cp := candResolved[i]
			change.New = &cp
			if row, ok := catalog.items[c.ID]; ok {
				if b.ID != c.ID {
					addNote(catalog.effectNote(row, "candidate"))
				}
				if b.Enchant != c.Enchant || b.ID != c.ID {
					addNote(catalog.enchantNote(row, c.Enchant, "candidate"))
				}
				if b.RandomSuffix != c.RandomSuffix || b.ID != c.ID {
					addNote(catalog.suffixNote(row, c.RandomSuffix, "candidate"))
				}
				if slot == protocol.Ranged && playerField == "hunter" && b.ID > 0 && b.ID != c.ID {
					if oldRow, ok := catalog.items[b.ID]; ok {
						if oldRow.RangedType != row.RangedType && !(usesArrows(oldRow.RangedType) && usesArrows(row.RangedType)) {
							addNote(&EffectNote{ItemID: row.ID, Name: row.Name, Role: "candidate", Status: AmmoUnverified})
						}
					}
				}
			}
		}
		changes = append(changes, change)
	}
	return changes, notes
}

func bulkDPSDifference(baseAvg, baseStdev, candAvg, candStdev, pairedErr float64, iterations int, isBaseline bool) (*DPSDifference, *protocol.Error) {
	delta := candAvg - baseAvg
	if isBaseline {
		zero := 0.0
		margin := baseAvg * PracticallySamePercent / 100
		return &DPSDifference{
			Absolute:   0,
			Percentage: &zero,
			Outcome:    "same",
			Uncertainty: DifferenceUncertainty{
				Method:             "paired_normal",
				StandardError:      0,
				ConfidenceLevel:    0.95,
				ConfidenceInterval: Interval{Lower: 0, Upper: 0},
				EquivalenceMargin:  margin,
				EquivalencePercent: PracticallySamePercent,
			},
		}, nil
	}
	uncertainty := DifferenceUncertainty{ConfidenceLevel: 0.95}
	var spread float64
	if finite(pairedErr) && pairedErr > 0 {
		uncertainty.Method, uncertainty.StandardError, spread = "paired_normal", pairedErr, pairedErr
	} else {
		n := math.Max(float64(iterations), 1)
		bound := (baseStdev + candStdev) / math.Sqrt(n)
		uncertainty.Method, uncertainty.StandardErrorUpperBound, spread = "conservative_normal_bound", bound, bound
	}
	interval := Interval{Lower: delta - 1.96*spread, Upper: delta + 1.96*spread}
	if !finite(spread) || !finite(interval.Lower) || !finite(interval.Upper) {
		return nil, problem("comparison_result_invalid", "Bulk comparison uncertainty overflowed.")
	}
	uncertainty.ConfidenceInterval = interval
	result := &DPSDifference{Absolute: delta, Outcome: "inconclusive", Uncertainty: uncertainty}
	if baseAvg > 0 {
		pct := delta / baseAvg * 100
		if !finite(pct) {
			return nil, problem("comparison_result_invalid", "Percentage difference overflowed.")
		}
		result.Percentage = &pct
		result.Uncertainty.EquivalenceMargin = baseAvg * PracticallySamePercent / 100
		result.Uncertainty.EquivalencePercent = PracticallySamePercent
	}
	margin := result.Uncertainty.EquivalenceMargin
	switch {
	case margin > 0 && interval.Lower > -margin && interval.Upper < margin:
		result.Outcome = "same"
	case interval.Lower > 0:
		result.Outcome = "upgrade"
	case interval.Upper < 0:
		result.Outcome = "downgrade"
	}
	return result, nil
}
