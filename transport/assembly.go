package transport

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"sync"
	"time"

	"needsim/protocol"
)

const (
	MaxActive     = 8
	MaxRemembered = 1024
	MaxAttempts   = 3
	IdleTimeout   = 2 * time.Minute
	TotalTimeout  = 15 * time.Minute
)

type Progress struct {
	SessionID      string    `json:"session_id"`
	RequestID      string    `json:"request_id"`
	State          string    `json:"state"`
	SHA256         string    `json:"sha256"`
	PayloadBytes   int       `json:"payload_bytes"`
	ReceivedFrames int       `json:"received_frames"`
	TotalFrames    int       `json:"total_frames"`
	MissingFrames  []int     `json:"missing_frames"`
	Attempt        int       `json:"attempt"`
	StartedAt      time.Time `json:"started_at"`
	UpdatedAt      time.Time `json:"updated_at"`
	Error          string    `json:"error,omitempty"`
}

type Snapshot struct {
	Sequence        uint64          `json:"sequence"`
	SessionID       string          `json:"session_id"`
	RequestID       string          `json:"request_id"`
	SHA256          string          `json:"sha256"`
	PayloadBytes    int             `json:"payload_bytes"`
	ReceivedAt      time.Time       `json:"received_at"`
	State           string          `json:"state"`
	ValidationError *protocol.Error `json:"validation_error,omitempty"`
	Request         json.RawMessage `json:"request"`
}

type Status struct {
	Active      int        `json:"active"`
	Frames      uint64     `json:"frames"`
	Duplicates  uint64     `json:"duplicates"`
	Completed   uint64     `json:"completed"`
	Unsupported uint64     `json:"unsupported"`
	Failed      uint64     `json:"failed"`
	Expired     uint64     `json:"expired"`
	LastError   string     `json:"last_error,omitempty"`
	Latest      *Progress  `json:"latest"`
	Transfers   []Progress `json:"transfers"`
}

type record struct {
	progress Progress
	parts    [][]byte
	lastNew  time.Time
	terminal bool
}

// Assembler retains at most eight partial payloads, 1024 identity tombstones,
// and one full snapshot. All counters/deduplication are session-local.
type Assembler struct {
	mu      sync.Mutex
	records map[string]*record
	order   []string // Recently touched identities, oldest first.
	status  Status
	latest  *Snapshot
}

func NewAssembler() *Assembler           { return &Assembler{records: make(map[string]*record)} }
func key(session, request string) string { return session + "/" + request }

func (a *Assembler) touch(id string) {
	a.order = slices.DeleteFunc(a.order, func(value string) bool { return value == id })
	a.order = append(a.order, id)
}

func (a *Assembler) active() int {
	count := 0
	for _, item := range a.records {
		if item.parts != nil {
			count++
		}
	}
	return count
}

func (a *Assembler) fail(item *record, state, reason string, now time.Time) {
	item.progress.MissingFrames = cloneProgress(item).MissingFrames
	item.parts = nil
	item.progress.State, item.progress.Error, item.progress.UpdatedAt = state, reason, now
	if state == "expired" {
		a.status.Expired++
	} else {
		a.status.Failed++
	}
	a.status.LastError = reason
}

func (a *Assembler) expire(now time.Time) {
	for _, item := range a.records {
		if item.parts != nil && (now.Sub(item.lastNew) >= IdleTimeout || now.Sub(item.progress.StartedAt) >= TotalTimeout) {
			a.fail(item, "expired", "snapshot frames expired; resend the same frozen request", now)
		}
	}
}

func (a *Assembler) Expire(now time.Time) { a.mu.Lock(); defer a.mu.Unlock(); a.expire(now) }

