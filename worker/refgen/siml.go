package refgen

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strings"
)

// Upstream writes some gear sets, rotations and build files in SIML (sim/siml/SPEC.md in the source tree) instead of
// JSON. The engine reads them itself: `wowsimcli siml parse -json <file>` prints what a file loads as, in the same
// protojson the JSON files hold, with its `use` imports resolved. So a .siml file is read through the engine built
// from the same source, never by a parser of our own.

// IsSIML says whether an upstream path is a SIML file.
func IsSIML(relative string) bool { return strings.HasSuffix(relative, ".siml") }

// useLine matches a SIML import: `use "weave_common.apl.siml"`, optionally followed by `with ...` arguments.
var useLine = regexp.MustCompile(`(?m)^\s*use\s+"([^"]+)"`)

// ReadSIML returns what the SIML file at relative (under source) loads as, as JSON, read by the engine binary, and the
// raw bytes of the file and of every file it imports, by path relative to source, so their checksums can be recorded.
func ReadSIML(engine, source, relative string) ([]byte, map[string][]byte, error) {
	if engine == "" {
		return nil, nil, fmt.Errorf("%s is a SIML file: reading it needs the engine binary built from the same source", relative)
	}
	// The engine runs inside the source tree (the paths it prints and resolves are relative to it), so a relative
	// engine path is taken from here first.
	engine, err := filepath.Abs(engine)
	if err != nil {
		return nil, nil, err
	}
	command := exec.Command(engine, "siml", "parse", "-json", filepath.FromSlash(relative))
	command.Dir = source
	var stdout, stderr bytes.Buffer
	command.Stdout, command.Stderr = &stdout, &stderr
	if err := command.Run(); err != nil {
		return nil, nil, fmt.Errorf("%s: the engine could not read it: %v: %s", relative, err, strings.TrimSpace(stderr.String()))
	}
	files := map[string][]byte{}
	if err := collectImports(source, relative, files); err != nil {
		return nil, nil, err
	}
	return stdout.Bytes(), files, nil
}

// collectImports reads relative and, recursively, the files its use lines name (relative to its own folder).
func collectImports(source, relative string, files map[string][]byte) error {
	if _, done := files[relative]; done {
		return nil
	}
	data, err := os.ReadFile(filepath.Join(source, filepath.FromSlash(relative)))
	if err != nil {
		return err
	}
	files[relative] = data
	for _, match := range useLine.FindAllSubmatch(data, -1) {
		imported := path.Clean(path.Join(path.Dir(relative), string(match[1])))
		if err := collectImports(source, imported, files); err != nil {
			return fmt.Errorf("%s imports %s: %w", relative, match[1], err)
		}
	}
	return nil
}

// Imported lists the SIML files under source that another SIML file imports with a use line: shared parts of rotations
// (Hunter's common.apl.siml), not rotations of their own. relatives are the files to look in, relative to source.
func Imported(source string, relatives []string) map[string]bool {
	imported := map[string]bool{}
	for _, relative := range relatives {
		data, err := os.ReadFile(filepath.Join(source, filepath.FromSlash(relative)))
		if err != nil {
			continue
		}
		for _, match := range useLine.FindAllSubmatch(data, -1) {
			imported[path.Clean(path.Join(path.Dir(relative), string(match[1])))] = true
		}
	}
	return imported
}
