package main

import (
	"archive/zip"
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"needsim/service/store"
	"needsim/service/update"
)

// scriptPackage is a package whose "needsim" prints the given version, which is all
// the install's start-up check needs.
func scriptPackage(t *testing.T, packageVersion, printed string) []byte {
	t.Helper()
	root := fmt.Sprintf("needsim-%s-%s-%s/", packageVersion, runtime.GOOS, runtime.GOARCH)
	var buffer bytes.Buffer
	writer := zip.NewWriter(&buffer)
	for name, file := range map[string]struct {
		body string
		mode os.FileMode
	}{
		root + "needsim":              {"#!/bin/sh\necho " + printed + "\n", 0o755},
		root + "engines/forever/file": {"engine", 0o644},
		root + "VERSION":              {packageVersion + "\n", 0o644},
	} {
		header := &zip.FileHeader{Name: name, Method: zip.Deflate}
		header.SetMode(file.mode)
		entry, _ := writer.CreateHeader(header)
		entry.Write([]byte(file.body))
	}
	writer.Close()
	return buffer.Bytes()
}

func releaseServer(t *testing.T, private ed25519.PrivateKey, packageVersion string, archive []byte) *httptest.Server {
	t.Helper()
	name := fmt.Sprintf("needsim-%s-%s-%s.zip", packageVersion, runtime.GOOS, runtime.GOARCH)
	digest := sha256.Sum256(archive)
	manifest, _ := json.Marshal(update.Manifest{Version: packageVersion, Created: "2026-11-02T00:00:00Z", Assets: []update.Asset{
		{Name: name, OS: runtime.GOOS, Arch: runtime.GOARCH, Size: int64(len(archive)), SHA256: hex.EncodeToString(digest[:])}}})
	signature := base64.StdEncoding.EncodeToString(ed25519.Sign(private, manifest))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer read-only" {
			http.Error(w, "no", http.StatusUnauthorized)
			return
		}
		base := "http://" + r.Host
		switch r.URL.Path {
		case "/repos/me/releases/releases/latest":
			json.NewEncoder(w).Encode(map[string]any{"tag_name": "v" + packageVersion, "assets": []map[string]any{
				{"name": "release.json", "url": base + "/a/1"}, {"name": "release.json.sig", "url": base + "/a/2"}, {"name": name, "url": base + "/a/3"}}})
		case "/a/1":
			w.Write(manifest)
		case "/a/2":
			w.Write([]byte(signature))
		case "/a/3":
			w.Write(archive)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	return server
}

func updateEnv(t *testing.T, public ed25519.PublicKey, root string) updateEnvironment {
	t.Helper()
	exe := filepath.Join(root, "needsim")
	return updateEnvironment{executable: exe, public: func() (ed25519.PublicKey, error) { return public, nil }, goos: runtime.GOOS, goarch: runtime.GOARCH}
}

func installBase(t *testing.T, baseVersion string) string {
	t.Helper()
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "VERSION"), []byte(baseVersion+"\n"), 0o644)
	os.WriteFile(filepath.Join(root, "needsim"), []byte("base"), 0o755)
	return root
}

