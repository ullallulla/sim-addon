package worker

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// A comparison creates up to three runs (a baseline and two placements), so runs keep three times as many directories as
// comparisons. Direct simulations also create runs, so a comparison's run
// directories can be pruned earlier than its own comparison.json/summary.json.
// At about 0.2 MB a run, the limits hold the folders to roughly 35 MB.
const (
	RetainedComparisons = 50
	retainedRuns        = 3 * RetainedComparisons
)

// pruneArtifacts removes the oldest prefix-named directories beyond keep. Call
// it only while holding the worker reservation so no active run is removed.
// Failures are ignored: pruning is housekeeping and must not fail a simulation.
func pruneArtifacts(base, prefix string, keep int) {
	entries, err := os.ReadDir(base)
	if err != nil {
		return
	}
	type directory struct {
		name string
		time int64
	}
	var directories []directory
	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), prefix) {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		directories = append(directories, directory{entry.Name(), info.ModTime().UnixNano()})
	}
	if len(directories) <= keep {
		return
	}
	sort.Slice(directories, func(i, j int) bool {
		if directories[i].time != directories[j].time {
			return directories[i].time < directories[j].time
		}
		return directories[i].name < directories[j].name
	})
	for _, old := range directories[:len(directories)-keep] {
		_ = os.RemoveAll(filepath.Join(base, old.name))
	}
}

func (r *Runner) pruneArtifacts() {
	root := r.artifactRoot()
	pruneArtifacts(filepath.Join(root, "runs"), "run-", retainedRuns)
	pruneArtifacts(filepath.Join(root, "comparisons"), "comparison-", RetainedComparisons)
	pruneArtifacts(filepath.Join(root, "bulk"), "bulk-", RetainedComparisons)
}

// removeEngineArtifacts deletes the run and comparison folders that builds before
// Config.ArtifactsDir wrote next to engine executables: the connected engine's, and
// every other built revision's in the same cache, which nothing pruned once a newer
// engine was in use. Only NeedSim's own prefix-named folders are removed, and the
// runs/ or comparisons/ folder itself only once it is empty. Failures are ignored.
func removeEngineArtifacts(cacheDir, engineDir string) {
	engines := []string{engineDir}
	if cacheDir != "" {
		others, _ := filepath.Glob(filepath.Join(cacheDir, "forever", "*", "build", "*"))
		engines = append(engines, others...)
	}
	for _, dir := range engines {
		for folder, prefix := range map[string]string{"runs": "run-", "comparisons": "comparison-"} {
			base := filepath.Join(dir, folder)
			entries, err := os.ReadDir(base)
			if err != nil {
				continue
			}
			for _, entry := range entries {
				if entry.IsDir() && strings.HasPrefix(entry.Name(), prefix) {
					_ = os.RemoveAll(filepath.Join(base, entry.Name()))
				}
			}
			_ = os.Remove(base) // only succeeds when empty
		}
	}
}
