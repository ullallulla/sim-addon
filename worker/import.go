package worker

import "needsim/protocol"

// importLocations lists the equip locations a comparison can evaluate. The
// catalog still decides whether the item itself is usable.
var importLocations = map[string]bool{
	"INVTYPE_CHEST": true, "INVTYPE_ROBE": true, "INVTYPE_FINGER": true, "INVTYPE_TRINKET": true,
	"INVTYPE_WEAPON": true, "INVTYPE_WEAPONMAINHAND": true, "INVTYPE_WEAPONOFFHAND": true, "INVTYPE_2HWEAPON": true,
	"INVTYPE_RANGED": true, "INVTYPE_RANGEDRIGHT": true, "INVTYPE_THROWN": true, "INVTYPE_HOLDABLE": true, "INVTYPE_RELIC": true, "INVTYPE_SHIELD": true,
}

// ComparisonFromExport turns a complete addon export into the exact comparison
// the runner will execute, running every check that could reject it first, so a
// caller can refuse unsupported input before it is queued. It starts no work.
//
// The candidate is evaluated as dropped: its link must carry no variant, and an
// enchant on it is rejected rather than silently discarded. Items whose effects
// the engine does not simulate are accepted, and their results are labeled.
func (r *Runner) ComparisonFromExport(request *protocol.Request, settings ExportSettings) (*PlacementComparison, *protocol.Error) {
	if request == nil {
		return nil, problem("invalid_request", "An addon export is required.")
	}
	if err := request.Validate(); err != nil {
		return nil, err
	}
	if location := request.Candidate.EquipLocation; !importLocations[location] {
		return nil, &protocol.Error{Code: "unsupported_candidate", Message: "Only chest armor, rings, trinkets, weapons, off-hand holdables and shields, ranged weapons and relics can be compared.",
			Issues: []protocol.Issue{{Path: "candidate.equip_location", Message: "Expected a chest, finger, trinket, weapon or ranged location, found " + location + "."}}}
	}
	spec, err := convertItem(request.Candidate.Item, "candidate.item")
	if err != nil {
		return nil, err
	}
	if spec["enchant"] != 0 {
		return nil, exportProblem("candidate.item", "The candidate is compared as dropped, without enchants; this link carries one.")
	}
	job, err := r.ConvertExport(request, settings)
	if err != nil {
		return nil, err
	}
	comparison := &PlacementComparison{ComparisonVersion: PlacementComparisonVersion, RequestID: request.RequestID, Baseline: job,
		Candidate: PlacementCandidate{ItemID: request.Candidate.Item.ID, RandomSuffix: spec["randomSuffix"]}, Faction: request.Character.Faction}
	if spec, failure := resolveSpec(request.Character.Class, settings.Rotation); failure == nil {
		if spec.Assumptions != nil {
			catalog, _ := r.loadCatalog()
			comparison.Assumptions = spec.Assumptions(request.Character, settings.Options, catalog)
		}
		if settings.Options != nil {
			if note := settings.Options.Encounter.note(); note != "" {
				comparison.Assumptions = append(comparison.Assumptions, note)
			}
		}
		if note := upstreamStatusNote(spec); note != "" {
			comparison.Assumptions = append(comparison.Assumptions, note)
		}
	}
	for _, profession := range request.Character.Professions {
		if profession.Rank == 300 {
			comparison.Professions = append(comparison.Professions, profession.ID)
		}
	}
	if _, err := r.preparePlacements(comparison); err != nil {
		return nil, err
	}
	return comparison, nil
}
