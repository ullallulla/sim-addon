// Command reference-fixtures rebuilds the reference fixtures in worker/fixtures from the upstream WoWSims Forever
// source and reports what a revision changes. Without -write it only reports (and exits 1 if any fixture's content
// changed), so it is safe to run against a new revision before deciding to move to it.
//
//	go run ./scripts/reference-fixtures                       # the pinned revision's source: should say "unchanged"
//	go run ./scripts/reference-fixtures -source DIR -revision SHA          # a newer checkout
//	                                    -engine BIN  # and the engine built from it, which reads upstream's SIML files
//	go run ./scripts/reference-fixtures -source DIR -revision SHA -write   # rewrite the fixtures and provenance
//
// After writing, run the engine-gated tests (NEEDSIM_ENGINE_CACHE=... go test ./...): the recorded upstream lines
// they check are what says the fixtures still reproduce the engine's own numbers. See docs/RELEASING.md.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"needsim/worker/engine"
	"needsim/worker/refgen"
)

func main() {
	flags := flag.NewFlagSet("reference-fixtures", flag.ExitOnError)
	cache := flags.String("engine-cache", engine.InstalledCacheDir(), "engine cache holding the pinned revision's source")
	source := flags.String("source", "", "upstream source tree (default: the pinned revision's, from the engine cache)")
	revision := flags.String("revision", "", "the revision the source is (default: the pinned one)")
	directory := flags.String("dir", filepath.Join("worker", "fixtures"), "fixture directory")
	write := flags.Bool("write", false, "rewrite the fixtures and their provenance")
	only := flags.String("only", "", "one fixture name")
	binary := flags.String("engine", "", "engine binary built from the source, which reads its SIML files (default: the pinned build, when -source is not set)")
	_ = flags.Parse(os.Args[1:])

	lock, err := engine.Pinned()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	if *revision == "" {
		*revision = lock.Revision
	}
	if *source == "" {
		*source = filepath.Join(*cache, "forever", lock.Revision, "source")
		if *binary == "" {
			manifest, err := engine.Installed(context.Background(), engine.BuildOptions{CacheDir: *cache})
			if err != nil {
				fmt.Fprintln(os.Stderr, "the pinned engine is not built (run needsim engine build):", err)
				os.Exit(2)
			}
			*binary = manifest.BinaryPath
		}
	}
	outcomes, err := refgen.Run(refgen.Options{Source: *source, Revision: *revision, Engine: *binary, Dir: *directory, Write: *write, Only: *only})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	changed := 0
	for _, outcome := range outcomes {
		fmt.Printf("%-24s %s\n", outcome.Name, outcome.Status)
		for _, change := range outcome.Changes {
			fmt.Printf("    content: %s\n", change)
		}
		for _, change := range outcome.SourceChanges {
			fmt.Printf("    upstream: %s\n", change)
		}
		if outcome.Status == "changed" || outcome.Status == "new" || len(outcome.SourceChanges) > 0 {
			changed++
		}
	}
	if changed > 0 {
		verb := "differ"
		if *write {
			verb = "were rewritten"
		}
		fmt.Printf("\n%d of %d fixtures %s from what the source gives. Review the constants in worker/refgen/recipes.go against the upstream files listed, then run the engine-gated tests.\n", changed, len(outcomes), verb)
		if !*write {
			os.Exit(1)
		}
	}
}
