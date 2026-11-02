// Command engine-bump moves the repository to a new WoWSims Forever revision and reports what that changed.
//
//	go run ./scripts/engine-bump -revision <40-hex commit>
//
// It does the mechanical steps of docs/RELEASING.md ("Updating the simulator engine") on a new git branch, never
// discarding anything: pin the revision and its input checksums, build the engine, regenerate the schema, talent
// mapping, class rules, reference fixtures and golden files, run every test, and write a report saying whether the
// bump was routine or needs attention, which recorded upstream lines stopped matching, and which upstream rotations
// no fixture uses. Nothing is committed. To abandon a bump: git switch main, then delete the branch.
package main

import (
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"
)

func main() {
	flags := flag.NewFlagSet("engine-bump", flag.ExitOnError)
	revision := flags.String("revision", "", "the upstream commit to move to (40 hex characters)")
	cache := flags.String("cache-dir", ".cache/engines", "engine cache")
	noBranch := flags.Bool("no-branch", false, "work on the current branch instead of creating engine-bump-<revision>")
	report := flags.String("report", "", "where to write the report (default: <cache-dir>/bump-<revision>.md)")
	plan := flags.Bool("plan", false, "print the steps without running any")
	flags.Parse(os.Args[1:])
	if flags.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "engine-bump takes only flags")
		os.Exit(2)
	}
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-stop
		fmt.Fprintln(os.Stderr, "\nInterrupted. The branch and any changes made so far are left as they are.")
		os.Exit(130)
	}()
	options := options{Revision: *revision, Cache: *cache, NoBranch: *noBranch, Report: *report, PlanOnly: *plan}
	os.Exit(execute(options, systemRunner{}, os.Stdout, os.Stderr))
}
