package update

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

// Limits on what a package may unpack to.
const (
	maxFiles        = 5000
	maxFileBytes    = 200 * 1024 * 1024
	maxUnpackedSize = 600 * 1024 * 1024
)

// Install is a NeedSim installation: a folder holding the version it was unpacked
// as (the base) and, after updates, a versions/ folder with one folder per
// installed version. The file "current" names the version to run; absent means the
// base. "history" lists the versions in the order they were made current.
type Install struct{ Root string }

// FindInstall locates the installation an executable belongs to: the folder holding
// versions/, which is the executable's folder or, for an executable inside
// versions/<v>/, the folder above that.
func FindInstall(executable string) Install {
	dir := filepath.Dir(executable)
	if filepath.Base(filepath.Dir(dir)) == "versions" {
		return Install{Root: filepath.Dir(filepath.Dir(dir))}
	}
	return Install{Root: dir}
}

// BaseVersion is the version the installation was first unpacked as.
func (i Install) BaseVersion() string {
	data, _ := os.ReadFile(filepath.Join(i.Root, "VERSION"))
	return strings.TrimSpace(string(data))
}

// Current is the version that should run, or "" if only the base is installed.
func (i Install) Current() string {
	data, _ := os.ReadFile(filepath.Join(i.Root, "current"))
	return strings.TrimSpace(string(data))
}

func (i Install) versionDir(v string) string { return filepath.Join(i.Root, "versions", v) }

// Dir is the directory holding a version ("" means the base install).
func (i Install) Dir(v string) string {
	if v == "" {
		return i.Root
	}
	return i.versionDir(v)
}

// AddonDir is the WoW addon folder bundled with a version ("" means the base install).
func (i Install) AddonDir(v string) string {
	return filepath.Join(i.Dir(v), "addon", "NeedSim")
}

// AddonChanged reports whether the bundled addon/NeedSim files differ between two
// installed versions. Returns false if the target version does not bundle an addon.
func (i Install) AddonChanged(fromVersion, toVersion string) bool {
	toFiles, err := hashDirectory(i.AddonDir(toVersion))
	if err != nil || len(toFiles) == 0 {
		return false
	}
	fromFiles, err := hashDirectory(i.AddonDir(fromVersion))
	if err != nil {
		return true
	}
	if len(fromFiles) != len(toFiles) {
		return true
	}
	for name, digest := range toFiles {
		if other, ok := fromFiles[name]; !ok || other != digest {
			return true
		}
	}
	return false
}

func hashDirectory(root string) (map[string][32]byte, error) {
	info, err := os.Stat(root)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, os.ErrNotExist
	}
	files := map[string][32]byte{}
	err = filepath.WalkDir(root, func(p string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil || entry.IsDir() {
			return walkErr
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		files[filepath.ToSlash(rel)] = sha256.Sum256(data)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return files, nil
}

// Executable is the path of the service binary for a version ("" means the base).
func (i Install) Executable(v string) string {
	name := "needsim"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	if v == "" {
		return filepath.Join(i.Root, name)
	}
	return filepath.Join(i.versionDir(v), name)
}

// Versions lists the installed update versions, oldest first.
func (i Install) Versions() []string {
	entries, _ := os.ReadDir(filepath.Join(i.Root, "versions"))
	var versions []string
	for _, entry := range entries {
		if entry.IsDir() && !strings.HasSuffix(entry.Name(), ".partial") {
			versions = append(versions, entry.Name())
		}
	}
	sort.Slice(versions, func(a, b int) bool { c, _ := Compare(versions[a], versions[b]); return c < 0 })
	return versions
}

// Installed reports whether versions/<v> holds a complete copy of a version, as
// Unpack leaves one: its executable and its engines folder. A rollback keeps the
// version it leaves installed, so a later update can switch back to it without
// downloading it again. Its package was verified against the signed manifest when
// it was unpacked, and the update checks again that it starts.
func (i Install) Installed(v string) bool {
	if _, err := parseVersion(v); err != nil {
		return false
	}
	if info, err := os.Stat(i.Executable(v)); err != nil || !info.Mode().IsRegular() {
		return false
	}
	info, err := os.Stat(filepath.Join(i.versionDir(v), "engines"))
	return err == nil && info.IsDir()
}

// Unpack extracts a package into versions/<version>, atomically: a failure leaves
// nothing behind. The package's single top-level folder is stripped.
func (i Install) Unpack(data []byte, v string) error {
	if _, err := parseVersion(v); err != nil {
		return err
	}
	archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return fmt.Errorf("the package is not a valid zip: %w", err)
	}
	if len(archive.File) == 0 || len(archive.File) > maxFiles {
		return errors.New("the package has an unreasonable number of files")
	}
	final := i.versionDir(v)
	if _, err := os.Stat(final); err == nil {
		return fmt.Errorf("version %s is already installed, but %s is not a complete copy; delete that folder and update again", v, final)
	}
	partial := final + ".partial"
	_ = os.RemoveAll(partial)
	if err := os.MkdirAll(partial, 0o755); err != nil {
		return err
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.RemoveAll(partial)
		}
	}()
	var total int64
	for _, file := range archive.File {
		relative, err := packagePath(file.Name)
		if err != nil {
			return err
		}
		if relative == "" {
			continue // the top-level folder itself
		}
		if file.FileInfo().Mode()&os.ModeSymlink != 0 || file.FileInfo().Mode()&os.ModeType != 0 && !file.FileInfo().IsDir() {
			return fmt.Errorf("the package contains a special file (%s)", file.Name)
		}
		destination := filepath.Join(partial, filepath.FromSlash(relative))
		if inside, err := filepath.Rel(partial, destination); err != nil || strings.HasPrefix(inside, "..") {
			return fmt.Errorf("the package tries to write outside its folder (%s)", file.Name)
		}
		if file.FileInfo().IsDir() {
			if err := os.MkdirAll(destination, 0o755); err != nil {
				return err
			}
			continue
		}
		if file.UncompressedSize64 > maxFileBytes {
			return fmt.Errorf("%s is larger than allowed", file.Name)
		}
		if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
			return err
		}
		written, err := extract(file, destination)
		if err != nil {
			return err
		}
		if total += written; total > maxUnpackedSize {
			return errors.New("the package unpacks to more than allowed")
		}
	}
	executable := filepath.Join(partial, filepath.Base(i.Executable(v)))
	if info, err := os.Stat(executable); err != nil || info.IsDir() {
		return errors.New("the package has no needsim executable")
	}
	if info, err := os.Stat(filepath.Join(partial, "engines")); err != nil || !info.IsDir() {
		return errors.New("the package has no engines folder")
	}
	if err := os.Rename(partial, final); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// packagePath turns an archive entry name into a safe relative slash path with the
