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
	pre     []string // pre-release identifiers ("rc.10" is ["rc", "10"]); none for a release
}

// ValidVersion reports whether text is a version the updater accepts: 1.2.3 with an
// optional pre-release suffix of dot-separated identifiers (1.2.3-rc.1). The release
// script checks its -version with this, so it can never sign one the updater refuses.
func ValidVersion(text string) error {
	_, err := parseVersion(text)
	return err
}

// parseVersion follows Semantic Versioning: each identifier is non-empty ASCII letters,
// digits and hyphens, and a numeric one has no leading zero. The suffix also names a
// folder under versions/, which these characters keep inside it.
func parseVersion(text string) (version, error) {
	invalid := fmt.Errorf("version %q must look like 1.2.3 or 1.2.3-rc.1", text)
	core, pre, hasPre := strings.Cut(text, "-")
	parts := strings.Split(core, ".")
	if len(parts) != 3 {
		return version{}, invalid
	}
	var v version
	for i, part := range parts {
		n, err := strconv.Atoi(part)
		if err != nil || n < 0 || n > 1_000_000 || part != strconv.Itoa(n) {
			return version{}, invalid
		}
		v.numbers[i] = n
	}
	if !hasPre {
		return v, nil
	}
	if len(pre) > 64 {
		return version{}, invalid
	}
	for _, identifier := range strings.Split(pre, ".") {
		if identifier == "" || (numeric(identifier) && len(identifier) > 1 && identifier[0] == '0') {
			return version{}, invalid
		}
		for _, r := range identifier {
			if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r == '-') {
				return version{}, invalid
			}
		}
		v.pre = append(v.pre, identifier)
	}
	return v, nil
}

func numeric(identifier string) bool {
	for _, r := range identifier {
		if r < '0' || r > '9' {
			return false
		}
	}
	return identifier != ""
}

// Compare orders two versions: negative if a is older than b, zero if equal, by
// Semantic Versioning precedence. A version with a pre-release suffix is older than
// the same without one; suffixes compare identifier by identifier, numeric ones as
// numbers (rc.9 before rc.10) and before alphanumeric ones, and a suffix that runs
// out first is older (rc before rc.1).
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
	case len(va.pre) == 0 && len(vb.pre) == 0:
		return 0, nil
	case len(va.pre) == 0:
		return 1, nil
	case len(vb.pre) == 0:
		return -1, nil
	}
	for i := 0; i < len(va.pre) && i < len(vb.pre); i++ {
		if order := compareIdentifiers(va.pre[i], vb.pre[i]); order != 0 {
			return order, nil
		}
	}
	switch {
	case len(va.pre) < len(vb.pre):
		return -1, nil
	case len(va.pre) > len(vb.pre):
		return 1, nil
	}
	return 0, nil
}

// compareIdentifiers orders two pre-release identifiers. Numeric ones have no leading
// zeros, so the shorter is smaller and equal lengths compare as text, with no overflow.
func compareIdentifiers(a, b string) int {
	an, bn := numeric(a), numeric(b)
	switch {
	case an && bn && len(a) != len(b):
		if len(a) < len(b) {
			return -1
		}
		return 1
	case an && !bn:
		return -1
	case !an && bn:
		return 1
	}
	return strings.Compare(a, b)
}
