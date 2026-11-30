// Build the NeedSim release packages: one zip per target holding the service, the
// prebuilt engine and its verified data, the addon, the friends' guide and the
// licenses, plus a manifest listing each zip's checksum, optionally signed.
//
//	go run ./scripts/release -version 0.2.0 [-key ~/.needsim/release.key]
//
// Nothing here publishes. Uploading dist/ to a release is a separate, deliberate step.
package main

import (
	"archive/zip"
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"needsim/service/update"
	"needsim/worker/engine"
)

type target struct{ goos, goarch string }

func (t target) String() string { return t.goos + "/" + t.goarch }
func (t target) exe(name string) string {
	if t.goos == "windows" {
		return name + ".exe"
	}
	return name
}

var targets = []target{{"linux", "amd64"}, {"windows", "amd64"}}

func main() {
	version := flag.String("version", "", "release version, for example 0.2.0 (required)")
	out := flag.String("out", "dist", "output directory")
	cache := flag.String("cache-dir", engine.DefaultCacheDir, "cache holding the built engines for both targets")
	keyFile := flag.String("key", "", "ed25519 private key (from `needsim release keygen`) to sign the manifest")
	flag.Parse()
	if err := run(*version, *out, *cache, *keyFile); err != nil {
		fmt.Fprintln(os.Stderr, "release:", err)
		os.Exit(1)
	}
}

func run(version, out, cache, keyFile string) error {
	// The updater's own check, so a signed release is always one it accepts.
	if err := update.ValidVersion(version); err != nil {
		return fmt.Errorf("-version: %w", err)
	}
	lock, err := engine.Pinned()
	if err != nil {
		return err
	}
	cache, err = filepath.Abs(cache)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(out, 0o755); err != nil {
		return err
	}
	manifest := update.Manifest{Version: version, Created: time.Now().UTC().Format(time.RFC3339), EngineRevision: lock.Revision}
	for _, t := range targets {
		asset, err := build(version, out, cache, lock, t)
		if err != nil {
			return fmt.Errorf("%s: %w", t, err)
		}
		manifest.Assets = append(manifest.Assets, asset)
		fmt.Printf("built %s (%d bytes)\n", asset.Name, asset.Size)
	}
	data, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if err := os.WriteFile(filepath.Join(out, "release.json"), data, 0o644); err != nil {
		return err
	}
	if keyFile == "" {
		fmt.Println("manifest NOT signed (no -key): the update client will refuse this release")
		return nil
	}
	private, err := update.ReadPrivateKey(keyFile)
	if err != nil {
		return err
	}
	signature := base64.StdEncoding.EncodeToString(ed25519.Sign(private, data))
	if err := os.WriteFile(filepath.Join(out, "release.json.sig"), []byte(signature+"\n"), 0o644); err != nil {
		return err
	}
	fmt.Println("signed release.json")
	return nil
}

func build(version, out, cache string, lock engine.Lock, t target) (update.Asset, error) {
	name := fmt.Sprintf("needsim-%s-%s-%s", version, t.goos, t.goarch)
	root := name // top-level folder inside the zip
	files := map[string][]byte{}
	add := func(path string, data []byte) { files[root+"/"+filepath.ToSlash(path)] = data }

	// The service, built reproducibly with the version recorded in it.
	binary := filepath.Join(os.TempDir(), fmt.Sprintf("needsim-build-%s-%s%s", t.goos, t.goarch, t.exe("")))
	defer os.Remove(binary)
	command := exec.Command("go", "build", "-trimpath", "-buildvcs=false", "-ldflags", "-s -w -X main.version="+version, "-o", binary, "./service/cmd/needsim")
	command.Env = append(os.Environ(), "GOOS="+t.goos, "GOARCH="+t.goarch, "CGO_ENABLED=0")
	if output, err := command.CombinedOutput(); err != nil {
		return update.Asset{}, fmt.Errorf("build the service: %w\n%s", err, output)
	}
	data, err := os.ReadFile(binary)
	if err != nil {
		return update.Asset{}, err
	}
	add(t.exe("needsim"), data)

	// The engine: its binary and manifest, the five locked input files at their
	// relative paths, and the effect list. The install verifies all of it by checksum.
	buildDir := filepath.Join(cache, "forever", lock.Revision, "build", strings.ReplaceAll(t.String(), "/", "-"))
	engineRoot := "engines/forever/" + lock.Revision
	for _, file := range []string{t.exe("wowsimcli"), t.exe("needsim-bulk"), "manifest.json", "LICENSE.wowsims"} {
		content, err := os.ReadFile(filepath.Join(buildDir, file))
		if err != nil {
			return update.Asset{}, fmt.Errorf("engine for %s is not built (%v); run: go run ./service/cmd/needsim engine build -target %s", t, err, t)
		}
		add(engineRoot+"/build/"+strings.ReplaceAll(t.String(), "/", "-")+"/"+file, content)
	}
	for relative := range lock.Files {
		content, err := os.ReadFile(filepath.Join(cache, "forever", lock.Revision, "source", filepath.FromSlash(relative)))
		if err != nil {
			return update.Asset{}, err
		}
		digest := sha256.Sum256(content)
		if hex.EncodeToString(digest[:]) != lock.Files[relative] {
			return update.Asset{}, fmt.Errorf("engine input %s does not match the lock", relative)
		}
		add(engineRoot+"/source/"+relative, content)
	}
	effects, err := os.ReadFile(filepath.Join(cache, "forever", lock.Revision, engine.RegisteredEffectsFile))
	if err != nil {
		return update.Asset{}, fmt.Errorf("the effect list is missing; run an engine build first: %w", err)
	}
	add(engineRoot+"/"+engine.RegisteredEffectsFile, effects)

	// The addon, without its tests.
	err = filepath.WalkDir("addon/NeedSim", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		content, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		add(filepath.Join("addon", strings.TrimPrefix(path, "addon/")), content)
		return nil
	})
	if err != nil {
		return update.Asset{}, err
	}

	guide, err := os.ReadFile("docs/FRIENDS.md")
	if err != nil {
		return update.Asset{}, err
	}
	add("README.md", guide)
	notice, err := notices(t)
	if err != nil {
		return update.Asset{}, err
	}
	add("NOTICE.txt", notice)
	add("VERSION", []byte(version+"\n"))

	path := filepath.Join(out, name+".zip")
	size, digest, err := writeZip(path, files)
	if err != nil {
		return update.Asset{}, err
	}
	return update.Asset{Name: filepath.Base(path), OS: t.goos, Arch: t.goarch, Size: size, SHA256: digest}, nil
}

