//go:build !windows

package store

import (
	"errors"
	"os"
	"syscall"
)

// tryLockFile takes an exclusive lock on file without waiting. held reports that
// another open file (in this or another process) already has it.
func tryLockFile(file *os.File) (held bool, err error) {
	err = syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return true, nil
	}
	return false, err
}

func unlockFile(file *os.File) error {
	return syscall.Flock(int(file.Fd()), syscall.LOCK_UN)
}
