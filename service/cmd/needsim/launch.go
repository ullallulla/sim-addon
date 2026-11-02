package main

import (
	"fmt"
	"os"
	"path/filepath"

	"needsim/service/update"
)

// launchActiveVersion lets the executable a user starts (the one in the install
// folder, which an update never replaces) hand over to the version an update made
// current. Executables inside versions/ run themselves, and so does a development
// build or an install that was never updated.
func launchActiveVersion() {
	if os.Getenv("NEEDSIM_LAUNCHED") != "" {
		return
	}
	executable, err := os.Executable()
	if err != nil {
		return
	}
	if resolved, err := filepath.EvalSymlinks(executable); err == nil {
		executable = resolved
	}
	install := update.FindInstall(executable)
	if filepath.Dir(executable) != install.Root {
		return
	}
	current := install.Current()
	if current == "" {
		return
	}
	target := install.Executable(current)
	if _, err := os.Stat(target); err != nil {
		fmt.Fprintf(os.Stderr, "Version %s is selected but missing; running the version in this folder instead.\n", current)
		return
	}
	if err := execVersion(target, os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "Could not start version %s (%v); running the version in this folder instead.\n", current, err)
	}
}
