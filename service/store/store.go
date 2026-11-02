// Package store persists imported requests, jobs and results in SQLite, so a
// restart neither reruns a completed request nor loses a completed comparison.
//
// The database is the record. Callers keep in-memory state only to stream
// progress for the job that is running. The store treats a job's JSON as
// opaque; the few columns beside it exist to find, order and retain jobs.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite" // pure Go: no CGO, so Windows cross-builds stay simple
)

// SchemaVersion is bumped whenever a migration is added.
const SchemaVersion = 1

const schema = `
CREATE TABLE IF NOT EXISTS meta (key TEXT PRIMARY KEY, value TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS jobs (
	id TEXT PRIMARY KEY,
	request_id TEXT NOT NULL,
	state TEXT NOT NULL,
	error_code TEXT NOT NULL DEFAULT '',
	queued_at INTEGER NOT NULL,
	job_json BLOB NOT NULL
);
CREATE INDEX IF NOT EXISTS jobs_queued_at ON jobs (queued_at);
CREATE TABLE IF NOT EXISTS inputs (
	job_id TEXT PRIMARY KEY REFERENCES jobs(id) ON DELETE CASCADE,
	export_json BLOB,
	comparison_json BLOB
);
CREATE TABLE IF NOT EXISTS imports (
	session_id TEXT NOT NULL,
	request_id TEXT NOT NULL,
	fingerprint TEXT NOT NULL,
	job_id TEXT NOT NULL REFERENCES jobs(id) ON DELETE CASCADE,
	PRIMARY KEY (session_id, request_id)
);`

// Job is the stored shape of a dashboard job.
type Job struct {
	ID        string
	RequestID string
	State     string
	ErrorCode string
	QueuedAt  time.Time
	JSON      []byte
}

// Inputs are the snapshot a job was created from: the pasted export (for
// imports) and the exact prepared comparison, which stays reproducible after
// an engine change.
type Inputs struct {
	Export     []byte
	Comparison []byte
}

// ImportKey is an export's identity.
type ImportKey struct{ Session, Request string }

// Existing is a previously accepted import.
type Existing struct {
	Fingerprint string
	Job         Job
}

// Retryable reports whether an identical re-paste should start a new attempt
// under this identity instead of returning this failed job: the job failed for a
// reason the service caused and the content is unchanged.
func (e Existing) Retryable(fingerprint string) bool {
	return e.Fingerprint == fingerprint && e.Job.State == "failed" && retryableCodes[e.Job.ErrorCode]
}

// retryableCodes are failures the service caused, not the input: an identical
// re-paste starts a new attempt under the same identity instead of returning
// the failed one.
var retryableCodes = map[string]bool{"interrupted": true, "simulation_canceled": true}

type Store struct {
	db   *sql.DB
	lock func()
}

// Open opens (creating if needed) the database in dir and takes the directory's
// single-service lock. An empty dir gives an in-memory store that is lost on exit.
func Open(dir string) (*Store, error) {
	dsn := "file::memory:?_pragma=foreign_keys(1)"
	var release func()
	if dir != "" {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, err
		}
		var err error
		if release, err = lockDirectory(dir); err != nil {
			return nil, err
		}
		dsn = "file:" + filepath.ToSlash(filepath.Join(dir, "needsim.db")) +
			"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(1)"
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		if release != nil {
			release()
		}
		return nil, err
	}
	// One connection serializes access and keeps an in-memory database alive.
	db.SetMaxOpenConns(1)
	s := &Store{db: db, lock: release}
	if err := s.migrate(); err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) migrate() error {
	if _, err := s.db.Exec(schema); err != nil {
		return fmt.Errorf("create schema: %w", err)
	}
	var version string
	err := s.db.QueryRow(`SELECT value FROM meta WHERE key = 'schema_version'`).Scan(&version)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		_, err = s.db.Exec(`INSERT INTO meta (key, value) VALUES ('schema_version', ?)`, fmt.Sprint(SchemaVersion))
		return err
	case err != nil:
		return err
	case version != fmt.Sprint(SchemaVersion):
		return fmt.Errorf("the database has schema version %s, this build expects %d; use a newer build or a fresh data directory", version, SchemaVersion)
	}
	return nil
}

// Close closes the database and releases the directory lock.
func (s *Store) Close() error {
	err := s.db.Close()
	if s.lock != nil {
		s.lock()
	}
	return err
}

