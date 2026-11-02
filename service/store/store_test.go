package store

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

var ctx = context.Background()

func job(id, state, code string, at int) Job {
	return Job{ID: id, RequestID: "request-" + id, State: state, ErrorCode: code, QueuedAt: time.UnixMilli(int64(at)), JSON: []byte(`{"id":"` + id + `"}`)}
}

func TestImportIdentityIsDurableAndConflictsAreRefused(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	key := ImportKey{"session", "request"}
	if existing, err := s.CreateJob(ctx, job("a", "queued", "", 1), Inputs{Export: []byte("export"), Comparison: []byte("comparison")}, &key, "fp1"); err != nil || existing != nil {
		t.Fatalf("first import: %v %v", existing, err)
	}
	completed := job("a", "complete", "", 1)
	completed.JSON = []byte(`{"id":"a","state":"complete"}`)
	if err := s.UpdateJob(ctx, completed); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	// A restart: same directory, new process state.
	s, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	existing, err := s.CreateJob(ctx, job("b", "queued", "", 2), Inputs{}, &key, "fp1")
	if err != nil || existing == nil || existing.Job.ID != "a" || existing.Job.State != "complete" || string(existing.Job.JSON) != `{"id":"a","state":"complete"}` {
		t.Fatalf("a repeated paste must return the stored job: %+v %v", existing, err)
	}
	existing, err = s.CreateJob(ctx, job("c", "queued", "", 3), Inputs{}, &key, "different")
	if err != nil || existing == nil || existing.Fingerprint != "fp1" || existing.Job.ID != "a" {
		t.Fatalf("conflicting content must see the original: %+v %v", existing, err)
	}
	if n, _ := s.Count(ctx); n != 1 {
		t.Fatalf("a deduplicated paste must create no job, found %d", n)
	}
	inputs, err := s.Inputs(ctx, "a")
	if err != nil || inputs == nil || string(inputs.Export) != "export" || string(inputs.Comparison) != "comparison" {
		t.Fatalf("input snapshot lost: %+v %v", inputs, err)
	}
}

func TestOnlyServiceCausedFailuresAreRetriedWithTheSameFingerprint(t *testing.T) {
	s, err := Open("")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, tt := range []struct {
		code  string
		retry bool
	}{{"interrupted", true}, {"simulation_canceled", true}, {"engine_process_failed", false}, {"simulation_timeout", false}} {
		key := ImportKey{"s", tt.code}
		if _, err := s.CreateJob(ctx, job("first-"+tt.code, "queued", "", 1), Inputs{}, &key, "fp"); err != nil {
			t.Fatal(err)
		}
		if err := s.UpdateJob(ctx, job("first-"+tt.code, "failed", tt.code, 1)); err != nil {
			t.Fatal(err)
		}
		existing, err := s.CreateJob(ctx, job("second-"+tt.code, "queued", "", 2), Inputs{}, &key, "fp")
		if err != nil || (existing == nil) != tt.retry {
			t.Fatalf("%s: retry=%v, got existing=%v err=%v", tt.code, tt.retry, existing, err)
		}
		if tt.retry {
			found, _ := s.FindImport(ctx, key)
			if found == nil || found.Job.ID != "second-"+tt.code {
				t.Fatalf("%s: the identity must move to the new attempt: %+v", tt.code, found)
			}
		}
		// A different fingerprint is a conflict whatever the failure was.
		if existing, _ := s.CreateJob(ctx, job("third-"+tt.code, "queued", "", 3), Inputs{}, &key, "other"); existing == nil {
			t.Fatalf("%s: a conflicting fingerprint must be refused", tt.code)
		}
	}
}

func TestLatestUnfinishedAndPrune(t *testing.T) {
	s, err := Open("")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for i, state := range []string{"complete", "failed", "running", "queued", "complete"} {
		key := ImportKey{"s", string(rune('a' + i))}
		if _, err := s.CreateJob(ctx, job(string(rune('a'+i)), state, "", i+1), Inputs{}, &key, "fp"); err != nil {
			t.Fatal(err)
		}
	}
	if latest, _ := s.Latest(ctx); latest == nil || latest.ID != "e" {
		t.Fatalf("latest: %+v", latest)
	}
	unfinished, err := s.Unfinished(ctx)
	if err != nil || len(unfinished) != 2 || unfinished[0].ID != "c" || unfinished[1].ID != "d" {
		t.Fatalf("unfinished: %+v %v", unfinished, err)
	}
	// Retention never deletes work that has not finished, and cascades identities.
	if n, err := s.Prune(ctx, 1); err != nil || n != 2 {
		t.Fatalf("prune: %d %v", n, err)
	}
	if found, _ := s.FindImport(ctx, ImportKey{"s", "a"}); found != nil {
		t.Fatal("a pruned job's identity must go with it")
	}
	if n, _ := s.Count(ctx); n != 3 {
		t.Fatalf("expected the newest finished job and both unfinished ones, found %d", n)
	}
	if missing, err := s.Get(ctx, "nope"); err != nil || missing != nil {
		t.Fatalf("unknown job: %v %v", missing, err)
	}
}

func TestOneServiceOwnsADataDirectoryAndACrashedOwnerIsTakenOver(t *testing.T) {
	dir := t.TempDir()
	first, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	// The second open belongs to this same process, which is alive but is not "another"
	// service: use a foreign live PID (the parent) to prove refusal.
	if err := os.WriteFile(filepath.Join(dir, ".lock"), []byte(strconv.Itoa(os.Getppid())), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(dir); err == nil || !strings.Contains(err.Error(), "in use by another needsim service") {
		t.Fatalf("a live owner must refuse a second service: %v", err)
	}
	first.Close()
	// A lock left by a process that no longer exists does not block the next start.
	if err := os.WriteFile(filepath.Join(dir, ".lock"), []byte("2147483646"), 0o600); err != nil {
		t.Fatal(err)
	}
	second, err := Open(dir)
	if err != nil {
		t.Fatalf("a stale lock must be taken over: %v", err)
	}
	second.Close()
	if _, err := os.Stat(filepath.Join(dir, ".lock")); !os.IsNotExist(err) {
		t.Fatal("closing must release the lock")
	}
}

func TestANewerSchemaIsNotSilentlyUsed(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE meta SET value = '99' WHERE key = 'schema_version'`); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if _, err := Open(dir); err == nil || !strings.Contains(err.Error(), "schema version 99") {
		t.Fatalf("a newer database must be refused: %v", err)
	}
}
