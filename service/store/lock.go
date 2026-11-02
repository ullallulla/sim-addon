package store

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
)

// lockDirectory makes one service own a data directory. The lock file holds the
// owner's process ID; a file left by a crashed service is taken over because its
// owner is gone, so a crash never blocks the next start.
func lockDirectory(dir string) (func(), error) {
	path := filepath.Join(dir, ".lock")
	for attempt := 0; attempt < 2; attempt++ {
		file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			fmt.Fprintln(file, os.Getpid())
			file.Close()
			return func() { os.Remove(path) }, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return nil, err
		}
		data, readErr := os.ReadFile(path)
		pid, parseErr := strconv.Atoi(strings.TrimSpace(string(data)))
		if readErr == nil && parseErr == nil && pid != os.Getpid() && processAlive(pid) {
			return nil, fmt.Errorf("data directory %s is in use by another needsim service (process %d); stop it or choose another -data-dir", dir, pid)
		}
		os.Remove(path) // stale: the owner is gone
	}
	return nil, fmt.Errorf("could not lock data directory %s", dir)
}

func processAlive(pid int) bool {
	process, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	if runtime.GOOS == "windows" {
		return true // FindProcess opens the process on Windows, so success means it exists
	}
	return process.Signal(syscall.Signal(0)) == nil
}

// InUse reports whether another live service owns dir, and which process.
func InUse(dir string) (int, bool) {
	data, err := os.ReadFile(filepath.Join(dir, ".lock"))
	if err != nil {
		return 0, false
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || pid == os.Getpid() || !processAlive(pid) {
		return 0, false
	}
	return pid, true
}