// CreateJob records a new job and, for an import, its identity, atomically. If
// the identity already exists it records nothing and returns the existing import,
// except when that import failed for a reason the service caused and the
// fingerprint is the same: then the identity moves to the new job and nil is
// returned, so the caller runs it.
func (s *Store) CreateJob(ctx context.Context, job Job, inputs Inputs, key *ImportKey, fingerprint string) (*Existing, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if key != nil {
		existing, err := findImport(ctx, tx, *key)
		if err != nil {
			return nil, err
		}
		if existing != nil {
			if !existing.Retryable(fingerprint) {
				return existing, nil
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM imports WHERE session_id = ? AND request_id = ?`, key.Session, key.Request); err != nil {
				return nil, err
			}
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO jobs (id, request_id, state, error_code, queued_at, job_json) VALUES (?, ?, ?, ?, ?, ?)`,
		job.ID, job.RequestID, job.State, job.ErrorCode, job.QueuedAt.UnixMilli(), job.JSON); err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO inputs (job_id, export_json, comparison_json) VALUES (?, ?, ?)`, job.ID, inputs.Export, inputs.Comparison); err != nil {
		return nil, err
	}
	if key != nil {
		if _, err := tx.ExecContext(ctx, `INSERT INTO imports (session_id, request_id, fingerprint, job_id) VALUES (?, ?, ?, ?)`, key.Session, key.Request, fingerprint, job.ID); err != nil {
			return nil, err
		}
	}
	return nil, tx.Commit()
}

type queryer interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func scanJob(row *sql.Row) (*Job, error) {
	var job Job
	var queued int64
	if err := row.Scan(&job.ID, &job.RequestID, &job.State, &job.ErrorCode, &queued, &job.JSON); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	job.QueuedAt = time.UnixMilli(queued).UTC()
	return &job, nil
}

const jobColumns = `jobs.id, jobs.request_id, jobs.state, jobs.error_code, jobs.queued_at, jobs.job_json`

func findImport(ctx context.Context, q queryer, key ImportKey) (*Existing, error) {
	var fingerprint string
	row := q.QueryRowContext(ctx, `SELECT imports.fingerprint, `+jobColumns+` FROM imports JOIN jobs ON jobs.id = imports.job_id WHERE imports.session_id = ? AND imports.request_id = ?`, key.Session, key.Request)
	var job Job
	var queued int64
	if err := row.Scan(&fingerprint, &job.ID, &job.RequestID, &job.State, &job.ErrorCode, &queued, &job.JSON); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	job.QueuedAt = time.UnixMilli(queued).UTC()
	return &Existing{Fingerprint: fingerprint, Job: job}, nil
}

// FindImport returns the import with this identity, or nil.
func (s *Store) FindImport(ctx context.Context, key ImportKey) (*Existing, error) {
	return findImport(ctx, s.db, key)
}

// UpdateJob replaces a job's state and JSON. A job that no longer exists (it was
// pruned while running) is ignored.
func (s *Store) UpdateJob(ctx context.Context, job Job) error {
	_, err := s.db.ExecContext(ctx, `UPDATE jobs SET state = ?, error_code = ?, job_json = ? WHERE id = ?`, job.State, job.ErrorCode, job.JSON, job.ID)
	return err
}

// Get returns a job by ID, or nil.
func (s *Store) Get(ctx context.Context, id string) (*Job, error) {
	return scanJob(s.db.QueryRowContext(ctx, `SELECT `+jobColumns+` FROM jobs WHERE id = ?`, id))
}

// Latest returns the most recently queued job, or nil.
func (s *Store) Latest(ctx context.Context) (*Job, error) {
	return scanJob(s.db.QueryRowContext(ctx, `SELECT `+jobColumns+` FROM jobs ORDER BY queued_at DESC, rowid DESC LIMIT 1`))
}

// List returns up to limit jobs, newest first.
func (s *Store) List(ctx context.Context, limit int) ([]Job, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+jobColumns+` FROM jobs ORDER BY queued_at DESC, rowid DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var jobs []Job
	for rows.Next() {
		var job Job
		var queued int64
		if err := rows.Scan(&job.ID, &job.RequestID, &job.State, &job.ErrorCode, &queued, &job.JSON); err != nil {
			return nil, err
		}
		job.QueuedAt = time.UnixMilli(queued).UTC()
		jobs = append(jobs, job)
	}
	return jobs, rows.Err()
}

// Unfinished returns jobs recorded as queued or running. After a restart none can
// really be running, so the caller marks each one failed.
func (s *Store) Unfinished(ctx context.Context) ([]Job, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+jobColumns+` FROM jobs WHERE state IN ('queued', 'running') ORDER BY queued_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var jobs []Job
	for rows.Next() {
		var job Job
		var queued int64
		if err := rows.Scan(&job.ID, &job.RequestID, &job.State, &job.ErrorCode, &queued, &job.JSON); err != nil {
			return nil, err
		}
		job.QueuedAt = time.UnixMilli(queued).UTC()
		jobs = append(jobs, job)
	}
	return jobs, rows.Err()
}

// Inputs returns the snapshot a job was created from.
func (s *Store) Inputs(ctx context.Context, id string) (*Inputs, error) {
	var inputs Inputs
	err := s.db.QueryRowContext(ctx, `SELECT export_json, comparison_json FROM inputs WHERE job_id = ?`, id).Scan(&inputs.Export, &inputs.Comparison)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return &inputs, err
}

// Prune keeps the newest keep jobs (never a queued or running one) and deletes the
// rest with their inputs and identities. It returns how many were deleted.
func (s *Store) Prune(ctx context.Context, keep int) (int, error) {
	result, err := s.db.ExecContext(ctx, `DELETE FROM jobs WHERE state NOT IN ('queued', 'running') AND id NOT IN (SELECT id FROM jobs ORDER BY queued_at DESC, rowid DESC LIMIT ?)`, keep)
	if err != nil {
		return 0, err
	}
	n, err := result.RowsAffected()
	return int(n), err
}

// Count returns the number of stored jobs.
func (s *Store) Count(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM jobs`).Scan(&n)
	return n, err
}
