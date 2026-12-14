package worker

import (
	"bytes"
	"encoding/json"

	"needsim/protocol"
)

// DefaultComparisonIterations is how many iterations an import's runs use when the
// person chooses none. The reference templates keep upstream's 100, which conversion
// reproduces exactly (the parity tests rely on it); a comparison needs more for a
// verdict, and paired, 5,000 iterations of a 60-second fight take about a second a run.
const DefaultComparisonIterations = 5000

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
	if request.Trigger.Type == "bags" && request.Candidate.Item.ID == 0 {
		return nil, &protocol.Error{Code: "unsupported_candidate", Message: "This is a bag export (/needsim bags) with no single dropped item. Switch to Gear Optimizer to compare all items in your bags."}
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
	if settings.Options == nil || settings.Options.Iterations == 0 {
		if job, err = withIterations(job, DefaultComparisonIterations); err != nil {
			return nil, err
		}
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
			if chosen := settings.Options.Consumables; chosen != nil {
				comparison.Assumptions = append(comparison.Assumptions, consumablesNote(chosen))
			}
			if note := customTalentsNote(settings.Options.Talents); note != "" {
				comparison.Assumptions = append(comparison.Assumptions, note)
			}
		}
		if note := legacyTalentsNote(request.Character.Talents); note != "" {
			comparison.Assumptions = append(comparison.Assumptions, note)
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

// BaselineJob holds a converted single-character simulation job and its assumptions.
type BaselineJob struct {
	Job         *Job     `json:"job"`
	Assumptions []string `json:"assumptions,omitempty"`
	Tank        bool     `json:"tank,omitempty"`
}

// BaselineResult wraps a single-character simulation result with its assumptions and tank flag.
type BaselineResult struct {
	Result      *Result  `json:"result"`
	Assumptions []string `json:"assumptions,omitempty"`
	Tank        bool     `json:"tank,omitempty"`
}

// BaselineFromExport converts a complete export into a single-character simulation job
// (no dropped candidate item required), using DefaultComparisonIterations when none is set.
func (r *Runner) BaselineFromExport(request *protocol.Request, settings ExportSettings) (*BaselineJob, *protocol.Error) {
	if request == nil {
		return nil, problem("invalid_request", "An addon export is required.")
	}
	job, err := r.ConvertExport(request, settings)
	if err != nil {
		return nil, err
	}
	if settings.Options == nil || settings.Options.Iterations == 0 {
		if job, err = withIterations(job, DefaultComparisonIterations); err != nil {
			return nil, err
		}
	}
	out := &BaselineJob{Job: job}
	if spec, failure := resolveSpec(request.Character.Class, settings.Rotation); failure == nil {
		out.Tank = spec.Tank
		if spec.Assumptions != nil {
			catalog, _ := r.loadCatalog()
			out.Assumptions = spec.Assumptions(request.Character, settings.Options, catalog)
		}
		if settings.Options != nil {
			if note := settings.Options.Encounter.note(); note != "" {
				out.Assumptions = append(out.Assumptions, note)
			}
			if chosen := settings.Options.Consumables; chosen != nil {
				out.Assumptions = append(out.Assumptions, consumablesNote(chosen))
			}
			if note := customTalentsNote(settings.Options.Talents); note != "" {
				out.Assumptions = append(out.Assumptions, note)
			}
		}
		if note := legacyTalentsNote(request.Character.Talents); note != "" {
			out.Assumptions = append(out.Assumptions, note)
		}
		if note := upstreamStatusNote(spec); note != "" {
			out.Assumptions = append(out.Assumptions, note)
		}
	}
	return out, nil
}

// withIterations returns a copy of the job that runs the given number of iterations.
func withIterations(job *Job, iterations int) (*Job, *protocol.Error) {
	decoder := json.NewDecoder(bytes.NewReader(job.Input))
	decoder.UseNumber()
	var input map[string]any
	if decoder.Decode(&input) != nil {
		return nil, problem("worker_unavailable", "The converted job could not be read.")
	}
	options, ok := input["simOptions"].(map[string]any)
	if !ok {
		return nil, problem("worker_unavailable", "The converted job has no simulation options.")
	}
	options["iterations"] = iterations
	copied := *job
	encoded, err := json.Marshal(input)
	if err != nil {
		return nil, problem("worker_unavailable", "The converted job could not be written: "+err.Error())
	}
	copied.Input = encoded
	return &copied, nil
}
