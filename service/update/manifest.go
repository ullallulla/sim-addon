// Package update installs new NeedSim releases from a private GitHub repository.
//
// A release is a signed manifest plus one zip per platform. The client checks the
// manifest's ed25519 signature before it trusts anything in it, checks each zip
// against the manifest's SHA-256, and installs side by side so the previous version
// stays available for rollback. Nothing here talks to the network unless asked.
package update

import (
	"fmt"
	"strconv"
	"strings"
)

// Asset is one downloadable package.
type Asset struct {
	Name   string `json:"name"`
	OS     string `json:"os"`
	Arch   string `json:"arch"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// Manifest describes a release. It is signed as exact bytes (release.json.sig).
type Manifest struct {
	Version        string  `json:"version"`
	Created        string  `json:"created"`
	EngineRevision string  `json:"engine_revision"`
	Assets         []Asset `json:"assets"`
}

// AssetFor returns the package for a platform.
func (m Manifest) AssetFor(goos, goarch string) (Asset, bool) {
	for _, asset := range m.Assets {
		if asset.OS == goos && asset.Arch == goarch {
			return asset, true
		}
	}
	return Asset{}, false
}

// Validate rejects a manifest whose contents could not be installed safely.
func (m Manifest) Validate() error {
	if _, err := parseVersion(m.Version); err != nil {
		return err
	}
	if len(m.Assets) == 0 || len(m.Assets) > 16 {
		return fmt.Errorf("the release lists %d packages", len(m.Assets))
	}
	for _, asset := range m.Assets {
		if asset.Name == "" || strings.ContainsAny(asset.Name, `/\`) || asset.Name == "." || asset.Name == ".." || asset.Size <= 0 || len(asset.SHA256) != 64 {
			return fmt.Errorf("the release lists an invalid package %q", asset.Name)
		}
	}
	return nil
}

type version struct {
	numbers [3]int
	pre     string
}

func parseVersion(text string) (version, error) {
	core, pre, _ := strings.Cut(text, "-")
	parts := strings.Split(core, ".")
	if len(parts) != 3 {
		return version{}, fmt.Errorf("version %q must look like 1.2.3", text)
	}
	var v version
	for i, part := range parts {
		n, err := strconv.Atoi(part)
		if err != nil || n < 0 || n > 1_000_000 || part != strconv.Itoa(n) {
			return version{}, fmt.Errorf("version %q must look like 1.2.3", text)
		}
		v.numbers[i] = n
	}
	for _, r := range pre {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r == '.' || r == '-') || strings.Contains(pre, "..") {
			return version{}, fmt.Errorf("version %q must look like 1.2.3", text)
		}
	}
	v.pre = pre
	return v, nil
}

// Compare orders two versions: negative if a is older than b, zero if equal. A
// version with a pre-release suffix is older than the same without one.
func Compare(a, b string) (int, error) {
	va, err := parseVersion(a)
	if err != nil {
		return 0, err
	}
	vb, err := parseVersion(b)
	if err != nil {
		return 0, err
	}
	for i := range va.numbers {
		if va.numbers[i] != vb.numbers[i] {
			if va.numbers[i] < vb.numbers[i] {
				return -1, nil
			}
			return 1, nil
		}
	}
	switch {
	case va.pre == vb.pre:
		return 0, nil
	case va.pre == "":
		return 1, nil
	case vb.pre == "":
		return -1, nil
	case va.pre < vb.pre:
		return -1, nil
	}
	return 1, nil
}
