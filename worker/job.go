// Package worker runs a verified native WoWSims executable for bounded jobs.
package worker

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"regexp"
	"strconv"
	"strings"

	"needsim/protocol"
	"needsim/worker/engine"
	"needsim/worker/schema"
)

const Version = 1
const MaxIterations = 100000
const MaxEncounterSeconds = 600

var requestIdentifier = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)

// Job is a native simulation job, separate from the addon's character export.
type Job struct {
	WorkerVersion  int             `json:"worker_version"`
	RequestID      string          `json:"request_id"`
	EngineRevision string          `json:"engine_revision"`
	CharacterLevel int             `json:"character_level"`
	Input          json.RawMessage `json:"input"`
}

type nativeRequest struct {
	Type string `json:"type"`
	Raid *struct {
		Parties []struct {
			Players []struct {
				Name      string          `json:"name"`
				Race      string          `json:"race"`
				Equipment json.RawMessage `json:"equipment"`
				Rotation  *struct {
					Type string `json:"type"`
				} `json:"rotation"`
				APIVersion int    `json:"apiVersion"`
				Class      string `json:"class"`
			} `json:"players"`
		} `json:"parties"`
	} `json:"raid"`
	Encounter *struct {
		APIVersion        int     `json:"apiVersion"`
		Duration          float64 `json:"duration"`
		DurationVariation float64 `json:"durationVariation"`
		Targets           []struct {
			Level int `json:"level"`
		} `json:"targets"`
	} `json:"encounter"`
	SimOptions *struct {
		Iterations          int    `json:"iterations"`
		RandomSeed          string `json:"randomSeed"`
		IsTest              bool   `json:"isTest"`
		Debug               bool   `json:"debug"`
		DebugFirstIteration bool   `json:"debugFirstIteration"`
		SaveAllValues       bool   `json:"saveAllValues"`
		Interactive         bool   `json:"interactive"`
	} `json:"simOptions"`
}

type validatedJob struct {
	job        Job
	native     []byte
	player     string
	iterations int
	// tank marks a tanking spec, whose results also carry threat and damage taken.
	tank bool
}

func ReadJob(reader io.Reader) (*Job, *protocol.Error) {
	var job Job
	if err := protocol.DecodeObject(reader, &job); err != nil {
		return nil, err
	}
	if _, err := validateJob(&job); err != nil {
		return nil, err
	}
	return &job, nil
}

