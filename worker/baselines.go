package worker

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sync"
)

// baselineCacheSize bounds how many baseline results stay in memory.
const baselineCacheSize = 32

// baselineCache remembers completed baseline runs, so a burst of rolls for one
// character simulates that character once. It is in memory only: after a restart
// the baseline is simply simulated again.
type baselineCache struct {
	mu      sync.Mutex
	entries map[string]*Result
	order   []string // oldest first
}

func (c *baselineCache) get(key string) (*Result, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	result, ok := c.entries[key]
	return result, ok
}

func (c *baselineCache) put(key string, result *Result) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[string]*Result)
	}
	if _, exists := c.entries[key]; !exists {
		c.order = append(c.order, key)
	}
	c.entries[key] = result
	for len(c.order) > baselineCacheSize {
		delete(c.entries, c.order[0])
		c.order = c.order[1:]
	}
}

// baselineKey identifies a baseline run completely. The validated native input
// already holds the whole character (talents, gear, enchants, professions,
// weapon skills), the rotation, consumables, buffs and encounter, and the
// quality parameters (iterations, seed). Added to it are what else can change the
// number: the exact engine binary, the adapter version and the worker version.
// The request ID labels a run but cannot change it, so it is not part of the key.
func (r *Runner) baselineKey(baseline *validatedJob) string {
	digest := sha256.Sum256(baseline.native)
	return fmt.Sprintf("%s|engine=%s|adapter=%d|worker=%d", hex.EncodeToString(digest[:]), r.manifest.BinarySHA256, AdapterVersion, Version)
}
