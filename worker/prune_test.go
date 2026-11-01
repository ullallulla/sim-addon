package worker

import (
	"fmt"
	"os"
	"path/filepath"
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