func validateJob(job *Job) (*validatedJob, *protocol.Error) {
	if job == nil {
		return nil, problem("invalid_simulation_request", "A worker job is required.")
	}
	if job.WorkerVersion != Version {
		return nil, problem("unsupported_worker_version", "Expected worker_version 1. Supply a native worker job, not an addon export.")
	}
	if !requestIdentifier.MatchString(job.RequestID) {
		return nil, problem("invalid_simulation_request", "request_id must be a 1–128 character identifier.")
	}
	lock, err := engine.Pinned()
	if err != nil {
		return nil, problem("worker_unavailable", err.Error())
	}
	if job.EngineRevision != lock.Revision {
		return nil, problem("engine_revision_mismatch", "Job engine_revision must match the pinned worker revision.")
	}
	if job.CharacterLevel != lock.CharacterLevel {
		return nil, problem("unsupported_character", "The installed engine supports level-60 jobs only.")
	}
	if len(job.Input) == 0 {
		return nil, problem("invalid_native_input", "input must contain a native RaidSimRequest.")
	}
	if len(job.Input) > protocol.MaxRequestBytes {
		return nil, problem("request_too_large", "Native input exceeds the 256 KiB limit.")
	}
	normalized, err := schema.Normalize(job.Input, lock.Revision)
	if err != nil {
		return nil, problem("invalid_native_input", "Invalid native simulator input: "+shortMessage(err.Error()))
	}
	var request nativeRequest
	if err := json.Unmarshal(normalized, &request); err != nil {
		return nil, problem("invalid_native_input", "Unsupported native input values: "+shortMessage(err.Error()))
	}
	if request.Type != "SimTypeIndividual" || request.Raid == nil || len(request.Raid.Parties) != 1 || len(request.Raid.Parties[0].Players) != 1 {
		return nil, problem("invalid_native_input", "A single-player individual simulation is required.")
	}
	player := request.Raid.Parties[0].Players[0]
	spec, nativePlayer := nativePlayerSpec(normalized, player.Class, lock.Revision)
	if strings.TrimSpace(player.Name) == "" || len(player.Name) > 128 || nativePlayer == nil {
		return nil, problem("unsupported_character", "A named player of a verified specialization ("+verifiedSummary()+") with explicit spec options is required.")
	}
	if player.APIVersion != lock.ProtoVersion {
		return nil, problem("invalid_native_input", "Player apiVersion must match the pinned schema version.")
	}
	if player.Race == "" || player.Race == "RaceUnknown" || len(player.Equipment) == 0 || player.Rotation == nil || player.Rotation.Type != "TypeAPL" {
		return nil, problem("invalid_native_input", "Specify a race, equipment, and an explicit APL rotation.")
	}
	if spec.ValidateOptions != nil {
		if failure := spec.ValidateOptions(nativePlayer); failure != nil {
			return nil, failure
		}
	}
	encounter := request.Encounter
	if encounter == nil || encounter.APIVersion != lock.ProtoVersion || len(encounter.Targets) < 1 || len(encounter.Targets) > maxTargets ||
		!finite(encounter.Duration) || encounter.Duration < 1 || encounter.Duration > MaxEncounterSeconds ||
		!finite(encounter.DurationVariation) || encounter.DurationVariation < 0 || encounter.DurationVariation > MaxEncounterSeconds {
		return nil, problem("invalid_native_input", fmt.Sprintf("Use 1–%d targets, the pinned encounter apiVersion, a duration of 1–%d seconds and a length variation of 0–%d seconds.", maxTargets, MaxEncounterSeconds, MaxEncounterSeconds))
	}
	for _, target := range encounter.Targets {
		if target.Level < 1 || target.Level > 73 {
			return nil, problem("invalid_native_input", "Every target needs a level between 1 and 73.")
		}
	}
	options := request.SimOptions
	if options == nil || options.Iterations < 3 || options.Iterations > MaxIterations || !options.IsTest ||
		options.Debug || options.DebugFirstIteration || options.SaveAllValues || options.Interactive {
		return nil, problem("invalid_native_input", fmt.Sprintf("Use 3–%d iterations, isTest true, and disable debug, saveAllValues, and interactive modes.", MaxIterations))
	}
	seed, seedError := strconv.ParseInt(options.RandomSeed, 10, 64)
	if seedError != nil || seed == 0 {
		return nil, problem("invalid_native_input", "Specify a nonzero 64-bit randomSeed so the run can be reproduced.")
	}
	copy := *job
	copy.Input = append(json.RawMessage(nil), normalized...)
	return &validatedJob{job: copy, native: normalized, player: player.Name, iterations: options.Iterations, tank: spec.Tank}, nil
}

func problem(code, message string) *protocol.Error {
	return &protocol.Error{Code: code, Message: message}
}
func finite(value float64) bool { return !math.IsNaN(value) && !math.IsInf(value, 0) }
func shortMessage(message string) string {
	runes := []rune(message)
	if len(runes) > 512 {
		return string(runes[:512]) + "…"
	}
	return message
}

// nativePlayerSpec finds the verified specialization of the single player in a
// normalized native request, together with the player's raw fields.
func nativePlayerSpec(normalized []byte, class, revision string) (specDefinition, map[string]json.RawMessage) {
	var raw struct {
		Raid struct {
			Parties []struct {
				Players []map[string]json.RawMessage `json:"players"`
			} `json:"parties"`
		} `json:"raid"`
	}
	if json.Unmarshal(normalized, &raw) != nil || len(raw.Raid.Parties) != 1 || len(raw.Raid.Parties[0].Players) != 1 {
		return specDefinition{}, nil
	}
	player := raw.Raid.Parties[0].Players[0]
	var talentsString string
	_ = json.Unmarshal(player["talentsString"], &talentsString)
	spec, ok := specForNativePlayer(class, player)
	if !ok {
		return specDefinition{}, nil
	}
	return spec, player
}
