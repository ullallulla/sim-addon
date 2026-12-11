package update

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	neturl "net/url"
	"strings"
	"time"
)

// DefaultAPI is GitHub's API root.
const DefaultAPI = "https://api.github.com"

// Limits keep a misbehaving server from filling the disk or memory.
const (
	maxManifestBytes = 256 * 1024
	maxPackageBytes  = 300 * 1024 * 1024
)

// Source says where releases are. Token is optional for public repositories; for a
// private repository it is a read-only GitHub token (stored in plain text).
type Source struct {
	Repo  string `json:"repo"`            // OWNER/REPO
	Token string `json:"token,omitempty"` // optional for public repos; read-only for private repos
	API   string `json:"api,omitempty"`
}

func (s Source) Validate() error {
	owner, name, ok := strings.Cut(s.Repo, "/")
	if !ok || owner == "" || name == "" || strings.ContainsAny(s.Repo, " \t\n?#") || strings.Count(s.Repo, "/") != 1 {
		return errors.New("the release repository must look like OWNER/REPO")
	}
	return nil
}

// Client reads releases. HTTP may be replaced in tests.
type Client struct {
	Source
	HTTP *http.Client
}

type releaseAsset struct {
	Name               string `json:"name"`
	URL                string `json:"url"`
	BrowserDownloadURL string `json:"browser_download_url,omitempty"`
	Size               int64  `json:"size"`
}

// Release is the latest release as GitHub reports it.
type Release struct {
	Tag    string         `json:"tag_name"`
	Assets []releaseAsset `json:"assets"`
}

func (c *Client) httpClient() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	// Go drops the Authorization header when a redirect leaves the original host, which
	// matters because GitHub sends asset downloads to a storage host.
	return &http.Client{Timeout: 5 * time.Minute, CheckRedirect: func(next *http.Request, via []*http.Request) error {
		if len(via) > 5 {
			return errors.New("too many redirects")
		}
		// Never send the token anywhere but the host it was given for, port included;
		// Go's own rule compares host names only.
		if next.URL.Host != via[0].URL.Host {
			next.Header.Del("Authorization")
		}
		return nil
	}}
}

func (c *Client) api() string {
	if c.API != "" {
		return strings.TrimRight(c.API, "/")
	}
	return DefaultAPI
}

func (c *Client) get(ctx context.Context, url, accept string, limit int64) ([]byte, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Accept", accept)
	request.Header.Set("User-Agent", "NeedSim")
	request.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	// The token goes only to the API's own host, never to a URL a response merely names.
	if api, err := neturl.Parse(c.api()); c.Token != "" && err == nil && strings.EqualFold(api.Host, request.URL.Host) {
		request.Header.Set("Authorization", "Bearer "+c.Token)
	}
	response, err := c.httpClient().Do(request)
	if err != nil {
		return nil, redact(err, c.Token)
	}
	defer response.Body.Close()
	switch {
	case response.StatusCode == http.StatusUnauthorized || response.StatusCode == http.StatusForbidden:
		if c.Token == "" {
			return nil, errors.New("GitHub refused the request (the repository may be private or rate-limited; try again later or set a token)")
		}
		return nil, errors.New("GitHub refused the token (expired, revoked, or without read access to the release repository)")
	case response.StatusCode == http.StatusNotFound:
		if c.Token == "" {
			return nil, errors.New("GitHub could not find that release or repository")
		}
		return nil, errors.New("GitHub could not find that release or repository (or the token cannot see it)")
	case response.StatusCode != http.StatusOK:
		return nil, fmt.Errorf("GitHub answered %s", response.Status)
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, limit+1))
	if err != nil {
		return nil, redact(err, c.Token)
	}
	if int64(len(data)) > limit {
		return nil, errors.New("the download is larger than allowed")
	}
	return data, nil
}

// redact keeps a token out of any error text.
func redact(err error, token string) error {
	if token == "" {
		return err
	}
	return errors.New(strings.ReplaceAll(err.Error(), token, "[token]"))
}

// Latest asks for the newest release.
func (c *Client) Latest(ctx context.Context) (*Release, error) {
	if err := c.Validate(); err != nil {
		return nil, err
	}
	data, err := c.get(ctx, c.api()+"/repos/"+c.Repo+"/releases/latest", "application/vnd.github+json", maxManifestBytes)
	if err != nil {
		return nil, err
	}
	var release Release
	if err := json.Unmarshal(data, &release); err != nil {
		return nil, errors.New("GitHub's answer was not a release")
	}
	return &release, nil
}

func (r *Release) asset(name string) (releaseAsset, bool) {
	for _, asset := range r.Assets {
		if asset.Name == name {
			return asset, true
		}
	}
	return releaseAsset{}, false
}

// assetURL picks the direct download URL for unauthenticated public releases (avoiding
// REST API rate-limit hits) and the API asset URL when authenticating with a token.
func (c *Client) assetURL(asset releaseAsset) string {
	if c.Token == "" && asset.BrowserDownloadURL != "" {
		return asset.BrowserDownloadURL
	}
	return asset.URL
}

// Manifest downloads and verifies the signed manifest. Nothing in it is trusted,
// or even parsed, until the signature has been checked.
func (c *Client) Manifest(ctx context.Context, release *Release, public ed25519.PublicKey) (*Manifest, error) {
	body, ok := release.asset("release.json")
	signature, signed := release.asset("release.json.sig")
	if !ok || !signed {
		return nil, errors.New("the release has no signed manifest (release.json and release.json.sig)")
	}
	manifestBytes, err := c.get(ctx, c.assetURL(body), "application/octet-stream", maxManifestBytes)
	if err != nil {
		return nil, err
	}
	signatureBytes, err := c.get(ctx, c.assetURL(signature), "application/octet-stream", 4096)
	if err != nil {
		return nil, err
	}
	if err := Verify(manifestBytes, string(signatureBytes), public); err != nil {
		return nil, err
	}
	var manifest Manifest
	if err := json.Unmarshal(manifestBytes, &manifest); err != nil {
		return nil, errors.New("the signed manifest is not valid JSON")
	}
	return &manifest, manifest.Validate()
}

// Package downloads one asset and checks it against the manifest's size and SHA-256.
func (c *Client) Package(ctx context.Context, release *Release, asset Asset) ([]byte, error) {
	listed, ok := release.asset(asset.Name)
	if !ok {
		return nil, fmt.Errorf("the release does not contain %s", asset.Name)
	}
	if asset.Size > maxPackageBytes {
		return nil, errors.New("the package is larger than allowed")
	}
	data, err := c.get(ctx, c.assetURL(listed), "application/octet-stream", maxPackageBytes)
	if err != nil {
		return nil, err
	}
	digest := sha256.Sum256(data)
	if int64(len(data)) != asset.Size || hex.EncodeToString(digest[:]) != strings.ToLower(asset.SHA256) {
		return nil, errors.New("the downloaded package does not match the signed manifest; nothing was installed")
	}
	return data, nil
}
