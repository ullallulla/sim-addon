package store

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// lockDirectory makes one service own a data directory. Ownership is an operating
// system lock on the file ".lock" (flock on Unix, LockFileEx on Windows), which the
// system releases when the owning process exits for any reason. So a crash or power
// loss never blocks the next start, and a reused process ID can never look like an
// owner. The file also holds the owner's process ID, but only for messages.
//
// The file itself is never removed: deleting it while another process has it open
// would let two processes lock two different files of the same name.
func lockDirectory(dir string) (func(), error) {
	file, err := os.OpenFile(filepath.Join(dir, ".lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	held, err := tryLockFile(file)
	if err != nil {
		file.Close()
		return nil, fmt.Errorf("could not lock data directory %s: %w", dir, err)
	}
	if held {
		pid := lockOwner(file)
		file.Close()
		if pid > 0 {
			return nil, fmt.Errorf("data directory %s is in use by another needsim service (process %d); stop it or choose another -data-dir", dir, pid)
		}
		return nil, fmt.Errorf("data directory %s is in use by another needsim service; stop it or choose another -data-dir", dir)
	}
	// Ownership is the lock; the PID is a label, so failing to write it is not fatal.
	if file.Truncate(0) == nil {
		_, _ = file.WriteAt([]byte(strconv.Itoa(os.Getpid())+"\n"), 0)
	}
	return func() {
		_ = file.Truncate(0)
		_ = unlockFile(file)
		_ = file.Close()
	}, nil
}

// lockOwner reads the process ID an owner wrote, or 0.
func lockOwner(file *os.File) int {
	buffer := make([]byte, 32)
	n, _ := file.ReadAt(buffer, 0)
	pid, err := strconv.Atoi(strings.TrimSpace(string(buffer[:n])))
	if err != nil || pid <= 0 {
		return 0
	}
	return pid
}

// InUse reports whether a running service owns dir, and its process ID when known
// (0 otherwise). It takes the lock only to test it and releases it at once.
func InUse(dir string) (int, bool) {
	file, err := os.OpenFile(filepath.Join(dir, ".lock"), os.O_RDWR, 0)
	if err != nil {
		return 0, false // no service has ever owned dir, or it cannot be checked
	}
	defer file.Close()
	held, err := tryLockFile(file)
	if err != nil {
		return 0, false
	}
	if !held {
		_ = unlockFile(file)
		return 0, false
	}
	return lockOwner(file), true
}
