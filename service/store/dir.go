package store

import (
	"os"
	"path/filepath"
	"runtime"
)

// DefaultDir is where the service keeps its database when -data-dir is not given:
// the user's application-data location, never a path relative to where the
// service happened to start.
func DefaultDir() string {
	switch runtime.GOOS {
	case "windows":
		if base := os.Getenv("LocalAppData"); base != "" {
			return filepath.Join(base, "needsim")
		}
	case "darwin":
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, "Library", "Application Support", "needsim")
		}
	default:
		if base := os.Getenv("XDG_DATA_HOME"); base != "" && filepath.IsAbs(base) {
			return filepath.Join(base, "needsim")
		}
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, ".local", "share", "needsim")
		}
	}
	return filepath.Join(os.TempDir(), "needsim")
}
