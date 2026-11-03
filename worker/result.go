package worker

import (
	"encoding/json"
	"fmt"
	"math"
)

type Interval struct {
	Lower float64 `json:"lower"`
	Upper float64 `json:"upper"`
}

type Uncertainty struct {
	Method             string   `json:"method"`
	StandardError      float64  `json:"standard_error"`
	ConfidenceLevel    float64  `json:"confidence_level"`
	ConfidenceInterval Interval `json:"confidence_interval"`
}

type Artifacts struct {
	Job    string `json:"job"`
	Input  string `json:"input"`
	Result string `json:"result"`
	Log    string `json:"log"`
}

type Result struct {
	Status         string      `json:"status"`
	WorkerVersion  int         `json:"worker_version"`
	RequestID      string      `json:"request_id"`
	RunID          string      `json:"run_id"`
	EngineRevision string      `json:"engine_revision"`
	EngineSHA256   string      `json:"engine_sha256"`
	CharacterLevel int         `json:"character_level"`
	InputSHA256    string      `json:"input_sha256"`
	Player         string      `json:"player"`
	Iterations     int         `json:"iterations"`
	DPS            float64     `json:"dps"`
	DPSStdev       float64     `json:"dps_stdev"`
	Uncertainty    Uncertainty `json:"uncertainty"`
	// Abilities break the DPS down by source, largest first.
	Abilities []Ability `json:"abilities,omitempty"`
	// Tank carries a tank's threat and damage taken; absent for every other spec.
	Tank      *TankMetrics `json:"tank,omitempty"`
	ElapsedMS int64        `json:"elapsed_ms"`
	Artifacts Artifacts    `json:"artifacts"`
	// values are the run's per-iteration metrics, present when the run was asked to keep
	// them (comparison runs). They pair a baseline with a candidate iteration by iteration
	// and are kept in memory only: unexported, so never in a response or the history.
	values *iterationValues
}

// iterationValues hold one value per iteration, in iteration order. The engine runs
// iteration i at seed+i, so iteration i of two runs saw the same luck.
type iterationValues struct {
	dps, tps, dtps []float64
}

func readResult(data []byte, expected *validatedJob) (*Result, error) {
	type distribution struct {
		Average   *float64  `json:"avg"`
		Stdev     *float64  `json:"stdev"`
		AllValues []float64 `json:"allValues"`
	}
	var native struct {
		Error      json.RawMessage `json:"error"`
		Iterations int             `json:"iterationsDone"`
		Raid       struct {
			DPS     *distribution `json:"dps"`
			Parties []struct {
				Players []struct {
					Name   string        `json:"name"`
					DPS    *distribution `json:"dps"`
					Threat *distribution `json:"threat"`
					DTPS   *distribution `json:"dtps"`
				} `json:"players"`
			} `json:"parties"`
		} `json:"raidMetrics"`
	}
	if err := json.Unmarshal(data, &native); err != nil {
		return nil, fmt.Errorf("Invalid result JSON: %w", err)
	}
	if len(native.Error) == 0 {
		return nil, fmt.Errorf("Result has no engine error status.")
	}
	if len(native.Error) > 0 && string(native.Error) != "null" {
		var failure struct {
			Message string `json:"message"`
		}
		if err := json.Unmarshal(native.Error, &failure); err != nil {
			return nil, fmt.Errorf("Malformed engine error.")
		}
		return nil, fmt.Errorf("Engine reported an error: %s", shortMessage(failure.Message))
	}
	if native.Iterations != expected.iterations || len(native.Raid.Parties) != 1 || len(native.Raid.Parties[0].Players) != 1 {
		return nil, fmt.Errorf("Expected %d completed iterations for one player.", expected.iterations)
	}
	player := native.Raid.Parties[0].Players[0]
	if player.Name != expected.player || player.DPS == nil || player.DPS.Average == nil || player.DPS.Stdev == nil ||
		native.Raid.DPS == nil || native.Raid.DPS.Average == nil {
		return nil, fmt.Errorf("Result is missing player or DPS metrics.")
	}
	average, stdev := *player.DPS.Average, *player.DPS.Stdev
	if !finite(average) || average < 0 || !finite(stdev) || stdev < 0 ||
		!finite(*native.Raid.DPS.Average) || *native.Raid.DPS.Average < 0 {
		return nil, fmt.Errorf("Result has invalid player or DPS metrics.")
	}
	standardError := stdev / math.Sqrt(float64(native.Iterations))
	interval := Interval{Lower: average - 1.96*standardError, Upper: average + 1.96*standardError}
	if !finite(standardError) || !finite(interval.Lower) || !finite(interval.Upper) {
		return nil, fmt.Errorf("Result uncertainty is not finite.")
	}
	var tank *TankMetrics
	if expected.tank {
		if player.Threat == nil || player.Threat.Average == nil || player.Threat.Stdev == nil || player.DTPS == nil || player.DTPS.Average == nil || player.DTPS.Stdev == nil ||
			!finite(*player.Threat.Average) || !finite(*player.Threat.Stdev) || !finite(*player.DTPS.Average) || !finite(*player.DTPS.Stdev) {
			return nil, fmt.Errorf("Result is missing the tank's threat or damage taken.")
		}
		tank = &TankMetrics{TPS: *player.Threat.Average, TPSStdev: *player.Threat.Stdev, DTPS: *player.DTPS.Average, DTPSStdev: *player.DTPS.Stdev}
	}
	// Values the engine kept are used only when there is one per completed iteration.
	var values *iterationValues
	if len(player.DPS.AllValues) == native.Iterations {
		values = &iterationValues{dps: player.DPS.AllValues}
		if tank != nil && len(player.Threat.AllValues) == native.Iterations && len(player.DTPS.AllValues) == native.Iterations {
			values.tps, values.dtps = player.Threat.AllValues, player.DTPS.AllValues
		}
	}
	return &Result{Status: "complete", Tank: tank, values: values, WorkerVersion: Version, RequestID: expected.job.RequestID,
		EngineRevision: expected.job.EngineRevision, CharacterLevel: expected.job.CharacterLevel,
		Player: player.Name, Iterations: native.Iterations, DPS: average, DPSStdev: stdev,
		Uncertainty: Uncertainty{Method: "normal_approximation", StandardError: standardError, ConfidenceLevel: 0.95,
			ConfidenceInterval: interval}}, nil
}

// TankMetrics are what a tank is judged on besides DPS: threat generated per second (more is better)
// and damage taken per second (less is better), from the same run.
type TankMetrics struct {
	TPS       float64 `json:"tps"`
	TPSStdev  float64 `json:"tps_stdev"`
	DTPS      float64 `json:"dtps"`
	DTPSStdev float64 `json:"dtps_stdev"`
}
