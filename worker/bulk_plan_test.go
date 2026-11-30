package worker

import "testing"

func TestPlanBulkStages(t *testing.T) {
	if got := PlanBulkStages(0, 10, 5000); len(got) != 0 {
		t.Fatalf("expected nil plan for 0 combinations, got %+v", got)
	}

	// Small selection (<= highTarget=15) goes directly to high precision.
	small := PlanBulkStages(10, 10, 5000)
	if len(small) != 1 || small[0].Stage != "high" || small[0].Iterations != 5000 || small[0].MaxInputSets != 10 {
		t.Fatalf("unexpected small plan: %+v", small)
	}

	// Moderate selection (16..30 for topResults=10) runs medium -> high.
	mod := PlanBulkStages(24, 10, 5000)
	if len(mod) != 2 || mod[0].Stage != "medium" || mod[1].Stage != "high" {
		t.Fatalf("expected 2-stage medium->high plan for 24 combos, got %+v", mod)
	}
	if mod[0].Iterations >= mod[1].Iterations || mod[1].Iterations != 5000 {
		t.Fatalf("expected increasing iterations into 5000, got %+v", mod)
	}
	if mod[0].MaxSurvivors != mod[1].MaxInputSets {
		t.Fatalf("medium survivors (%d) must match high input (%d)", mod[0].MaxSurvivors, mod[1].MaxInputSets)
	}

	// Large selections run all 3 stages: low -> medium -> high.
	for _, tc := range []struct {
		combos       int
		topResults   int
		highIters    int
		wantLowIters int
		wantMedIters int
	}{
		{combos: 64, topResults: 10, highIters: 5000, wantLowIters: 250, wantMedIters: 500},
		{combos: 1000, topResults: 10, highIters: 5000, wantLowIters: 250, wantMedIters: 500},
		{combos: 5000, topResults: 10, highIters: 5000, wantLowIters: 250, wantMedIters: 500},
		{combos: 50000, topResults: 10, highIters: 5000, wantLowIters: 250, wantMedIters: 500},
		{combos: 500, topResults: 5, highIters: 10000, wantLowIters: 250, wantMedIters: 1000},
		{combos: 500, topResults: 10, highIters: 1000, wantLowIters: 250, wantMedIters: 500},
	} {
		plan := PlanBulkStages(tc.combos, tc.topResults, tc.highIters)
		if len(plan) != 3 {
			t.Fatalf("combos=%d top=%d high=%d: expected 3 stages, got %+v", tc.combos, tc.topResults, tc.highIters, plan)
		}
		if plan[0].Stage != "low" || plan[1].Stage != "medium" || plan[2].Stage != "high" {
			t.Fatalf("unexpected stage order: %+v", plan)
		}
		if plan[0].Iterations != tc.wantLowIters || plan[1].Iterations != tc.wantMedIters || plan[2].Iterations != tc.highIters {
			t.Fatalf("combos=%d high=%d: got iters (%d,%d,%d), want (%d,%d,%d)",
				tc.combos, tc.highIters, plan[0].Iterations, plan[1].Iterations, plan[2].Iterations,
				tc.wantLowIters, tc.wantMedIters, tc.highIters)
		}
		if !(plan[0].Iterations < plan[1].Iterations && plan[1].Iterations < plan[2].Iterations) {
			t.Fatalf("stage iterations must strictly increase: %+v", plan)
		}
		if !(plan[0].MaxInputSets > plan[1].MaxInputSets && plan[1].MaxInputSets > plan[2].MaxInputSets) {
			t.Fatalf("stage input caps must strictly decrease: %+v", plan)
		}
		if plan[0].MinSurvivors > plan[0].MaxSurvivors || plan[1].MinSurvivors > plan[1].MaxSurvivors {
			t.Fatalf("invalid survivor bounds: %+v", plan)
		}
		if plan[1].MinSurvivors < tc.topResults {
			t.Fatalf("medium min survivors %d < topResults %d", plan[1].MinSurvivors, tc.topResults)
		}
	}

	// High iterations between 251 and 500 run 2 stages: low (250) -> high.
	midIters := PlanBulkStages(500, 10, 400)
	if len(midIters) != 2 || midIters[0].Stage != "low" || midIters[0].Iterations != 250 || midIters[1].Stage != "high" || midIters[1].Iterations != 400 {
		t.Fatalf("expected 2-stage low(250)->high(400) plan for highIters=400, got %+v", midIters)
	}

	// High iterations <= 250 skip culling stages.
	tinyIters := PlanBulkStages(500, 10, 250)
	if len(tinyIters) != 1 || tinyIters[0].Stage != "high" || tinyIters[0].Iterations != 250 {
		t.Fatalf("expected single high stage for highIters=250, got %+v", tinyIters)
	}
}
