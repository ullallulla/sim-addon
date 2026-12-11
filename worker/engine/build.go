package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

const DefaultCacheDir = ".cache/engines"

// defaultGoAMD64 targets x86-64-v3 (AVX2/FMA/BMI1/BMI2, supported by CPUs from ~2013+)
// for faster native simulation loops without modifying upstream WoWSims.
const defaultGoAMD64 = "v3"

type BuildOptions struct {
	CacheDir string
	Target   string
}

type Manifest struct {
	FormatVersion            int               `json:"format_version"`
	Repository               string            `json:"repository"`
	Revision                 string            `json:"revision"`
	Target                   string            `json:"target"`
	BinaryPath               string            `json:"binary_path"`
	BinarySHA256             string            `json:"binary_sha256"`
	BulkBinaryPath           string            `json:"bulk_binary_path,omitempty"`
	BulkBinarySHA256         string            `json:"bulk_binary_sha256,omitempty"`
	BulkSourceSHA256         string            `json:"bulk_source_sha256,omitempty"`
	SourcePath               string            `json:"source_path"`
	GoVersion                string            `json:"go_version"`
	GoAMD64                  string            `json:"goamd64,omitempty"`
	PGOEnabled               bool              `json:"pgo_enabled,omitempty"`
	ProtocVersion            string            `json:"protoc_version"`
	ProtobufGeneratorVersion string            `json:"protobuf_generator_version"`
	BuildTags                []string          `json:"build_tags"`
	InputSHA256              map[string]string `json:"input_sha256"`
	BuiltAt                  string            `json:"built_at"`
}

type paths struct {
	cache, root, source, output, binary, bulkBinary, manifest string
}

func targetParts(target string) (string, string, error) {
	switch target {
	case "linux/amd64", "windows/amd64":
		parts := strings.Split(target, "/")
		return parts[0], parts[1], nil
	default:
		return "", "", fmt.Errorf("supported engine targets are linux/amd64 and windows/amd64")
	}
}

func buildPaths(options BuildOptions, lock Lock) (paths, error) {
	if _, _, err := targetParts(options.Target); err != nil {
		return paths{}, err
	}
	if options.CacheDir == "" {
		options.CacheDir = DefaultCacheDir
	}
	cache, err := filepath.Abs(options.CacheDir)
	if err != nil {
		return paths{}, err
	}
	root := filepath.Join(cache, "forever", lock.Revision)
	output := filepath.Join(root, "build", strings.ReplaceAll(options.Target, "/", "-"))
	binary, bulkBinary := "wowsimcli", "needsim-bulk"
	if strings.HasPrefix(options.Target, "windows/") {
		binary += ".exe"
		bulkBinary += ".exe"
	}
	return paths{cache: cache, root: root, source: filepath.Join(root, "source"), output: output,
		binary: filepath.Join(output, binary), bulkBinary: filepath.Join(output, bulkBinary), manifest: filepath.Join(output, "manifest.json")}, nil
}

