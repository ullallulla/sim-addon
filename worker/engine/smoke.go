package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

const SmokeIterations = 100

type SmokeResult struct {
	Status         string  `json:"status"`
	Revision       string  `json:"revision"`
	Target         string  `json:"target"`
	CharacterLevel int     `json:"character_level"`
	Player         string  `json:"player"`
	Iterations     int     `json:"iterations"`
	DPS            float64 `json:"dps"`
	DPSStdev       float64 `json:"dps_stdev"`
	RequestSHA256  string  `json:"request_sha256"`
	RequestPath    string  `json:"request_path"`
	ResultPath     string  `json:"result_path"`
	LogPath        string  `json:"log_path"`
}

func Smoke(ctx context.Context, options BuildOptions, log io.Writer) (*SmokeResult, error) {
	if log == nil {
		log = io.Discard
	}
	if options.Target != runtime.GOOS+"/"+runtime.GOARCH {
		return nil, fmt.Errorf("smoke checks execute on the native platform; use -target %s/%s", runtime.GOOS, runtime.GOARCH)
	}
	lock, err := Pinned()
	if err != nil {
		return nil, err
	}
	p, err := buildPaths(options, lock)
	if err != nil {
		return nil, err
	}
	m, err := readManifest(p, lock, options.Target)
	if err != nil {
		return nil, err
	}
	if err := verifyInputs(p.source, lock); err != nil {
		return nil, err
	}
	env := buildEnv(p.cache, runtime.GOOS, runtime.GOARCH)
	version, err := capture(ctx, p.source, env, p.binary, "version")
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(version) != lock.Revision {
		return nil, fmt.Errorf("worker version does not match the pinned revision")
	}
	input, err := smokeInput(p.source, lock)
	if err != nil {
		return nil, err
	}
	smokeDir := filepath.Join(p.output, "smoke")
	if err := os.MkdirAll(smokeDir, 0755); err != nil {
		return nil, err
	}
	// Every invocation gets a new directory so an old successful result cannot
	// hide a failure that exits without writing output.
	runDir, err := os.MkdirTemp(smokeDir, "run-")
	if err != nil {
		return nil, err
	}
	inputPath := filepath.Join(runDir, "request.json")
	outputPath := filepath.Join(runDir, "result.json")
	logPath := filepath.Join(runDir, "engine.log")
	if err := os.WriteFile(inputPath, append(input, '\n'), 0644); err != nil {
		return nil, err
	}
	engineLog, err := os.Create(logPath)
	if err != nil {
		return nil, err
	}
	defer engineLog.Close()
	if err := run(ctx, m.SourcePath, env, io.MultiWriter(log, engineLog), p.binary, "sim", "--infile", inputPath, "--outfile", outputPath); err != nil {
		return nil, err
	}
	output, err := os.ReadFile(outputPath)
	if err != nil {
		return nil, fmt.Errorf("engine did not write a result: %w", err)
	}
	result, err := checkSmokeOutput(output)
	if err != nil {
		return nil, fmt.Errorf("Warrior smoke check failed (see %s): %w", logPath, err)
	}
	digest := sha256.Sum256(append(input, '\n'))
	result.Revision, result.Target, result.CharacterLevel = lock.Revision, options.Target, lock.CharacterLevel
	result.RequestPath, result.ResultPath, result.LogPath = inputPath, outputPath, logPath
	result.RequestSHA256 = hex.EncodeToString(digest[:])
	if err := writeJSON(filepath.Join(runDir, "summary.json"), result); err != nil {
		return nil, err
	}
	return result, nil
}

func smokeInput(source string, lock Lock) ([]byte, error) {
	gear, err := os.ReadFile(filepath.Join(source, filepath.FromSlash(lock.GearPath)))
	if err != nil {
		return nil, err
	}
	rotation, err := os.ReadFile(filepath.Join(source, filepath.FromSlash(lock.RotationPath)))
	if err != nil {
		return nil, err
	}
	stats := make([]float64, 28)
	stats[14], stats[27] = 320, 3731 // Attack power and armor from upstream's default target.
	player := map[string]any{
		"apiVersion": lock.ProtoVersion, "name": "NeedSim Fury reference", "race": "RaceOrc", "class": "ClassWarrior",
		"equipment": json.RawMessage(gear), "talentsString": lock.WarriorTalents, "rotation": json.RawMessage(rotation),
		"profession1": "Engineering", "profession2": "Blacksmithing", "distanceFromTarget": 0,
		"dpsWarrior": map[string]any{"options": map[string]any{"classOptions": map[string]any{
			"defaultStance": "WarriorStanceBerserker", "useBattleShout": true}}},
		"consumables": map[string]any{"resourcePotId": 13442, "foodId": 20452, "explosiveId": 260814,
			"mhImbueId": 12643, "ohImbueId": 12404, "elixirIds": []int{13452}, "extraIds": []int{10646, 12451, 12460, 5206, 8410}},
	}
	return json.MarshalIndent(map[string]any{
		"type": "SimTypeIndividual",
		"raid": map[string]any{"parties": []any{map[string]any{"players": []any{player}}}},
		"encounter": map[string]any{"apiVersion": lock.ProtoVersion, "duration": 60, "durationVariation": 0,
			"executeProportion20": 0.2, "targets": []any{map[string]any{"level": 63,
				"stats": stats, "swingSpeed": 2, "minBaseDamage": 2601, "parryHaste": true, "canCrush": true, "damageSpread": 0.5}}},
		// isTest makes the upstream concurrent runner use three splits instead of
		// one per detected CPU, giving a stable small smoke workload.
		"simOptions": map[string]any{"iterations": SmokeIterations, "randomSeed": "101", "isTest": true},
	}, "", "  ")
}

func checkSmokeOutput(data []byte) (*SmokeResult, error) {
	type distribution struct {
		Avg   float64 `json:"avg"`
		Stdev float64 `json:"stdev"`
	}
	type player struct {
		Name string       `json:"name"`
		DPS  distribution `json:"dps"`
	}
	var result struct {
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
		Iterations int `json:"iterationsDone"`
		Raid       struct {
			DPS     distribution `json:"dps"`
			Parties []struct {
				Players []player `json:"players"`
			} `json:"parties"`
		} `json:"raidMetrics"`
	}
	if err := json.Unmarshal(data, &result); err != nil {
		return nil, fmt.Errorf("invalid engine result JSON: %w", err)
	}
	if result.Error != nil {
		return nil, fmt.Errorf("engine reported an error: %s", result.Error.Message)
	}
	if result.Iterations != SmokeIterations || len(result.Raid.Parties) != 1 || len(result.Raid.Parties[0].Players) != 1 {
		return nil, fmt.Errorf("expected %d completed iterations for one Warrior", SmokeIterations)
	}
	warrior := result.Raid.Parties[0].Players[0]
	if warrior.Name != "NeedSim Fury reference" || !positiveFinite(warrior.DPS.Avg) || !positiveFinite(result.Raid.DPS.Avg) ||
		math.IsNaN(warrior.DPS.Stdev) || math.IsInf(warrior.DPS.Stdev, 0) || warrior.DPS.Stdev < 0 {
		return nil, fmt.Errorf("result does not contain finite positive Warrior DPS")
	}
	return &SmokeResult{Status: "ok", Player: warrior.Name, Iterations: result.Iterations, DPS: warrior.DPS.Avg, DPSStdev: warrior.DPS.Stdev}, nil
}

func positiveFinite(value float64) bool {
	return value > 0 && !math.IsNaN(value) && !math.IsInf(value, 0)
}
