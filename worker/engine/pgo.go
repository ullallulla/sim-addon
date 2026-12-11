package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"

	"needsim/worker/fixtures"
)

const pgoProfileIterations = 600

// canRunHostPGO reports whether the target engine binary can be executed on this
// host to collect a Go Profile-Guided Optimization (PGO) CPU profile.
func canRunHostPGO(target string) bool {
	return target == runtime.GOOS+"/"+runtime.GOARCH
}

// pgoWorkloadInputs returns representative native RaidSimRequest payloads across
// all 9 classes whose pinned revision matches lock.Revision, falling back to the
// upstream Fury smoke input if fixtures have not been regenerated for a new pin.
func pgoWorkloadInputs(source string, lock Lock) ([][]byte, error) {
	candidates := []string{
		fixtures.WarriorFury(),
		fixtures.Rogue(),
		fixtures.Hunter("default"),
		fixtures.Mage("arcane"),
		fixtures.Warlock("destro"),
		fixtures.PriestShadow(),
		fixtures.ShamanEnhancement(),
		fixtures.Retribution("retribution"),
		fixtures.DruidFeralCat(),
	}
	var inputs [][]byte
	for _, raw := range candidates {
		if raw == "" {
			continue
		}
		var job struct {
			EngineRevision string          `json:"engine_revision"`
			Input          json.RawMessage `json:"input"`
		}
		if err := json.Unmarshal([]byte(raw), &job); err != nil {
			continue
		}
		if job.EngineRevision == lock.Revision && len(job.Input) > 0 {
			inputs = append(inputs, job.Input)
		}
	}
	if len(inputs) > 0 {
		return inputs, nil
	}
	fallback, err := smokeInput(source, lock)
	if err != nil {
		return nil, err
	}
	return [][]byte{fallback}, nil
}

// collectPGOProfile runs bulkBinary's pgo-profile subcommand across representative
// class simulations and returns the path to the resulting CPU pprof file along
// with a cleanup function for its temporary directory.
func collectPGOProfile(ctx context.Context, p paths, lock Lock, bulkBinary string, log io.Writer) (string, func(), error) {
	inputs, err := pgoWorkloadInputs(p.source, lock)
	if err != nil {
		return "", func() {}, fmt.Errorf("prepare PGO workload: %w", err)
	}
	tmpDir, err := os.MkdirTemp(p.output, "pgo-*")
	if err != nil {
		return "", func() {}, err
	}
	cleanup := func() { _ = os.RemoveAll(tmpDir) }

	profilePath := filepath.Join(tmpDir, "default.pgo")
	args := []string{"pgo-profile", "--out", profilePath, "--iterations", strconv.Itoa(pgoProfileIterations)}
	for i, input := range inputs {
		reqPath := filepath.Join(tmpDir, fmt.Sprintf("spec-%d.json", i))
		if err := os.WriteFile(reqPath, input, 0600); err != nil {
			cleanup()
			return "", func() {}, err
		}
		args = append(args, reqPath)
	}

	profileThreads := min(8, max(2, runtime.NumCPU()))
	profileEnv := setEnv(os.Environ(), map[string]string{
		"GOMAXPROCS": strconv.Itoa(profileThreads),
		"GOGC":       "400",
	})
	fmt.Fprintf(log, "Collecting Go PGO CPU profile across %d class specs (%d fights each)...\n", len(inputs), pgoProfileIterations)
	if err := run(ctx, p.source, profileEnv, log, bulkBinary, args...); err != nil {
		cleanup()
		return "", func() {}, fmt.Errorf("collect PGO profile: %w", err)
	}
	info, err := os.Stat(profilePath)
	if err != nil || info.Size() == 0 {
		cleanup()
		return "", func() {}, fmt.Errorf("PGO profile was empty or missing")
	}
	return profilePath, cleanup, nil
}