func TestUpdateCheckInstallRollbackEndToEnd(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake package is a shell script")
	}
	public, private, _ := ed25519.GenerateKey(nil)
	server := releaseServer(t, private, "1.1.0", scriptPackage(t, "1.1.0", "1.1.0"))
	root, data := installBase(t, "1.0.0"), t.TempDir()
	env := updateEnv(t, public, root)
	run := func(args ...string) (int, string, string) {
		var out, errs bytes.Buffer
		code := runUpdateIn(env, append([]string{"-data-dir", data, "-api", server.URL}, args...), &out, &errs)
		return code, out.String(), errs.String()
	}

	if code, _, errs := run("-check"); code != 1 || !strings.Contains(errs, "No update source is set") {
		t.Fatalf("without a source: %d %q", code, errs)
	}
	if code, out, _ := run("-repo", "me/releases", "-token", "read-only"); code != 0 || !strings.Contains(out, "plain text") {
		t.Fatalf("saving the source: %d %q", code, out)
	}
	if info, err := os.Stat(filepath.Join(data, "update.json")); err != nil || (runtime.GOOS != "windows" && info.Mode().Perm() != 0o600) {
		t.Fatalf("the token file must be private: %v %v", info, err)
	}
	if code, out, _ := run("-check"); code != 0 || !strings.Contains(out, "Version 1.1.0 is available (you have 1.0.0)") {
		t.Fatalf("check: %d %q", code, out)
	}
	if _, err := os.Stat(filepath.Join(root, "versions")); err == nil {
		t.Fatal("a check must install nothing")
	}
	if code, out, errs := run(); code != 0 || !strings.Contains(out, "Updated 1.0.0 → 1.1.0") {
		t.Fatalf("update: %d %q %q", code, out, errs)
	}
	install := update.FindInstall(env.executable)
	if install.Current() != "1.1.0" {
		t.Fatalf("the new version must be current: %q", install.Current())
	}
	if code, out, _ := run(); code != 0 || !strings.Contains(out, "Up to date (1.1.0)") {
		t.Fatalf("a second update: %d %q", code, out)
	}
	if code, out, _ := run("-rollback"); code != 0 || !strings.Contains(out, "1.0.0") || install.Current() != "" {
		t.Fatalf("rollback: %d %q current %q", code, out, install.Current())
	}
	// Updating again after a rollback switches back to the copy already installed,
	// without downloading it again (it used to fail with "already installed").
	if code, out, errs := run(); code != 0 || strings.Contains(out, "Downloading") ||
		!strings.Contains(out, "already installed") || !strings.Contains(out, "Updated 1.0.0 → 1.1.0") {
		t.Fatalf("update after a rollback: %d %q %q", code, out, errs)
	}
	if install.Current() != "1.1.0" {
		t.Fatalf("the reinstated version must be current: %q", install.Current())
	}
	if code, out, _ := run("-rollback"); code != 0 || !strings.Contains(out, "1.0.0") || install.Current() != "" {
		t.Fatalf("a second rollback: %d %q current %q", code, out, install.Current())
	}
}

// A versions/<v> folder that is not a complete install (for example one emptied by
// hand) is not reused: the update reports it instead of switching to it.
func TestAnIncompleteInstalledVersionIsNotReused(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake package is a shell script")
	}
	public, private, _ := ed25519.GenerateKey(nil)
	server := releaseServer(t, private, "1.1.0", scriptPackage(t, "1.1.0", "1.1.0"))
	root, data := installBase(t, "1.0.0"), t.TempDir()
	os.WriteFile(filepath.Join(data, "update.json"), []byte(`{"repo":"me/releases","token":"read-only"}`), 0o600)
	os.MkdirAll(filepath.Join(root, "versions", "1.1.0"), 0o755)
	var out, errs bytes.Buffer
	if code := runUpdateIn(updateEnv(t, public, root), []string{"-data-dir", data, "-api", server.URL}, &out, &errs); code != 1 || !strings.Contains(errs.String(), "not a complete copy") {
		t.Fatalf("%d %q %q", code, out.String(), errs.String())
	}
	if install := update.FindInstall(filepath.Join(root, "needsim")); install.Current() != "" {
		t.Fatalf("an incomplete version must not become current: %q", install.Current())
	}
}

func TestUpdateRefusesWhileTheServiceRunsAndAnUnsignedRelease(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake package is a shell script")
	}
	public, private, _ := ed25519.GenerateKey(nil)
	other, _, _ := ed25519.GenerateKey(nil)
	server := releaseServer(t, private, "1.1.0", scriptPackage(t, "1.1.0", "1.1.0"))
	root, data := installBase(t, "1.0.0"), t.TempDir()
	os.WriteFile(filepath.Join(data, "update.json"), []byte(`{"repo":"me/releases","token":"read-only"}`), 0o600)

	var out, errs bytes.Buffer
	service, err := store.Open(data) // a running service owns the data directory
	if err != nil {
		t.Fatal(err)
	}
	if code := runUpdateIn(updateEnv(t, public, root), []string{"-data-dir", data, "-api", server.URL}, &out, &errs); code != 1 || !strings.Contains(errs.String(), "service is running") {
		service.Close()
		t.Fatalf("an update must wait for the service: %d %q", code, errs.String())
	}
	service.Close()
	errs.Reset()
	if code := runUpdateIn(updateEnv(t, other, root), []string{"-data-dir", data, "-api", server.URL}, &out, &errs); code != 1 || !strings.Contains(errs.String(), "Refusing this release") {
		t.Fatalf("a release signed by an unknown key must be refused: %d %q", code, errs.String())
	}
	if _, err := os.Stat(filepath.Join(root, "versions")); err == nil {
		t.Fatal("a refused release left files behind")
	}
}

