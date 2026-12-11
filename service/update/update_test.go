package update

import (
	"archive/zip"
	"bytes"
	"context"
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
	"sync"
	"testing"
)

func TestVersionOrder(t *testing.T) {
	for _, tt := range []struct {
		a, b string
		want int
	}{{"1.2.3", "1.2.3", 0}, {"1.2.3", "1.10.0", -1}, {"2.0.0", "1.99.99", 1}, {"1.0.0-rc1", "1.0.0", -1}, {"1.0.0", "1.0.0-rc1", 1}, {"1.0.0-a", "1.0.0-b", -1}} {
		if got, err := Compare(tt.a, tt.b); err != nil || got != tt.want {
			t.Errorf("Compare(%s, %s) = %d, %v; want %d", tt.a, tt.b, got, err, tt.want)
		}
	}
	for _, bad := range []string{"", "1.2", "1.2.3.4", "v1.2.3", "1.02.3", "a.b.c", "1.2.-3", "../1.0.0",
		"1.0.0-", "1.0.0-rc.", "1.0.0-.rc", "1.0.0-rc..1", "1.0.0-rc.01", "1.0.0-rc_1", "1.0.0-" + strings.Repeat("a", 65)} {
		if _, err := Compare(bad, "1.0.0"); err == nil {
			t.Errorf("version %q accepted", bad)
		}
		if ValidVersion(bad) == nil {
			t.Errorf("ValidVersion(%q) accepted it", bad)
		}
	}
}

// Pre-release suffixes follow Semantic Versioning precedence, its own example chain
// included: numeric identifiers compare as numbers, so rc.10 is newer than rc.9.
func TestPreReleaseOrder(t *testing.T) {
	chain := []string{"1.0.0-alpha", "1.0.0-alpha.1", "1.0.0-alpha.beta", "1.0.0-beta", "1.0.0-beta.2", "1.0.0-beta.11",
		"1.0.0-rc.1", "1.0.0-rc.9", "1.0.0-rc.10", "1.0.0-rc.99999999999999999999", "1.0.0-rc.x", "1.0.0", "1.0.1-0", "1.0.1"}
	for i, a := range chain {
		if ValidVersion(a) != nil {
			t.Fatalf("%s must be valid", a)
		}
		for j, b := range chain {
			want := 0
			switch {
			case i < j:
				want = -1
			case i > j:
				want = 1
			}
			if got, err := Compare(a, b); err != nil || got != want {
				t.Errorf("Compare(%s, %s) = %d, %v; want %d", a, b, got, err, want)
			}
		}
	}
	if got, _ := Compare("1.0.0-rc-1", "1.0.0-rc-1"); got != 0 {
		t.Error("hyphens inside an identifier are allowed and compare as text")
	}
}

