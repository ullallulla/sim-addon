package screenshots

import (
	"container/list"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"needsim/transport"

	"github.com/fsnotify/fsnotify"
)

const (
	DefaultWorkers = 2
	maxPending     = 256
	queueSize      = 16
	recentLimit    = 1024
	maxAttempts    = 5
)

type Config struct {
	Directory string
	Workers   int
}

type Receipt struct {
	Sequence   uint64    `json:"sequence"`
	Payload    string    `json:"payload"`
	Filename   string    `json:"filename"`
	SHA256     string    `json:"sha256"`
	ReceivedAt time.Time `json:"received_at"`
}

type Status struct {
	State       string           `json:"state"`
	Directory   string           `json:"directory,omitempty"`
	Workers     int              `json:"workers"`
	Pending     int              `json:"pending"`
	Active      int              `json:"active"`
	Processed   uint64           `json:"processed"`
	Received    uint64           `json:"received"`
	Ignored     uint64           `json:"ignored"`
	Unsupported uint64           `json:"unsupported"`
	Duplicates  uint64           `json:"duplicates"`
	Failed      uint64           `json:"failed"`
	Dropped     uint64           `json:"dropped"`
	Error       string           `json:"error,omitempty"`
	Warning     string           `json:"warning,omitempty"`
	LastFailure string           `json:"last_failure,omitempty"`
	Latest      *Receipt         `json:"latest"`
	Transport   transport.Status `json:"transport"`
}

// Watcher owns one coordinator, a fixed decoder pool and bounded queues/caches.
// Start it before capturing: existing files are intentionally not imported.
type Watcher struct {
	mu       sync.Mutex
	status   Status
	cancel   context.CancelFunc
	done     chan struct{}
	assembly *transport.Assembler
	// Timing and decoder hooks keep failure/concurrency tests deterministic.
	poll, settle, lifetime time.Duration
	decoder                func(context.Context, decodeJob) decodeResult
}

type candidate struct {
	info                            os.FileInfo
	firstSeen, stableSince, retryAt time.Time
	attempts                        int
	inflight, dirty                 bool
}

type decodeJob struct {
	directory, name string
	info            os.FileInfo
	candidate       *candidate
}

// smallLRU bounds both completed-file metadata and content deduplication. Only
// the coordinator uses these caches; no filesystem data lives in the HTTP layer.
type smallLRU struct {
	items map[string]*list.Element
	order *list.List
}

type cacheEntry struct {
	key  string
	info os.FileInfo
}

func newLRU() *smallLRU { return &smallLRU{items: make(map[string]*list.Element), order: list.New()} }
func (c *smallLRU) get(key string) (os.FileInfo, bool) {
	entry, ok := c.items[key]
	if !ok {
		return nil, false
	}
	c.order.MoveToFront(entry)
	return entry.Value.(cacheEntry).info, true
}
func (c *smallLRU) add(key string, info os.FileInfo) {
	if entry, ok := c.items[key]; ok {
		entry.Value = cacheEntry{key, info}
		c.order.MoveToFront(entry)
		return
	}
	c.items[key] = c.order.PushFront(cacheEntry{key, info})
	if c.order.Len() > recentLimit {
		entry := c.order.Back()
		delete(c.items, entry.Value.(cacheEntry).key)
		c.order.Remove(entry)
	}
}

func New(ctx context.Context, config Config) (*Watcher, error) {
	return start(ctx, config, nil)
}

func start(ctx context.Context, config Config, configure func(*Watcher)) (*Watcher, error) {
	if strings.TrimSpace(config.Directory) == "" {
		return nil, errors.New("screenshots-dir must name an existing directory")
	}
	if config.Workers == 0 {
		config.Workers = DefaultWorkers
	}
	if config.Workers < 1 || config.Workers > 4 {
		return nil, errors.New("screenshot-workers must be between 1 and 4")
	}
	directory, err := filepath.Abs(config.Directory)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(directory)
	if err != nil || !info.IsDir() {
		return nil, fmt.Errorf("screenshots-dir must name an existing directory: %s", directory)
	}
	fs, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, fmt.Errorf("create screenshot watcher: %w", err)
	}
	if err := fs.Add(directory); err != nil {
		fs.Close()
		return nil, fmt.Errorf("watch screenshots-dir: %w", err)
	}
	ctx, cancel := context.WithCancel(ctx)
	w := &Watcher{status: Status{State: "watching", Directory: directory, Workers: config.Workers},
		cancel: cancel, done: make(chan struct{}), poll: 250 * time.Millisecond,
		settle: 750 * time.Millisecond, lifetime: 30 * time.Second, decoder: decode, assembly: transport.NewAssembler()}
	if configure != nil {
		configure(w)
	}
	go w.run(ctx, fs, info)
	return w, nil
}