// Add validates a complete frame before allocating assembly storage. Duplicate
// frames never refresh expiry. Completed/unsupported identities never complete
// twice while remembered, even if screenshots use different image bytes.
func (a *Assembler) Add(text string, now time.Time) error {
	frame, err := Parse(text)
	a.mu.Lock()
	defer a.mu.Unlock()
	if err != nil {
		a.status.Failed++
		a.status.LastError = err.Error()
		return err
	}
	a.expire(now)
	id := key(frame.SessionID, frame.RequestID)
	item := a.records[id]
	if item != nil && (item.progress.SHA256 != frame.SHA256 || item.progress.TotalFrames != frame.Count || item.progress.PayloadBytes != frame.Length) {
		a.status.Failed++
		a.status.LastError = "conflicting metadata for the same snapshot identity"
		return fmt.Errorf("%s", a.status.LastError)
	}
	if item != nil && item.terminal {
		a.status.Duplicates++
		a.touch(id)
		return nil
	}
	if item == nil || item.parts == nil {
		if a.active() >= MaxActive {
			a.status.LastError = "too many partial snapshots; wait for expiry before resending"
			return fmt.Errorf("%s", a.status.LastError)
		}
		if item == nil {
			if len(a.records) >= MaxRemembered {
				for _, oldest := range a.order {
					if a.records[oldest].parts == nil {
						delete(a.records, oldest)
						a.order = slices.DeleteFunc(a.order, func(value string) bool { return value == oldest })
						break
					}
				}
			}
			item = &record{progress: Progress{SessionID: frame.SessionID, RequestID: frame.RequestID,
				SHA256: frame.SHA256, TotalFrames: frame.Count, PayloadBytes: frame.Length}}
			a.records[id] = item
		}
		if item.progress.Attempt >= MaxAttempts {
			return fmt.Errorf("snapshot retry limit reached; collect a new export")
		}
		item.progress.Attempt++
		item.progress.MissingFrames = nil
		item.progress.State, item.progress.Error, item.progress.ReceivedFrames = "receiving", "", 0
		item.progress.StartedAt, item.lastNew = now, now
		item.parts = make([][]byte, frame.Count)
	}
	a.touch(id)
	index := frame.Index - 1
	if item.parts[index] != nil {
		if !bytes.Equal(item.parts[index], frame.Data) {
			a.fail(item, "failed", "conflicting duplicate snapshot frame; resend all frames", now)
			return fmt.Errorf("conflicting duplicate snapshot frame")
		}
		a.status.Duplicates++
		return nil
	}
	item.parts[index] = frame.Data
	item.progress.ReceivedFrames++
	item.progress.UpdatedAt, item.lastNew = now, now
	a.status.Frames++
	if item.progress.ReceivedFrames != frame.Count {
		return nil
	}
	data := bytes.Join(item.parts, nil)
	if len(data) != frame.Length || fmt.Sprintf("%x", sha256.Sum256(data)) != frame.SHA256 {
		a.fail(item, "failed", "snapshot length or SHA-256 mismatch; resend all frames", now)
		return fmt.Errorf("snapshot integrity check failed")
	}
	var request protocol.Request
	if failure := protocol.DecodeObject(bytes.NewReader(data), &request); failure != nil {
		a.fail(item, "failed", "invalid snapshot JSON: "+failure.Message, now)
		return fmt.Errorf("invalid snapshot JSON")
	}
	if request.SessionID != frame.SessionID || request.RequestID != frame.RequestID {
		a.fail(item, "failed", "frame identity does not match snapshot JSON", now)
		return fmt.Errorf("snapshot identity mismatch")
	}
	failure := request.Validate()
	state := "complete"
	if failure != nil {
		state = "unsupported"
		a.status.Unsupported++
	} else {
		a.status.Completed++
	}
	sequence := a.status.Completed + a.status.Unsupported
	a.latest = &Snapshot{Sequence: sequence, SessionID: frame.SessionID, RequestID: frame.RequestID,
		SHA256: frame.SHA256, PayloadBytes: len(data), ReceivedAt: now.UTC(), State: state,
		ValidationError: failure, Request: json.RawMessage(data)}
	item.progress.State, item.parts, item.terminal = state, nil, true
	if failure != nil {
		item.progress.Error = failure.Code + ": " + failure.Message
	}
	return nil
}

func cloneProgress(item *record) Progress {
	progress := item.progress
	progress.MissingFrames = slices.Clone(progress.MissingFrames)
	if progress.MissingFrames == nil {
		progress.MissingFrames = make([]int, 0)
	}
	if item.parts != nil {
		progress.MissingFrames = make([]int, 0)
		for index, part := range item.parts {
			if part == nil {
				progress.MissingFrames = append(progress.MissingFrames, index+1)
			}
		}
	}
	return progress
}

func (a *Assembler) Status() Status {
	a.mu.Lock()
	defer a.mu.Unlock()
	status := a.status
	status.Active, status.Transfers = a.active(), make([]Progress, 0)
	for index := len(a.order) - 1; index >= 0; index-- {
		item := a.records[a.order[index]]
		if status.Latest == nil || item.progress.UpdatedAt.After(status.Latest.UpdatedAt) {
			value := cloneProgress(item)
			status.Latest = &value
		}
		if item.parts != nil {
			status.Transfers = append(status.Transfers, cloneProgress(item))
		}
	}
	return status
}

func (a *Assembler) Latest() *Snapshot {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.latest == nil {
		return nil
	}
	value := *a.latest
	value.Request = bytes.Clone(value.Request)
	if value.ValidationError != nil {
		failure := *value.ValidationError
		failure.Issues = slices.Clone(failure.Issues)
		value.ValidationError = &failure
	}
	return &value
}