func TestSignatureMustMatchTheExactBytesAndTheKey(t *testing.T) {
	public, private, _ := ed25519.GenerateKey(nil)
	_, otherPrivate, _ := ed25519.GenerateKey(nil)
	manifest := []byte(`{"version":"1.0.0"}`)
	sign := func(key ed25519.PrivateKey, data []byte) string {
		return base64.StdEncoding.EncodeToString(ed25519.Sign(key, data))
	}
	if err := Verify(manifest, sign(private, manifest)+"\n", public); err != nil {
		t.Fatalf("a good signature was refused: %v", err)
	}
	for name, signature := range map[string]string{
		"another key":     sign(otherPrivate, manifest),
		"changed content": sign(private, []byte(`{"version":"9.9.9"}`)),
		"not base64":      "%%%",
		"too short":       base64.StdEncoding.EncodeToString([]byte("short")),
		"empty":           "",
	} {
		if err := Verify(manifest, signature, public); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestKeygenWritesAPrivateKeyOnceAndNeverOverwrites(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "release.key")
	public, err := GenerateKey(path)
	if err != nil || len(public) != 64 {
		t.Fatalf("keygen: %q %v", public, err)
	}
	if info, err := os.Stat(path); err != nil || (runtime.GOOS != "windows" && info.Mode().Perm() != 0o600) {
		t.Fatalf("private key file: %v %v", info, err)
	}
	private, err := ReadPrivateKey(path)
	if err != nil || hex.EncodeToString(private.Public().(ed25519.PublicKey)) != public {
		t.Fatalf("the private key does not match the printed public key: %v", err)
	}
	if _, err := GenerateKey(path); err == nil {
		t.Fatal("an existing key must never be overwritten")
	}
}

func TestEmbeddedKeyMustBeSetBeforeUpdatesAreTrusted(t *testing.T) {
	saved := releasePublic
	defer func() { releasePublic = saved }()
	releasePublic = "unset\n"
	if _, err := PublicKey(); err == nil || !strings.Contains(err.Error(), "keygen") {
		t.Fatalf("an unset key must say how to set it: %v", err)
	}
	releasePublic = "zz"
	if _, err := PublicKey(); err == nil {
		t.Fatal("a malformed key was accepted")
	}
}

// ---- a fake GitHub release API -------------------------------------------------

func makeZip(t *testing.T, files map[string]string, modes map[string]os.FileMode) []byte {
	t.Helper()
	var buffer bytes.Buffer
	writer := zip.NewWriter(&buffer)
	for name, content := range files {
		header := &zip.FileHeader{Name: name, Method: zip.Deflate}
		mode := os.FileMode(0o644)
		if m, ok := modes[name]; ok {
			mode = m
		}
		header.SetMode(mode)
		entry, err := writer.CreateHeader(header)
		if err != nil {
			t.Fatal(err)
		}
		entry.Write([]byte(content))
	}
	writer.Close()
	return buffer.Bytes()
}

func goodPackage(t *testing.T, version string) []byte {
	exe := "needsim"
	if runtime.GOOS == "windows" {
		exe += ".exe"
	}
	root := fmt.Sprintf("needsim-%s-%s-%s/", version, runtime.GOOS, runtime.GOARCH)
	return makeZip(t, map[string]string{root + exe: "binary " + version, root + "engines/forever/x/file": "engine", root + "VERSION": version + "\n"},
		map[string]os.FileMode{root + exe: 0o755})
}

type fakeGitHub struct {
	t             *testing.T
	server, cdn   *httptest.Server
	mu            sync.Mutex
	apiAuth       []string // Authorization headers the API host saw
	cdnAuth       []string // ... and the redirect target saw
	manifestBytes []byte
	signature     string
	zipBytes      []byte
	zipName       string
}

func newFakeGitHub(t *testing.T, private ed25519.PrivateKey, version string, tamper func(*fakeGitHub)) *fakeGitHub {
	f := &fakeGitHub{t: t, zipBytes: goodPackage(t, version)}
	f.zipName = fmt.Sprintf("needsim-%s-%s-%s.zip", version, runtime.GOOS, runtime.GOARCH)
	digest := sha256.Sum256(f.zipBytes)
	manifest := Manifest{Version: version, Created: "2026-11-02T00:00:00Z", EngineRevision: "abc",
		Assets: []Asset{{Name: f.zipName, OS: runtime.GOOS, Arch: runtime.GOARCH, Size: int64(len(f.zipBytes)), SHA256: hex.EncodeToString(digest[:])}}}
	f.manifestBytes, _ = json.MarshalIndent(manifest, "", "  ")
	f.signature = base64.StdEncoding.EncodeToString(ed25519.Sign(private, f.manifestBytes))
	if tamper != nil {
		tamper(f)
	}
	// The CDN stands in for the storage host GitHub redirects asset downloads to.
	f.cdn = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.cdnAuth = append(f.cdnAuth, r.Header.Get("Authorization"))
		f.mu.Unlock()
		switch r.URL.Path {
		case "/manifest":
			w.Write(f.manifestBytes)
		case "/signature":
			w.Write([]byte(f.signature))
		case "/package":
			w.Write(f.zipBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.apiAuth = append(f.apiAuth, r.Header.Get("Authorization"))
		f.mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer secret-token" {
			http.Error(w, "bad credentials", http.StatusUnauthorized)
			return
		}
		base := "http://" + r.Host
		switch r.URL.Path {
		case "/repos/owner/repo/releases/latest":
			json.NewEncoder(w).Encode(map[string]any{"tag_name": "v" + version, "assets": []map[string]any{
				{"name": "release.json", "url": base + "/assets/1", "size": len(f.manifestBytes)},
				{"name": "release.json.sig", "url": base + "/assets/2", "size": len(f.signature)},
				{"name": f.zipName, "url": base + "/assets/3", "size": len(f.zipBytes)},
			}})
		case "/assets/1", "/assets/2", "/assets/3":
			target := map[string]string{"/assets/1": "/manifest", "/assets/2": "/signature", "/assets/3": "/package"}[r.URL.Path]
			http.Redirect(w, r, f.cdn.URL+target, http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(func() { f.server.Close(); f.cdn.Close() })
	return f
}

func (f *fakeGitHub) client() *Client {
	return &Client{Source: Source{Repo: "owner/repo", Token: "secret-token", API: f.server.URL}}
}

func TestFullDownloadVerifiesAndNeverForwardsTheTokenToTheRedirectHost(t *testing.T) {
	public, private, _ := ed25519.GenerateKey(nil)
	github := newFakeGitHub(t, private, "1.1.0", nil)
	client := github.client()
	release, err := client.Latest(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	manifest, err := client.Manifest(context.Background(), release, public)
	if err != nil || manifest.Version != "1.1.0" {
		t.Fatalf("manifest: %+v %v", manifest, err)
	}
	asset, ok := manifest.AssetFor(runtime.GOOS, runtime.GOARCH)
	if !ok {
		t.Fatal("no package for this platform")
	}
	data, err := client.Package(context.Background(), release, asset)
	if err != nil || !bytes.Equal(data, github.zipBytes) {
		t.Fatalf("package: %v", err)
	}
	for _, header := range github.cdnAuth {
		if header != "" {
			t.Fatalf("the token was forwarded to the redirect host: %q", header)
		}
	}
	if len(github.cdnAuth) != 3 || len(github.apiAuth) < 4 {
		t.Fatalf("expected the API to see the token and the storage host not: api %v, cdn %v", github.apiAuth, github.cdnAuth)
	}
}

func TestATamperedOrMisSignedReleaseIsRefusedBeforeAnythingIsTrusted(t *testing.T) {
	public, private, _ := ed25519.GenerateKey(nil)
	_, other, _ := ed25519.GenerateKey(nil)
	for name, tamper := range map[string]func(*fakeGitHub){
		"signed by another key": func(f *fakeGitHub) {
			f.signature = base64.StdEncoding.EncodeToString(ed25519.Sign(other, f.manifestBytes))
		},
		"manifest edited after signing": func(f *fakeGitHub) {
			f.manifestBytes = bytes.Replace(f.manifestBytes, []byte(`"1.1.0"`), []byte(`"9.9.9"`), 1)
		},
		"unsigned": func(f *fakeGitHub) { f.signature = "" },
	} {
		github := newFakeGitHub(t, private, "1.1.0", tamper)
		client := github.client()
		release, err := client.Latest(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := client.Manifest(context.Background(), release, public); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestAPackageThatDoesNotMatchTheSignedChecksumIsRefused(t *testing.T) {
	public, private, _ := ed25519.GenerateKey(nil)
	github := newFakeGitHub(t, private, "1.1.0", nil)
	github.zipBytes = append(github.zipBytes, 'x') // the host serves something else than what was signed
	client := github.client()
	release, _ := client.Latest(context.Background())
	manifest, err := client.Manifest(context.Background(), release, public)
	if err != nil {
		t.Fatal(err)
	}
	asset, _ := manifest.AssetFor(runtime.GOOS, runtime.GOARCH)
	if _, err := client.Package(context.Background(), release, asset); err == nil || !strings.Contains(err.Error(), "does not match the signed manifest") {
		t.Fatalf("a swapped package must be refused: %v", err)
	}
}

func TestTheTokenNeverAppearsInErrorsAndBadTokensAreExplained(t *testing.T) {
	_, private, _ := ed25519.GenerateKey(nil)
	github := newFakeGitHub(t, private, "1.1.0", nil)
	bad := &Client{Source: Source{Repo: "owner/repo", Token: "wrong-token", API: github.server.URL}}
	if _, err := bad.Latest(context.Background()); err == nil || strings.Contains(err.Error(), "wrong-token") || !strings.Contains(err.Error(), "refused the token") {
		t.Fatalf("a bad token must be explained without echoing it: %v", err)
	}
	unreachable := &Client{Source: Source{Repo: "owner/repo", Token: "secret-token", API: "http://127.0.0.1:1"}}
	if _, err := unreachable.Latest(context.Background()); err == nil || strings.Contains(err.Error(), "secret-token") {
		t.Fatalf("a network error must not echo the token: %v", err)
	}
	missing := &Client{Source: Source{Repo: "owner/missing", Token: "secret-token", API: github.server.URL}}
	if _, err := missing.Latest(context.Background()); err == nil || !strings.Contains(err.Error(), "could not find") {
		t.Fatalf("a missing repository: %v", err)
	}
	for _, repo := range []string{"", "owner", "owner/", "/repo", "a/b/c", "owner/re po", "owner/repo?x"} {
		if err := (Source{Repo: repo}).Validate(); err == nil {
			t.Errorf("repository %q accepted", repo)
		}
	}
}

// ---- unpacking and versions ----------------------------------------------------

func TestUnpackRefusesUnsafePackagesAndLeavesNothingBehind(t *testing.T) {
	exe := "needsim"
	if runtime.GOOS == "windows" {
		exe += ".exe"
	}
	for name, files := range map[string]map[string]string{
		"parent path":      {"p/" + exe: "x", "p/engines/a": "x", "p/../../escape": "x"},
		"absolute path":    {"p/" + exe: "x", "p/engines/a": "x", "/etc/passwd": "x"},
		"backslash":        {"p/" + exe: "x", "p/engines/a": "x", `p\..\escape`: "x"},
		"drive letter":     {"p/" + exe: "x", "p/engines/a": "x", "C:/escape": "x"},
		"no executable":    {"p/engines/a": "x"},
		"no engines":       {"p/" + exe: "x"},
		"dot-dot in place": {"p/" + exe: "x", "p/engines/a": "x", "p/a/../b": "x"},
	} {
		install := Install{Root: t.TempDir()}
		if err := install.Unpack(makeZip(t, files, nil), "1.1.0"); err == nil {
			t.Errorf("%s: accepted", name)
		}
		entries, _ := os.ReadDir(filepath.Join(install.Root, "versions"))
		if len(entries) != 0 {
			t.Errorf("%s: left %d entries behind", name, len(entries))
		}
		if _, err := os.Stat(filepath.Join(install.Root, "..", "escape")); err == nil {
			t.Errorf("%s: wrote outside the install", name)
		}
	}
	install := Install{Root: t.TempDir()}
	if err := install.Unpack([]byte("not a zip"), "1.1.0"); err == nil {
		t.Error("a non-zip was accepted")
	}
	if err := install.Unpack(goodPackage(t, "1.1.0"), "../evil"); err == nil {
		t.Error("an unsafe version name was accepted")
	}
}

func TestUnpackInstallsSideBySideAndKeepsExecutableBits(t *testing.T) {
	install := Install{Root: t.TempDir()}
	if err := install.Unpack(goodPackage(t, "1.1.0"), "1.1.0"); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(install.Executable("1.1.0"))
	if err != nil || (runtime.GOOS != "windows" && info.Mode().Perm()&0o111 == 0) {
		t.Fatalf("the unpacked executable: %v %v", info, err)
	}
	if err := install.Unpack(goodPackage(t, "1.1.0"), "1.1.0"); err == nil {
		t.Fatal("installing the same version twice must be refused")
	}
	if data, _ := os.ReadFile(filepath.Join(install.Root, "versions", "1.1.0", "VERSION")); strings.TrimSpace(string(data)) != "1.1.0" {
		t.Fatalf("the top-level folder was not stripped: %q", data)
	}
}

func TestActivateRollbackAndPrune(t *testing.T) {
	install := Install{Root: t.TempDir()}
	os.WriteFile(filepath.Join(install.Root, "VERSION"), []byte("1.0.0\n"), 0o644)
	for _, v := range []string{"1.1.0", "1.2.0", "1.3.0", "1.4.0"} {
		if err := install.Unpack(goodPackage(t, v), v); err != nil {
			t.Fatal(err)
		}
	}
	if install.Current() != "" || install.BaseVersion() != "1.0.0" {
		t.Fatalf("a fresh install runs its base: current %q base %q", install.Current(), install.BaseVersion())
	}
	for _, v := range []string{"1.1.0", "1.2.0"} {
		if err := install.Activate(v); err != nil {
			t.Fatal(err)
		}
	}
	if err := install.Activate("9.9.9"); err == nil {
		t.Fatal("activating a version that is not installed must fail")
	}
	if to, err := install.Rollback(); err != nil || to != "1.1.0" || install.Current() != "1.1.0" {
		t.Fatalf("rollback: %q %v current %q", to, err, install.Current())
	}
	if to, err := install.Rollback(); err != nil || to != "" || install.Current() != "" {
		t.Fatalf("rollback to the base: %q %v", to, err)
	}
	if _, err := install.Rollback(); err == nil {
		t.Fatal("there is nothing earlier than the base")
	}
	install.Activate("1.2.0")
	install.Prune(2)
	remaining := install.Versions()
	if len(remaining) < 2 || remaining[len(remaining)-1] != "1.4.0" {
		t.Fatalf("prune must keep the newest: %v", remaining)
	}
	if _, err := os.Stat(install.Executable("1.2.0")); err != nil {
		t.Fatal("prune removed the current version")
	}
}

func TestFindInstallFromTheBaseAndFromAVersionFolder(t *testing.T) {
	root := filepath.Join("some", "dir", "needsim")
	if got := FindInstall(filepath.Join(root, "needsim")); got.Root != root {
		t.Errorf("base: %s", got.Root)
	}
	if got := FindInstall(filepath.Join(root, "versions", "1.1.0", "needsim")); got.Root != root {
		t.Errorf("version: %s", got.Root)
	}
}

func TestPreReleaseSuffixCannotEscapeTheVersionsFolder(t *testing.T) {
	for _, bad := range []string{"1.2.3-../x", "1.2.3-a/b", `1.2.3-a\b`, "1.2.3-a..b"} {
		if _, err := parseVersion(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	if _, err := parseVersion("1.2.3-rc.1"); err != nil {
		t.Error(err)
	}
}

func TestTokenIsNotSentToAnotherHost(t *testing.T) {
	var got string
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { got = r.Header.Get("Authorization") }))
	defer other.Close()
	api := httptest.NewServer(http.NotFoundHandler())
	defer api.Close()
	c := &Client{Source: Source{Repo: "a/b", Token: "secret", API: api.URL}}
	_, _ = c.get(context.Background(), other.URL, "x", 10)
	if got != "" {
		t.Fatalf("token sent to another host: %q", got)
	}
}

func TestPublicReleaseUsesBrowserDownloadURLWithoutToken(t *testing.T) {
	public, private, _ := ed25519.GenerateKey(nil)
	zipBytes := goodPackage(t, "1.2.0")
	zipName := fmt.Sprintf("needsim-1.2.0-%s-%s.zip", runtime.GOOS, runtime.GOARCH)
	digest := sha256.Sum256(zipBytes)
	manifestBytes, _ := json.MarshalIndent(Manifest{
		Version: "1.2.0", Created: "2026-12-11T00:00:00Z", EngineRevision: "abc",
		Assets: []Asset{{Name: zipName, OS: runtime.GOOS, Arch: runtime.GOARCH, Size: int64(len(zipBytes)), SHA256: hex.EncodeToString(digest[:])}},
	}, "", "  ")
	signature := base64.StdEncoding.EncodeToString(ed25519.Sign(private, manifestBytes))

	var apiHits, directHits int
	direct := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		directHits++
		if r.Header.Get("Authorization") != "" {
			t.Errorf("unexpected auth header on public download: %q", r.Header.Get("Authorization"))
		}
		switch r.URL.Path {
		case "/release.json":
			w.Write(manifestBytes)
		case "/release.json.sig":
			w.Write([]byte(signature))
		case "/" + zipName:
			w.Write(zipBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer direct.Close()

	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		apiHits++
		if r.Header.Get("Authorization") != "" {
			t.Errorf("unexpected auth header on public API request: %q", r.Header.Get("Authorization"))
		}
		switch r.URL.Path {
		case "/repos/ullallulla/sim-addon/releases/latest":
			json.NewEncoder(w).Encode(map[string]any{"tag_name": "v1.2.0", "assets": []map[string]any{
				{"name": "release.json", "url": "http://unused/1", "browser_download_url": direct.URL + "/release.json", "size": len(manifestBytes)},
				{"name": "release.json.sig", "url": "http://unused/2", "browser_download_url": direct.URL + "/release.json.sig", "size": len(signature)},
				{"name": zipName, "url": "http://unused/3", "browser_download_url": direct.URL + "/" + zipName, "size": len(zipBytes)},
			}})
		case "/repos/ullallulla/forbidden/releases/latest":
			http.Error(w, "rate limit", http.StatusForbidden)
		default:
			http.NotFound(w, r)
		}
	}))
	defer api.Close()

	client := &Client{Source: Source{Repo: "ullallulla/sim-addon", API: api.URL}}
	release, err := client.Latest(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	manifest, err := client.Manifest(context.Background(), release, public)
	if err != nil || manifest.Version != "1.2.0" {
		t.Fatalf("manifest: %+v %v", manifest, err)
	}
	asset, _ := manifest.AssetFor(runtime.GOOS, runtime.GOARCH)
	got, err := client.Package(context.Background(), release, asset)
	if err != nil || !bytes.Equal(got, zipBytes) {
		t.Fatalf("package: %v", err)
	}
	if apiHits != 1 || directHits != 3 {
		t.Fatalf("expected 1 API call and 3 direct downloads, got api=%d direct=%d", apiHits, directHits)
	}

	forbidden := &Client{Source: Source{Repo: "ullallulla/forbidden", API: api.URL}}
	if _, err := forbidden.Latest(context.Background()); err == nil || strings.Contains(err.Error(), "refused the token") {
		t.Fatalf("tokenless 403 error should not mention a token refusal: %v", err)
	}
}

func TestAddonChangedDetectsDifferencesBetweenVersions(t *testing.T) {
	exe := "needsim"
	if runtime.GOOS == "windows" {
		exe += ".exe"
	}
	install := Install{Root: t.TempDir()}
	writeAddon := func(dir string, files map[string]string) {
		for name, body := range files {
			p := filepath.Join(dir, filepath.FromSlash(name))
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	pkgWithAddon := func(v string, addon map[string]string) []byte {
		root := fmt.Sprintf("needsim-%s-%s-%s/", v, runtime.GOOS, runtime.GOARCH)
		files := map[string]string{
			root + exe:                 "bin",
			root + "engines/forever/x": "engine",
			root + "VERSION":           v + "\n",
		}
		for name, body := range addon {
			files[root+"addon/NeedSim/"+name] = body
		}
		return makeZip(t, files, map[string]os.FileMode{root + exe: 0o755})
	}

	// Base install has addon v1.
	writeAddon(install.AddonDir(""), map[string]string{"NeedSim.toc": "v1", "Core.lua": "print(1)"})

	if err := install.Unpack(pkgWithAddon("1.1.0", map[string]string{"NeedSim.toc": "v1", "Core.lua": "print(1)"}), "1.1.0"); err != nil {
		t.Fatal(err)
	}
	if install.AddonChanged("", "1.1.0") {
		t.Fatal("identical addon should not report changed")
	}

	if err := install.Unpack(pkgWithAddon("1.2.0", map[string]string{"NeedSim.toc": "v2", "Core.lua": "print(2)"}), "1.2.0"); err != nil {
		t.Fatal(err)
	}
	if !install.AddonChanged("1.1.0", "1.2.0") {
		t.Fatal("modified addon must report changed")
	}

	if err := install.Unpack(pkgWithAddon("1.3.0", map[string]string{"NeedSim.toc": "v2", "Core.lua": "print(2)", "Extra.lua": "new"}), "1.3.0"); err != nil {
		t.Fatal(err)
	}
	if !install.AddonChanged("1.2.0", "1.3.0") || !install.AddonChanged("1.3.0", "1.2.0") {
		t.Fatal("added or removed addon file must report changed")
	}

	// Package without an addon folder should not claim the addon changed.
	if err := install.Unpack(goodPackage(t, "1.4.0"), "1.4.0"); err != nil {
		t.Fatal(err)
	}
	if install.AddonChanged("1.3.0", "1.4.0") {
		t.Fatal("package with no addon folder should not report changed")
	}
}