func (w *Watcher) Status() Status {
	w.mu.Lock()
	defer w.mu.Unlock()
	status := w.status
	status.Transport = w.assembly.Status()
	if status.Latest != nil {
		value := *status.Latest
		status.Latest = &value
	}
	return status
}

func (w *Watcher) LatestSnapshot() *transport.Snapshot { return w.assembly.Latest() }

// Close is idempotent and joins the coordinator and decoder pool. Cancellation
// is checked between bounded image/QR operations; it cannot interrupt a decoder
// library call already running on a worker.
func (w *Watcher) Close() { w.cancel(); <-w.done }

func imageName(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".jpg", ".jpeg", ".png":
		return true
	}
	return false
}

func (w *Watcher) run(ctx context.Context, fs *fsnotify.Watcher, directoryInfo os.FileInfo) {
	jobs, results := make(chan decodeJob, queueSize), make(chan decodeResult, w.status.Workers)
	var workers sync.WaitGroup
	for range w.status.Workers {
		workers.Go(func() {
			for {
				select {
				case <-ctx.Done():
					return
				case job := <-jobs:
					if ctx.Err() != nil {
						return
					}
					result := w.decoder(ctx, job)
					select {
					case results <- result:
					case <-ctx.Done():
						return
					}
				}
			}
		})
	}
	defer func() {
		w.cancel()
		fs.Close()
		workers.Wait()
		w.mu.Lock()
		w.status.State, w.status.Pending, w.status.Active = "stopped", 0, 0
		w.mu.Unlock()
		close(w.done)
	}()
	pending, completed, digests := make(map[string]*candidate), newLRU(), newLRU()
	ticker := time.NewTicker(w.poll)
	defer ticker.Stop()
	directory := w.status.Directory
	watching := true
	for {
		select {
		case <-ctx.Done():
			return
		case err, ok := <-fs.Errors:
			if !ok {
				return
			}
			w.mu.Lock()
			w.status.Warning = "Screenshot watcher event loss; recopy any missing capture. " + err.Error()
			w.mu.Unlock()
		case event, ok := <-fs.Events:
			if !ok {
				return
			}
			if filepath.Clean(event.Name) == directory && event.Has(fsnotify.Remove|fsnotify.Rename) {
				watching = false
				_ = fs.Remove(directory)
				w.mu.Lock()
				w.status.State, w.status.Error = "unavailable", "Screenshot directory was removed or renamed; waiting for it to return."
				w.mu.Unlock()
				continue
			}
			if !event.Has(fsnotify.Create|fsnotify.Write) || filepath.Dir(event.Name) != directory || !imageName(event.Name) {
				continue
			}
			name := filepath.Base(event.Name)
			if entry := pending[name]; entry != nil {
				if entry.inflight {
					entry.dirty = true
				} else {
					entry.stableSince = time.Now()
				}
				continue
			}
			if len(pending) >= maxPending {
				w.mu.Lock()
				w.status.Dropped++
				w.status.Warning = "Screenshot backlog is full; recopy missing captures after it drains."
				w.mu.Unlock()
				continue
			}
			info, err := os.Lstat(event.Name)
			if err != nil || !info.Mode().IsRegular() {
				continue
			}
			if previous, ok := completed.get(name); ok && sameFile(previous, info) {
				continue
			}
			now := time.Now()
			pending[name] = &candidate{info: info, firstSeen: now, stableSince: now}
		case now := <-ticker.C:
			w.assembly.Expire(now)
			current, err := os.Stat(directory)
			if err != nil || !current.IsDir() || !os.SameFile(current, directoryInfo) {
				if watching {
					_ = fs.Remove(directory)
					watching = false
				}
				w.mu.Lock()
				w.status.State, w.status.Error = "unavailable", "Screenshot directory is unavailable; waiting for it to return."
				w.mu.Unlock()
			}
			if !watching && err == nil && current.IsDir() {
				if err := fs.Add(directory); err == nil {
					watching, directoryInfo = true, current
					w.mu.Lock()
					w.status.State, w.status.Error = "watching", ""
					w.mu.Unlock()
				}
			}
			for name, entry := range pending {
				if entry.inflight {
					continue
				}
				if now.Sub(entry.firstSeen) >= w.lifetime {
					w.recordFailure(name, errors.New("screenshot did not become readable before timeout"))
					completed.add(name, entry.info)
					delete(pending, name)
					continue
				}
				info, err := os.Lstat(filepath.Join(directory, name))
				if err != nil || !info.Mode().IsRegular() {
					delete(pending, name)
					continue
				}
				if !sameFile(info, entry.info) {
					entry.info, entry.stableSince, entry.attempts = info, now, 0
					continue
				}
				if info.Size() <= 0 || now.Sub(entry.stableSince) < w.settle || now.Before(entry.retryAt) {
					continue
				}
				if info.Size() > MaxBytes {
					w.recordFailure(name, errors.New("screenshot exceeds 32 MiB"))
					completed.add(name, entry.info)
					delete(pending, name)
					continue
				}
				select {
				case jobs <- decodeJob{directory, name, info, entry}:
					entry.inflight, entry.dirty = true, false
					entry.attempts++
				default: // Leave it pending; never block native filesystem events.
				}
			}
		case result := <-results:
			entry := pending[result.job.name]
			if entry != result.job.candidate {
				continue
			}
			entry.inflight = false
			now := time.Now()
			info, err := os.Lstat(filepath.Join(directory, result.job.name))
			if err != nil || !info.Mode().IsRegular() {
				delete(pending, result.job.name)
				continue
			}
			if entry.dirty || !sameFile(info, result.job.info) {
				entry.info, entry.stableSince, entry.attempts = info, now, 0
				continue
			}
			if result.err != nil && result.retry && entry.attempts < maxAttempts && now.Sub(entry.firstSeen) < w.lifetime {
				entry.retryAt = now.Add(w.settle)
				continue
			}
			completed.add(result.job.name, info)
			delete(pending, result.job.name)
			if result.err != nil {
				w.recordFailure(result.job.name, result.err)
				continue
			}
			w.mu.Lock()
			w.status.Processed++
			_, duplicate := digests.get(result.digest)
			if duplicate {
				w.status.Duplicates++
			} else {
				digests.add(result.digest, nil)
			}
			accepted, unsupported, frameSeen := false, false, false
			for _, payload := range result.payloads {
				if payload == TestPayload {
					accepted = true
				} else if strings.HasPrefix(payload, transport.FramePrefix) {
					// Identical JPGs may repair an expired assembly. Multipart
					// identity/index deduplication belongs to the assembler.
					frameSeen = true
					_ = w.assembly.Add(payload, now)
				} else if strings.HasPrefix(payload, Prefix) {
					unsupported = true
				}
			}
			if !duplicate {
				if accepted {
					w.status.Received++
					w.status.Latest = &Receipt{w.status.Received, TestPayload, result.job.name, result.digest, now.UTC()}
				} else if !frameSeen {
					w.status.Ignored++
					if unsupported {
						w.status.Unsupported++
					}
				}
			}
			w.mu.Unlock()
		}
		w.mu.Lock()
		w.status.Pending, w.status.Active = len(pending), 0
		for _, entry := range pending {
			if entry.inflight {
				w.status.Active++
			}
		}
		// Active reports queued/running decoder work, not additional goroutines.
		w.mu.Unlock()
	}
}

func (w *Watcher) recordFailure(name string, err error) {
	w.mu.Lock()
	w.status.Failed++
	w.status.LastFailure = name + ": " + err.Error()
	w.mu.Unlock()
}