func TestAnInstalledVersionThatDoesNotStartIsRemoved(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake package is a shell script")
	}
	public, private, _ := ed25519.GenerateKey(nil)
	server := releaseServer(t, private, "1.1.0", scriptPackage(t, "1.1.0", "0.0.1")) // reports the wrong version
	root, data := installBase(t, "1.0.0"), t.TempDir()
	os.WriteFile(filepath.Join(data, "update.json"), []byte(`{"repo":"me/releases","token":"read-only"}`), 0o600)
	var out, errs bytes.Buffer
	if code := runUpdateIn(updateEnv(t, public, root), []string{"-data-dir", data, "-api", server.URL}, &out, &errs); code != 1 || !strings.Contains(errs.String(), "did not start correctly") {
		t.Fatalf("%d %q", code, errs.String())
	}
	install := update.FindInstall(filepath.Join(root, "needsim"))
	if install.Current() != "" || len(install.Versions()) != 0 {
		t.Fatalf("a failed install must change nothing: current %q versions %v", install.Current(), install.Versions())
	}
}

func TestDevelopmentBuildsCountAsOlderThanAnyRelease(t *testing.T) {
	if newer, err := isNewer("0.1.0", "dev"); err != nil || !newer {
		t.Fatalf("a release must be newer than a development build: %v %v", newer, err)
	}
	if newer, _ := isNewer("1.0.0", "1.0.0"); newer {
		t.Fatal("the same version is not an update")
	}
	if newer, _ := isNewer("0.9.0", "1.0.0"); newer {
		t.Fatal("an older release must never be installed by update")
	}
}

func TestKeygenWritesOutsideTheRepositoryAndPrintsTheKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "release.key")
	var out, errs bytes.Buffer
	if code := runRelease([]string{"keygen", "-out", path}, &out, &errs); code != 0 || !strings.Contains(out.String(), "service/update/release.pub") {
		t.Fatalf("keygen: %d %q %q", code, out.String(), errs.String())
	}
	if code := runRelease([]string{"keygen", "-out", path}, &out, &errs); code != 1 {
		t.Fatal("an existing key must not be overwritten")
	}
}

