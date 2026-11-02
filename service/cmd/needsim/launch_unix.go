//go:build !windows

package main

import (
	"os"
	"syscall"
)

// execVersion replaces this process with the active version's executable.
func execVersion(target string, args []string) error {
	return syscall.Exec(target, append([]string{target}, args...), append(os.Environ(), "NEEDSIM_LAUNCHED=1"))
}
