package store

import (
	"context"
	"database/sql"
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
			found, _ := s.FindImport(ctx, key, "fp", "")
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
	if found, _ := s.FindImport(ctx, ImportKey{"s", "a"}, "fp", ""); found != nil {
		t.Fatal("a pruned job's identity must go with it")
	}
	if n, _ := s.Count(ctx); n != 3 {
		t.Fatalf("expected the newest finished job and both unfinished ones, found %d", n)
	}
	if missing, err := s.Get(ctx, "nope"); err != nil || missing != nil {
		t.Fatalf("unknown job: %v %v", missing, err)
	}
}

func TestOneServiceOwnsADataDirectory(t *testing.T) {
	dir := t.TempDir()
	if pid, busy := InUse(dir); busy {
		t.Fatalf("an unused directory is not in use (process %d)", pid)
	}
	first, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	// The operating system lock is per open file, so a second open in this same
	// process is refused exactly as another process would be.
	own := "(process " + strconv.Itoa(os.Getpid()) + ")"
	if _, err := Open(dir); err == nil || !strings.Contains(err.Error(), "in use by another needsim service") || !strings.Contains(err.Error(), own) {
		t.Fatalf("a live owner must refuse a second service, naming its process: %v", err)
	}
	if pid, busy := InUse(dir); !busy || pid != os.Getpid() {
		t.Fatalf("InUse while owned: %d %v", pid, busy)
	}
	if pid, busy := InUse(dir); !busy || pid != os.Getpid() {
		t.Fatalf("checking must not take the lock away from its owner: %d %v", pid, busy)
	}
	first.Close()
	if pid, busy := InUse(dir); busy {
		t.Fatalf("closing must release the lock (still owned by %d)", pid)
	}
	second, err := Open(dir)
	if err != nil {
		t.Fatalf("a released directory must open again: %v", err)
	}
	second.Close()
}

