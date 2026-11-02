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
const (
	retainedComparisons = 100
	retainedRuns        = 3 * retainedComparisons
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
	root := filepath.Dir(r.manifest.BinaryPath)
	pruneArtifacts(filepath.Join(root, "runs"), "run-", retainedRuns)
	pruneArtifacts(filepath.Join(root, "comparisons"), "comparison-", retainedComparisons)
}