func TestPublicRepoUpdateDefaultRepoAndAddonChangeReminder(t *testing.T) {
	public, private, _ := ed25519.GenerateKey(nil)
	exe := "needsim"
	if runtime.GOOS == "windows" {
		exe += ".exe"
	}
	// Use a synthetic arch so the startup smoke-exec is skipped on Windows while still
	// exercising the real API fetch, signature check, unpack, activate, addon diff, and rollback.
	const testArch = "testarch"

	makePkg := func(v string, addonLua string) []byte {
		root := fmt.Sprintf("needsim-%s-%s-%s/", v, runtime.GOOS, testArch)
		var buf bytes.Buffer
		w := zip.NewWriter(&buf)
		for name, body := range map[string]string{
			root + exe:                        "bin " + v,
			root + "engines/forever/file":     "engine",
			root + "VERSION":                  v + "\n",
			root + "addon/NeedSim/NeedSim.lua": addonLua,
		} {
			hdr := &zip.FileHeader{Name: name, Method: zip.Deflate}
			hdr.SetMode(0o644)
			if strings.HasSuffix(name, exe) {
				hdr.SetMode(0o755)
			}
			f, _ := w.CreateHeader(hdr)
			f.Write([]byte(body))
		}
		w.Close()
		return buf.Bytes()
	}

	var currentVersion string
	var currentArchive []byte
	setRelease := func(v, addonLua string) {
		currentVersion = v
		currentArchive = makePkg(v, addonLua)
	}
	setRelease("1.1.0", "addon v1")

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			http.Error(w, "public repo should not need auth", http.StatusBadRequest)
			return
		}
		name := fmt.Sprintf("needsim-%s-%s-%s.zip", currentVersion, runtime.GOOS, testArch)
		digest := sha256.Sum256(currentArchive)
		manifest, _ := json.Marshal(update.Manifest{
			Version: currentVersion, Created: "2026-12-11T00:00:00Z",
			Assets: []update.Asset{{Name: name, OS: runtime.GOOS, Arch: testArch, Size: int64(len(currentArchive)), SHA256: hex.EncodeToString(digest[:])}},
		})
		sig := base64.StdEncoding.EncodeToString(ed25519.Sign(private, manifest))
		base := "http://" + r.Host
		switch r.URL.Path {
		case "/repos/ullallulla/sim-addon/releases/latest":
			json.NewEncoder(w).Encode(map[string]any{"tag_name": "v" + currentVersion, "assets": []map[string]any{
				{"name": "release.json", "url": base + "/unused", "browser_download_url": base + "/d/manifest"},
				{"name": "release.json.sig", "url": base + "/unused", "browser_download_url": base + "/d/sig"},
				{"name": name, "url": base + "/unused", "browser_download_url": base + "/d/pkg"},
			}})
		case "/d/manifest":
			w.Write(manifest)
		case "/d/sig":
			w.Write([]byte(sig))
		case "/d/pkg":
			w.Write(currentArchive)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	savedDefault := defaultUpdateRepo
	defaultUpdateRepo = "ullallulla/sim-addon"
	t.Cleanup(func() { defaultUpdateRepo = savedDefault })

	root, data := t.TempDir(), t.TempDir()
	os.WriteFile(filepath.Join(root, "VERSION"), []byte("1.0.0\n"), 0o644)
	os.WriteFile(filepath.Join(root, exe), []byte("base"), 0o755)
	os.MkdirAll(filepath.Join(root, "addon", "NeedSim"), 0o755)
	os.WriteFile(filepath.Join(root, "addon", "NeedSim", "NeedSim.lua"), []byte("addon v1"), 0o644)

	env := updateEnvironment{
		executable: filepath.Join(root, exe),
		public:     func() (ed25519.PublicKey, error) { return public, nil },
		goos:       runtime.GOOS,
		goarch:     testArch,
	}
	run := func(args ...string) (int, string, string) {
		var out, errs bytes.Buffer
		code := runUpdateIn(env, append([]string{"-data-dir", data, "-api", server.URL}, args...), &out, &errs)
		return code, out.String(), errs.String()
	}

	// Works out of the box with defaultUpdateRepo and no token or saved update.json.
	if code, out, errs := run(); code != 0 || !strings.Contains(out, "Updated 1.0.0 → 1.1.0") {
		t.Fatalf("public update 1.1.0: %d %q %q", code, out, errs)
	} else if strings.Contains(out, "WoW addon") {
		t.Fatalf("unchanged addon must not trigger reminder: %q", out)
	}

	// Next release changes the addon: reminder must be printed with the new addon path.
	setRelease("1.2.0", "addon v2")
	if code, out, errs := run(); code != 0 || !strings.Contains(out, "Updated 1.1.0 → 1.2.0") ||
		!strings.Contains(out, "The WoW addon changed in this version") ||
		!strings.Contains(out, filepath.Join("versions", "1.2.0", "addon", "NeedSim")) {
		t.Fatalf("public update 1.2.0 with addon change: %d %q %q", code, out, errs)
	}

	// Rolling back to 1.1.0 (which has addon v1) must also remind the user.
	if code, out, errs := run("-rollback"); code != 0 ||
		!strings.Contains(out, "The WoW addon differs in this version") ||
		!strings.Contains(out, filepath.Join("versions", "1.1.0", "addon", "NeedSim")) {
		t.Fatalf("rollback with addon diff: %d %q %q", code, out, errs)
	}

	// Saving a public repo explicitly should not warn about storing a plain-text token.
	if code, out, errs := run("-repo", "ullallulla/sim-addon"); code != 0 || strings.Contains(out, "plain text") {
		t.Fatalf("saving public repo: %d %q %q", code, out, errs)
	}
}
