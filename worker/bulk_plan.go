package worker

import "math"

// BulkStagePlan describes one planned precision stage in the Gear Optimizer's
// progressive funnel (low -> medium -> high).
type BulkStagePlan struct {
	Stage        string `json:"stage"`
	MaxInputSets int    `json:"max_input_sets"`
	MinSurvivors int    `json:"min_survivors"`
	MaxSurvivors int    `json:"max_survivors"`
	Iterations   int    `json:"iterations"`
}

// bulkHighIterations returns the high-precision iteration target for a bulk run:
// the user's explicit Iterations option when set, otherwise DefaultComparisonIterations.
func bulkHighIterations(settings ExportSettings) int {
	if settings.Options != nil && settings.Options.Iterations > 0 {
		return settings.Options.Iterations
	}
	return DefaultComparisonIterations
}

const minBulkLowIterations = 250

// PlanBulkStages computes the progressive precision funnel (low -> medium -> high)
// for a bulk simulation of combinations gear sets, returning topResults loadouts
// evaluated at highIterations in the final stage.
//
// Keep this logic in sync with planPrecisionStages in worker/engine/bulk_cli.go.
func PlanBulkStages(combinations, topResults, highIterations int) []BulkStagePlan {
	if combinations <= 0 {
		return nil
	}
	if topResults <= 0 {
		topResults = DefaultBulkTopResults
	}
	if topResults > combinations {
		topResults = combinations
	}
	if highIterations <= 0 {
		highIterations = DefaultComparisonIterations
	}
	if highIterations < 3 {
		highIterations = 3
	}

	highTarget := max(topResults+5, int(math.Ceil(float64(topResults)*1.5)))
	if combinations <= highTarget || highIterations <= minBulkLowIterations {
		return []BulkStagePlan{{
			Stage:        "high",
			MaxInputSets: combinations,
			MinSurvivors: topResults,
			MaxSurvivors: combinations,
			Iterations:   highIterations,
		}}
	}

	lowIters := minBulkLowIterations
	mediumIters := highIterations / 10
	if mediumIters < minBulkLowIterations*2 {
		mediumIters = minBulkLowIterations * 2
	}
	if mediumIters > 1500 {
		mediumIters = 1500
	}
	hasMedium := mediumIters < highIterations

	var stages []BulkStagePlan
	remaining := combinations

	if hasMedium && combinations > highTarget*2 {
		lowMaxCap := max(200, highTarget*6)
		lowMax := int(math.Ceil(math.Sqrt(float64(combinations) * float64(highTarget))))
		if lowMax < highTarget+1 {
			lowMax = highTarget + 1
		}
		if lowMax > lowMaxCap {
			lowMax = lowMaxCap
		}
		if lowMax >= combinations {
			lowMax = combinations - 1
		}
		if lowMax > highTarget {
			lowMin := highTarget + max(1, (lowMax-highTarget)/4)
			if lowMin > lowMax {
				lowMin = lowMax
			}
			stages = append(stages, BulkStagePlan{
				Stage:        "low",
				MaxInputSets: remaining,
				MinSurvivors: lowMin,
				MaxSurvivors: lowMax,
				Iterations:   lowIters,
			})
			remaining = lowMax
		}
	} else if !hasMedium && remaining > highTarget {
		stages = append(stages, BulkStagePlan{
			Stage:        "low",
			MaxInputSets: remaining,
			MinSurvivors: topResults,
			MaxSurvivors: highTarget,
			Iterations:   lowIters,
		})
		remaining = highTarget
	}

	if hasMedium && remaining > highTarget {
		stages = append(stages, BulkStagePlan{
			Stage:        "medium",
			MaxInputSets: remaining,
			MinSurvivors: topResults,
			MaxSurvivors: highTarget,
			Iterations:   mediumIters,
		})
		remaining = highTarget
	}

	stages = append(stages, BulkStagePlan{
		Stage:        "high",
		MaxInputSets: remaining,
		MinSurvivors: topResults,
		MaxSurvivors: remaining,
		Iterations:   highIterations,
	})

	return stages
}
