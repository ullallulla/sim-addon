package worker

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPruneArtifactsKeepsNewestAndIgnoresOthers(t *testing.T) {
	base := t.TempDir()
	start := time.Now().Add(-time.Hour)
	for i := 0; i < 5; i++ {
		dir := filepath.Join(base, fmt.Sprintf("run-%d", i))
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		stamp := start.Add(time.Duration(i) * time.Minute)
		if err := os.Chtimes(dir, stamp, stamp); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(base, "other"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, "run-file"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	pruneArtifacts(base, "run-", 2)
	for i, want := range []bool{false, false, false, true, true} {
		_, err := os.Stat(filepath.Join(base, fmt.Sprintf("run-%d", i)))
		if (err == nil) != want {
			t.Fatalf("run-%d exists=%v, want %v", i, err == nil, want)
		}
	}
	for _, name := range []string{"other", "run-file"} {
		if _, err := os.Stat(filepath.Join(base, name)); err != nil {
			t.Fatalf("%s must not be pruned: %v", name, err)
		}
	}
	pruneArtifacts(filepath.Join(base, "missing"), "run-", 1) // must not panic
}

func TestRunsGoToTheArtifactsDirectory(t *testing.T) {
	t.Setenv("NEEDSIM_TEST_ENGINE", "success")
	runner := helperRunner(t)
	runner.artifacts = t.TempDir()
	result, err := runner.Run(context.Background(), fixtureJob(t))
	if err != nil {
		t.Fatal(err)
	}
	runs := filepath.Join(runner.artifacts, "runs") + string(filepath.Separator)
	for _, path := range []string{result.Artifacts.Input, result.Artifacts.Result, result.Artifacts.Job, result.Artifacts.Log} {
		if !strings.HasPrefix(path, runs) {
			t.Fatalf("%s is not under %s", path, runs)
		}
		if _, err := os.Stat(path); err != nil {
			t.Fatal(err)
		}
	}
}

// Builds before the artifacts directory wrote runs next to each engine. Those
// folders, for every built revision, are removed; nothing else in the cache is.
func TestOldEngineArtifactsAreRemoved(t *testing.T) {
	cache := t.TempDir()
	current := filepath.Join(cache, "forever", "aaaa", "build", "linux-amd64")
	old := filepath.Join(cache, "forever", "bbbb", "build", "windows-amd64")
	write := func(path string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, engine := range []string{current, old} {
		write(filepath.Join(engine, "wowsimcli"))
		write(filepath.Join(engine, "runs", "run-1", "result.json"))
		write(filepath.Join(engine, "comparisons", "comparison-1", "summary.json"))
		write(filepath.Join(engine, "smoke", "run-1", "result.json")) // the engine check's own runs stay
	}
	write(filepath.Join(old, "runs", "notes.txt")) // not NeedSim's: kept, with its folder

	removeEngineArtifacts(cache, current)

	for _, engine := range []string{current, old} {
		for _, gone := range []string{"runs/run-1", "comparisons"} {
			if _, err := os.Stat(filepath.Join(engine, filepath.FromSlash(gone))); !os.IsNotExist(err) {
				t.Fatalf("%s/%s must be removed: %v", engine, gone, err)
			}
		}
		for _, kept := range []string{"wowsimcli", "smoke/run-1/result.json"} {
			if _, err := os.Stat(filepath.Join(engine, filepath.FromSlash(kept))); err != nil {
				t.Fatalf("%s/%s must be kept: %v", engine, kept, err)
			}
		}
	}
	if _, err := os.Stat(filepath.Join(current, "runs")); !os.IsNotExist(err) {
		t.Fatalf("an emptied runs folder must be removed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(old, "runs", "notes.txt")); err != nil {
		t.Fatalf("a file NeedSim did not write must be kept: %v", err)
	}
	removeEngineArtifacts("", filepath.Join(cache, "missing")) // must not panic
}