// writeZip writes files in sorted order with fixed timestamps, so the same inputs
// give the same archive; executables keep their execute bit.
func writeZip(path string, files map[string][]byte) (int64, string, error) {
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	var buffer bytes.Buffer
	archive := zip.NewWriter(&buffer)
	for _, name := range names {
		header := &zip.FileHeader{Name: name, Method: zip.Deflate, Modified: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
		mode := fs.FileMode(0o644)
		if base := filepath.Base(name); base == "needsim" || base == "wowsimcli" {
			mode = 0o755
		}
		header.SetMode(mode)
		writer, err := archive.CreateHeader(header)
		if err != nil {
			return 0, "", err
		}
		if _, err := writer.Write(files[name]); err != nil {
			return 0, "", err
		}
	}
	if err := archive.Close(); err != nil {
		return 0, "", err
	}
	if err := os.WriteFile(path, buffer.Bytes(), 0o644); err != nil {
		return 0, "", err
	}
	digest := sha256.Sum256(buffer.Bytes())
	return int64(buffer.Len()), hex.EncodeToString(digest[:]), nil
}

// notices collects the licenses of every Go module linked into the service for the
// target, and the WoWSims license, into one file.
func notices(t target) ([]byte, error) {
	command := exec.Command("go", "list", "-deps", "-f", "{{with .Module}}{{.Path}} {{.Version}} {{.Dir}}{{end}}", "./service/cmd/needsim")
	command.Env = append(os.Environ(), "GOOS="+t.goos, "GOARCH="+t.goarch, "CGO_ENABLED=0")
	output, err := command.Output()
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var modules [][3]string
	for _, line := range strings.Split(strings.TrimSpace(string(output)), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 3 || fields[2] == "" || seen[fields[0]] {
			continue
		}
		seen[fields[0]] = true
		modules = append(modules, [3]string{fields[0], fields[1], fields[2]})
	}
	sort.Slice(modules, func(i, j int) bool { return modules[i][0] < modules[j][0] })
	var notice bytes.Buffer
	notice.WriteString("NeedSim third-party notices\n===========================\n\n")
	notice.WriteString("NeedSim runs the WoWSims Forever simulator (https://github.com/wowsims/forever),\n" +
		"whose license is in engines/forever/*/build/*/LICENSE.wowsims. It is not affiliated with WoWSims\nor Blizzard.\n\n")
	for _, module := range modules {
		if module[1] == "" || module[1] == "<nil>" { // the main module
			continue
		}
		var found bool
		entries, _ := os.ReadDir(module[2])
		for _, entry := range entries {
			upper := strings.ToUpper(entry.Name())
			if entry.IsDir() || !(strings.HasPrefix(upper, "LICENSE") || strings.HasPrefix(upper, "COPYING") || strings.HasPrefix(upper, "NOTICE") || strings.HasPrefix(upper, "PATENTS")) {
				continue
			}
			content, err := os.ReadFile(filepath.Join(module[2], entry.Name()))
			if err != nil {
				continue
			}
			fmt.Fprintf(&notice, "---- %s %s: %s ----\n%s\n\n", module[0], module[1], entry.Name(), bytes.TrimSpace(content))
			found = true
		}
		if !found {
			return nil, fmt.Errorf("no license file found for %s %s; add it to the notices by hand before releasing", module[0], module[1])
		}
	}
	return io.ReadAll(&notice)
}