func Build(ctx context.Context, options BuildOptions, log io.Writer) (*Manifest, error) {
	if log == nil {
		log = io.Discard
	}
	lock, err := Pinned()
	if err != nil {
		return nil, err
	}
	p, err := buildPaths(options, lock)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(p.root, 0755); err != nil {
		return nil, err
	}
	guardPath := filepath.Join(p.root, ".build.lock")
	guard, err := os.OpenFile(guardPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return nil, fmt.Errorf("acquire engine build lock %s: %w; another build may be running", guardPath, err)
	}
	fmt.Fprintln(guard, os.Getpid())
	guard.Close()
	defer os.Remove(guardPath)

	env := buildEnv(p.cache, runtime.GOOS, runtime.GOARCH)
	if err := prepareSource(ctx, p.source, lock, env, log); err != nil {
		return nil, err
	}
	if err := verifyInputs(p.source, lock); err != nil {
		return nil, err
	}
	if _, err := os.Stat(p.manifest); err == nil {
		manifest, err := readManifest(p, lock, options.Target)
		if err != nil {
			return nil, fmt.Errorf("cached engine failed verification: %w; use a fresh -cache-dir", err)
		}
		goos, goarch, _ := targetParts(options.Target)
		buildEnvironment := buildEnv(p.cache, goos, goarch)
		wantPGO := canRunHostPGO(options.Target)
		needMain := manifest.GoAMD64 != defaultGoAMD64 || (wantPGO && !manifest.PGOEnabled)
		needBulk := needMain || manifest.BulkBinarySHA256 == "" || manifest.BulkSourceSHA256 != bulkCLISourceSHA256()
		if needMain || needBulk {
			pgoPath := ""
			pgoApplied := false
			if wantPGO {
				// Ensure a runnable bulk binary exists before collecting the CPU profile.
				if manifest.BulkBinarySHA256 == "" || manifest.BulkSourceSHA256 != bulkCLISourceSHA256() {
					fmt.Fprintln(log, "Building unprofiled companion bulk simulator for PGO profiling:", p.bulkBinary)
					unprofDigest, err := buildBulkCLI(ctx, p, lock, buildEnvironment, "", log)
					if err != nil {
						return nil, err
					}
					manifest.BulkBinaryPath, manifest.BulkBinarySHA256, manifest.BulkSourceSHA256 = p.bulkBinary, unprofDigest, bulkCLISourceSHA256()
					if err := writeJSON(p.manifest, manifest); err != nil {
						return nil, err
					}
				}
				prof, cleanup, pgoErr := collectPGOProfile(ctx, p, lock, p.bulkBinary, log)
				if pgoErr != nil {
					fmt.Fprintln(log, "Warning: skipping Go PGO optimization:", pgoErr)
				} else {
					defer cleanup()
					pgoPath = prof
					pgoApplied = true
				}
			}
			if needMain {
				fmt.Fprintln(log, "Rebuilding native engine with GOAMD64="+defaultGoAMD64+":", p.binary)
				digest, err := buildMainCLI(ctx, p, lock, buildEnvironment, pgoPath, log)
				if err != nil {
					return nil, err
				}
				manifest.BinaryPath, manifest.BinarySHA256, manifest.GoAMD64, manifest.PGOEnabled = p.binary, digest, defaultGoAMD64, pgoApplied
				if err := writeJSON(p.manifest, manifest); err != nil {
					return nil, err
				}
			}
			if needBulk {
				fmt.Fprintln(log, "Building companion bulk simulator:", p.bulkBinary)
				bulkDigest, err := buildBulkCLI(ctx, p, lock, buildEnvironment, pgoPath, log)
				if err != nil {
					return nil, err
				}
				manifest.BulkBinaryPath, manifest.BulkBinarySHA256, manifest.BulkSourceSHA256, manifest.PGOEnabled = p.bulkBinary, bulkDigest, bulkCLISourceSHA256(), pgoApplied
				if err := writeJSON(p.manifest, manifest); err != nil {
					return nil, err
				}
			}
		} else {
			fmt.Fprintln(log, "Using the verified cached engine:", p.binary)
		}
		recordRegisteredEffects(ctx, options, log)
		return manifest, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if _, err := os.Stat(p.binary); err == nil {
		return nil, fmt.Errorf("incomplete cached build at %s; use a fresh -cache-dir", p.output)
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}

	goVersion, err := capture(ctx, "", env, "go", "version")
	if err != nil {
		return nil, err
	}
	protocVersion, err := capture(ctx, "", env, "protoc", "--version")
	if err != nil {
		return nil, fmt.Errorf("install the Protocol Buffers compiler (protoc) and retry: %w", err)
	}
	toolDir := filepath.Join(p.cache, "tools", "protoc-gen-go", lock.ProtobufGeneratorVersion, runtime.GOOS+"-"+runtime.GOARCH)
	plugin := filepath.Join(toolDir, "protoc-gen-go")
	if runtime.GOOS == "windows" {
		plugin += ".exe"
	}
	toolEnv := setEnv(env, map[string]string{"GOBIN": toolDir})
	if _, err := os.Stat(plugin); errors.Is(err, os.ErrNotExist) {
		if err := run(ctx, p.source, toolEnv, log, "go", "install", "google.golang.org/protobuf/cmd/protoc-gen-go@"+lock.ProtobufGeneratorVersion); err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	toolInfo, err := capture(ctx, "", env, "go", "version", "-m", plugin)
	if err != nil {
		return nil, err
	}
	if !strings.Contains(toolInfo, "google.golang.org/protobuf\t"+lock.ProtobufGeneratorVersion) {
		return nil, fmt.Errorf("cached protoc-gen-go does not match %s", lock.ProtobufGeneratorVersion)
	}
	if err := os.MkdirAll(filepath.Join(p.source, "sim", "core", "proto"), 0755); err != nil {
		return nil, err
	}
	protoFiles, err := filepath.Glob(filepath.Join(p.source, "proto", "*.proto"))
	if err != nil || len(protoFiles) == 0 {
		return nil, fmt.Errorf("no upstream protobuf input files found")
	}
	args := []string{"-I=./proto", "--plugin=protoc-gen-go=" + plugin,
		"--go_opt=Mgoogle/protobuf/descriptor.proto=google.golang.org/protobuf/types/descriptorpb", "--go_out=./sim/core"}
	for _, file := range protoFiles {
		args = append(args, filepath.ToSlash(filepath.Join("proto", filepath.Base(file))))
	}
	if err := run(ctx, p.source, env, log, "protoc", args...); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(p.output, 0755); err != nil {
		return nil, err
	}
	goos, goarch, _ := targetParts(options.Target)
	buildEnvironment := buildEnv(p.cache, goos, goarch)
	license, err := os.ReadFile(filepath.Join(p.source, "LICENSE"))
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(p.output, "LICENSE.wowsims"), license, 0644); err != nil {
		return nil, err
	}
	bulkDigest, err := buildBulkCLI(ctx, p, lock, buildEnvironment, "", log)
	if err != nil {
		return nil, err
	}
	pgoPath := ""
	pgoApplied := false
	if canRunHostPGO(options.Target) {
		prof, cleanup, pgoErr := collectPGOProfile(ctx, p, lock, p.bulkBinary, log)
		if pgoErr != nil {
			fmt.Fprintln(log, "Warning: skipping Go PGO optimization:", pgoErr)
		} else {
			defer cleanup()
			pgoPath = prof
			pgoApplied = true
			fmt.Fprintln(log, "Rebuilding companion bulk simulator with Go PGO:", p.bulkBinary)
			bulkDigest, err = buildBulkCLI(ctx, p, lock, buildEnvironment, pgoPath, log)
			if err != nil {
				return nil, err
			}
		}
	}
	digest, err := buildMainCLI(ctx, p, lock, buildEnvironment, pgoPath, log)
	if err != nil {
		return nil, err
	}
	manifest := &Manifest{FormatVersion: 1, Repository: lock.Repository, Revision: lock.Revision, Target: options.Target,
		BinaryPath: p.binary, BinarySHA256: digest, BulkBinaryPath: p.bulkBinary, BulkBinarySHA256: bulkDigest, BulkSourceSHA256: bulkCLISourceSHA256(), SourcePath: p.source, GoVersion: strings.TrimSpace(goVersion), GoAMD64: defaultGoAMD64, PGOEnabled: pgoApplied,
		ProtocVersion: strings.TrimSpace(protocVersion), ProtobufGeneratorVersion: lock.ProtobufGeneratorVersion,
		BuildTags: []string{"with_db"}, InputSHA256: lock.Files, BuiltAt: time.Now().UTC().Format(time.RFC3339)}
	if err := writeJSON(p.manifest, manifest); err != nil {
		return nil, err
	}
	recordRegisteredEffects(ctx, options, log)
	return manifest, nil
}

func buildMainCLI(ctx context.Context, p paths, lock Lock, buildEnvironment []string, pgoPath string, log io.Writer) (string, error) {
	temporaryBinary := p.binary + ".building"
	defer os.Remove(temporaryBinary)
	args := []string{"build", "-mod=readonly", "-trimpath", "-buildvcs=false", "-p=2", "-tags=with_db"}
	if pgoPath != "" {
		args = append(args, "-pgo="+pgoPath)
	}
	args = append(args, "-ldflags=-X main.Version="+lock.Revision+" -s -w", "-o", temporaryBinary, "./cmd/wowsimcli")
	if err := run(ctx, p.source, buildEnvironment, log, "go", args...); err != nil {
		return "", err
	}
	digest, err := fileSHA256(temporaryBinary)
	if err != nil {
		return "", err
	}
	if err := os.Rename(temporaryBinary, p.binary); err != nil {
		return "", err
	}
	return digest, nil
}

func prepareSource(ctx context.Context, source string, lock Lock, env []string, log io.Writer) error {
	if _, err := os.Stat(filepath.Join(source, ".git")); errors.Is(err, os.ErrNotExist) {
		if err := os.MkdirAll(source, 0755); err != nil {
			return err
		}
		if err := run(ctx, source, env, log, "git", "init"); err != nil {
			return err
		}
		// The pinned checksums are of the committed bytes; a global autocrlf (the Windows default) would rewrite them.
		if err := run(ctx, source, env, log, "git", "config", "core.autocrlf", "false"); err != nil {
			return err
		}
		if err := run(ctx, source, env, log, "git", "remote", "add", "origin", lock.Repository); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	head, headErr := capture(ctx, source, env, "git", "rev-parse", "HEAD")
	if headErr != nil {
		if err := run(ctx, source, env, log, "git", "fetch", "--depth", "1", lock.Repository, lock.Revision); err != nil {
			return err
		}
		if err := run(ctx, source, env, log, "git", "checkout", "--detach", "FETCH_HEAD"); err != nil {
			return err
		}
		head, headErr = capture(ctx, source, env, "git", "rev-parse", "HEAD")
	}
	if headErr != nil || strings.TrimSpace(head) != lock.Revision {
		return fmt.Errorf("engine source is not pinned at %s; use a fresh -cache-dir", lock.Revision)
	}
	status, err := capture(ctx, source, env, "git", "status", "--porcelain", "--untracked-files=no")
	if err != nil {
		return err
	}
	if strings.TrimSpace(status) != "" {
		return fmt.Errorf("engine source has tracked changes; use a fresh -cache-dir")
	}
	return nil
}

func verifyInputs(source string, lock Lock) error {
	for _, path := range sortedPaths(lock.Files) {
		digest, err := fileSHA256(filepath.Join(source, filepath.FromSlash(path)))
		if err != nil {
			return fmt.Errorf("required engine input %s: %w", path, err)
		}
		if digest != lock.Files[path] {
			return fmt.Errorf("engine input checksum mismatch: %s", path)
		}
	}
	return nil
}

func readManifest(p paths, lock Lock, target string) (*Manifest, error) {
	data, err := os.ReadFile(p.manifest)
	if err != nil {
		return nil, fmt.Errorf("read engine manifest (run engine build first): %w", err)
	}
	var m Manifest
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("decode engine manifest: %w", err)
	}
	// The manifest's own paths are where the build happened. An installed copy may
	// have moved, so identity rests on the revision, the lock's checksums and the
	// binary's checksum, and the paths are replaced with the ones in use.
	if m.FormatVersion != 1 || m.Repository != lock.Repository || m.Revision != lock.Revision || m.Target != target ||
		m.ProtobufGeneratorVersion != lock.ProtobufGeneratorVersion ||
		len(m.BuildTags) != 1 || m.BuildTags[0] != "with_db" || len(m.InputSHA256) != len(lock.Files) {
		return nil, fmt.Errorf("engine manifest does not match the pinned build")
	}
	for path, digest := range lock.Files {
		if m.InputSHA256[path] != digest {
			return nil, fmt.Errorf("engine manifest input mismatch: %s", path)
		}
	}
	digest, err := fileSHA256(p.binary)
	if err != nil {
		return nil, err
	}
	if digest != m.BinarySHA256 {
		return nil, fmt.Errorf("engine executable checksum mismatch")
	}
	if m.BulkBinarySHA256 != "" {
		bulkDigest, err := fileSHA256(p.bulkBinary)
		if err != nil {
			return nil, fmt.Errorf("bulk simulator executable: %w", err)
		}
		if bulkDigest != m.BulkBinarySHA256 {
			return nil, fmt.Errorf("bulk simulator executable checksum mismatch")
		}
		m.BulkBinaryPath = p.bulkBinary
	} else {
		m.BulkBinaryPath = ""
	}
	m.BinaryPath, m.SourcePath = p.binary, p.source
	return &m, nil
}

func buildEnv(cache, goos, goarch string) []string {
	return setEnv(os.Environ(), map[string]string{
		"GOOS": goos, "GOARCH": goarch, "GOAMD64": defaultGoAMD64, "CGO_ENABLED": "0",
		"GOTOOLCHAIN": "local", "GOWORK": "off", "GOFLAGS": "", "GOMAXPROCS": "2",
		"GOMODCACHE": filepath.Join(cache, "go-mod"), "GOCACHE": filepath.Join(cache, "go-build"),
		"GOPATH": filepath.Join(cache, "go-path"), "GOBIN": "",
	})
}

func setEnv(env []string, updates map[string]string) []string {
	result := make([]string, 0, len(env)+len(updates))
	for _, entry := range env {
		key, _, _ := strings.Cut(entry, "=")
		replaced := false
		for update := range updates {
			if strings.EqualFold(key, update) {
				replaced = true
				break
			}
		}
		if !replaced {
			result = append(result, entry)
		}
	}
	for _, key := range sortedPaths(updates) {
		result = append(result, key+"="+updates[key])
	}
	return result
}

func run(ctx context.Context, directory string, env []string, log io.Writer, name string, args ...string) error {
	fmt.Fprintf(log, "+ %s %s\n", name, strings.Join(args, " "))
	command := exec.CommandContext(ctx, name, args...)
	command.Dir, command.Env, command.Stdout, command.Stderr = directory, env, log, log
	if err := command.Run(); err != nil {
		return fmt.Errorf("%s failed: %w", name, err)
	}
	return nil
}

func capture(ctx context.Context, directory string, env []string, name string, args ...string) (string, error) {
	command := exec.CommandContext(ctx, name, args...)
	command.Dir, command.Env = directory, env
	output, err := command.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, strings.TrimSpace(string(output)))
	}
	return string(output), nil
}

func fileSHA256(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func writeJSON(path string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0644)
}

func sortedPaths(values map[string]string) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// recordRegisteredEffects is deliberately non-fatal: without the list the
// service reports item-effect support as unknown instead of failing the build.
func recordRegisteredEffects(ctx context.Context, options BuildOptions, log io.Writer) {
	if _, err := EnsureRegisteredEffects(ctx, options, log); err != nil {
		fmt.Fprintln(log, "Warning: item effect support will be reported as unknown:", err)
	}
}

// InstalledCacheDir is the default engine location for running the service. A
// packaged install carries its engine in an "engines" folder next to the
// executable, found whatever the working directory is; a development checkout
// uses the build cache relative to the working directory.
func InstalledCacheDir() string {
	if executable, err := os.Executable(); err == nil {
		if resolved, err := filepath.EvalSymlinks(executable); err == nil {
			executable = resolved
		}
		beside := filepath.Join(filepath.Dir(executable), "engines")
		if info, err := os.Stat(beside); err == nil && info.IsDir() {
			return beside
		}
	}
	return DefaultCacheDir
}
