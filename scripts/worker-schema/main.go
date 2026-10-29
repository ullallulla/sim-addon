// Regenerate the worker's embedded schema from its exact cached upstream commit.
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"needsim/worker/engine"
)

func main() {
	cache := flag.String("cache-dir", engine.DefaultCacheDir, "cache containing the pinned upstream source")
	output := flag.String("out", "worker/schema", "schema output directory")
	flag.Parse()
	if err := generate(*cache, *output); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func generate(cache, output string) error {
	lock, err := engine.Pinned()
	if err != nil {
		return err
	}
	source, err := filepath.Abs(filepath.Join(cache, "forever", lock.Revision, "source"))
	if err != nil {
		return err
	}
	git := exec.Command("git", "rev-parse", "HEAD")
	git.Dir = source
	revision, err := git.Output()
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(revision)) != lock.Revision {
		return fmt.Errorf("source revision differs from the engine lock")
	}
	git = exec.Command("git", "status", "--porcelain", "--untracked-files=no")
	git.Dir = source
	status, err := git.Output()
	if err != nil {
		return err
	}
	if len(status) > 0 {
		return fmt.Errorf("source has tracked changes")
	}
	if err := os.MkdirAll(output, 0755); err != nil {
		return err
	}
	temporary, err := os.CreateTemp(output, "descriptor-*.pb")
	if err != nil {
		return err
	}
	defer os.Remove(temporary.Name())
	temporary.Close()
	command := exec.Command("protoc", "-I="+filepath.Join(source, "proto"), "--include_imports", "--descriptor_set_out="+temporary.Name(), "api.proto", "ui.proto")
	command.Stdout, command.Stderr = os.Stdout, os.Stderr
	if err := command.Run(); err != nil {
		return err
	}
	descriptor, err := os.ReadFile(temporary.Name())
	if err != nil {
		return err
	}
	version, err := exec.Command("protoc", "--version").Output()
	if err != nil {
		return err
	}
	files, err := filepath.Glob(filepath.Join(source, "proto", "*.proto"))
	if err != nil {
		return err
	}
	if len(files) == 0 {
		return fmt.Errorf("pinned source has no protobuf files")
	}
	sources := make(map[string]string)
	for _, path := range files {
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		sources["proto/"+filepath.Base(path)] = digest(data)
	}
	manifest := struct {
		Revision      string            `json:"engine_revision"`
		SHA256        string            `json:"descriptor_sha256"`
		ProtocVersion string            `json:"protoc_version"`
		Sources       map[string]string `json:"source_sha256"`
	}{lock.Revision, digest(descriptor), strings.TrimSpace(string(version)), sources}
	metadata, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(output, "forever.pb"), descriptor, 0644); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(output, "manifest.json"), append(metadata, '\n'), 0644); err != nil {
		return err
	}
	license, err := os.ReadFile(filepath.Join(source, "LICENSE"))
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(filepath.Dir(output), "UPSTREAM_LICENSE"), license, 0644); err != nil {
		return err
	}
	fmt.Println("Generated native worker schema for", lock.Revision)
	return nil
}

func digest(data []byte) string { sum := sha256.Sum256(data); return hex.EncodeToString(sum[:]) }
