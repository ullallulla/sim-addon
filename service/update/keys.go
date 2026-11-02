package update

import (
	"crypto/ed25519"
	"crypto/rand"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// releasePublic is the hex ed25519 public key releases must be signed with. It is
// committed; the matching private key never is. "unset" until `needsim release
// keygen` has been run and its output committed.
//
//go:embed release.pub
var releasePublic string

// PublicKey returns the key embedded in this build.
func PublicKey() (ed25519.PublicKey, error) {
	text := strings.TrimSpace(releasePublic)
	if text == "" || text == "unset" {
		return nil, errors.New("this build has no release key, so updates cannot be verified; run `needsim release keygen` and commit service/update/release.pub")
	}
	key, err := hex.DecodeString(text)
	if err != nil || len(key) != ed25519.PublicKeySize {
		return nil, errors.New("the embedded release key is malformed")
	}
	return ed25519.PublicKey(key), nil
}

// GenerateKey writes a new private key to path (refusing to overwrite one) and
// returns the matching public key in hex. The path should be outside the repository.
func GenerateKey(path string) (string, error) {
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", fmt.Errorf("cannot create %s (it must not already exist): %w", path, err)
	}
	defer file.Close()
	if _, err := file.WriteString(hex.EncodeToString(private) + "\n"); err != nil {
		return "", err
	}
	return hex.EncodeToString(public), nil
}

// ReadPrivateKey reads a key written by GenerateKey.
func ReadPrivateKey(path string) (ed25519.PrivateKey, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	key, err := hex.DecodeString(strings.TrimSpace(string(data)))
	if err != nil || len(key) != ed25519.PrivateKeySize {
		return nil, errors.New("the private key file is malformed")
	}
	return ed25519.PrivateKey(key), nil
}

// Verify checks a base64 signature over the exact manifest bytes.
func Verify(manifest []byte, signature string, public ed25519.PublicKey) error {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(signature))
	if err != nil || len(raw) != ed25519.SignatureSize {
		return errors.New("the release signature is malformed")
	}
	if !ed25519.Verify(public, manifest, raw) {
		return errors.New("the release signature does not match: this release was not signed by the NeedSim release key")
	}
	return nil
}
