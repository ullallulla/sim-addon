package main

import (
	"context"
	"crypto/ed25519"
	"path/filepath"
	"sync"
	"time"

	"needsim/service/httpapi"
	"needsim/service/update"
)

// updateCheckInterval is how often a running service looks for a newer release.
const updateCheckInterval = 24 * time.Hour

// updateChecker looks for newer releases in the background and remembers the answer for the status panel. It only
// reads: installing stays the person's `needsim update`, which needs the service stopped. With no update source
// saved it does nothing and never touches the network.
type updateChecker struct {
	configPath string
	api        string
	running    string
	public     func() (ed25519.PublicKey, error)
	now        func() time.Time

	mu     sync.Mutex
	status httpapi.UpdateStatus
}

func newUpdateChecker(dataDir, running, api string) *updateChecker {
	return &updateChecker{configPath: filepath.Join(dataDir, "update.json"), api: api, running: running,
		public: update.PublicKey, now: time.Now, status: httpapi.UpdateStatus{Current: running}}
}

func (c *updateChecker) Status() httpapi.UpdateStatus {
	c.mu.Lock()
	defer c.mu.Unlock()
	status := c.status
	// The source can be saved while the service runs, so ask each time.
	source := readSource(c.configPath)
	status.Configured = source.Repo != "" && source.Token != ""
	return status
}

func (c *updateChecker) CheckNow(ctx context.Context) httpapi.UpdateStatus {
	c.mu.Lock()
	if c.status.Checking {
		c.mu.Unlock()
		return c.Status()
	}
	c.status.Checking = true
	c.mu.Unlock()

	available, err := c.check(ctx)

	c.mu.Lock()
	now := c.now()
	c.status.Checking, c.status.CheckedAt = false, &now
	c.status.Available, c.status.Error = available, ""
	if err != nil {
		c.status.Error = err.Error()
	}
	c.mu.Unlock()
	return c.Status()
}

// check returns the newer version, or "" when this one is current.
func (c *updateChecker) check(ctx context.Context) (string, error) {
	source := readSource(c.configPath)
	if source.Repo == "" || source.Token == "" {
		return "", nil
	}
	if c.api != "" {
		source.API = c.api
	}
	public, err := c.public()
	if err != nil {
		return "", err
	}
	client := &update.Client{Source: source}
	release, err := client.Latest(ctx)
	if err != nil {
		return "", err
	}
	manifest, err := client.Manifest(ctx, release, public)
	if err != nil {
		return "", err
	}
	newer, err := isNewer(manifest.Version, c.running)
	if err != nil || !newer {
		return "", err
	}
	return manifest.Version, nil
}

// Run checks shortly after start and then daily, until ctx ends. A failed check (offline, a bad token) is only
// recorded in the status; it never stops the service.
func (c *updateChecker) Run(ctx context.Context, first time.Duration) {
	timer := time.NewTimer(first)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		if c.Status().Configured {
			checkCtx, cancel := context.WithTimeout(ctx, time.Minute)
			c.CheckNow(checkCtx)
			cancel()
		}
		timer.Reset(updateCheckInterval)
	}
}
