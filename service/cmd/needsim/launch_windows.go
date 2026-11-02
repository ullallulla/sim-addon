//go:build windows

package main

import (
	"os"
	"os/exec"
)

// execVersion runs the active version's executable as a child with this process's
// console and exits with its status; Windows cannot replace a running process.
func execVersion(target string, args []string) error {
	command := exec.Command(target, args...)
	command.Stdin, command.Stdout, command.Stderr = os.Stdin, os.Stdout, os.Stderr
	command.Env = append(os.Environ(), "NEEDSIM_LAUNCHED=1")
	err := command.Run()
	if exit, ok := err.(*exec.ExitError); ok {
		os.Exit(exit.ExitCode())
	}
	if err != nil {
		return err
	}
	os.Exit(0)
	return nil
}
