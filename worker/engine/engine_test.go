package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestSourceFetchPinsCommitAndPreservesChanges(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is required for the source checkout test")
	}
	remote, source := t.TempDir(), filepath.Join(t.TempDir(), "source")
	ctx := context.Background()
	env := os.Environ()
	if err := run(ctx, remote, env, io.Discard, "git", "init"); err != nil {
		t.Fatal(err)
	}
	tracked := filepath.Join(remote, "data.txt")
	if err := os.WriteFile(tracked, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := run(ctx, remote, env, io.Discard, "git", "add", "data.txt"); err != nil {
		t.Fatal(err)
	}
	if err := run(ctx, remote, env, io.Discard, "git", "-c", "user.name=NeedSim test", "-c", "user.email=needsim@example.invalid", "commit", "-m", "data"); err != nil {
		t.Fatal(err)
	}
	revision, err := capture(ctx, remote, env, "git", "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	lock := Lock{Repository: remote, Revision: strings.TrimSpace(revision)}
	if err := prepareSource(ctx, source, lock, env, io.Discard); err != nil {
		t.Fatal(err)
	}
	actual, err := capture(ctx, source, env, "git", "rev-parse", "HEAD")
	if err != nil || strings.TrimSpace(actual) != lock.Revision {
		t.Fatal("checkout did not pin the requested commit")
	}
	local := filepath.Join(source, "data.txt")
	if err := os.WriteFile(local, []byte("keep this change"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := prepareSource(ctx, source, lock, env, io.Discard); err == nil {
		t.Fatal("accepted tracked source changes")
	}
	data, err := os.ReadFile(local)
	if err != nil || string(data) != "keep this change" {
		t.Fatal("overwrote local source changes")
	}
}

func TestInputChecksumsCatchMissingAndChangedData(t *testing.T) {
	directory := t.TempDir()
	data := []byte("test database bytes")
	digest := sha256.Sum256(data)
	lock := Lock{Files: map[string]string{"db.bin": hex.EncodeToString(digest[:])}}
	if err := verifyInputs(directory, lock); err == nil {
		t.Fatal("accepted missing database")
	}
	path := filepath.Join(directory, "db.bin")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := verifyInputs(directory, lock); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("changed data"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := verifyInputs(directory, lock); err == nil {
		t.Fatal("accepted changed database")
	}
}

func TestCachedBuildIdentityAndIntegrity(t *testing.T) {
	lock, err := Pinned()
	if err != nil {
		t.Fatal(err)
	}
	p, err := buildPaths(BuildOptions{CacheDir: t.TempDir(), Target: "linux/amd64"}, lock)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(p.output, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p.binary, []byte("checksum test fixture, not an executable"), 0600); err != nil {
		t.Fatal(err)
	}
	digest, err := fileSHA256(p.binary)
	if err != nil {
		t.Fatal(err)
	}
	manifest := &Manifest{FormatVersion: 1, Repository: lock.Repository, Revision: lock.Revision,
		Target: "linux/amd64", BinaryPath: p.binary, BinarySHA256: digest, SourcePath: p.source,
		ProtobufGeneratorVersion: lock.ProtobufGeneratorVersion, BuildTags: []string{"with_db"}, InputSHA256: lock.Files}
	if err := writeJSON(p.manifest, manifest); err != nil {
		t.Fatal(err)
	}
	if _, err := readManifest(p, lock, "linux/amd64"); err != nil {
		t.Fatal(err)
	}
	manifest.BuildTags = nil
	if err := writeJSON(p.manifest, manifest); err != nil {
		t.Fatal(err)
	}
	if _, err := readManifest(p, lock, "linux/amd64"); err == nil {
		t.Fatal("accepted a worker without the database build tag")
	}
	manifest.BuildTags = []string{"with_db"}
	if err := writeJSON(p.manifest, manifest); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p.binary, []byte("changed binary"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := readManifest(p, lock, "linux/amd64"); err == nil {
		t.Fatal("accepted a changed executable")
	}
}

func TestCachedBuildVerifiesBulkBinaryChecksum(t *testing.T) {
	lock, err := Pinned()
	if err != nil {
		t.Fatal(err)
	}
	p, err := buildPaths(BuildOptions{CacheDir: t.TempDir(), Target: "linux/amd64"}, lock)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(p.output, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p.binary, []byte("cli"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p.bulkBinary, []byte("bulk"), 0600); err != nil {
		t.Fatal(err)
	}
	digest, err := fileSHA256(p.binary)
	if err != nil {
		t.Fatal(err)
	}
	bulkDigest, err := fileSHA256(p.bulkBinary)
	if err != nil {
		t.Fatal(err)
	}
	manifest := &Manifest{FormatVersion: 1, Repository: lock.Repository, Revision: lock.Revision,
		Target: "linux/amd64", BinaryPath: p.binary, BinarySHA256: digest, BulkBinaryPath: p.bulkBinary, BulkBinarySHA256: bulkDigest,
		SourcePath: p.source, ProtobufGeneratorVersion: lock.ProtobufGeneratorVersion, BuildTags: []string{"with_db"}, InputSHA256: lock.Files}
	if err := writeJSON(p.manifest, manifest); err != nil {
		t.Fatal(err)
	}
	loaded, err := readManifest(p, lock, "linux/amd64")
	if err != nil || loaded.BulkBinaryPath != p.bulkBinary {
		t.Fatalf("failed to load manifest with bulk binary: %+v %v", loaded, err)
	}
	if err := os.WriteFile(p.bulkBinary, []byte("tampered"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := readManifest(p, lock, "linux/amd64"); err == nil {
		t.Fatal("accepted a tampered bulk executable")
	}
}

func TestBuildLockPreservesAnotherBuild(t *testing.T) {
	lock, err := Pinned()
	if err != nil {
		t.Fatal(err)
	}
	options := BuildOptions{CacheDir: t.TempDir(), Target: "linux/amd64"}
	p, err := buildPaths(options, lock)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(p.root, 0755); err != nil {
		t.Fatal(err)
	}
	guard := filepath.Join(p.root, ".build.lock")
	if err := os.WriteFile(guard, []byte("another process"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Build(context.Background(), options, io.Discard); err == nil {
		t.Fatal("started a concurrent build")
	}
	data, err := os.ReadFile(guard)
	if err != nil || string(data) != "another process" {
		t.Fatal("modified another build's lock")
	}
}

func TestEnvironmentOverridesAreUniqueOnWindows(t *testing.T) {
	env := setEnv([]string{"GoOs=windows", "GOCACHE=old", "KEEP=present"}, map[string]string{"GOOS": "linux", "GOCACHE": "new"})
	if strings.Join(env, ";") != "KEEP=present;GOCACHE=new;GOOS=linux" {
		t.Fatalf("unexpected overrides: %v", env)
	}
}

func TestSmokeRejectsWrongPlatformBeforeExecution(t *testing.T) {
	target := "windows/amd64"
	if runtime.GOOS == "windows" {
		target = "linux/amd64"
	}
	if _, err := Smoke(context.Background(), BuildOptions{CacheDir: t.TempDir(), Target: target}, io.Discard); err == nil {
		t.Fatal("attempted a foreign executable")
	}
}

func TestSmokeOutputRejectsZeroExitErrorsAndIncompleteResults(t *testing.T) {
	valid := `{"iterationsDone":100,"error":null,"raidMetrics":{"dps":{"avg":500},"parties":[{"players":[{"name":"NeedSim Fury reference","dps":{"avg":500,"stdev":20}}]}]}}`
	result, err := checkSmokeOutput([]byte(valid))
	if err != nil || result.DPS != 500 {
		t.Fatalf("valid output rejected: %+v %v", result, err)
	}
	for name, input := range map[string]string{
		"error with exit zero":  strings.Replace(valid, `"error":null`, `"error":{"message":"unknown item"}`, 1),
		"incomplete iterations": strings.Replace(valid, `"iterationsDone":100`, `"iterationsDone":99`, 1),
		"zero DPS":              strings.ReplaceAll(valid, `"avg":500`, `"avg":0`),
		"wrong character":       strings.Replace(valid, "NeedSim Fury reference", "another player", 1),
		"invalid numbers":       strings.Replace(valid, `"stdev":20`, `"stdev":"NaN"`, 1),
		"missing metrics":       `{}`, "truncated": `{`,
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := checkSmokeOutput([]byte(input)); err == nil {
				t.Fatal("accepted a failed or incomplete smoke result")
			}
		})
	}
}

func TestSmokeInputUsesUpstreamGearAndRotation(t *testing.T) {
	lock, err := Pinned()
	if err != nil {
		t.Fatal(err)
	}
	source := t.TempDir()
	for path, data := range map[string]string{
		lock.GearPath:     `{"items":[{"id":12620}]}`,
		lock.RotationPath: `{"type":"TypeAPL","priorityList":[]}`,
	} {
		path := filepath.Join(source, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	data, err := smokeInput(source, lock)
	if err != nil {
		t.Fatal(err)
	}
	var request struct {
		Raid struct {
			Parties []struct {
				Players []struct {
					Class     string `json:"class"`
					Talents   string `json:"talentsString"`
					Equipment struct {
						Items []struct {
							ID int `json:"id"`
						} `json:"items"`
					} `json:"equipment"`
					Rotation struct {
						Type string `json:"type"`
					} `json:"rotation"`
				} `json:"players"`
			} `json:"parties"`
		} `json:"raid"`
	}
	if err := json.Unmarshal(data, &request); err != nil {
		t.Fatal(err)
	}
	player := request.Raid.Parties[0].Players[0]
	if player.Class != "ClassWarrior" || player.Talents != lock.WarriorTalents || player.Equipment.Items[0].ID != 12620 || player.Rotation.Type != "TypeAPL" {
		t.Fatalf("reference request lost upstream inputs: %s", data)
	}
}

func TestPGOWorkloadInputsMatchPinnedRevision(t *testing.T) {
	lock, err := Pinned()
	if err != nil {
		t.Fatal(err)
	}
	inputs, err := pgoWorkloadInputs(t.TempDir(), lock)
	if err != nil {
		t.Fatalf("pgoWorkloadInputs failed: %v", err)
	}
	if len(inputs) < 9 {
		t.Fatalf("expected 9 representative class fixtures matching pinned revision %s, got %d", lock.Revision, len(inputs))
	}
	if !canRunHostPGO(runtime.GOOS + "/" + runtime.GOARCH) {
		t.Fatal("expected host target to support PGO")
	}
	other := "linux/amd64"
	if runtime.GOOS == "linux" {
		other = "windows/amd64"
	}
	if canRunHostPGO(other) {
		t.Fatalf("expected foreign target %s to skip host PGO", other)
	}
}