// top-level folder removed ("" for the folder itself).
func packagePath(name string) (string, error) {
	clean := strings.TrimSuffix(name, "/")
	if clean == "" || strings.ContainsRune(name, '\\') || strings.ContainsRune(name, 0) || path.IsAbs(clean) || strings.Contains(clean, ":") {
		return "", fmt.Errorf("the package has an unsafe path (%q)", name)
	}
	for _, part := range strings.Split(clean, "/") {
		if part == ".." || part == "." || part == "" {
			return "", fmt.Errorf("the package has an unsafe path (%q)", name)
		}
	}
	_, rest, found := strings.Cut(clean, "/")
	if !found {
		return "", nil
	}
	return rest, nil
}

func extract(file *zip.File, destination string) (int64, error) {
	source, err := file.Open()
	if err != nil {
		return 0, err
	}
	defer source.Close()
	mode := os.FileMode(0o644)
	if file.Mode()&0o111 != 0 {
		mode = 0o755
	}
	target, err := os.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return 0, err
	}
	written, err := io.Copy(target, io.LimitReader(source, maxFileBytes+1))
	if closeErr := target.Close(); err == nil {
		err = closeErr
	}
	if err == nil && written > maxFileBytes {
		err = fmt.Errorf("%s is larger than allowed", file.Name)
	}
	return written, err
}

// Activate makes a version the one to run ("" returns to the base) and records it.
func (i Install) Activate(v string) error {
	if v != "" {
		if _, err := os.Stat(i.versionDir(v)); err != nil {
			return fmt.Errorf("version %s is not installed", v)
		}
	}
	history := i.history()
	if len(history) == 0 || history[len(history)-1] != v {
		history = append(history, v)
	}
	if err := i.writeHistory(history); err != nil {
		return err
	}
	return writeAtomic(filepath.Join(i.Root, "current"), []byte(v+"\n"))
}

// baseMarker stands for the base version in the history file.
const baseMarker = "base"

func (i Install) history() []string {
	data, _ := os.ReadFile(filepath.Join(i.Root, "history"))
	var history []string
	for _, line := range strings.Split(string(data), "\n") {
		switch line = strings.TrimSpace(line); line {
		case "":
		case baseMarker:
			history = append(history, "")
		default:
			history = append(history, line)
		}
	}
	if len(history) == 0 {
		return []string{""} // the base was the first version in use
	}
	return history
}

func (i Install) writeHistory(history []string) error {
	lines := make([]string, len(history))
	for n, v := range history {
		lines[n] = v
		if v == "" {
			lines[n] = baseMarker
		}
	}
	return writeAtomic(filepath.Join(i.Root, "history"), []byte(strings.Join(lines, "\n")+"\n"))
}

// Rollback returns to the version that was current before the present one and
// reports which it chose ("" is the base). The versions it leaves are dropped from
// the history, so a later rollback goes further back instead of forward again.
func (i Install) Rollback() (string, error) {
	current := i.Current()
	history := i.history()
	position := -1
	for n := len(history) - 1; n >= 0; n-- {
		if history[n] == current {
			position = n
			break
		}
	}
	for n := position - 1; n >= 0; n-- {
		if history[n] != "" {
			if _, err := os.Stat(i.versionDir(history[n])); err != nil {
				continue // pruned
			}
		}
		if err := i.writeHistory(history[:n+1]); err != nil {
			return "", err
		}
		if err := writeAtomic(filepath.Join(i.Root, "current"), []byte(history[n]+"\n")); err != nil {
			return "", err
		}
		return history[n], nil
	}
	return "", errors.New("there is no earlier version to return to")
}

// Prune removes installed versions beyond the newest keep, never the current one
// or the one a rollback would choose.
func (i Install) Prune(keep int) {
	versions := i.Versions()
	protected := map[string]bool{i.Current(): true}
	for n := len(i.history()) - 1; n >= 0; n-- {
		protected[i.history()[n]] = true
		if len(protected) >= 3 {
			break
		}
	}
	for len(versions) > keep {
		oldest := versions[0]
		versions = versions[1:]
		if !protected[oldest] {
			_ = os.RemoveAll(i.versionDir(oldest))
		}
	}
}

func writeAtomic(path string, data []byte) error {
	temporary := path + ".tmp"
	if err := os.WriteFile(temporary, data, 0o644); err != nil {
		return err
	}
	return os.Rename(temporary, path)
}
