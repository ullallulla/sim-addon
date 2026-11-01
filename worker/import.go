package worker

import "needsim/protocol"

// ComparisonFromExport turns a complete addon export into the exact comparison
// the runner will execute, running every check that could reject it first, so a
// caller can refuse unsupported input before it is queued. It starts no work.
//
// Only an ordinary plate chest replacing the equipped chest is supported until
// chunk 13. The candidate is evaluated as dropped: its link must carry no
// variant, and an enchant on it is rejected rather than silently discarded.
func (r *Runner) ComparisonFromExport(request *protocol.Request, settings ExportSettings) (*Comparison, *protocol.Error) {
	if request == nil {
		return nil, problem("invalid_request", "An addon export is required.")
	}
	if err := request.Validate(); err != nil {
		return nil, err
	}
	if location := request.Candidate.EquipLocation; location != "INVTYPE_CHEST" && location != "INVTYPE_ROBE" {
		return nil, &protocol.Error{Code: "unsupported_candidate", Message: "Only chest armor comparisons are supported until rings, trinkets and weapons are added.",
			Issues: []protocol.Issue{{Path: "candidate.equip_location", Message: "Expected INVTYPE_CHEST, found " + location + "."}}}
	}
	if request.Character.Equipment[protocol.Chest].Status != "equipped" {
		return nil, exportProblem("character.equipment.chest", "A chest comparison needs an equipped chest to replace; the slot is empty.")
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
	comparison := &Comparison{ComparisonVersion: ComparisonVersion, RequestID: request.RequestID, Baseline: job,
		Candidate: ArmorCandidate{Slot: "chest", ItemID: request.Candidate.Item.ID}}
	if _, err := r.prepareComparison(comparison); err != nil {
		return nil, err
	}
	return comparison, nil
}