// A crash or power loss leaves the lock file behind with a process ID that may since
// have been given to another live process of the same user. Only the operating system
// lock counts, so neither the service nor the updater may be blocked by it.
func TestALockFileLeftByACrashNeverBlocks(t *testing.T) {
	dir := t.TempDir()
	for _, left := range []string{strconv.Itoa(os.Getppid()), strconv.Itoa(os.Getpid()), "2147483646", "not a pid", ""} {
		if err := os.WriteFile(filepath.Join(dir, ".lock"), []byte(left+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if pid, busy := InUse(dir); busy {
			t.Fatalf("a leftover lock file naming %q must not count as in use (process %d)", left, pid)
		}
		s, err := Open(dir)
		if err != nil {
			t.Fatalf("a leftover lock file naming %q must be taken over: %v", left, err)
		}
		s.Close()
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

// One export can run again with other settings, as a new job beside the first; the same settings are still a
// duplicate, and a different export under the same IDs is still a conflict. All of it survives a restart.
func TestTheSameExportRunsAgainWithOtherSettings(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	key := ImportKey{"session", "request"}
	export := Inputs{Export: []byte(`{"export":1}`)}
	if existing, err := s.CreateJob(ctx, job("a", "queued", "", 1), export, &key, "settings-1"); err != nil || existing != nil {
		t.Fatalf("first import: %+v %v", existing, err)
	}
	if existing, err := s.CreateJob(ctx, job("b", "queued", "", 2), export, &key, "settings-2"); err != nil || existing != nil {
		t.Fatalf("other settings must be a new run: %+v %v", existing, err)
	}
	s.Close()
	if s, err = Open(dir); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	digest := ExportDigest(export.Export)
	for fingerprint, want := range map[string]string{"settings-1": "a", "settings-2": "b"} {
		existing, err := s.CreateJob(ctx, job("dup-"+fingerprint, "queued", "", 3), export, &key, fingerprint)
		if err != nil || existing == nil || existing.Job.ID != want || existing.Fingerprint != fingerprint {
			t.Fatalf("%s: the same settings again must return job %s: %+v %v", fingerprint, want, existing, err)
		}
		if found, _ := s.FindImport(ctx, key, fingerprint, digest); found == nil || found.Job.ID != want {
			t.Fatalf("%s: lookup: %+v", fingerprint, found)
		}
	}
	if found, _ := s.FindImport(ctx, key, "settings-3", digest); found != nil {
		t.Fatalf("a third setting of the same export must be free to run: %+v", found)
	}
	conflict, err := s.CreateJob(ctx, job("c", "queued", "", 4), Inputs{Export: []byte(`{"export":2}`)}, &key, "settings-1-other")
	if err != nil || conflict == nil || conflict.Fingerprint == "settings-1-other" {
		t.Fatalf("a different export under the same IDs must conflict: %+v %v", conflict, err)
	}
	if n, _ := s.Count(ctx); n != 2 {
		t.Fatalf("want the two runs and nothing else, found %d", n)
	}
}

// A version 1 database (one import per session and request ID) opens as version 2, keeping its imports, which then
// know their export's digest: a re-paste is still a duplicate, other settings run, another export conflicts.
func TestAVersion1DatabaseIsMigrated(t *testing.T) {
	dir := t.TempDir()
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(filepath.Join(dir, "needsim.db")))
	if err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{
		`CREATE TABLE meta (key TEXT PRIMARY KEY, value TEXT NOT NULL)`,
		`CREATE TABLE jobs (id TEXT PRIMARY KEY, request_id TEXT NOT NULL, state TEXT NOT NULL, error_code TEXT NOT NULL DEFAULT '', queued_at INTEGER NOT NULL, job_json BLOB NOT NULL)`,
		`CREATE INDEX jobs_queued_at ON jobs (queued_at)`,
		`CREATE TABLE inputs (job_id TEXT PRIMARY KEY REFERENCES jobs(id) ON DELETE CASCADE, export_json BLOB, comparison_json BLOB)`,
		`CREATE TABLE imports (session_id TEXT NOT NULL, request_id TEXT NOT NULL, fingerprint TEXT NOT NULL, job_id TEXT NOT NULL REFERENCES jobs(id) ON DELETE CASCADE, PRIMARY KEY (session_id, request_id))`,
		`INSERT INTO meta VALUES ('schema_version', '1')`,
		`INSERT INTO jobs VALUES ('old', 'request', 'complete', '', 1, '{"id":"old"}')`,
		`INSERT INTO inputs VALUES ('old', '{"export":1}', '{}')`,
		`INSERT INTO imports VALUES ('session', 'request', 'fp-old', 'old')`,
	} {
		if _, err := db.Exec(statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	db.Close()
	s, err := Open(dir)
	if err != nil {
		t.Fatalf("a version 1 database must open: %v", err)
	}
	defer s.Close()
	var version string
	if err := s.db.QueryRow(`SELECT value FROM meta WHERE key = 'schema_version'`).Scan(&version); err != nil || version != "2" {
		t.Fatalf("schema version after migrating: %q %v", version, err)
	}
	key := ImportKey{"session", "request"}
	export := []byte(`{"export":1}`)
	if existing, _ := s.CreateJob(ctx, job("again", "queued", "", 2), Inputs{Export: export}, &key, "fp-old"); existing == nil || existing.Job.ID != "old" {
		t.Fatalf("the migrated import must still be a duplicate: %+v", existing)
	}
	if existing, err := s.CreateJob(ctx, job("rerun", "queued", "", 3), Inputs{Export: export}, &key, "fp-new"); err != nil || existing != nil {
		t.Fatalf("the migrated export must run with other settings: %+v %v", existing, err)
	}
	if existing, _ := s.CreateJob(ctx, job("other", "queued", "", 4), Inputs{Export: []byte(`{"export":2}`)}, &key, "fp-other"); existing == nil {
		t.Fatal("another export under the migrated IDs must conflict")
	}
}
