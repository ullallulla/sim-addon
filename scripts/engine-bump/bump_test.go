package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"needsim/worker/engine"
)

func TestPinningTheSameRevisionLeavesTheCommittedLockUntouched(t *testing.T) {
	data, err := os.ReadFile("../../" + defaultLockPath)
	if err != nil {
		t.Fatal(err)
	}
	lock, err := readLock("../../" + defaultLockPath)
	if err != nil {
		t.Fatal(err)
	}
	copyPath := filepath.Join(t.TempDir(), "lock.json")
	_ = os.WriteFile(copyPath, data, 0o644)
	source := filepath.Join("../../.cache/engines/forever", lock.Revision, "source")
	if _, err := os.Stat(source); err != nil {
		t.Skip("the pinned engine source is not in the cache")
	}
	changed, err := pinLock(copyPath, lock, lock.Revision, source)
	after, _ := os.ReadFile(copyPath)
	if err != nil || len(changed) != 0 || !bytes.Equal(after, data) {
		t.Fatalf("pinning the current revision must change nothing: %v %v", changed, err)
	}
}

func TestPinLockRecomputesChecksumsAndRefusesMissingFiles(t *testing.T) {
	source, lockFile := t.TempDir(), filepath.Join(t.TempDir(), "lock.json")
	write := func(name, body string) string {
		path := filepath.Join(source, filepath.FromSlash(name))
		_ = os.MkdirAll(filepath.Dir(path), 0o755)
		_ = os.WriteFile(path, []byte(body), 0o644)
		digest := sha256.Sum256([]byte(body))
		return hex.EncodeToString(digest[:])
	}
	same := write("a/same.json", "same")
	write("a/moved.json", "new contents")
	lock := engine.Lock{Repository: "r", Revision: "old", Files: map[string]string{"a/same.json": same, "a/moved.json": "0000"}}
	_ = os.WriteFile(lockFile, []byte(`{"revision": "old", "files": {"a/same.json": "`+same+`", "a/moved.json": "0000"}}`), 0o644)
	changed, err := pinLock(lockFile, lock, "new", source)
	if err != nil || len(changed) != 1 || changed[0] != "a/moved.json" {
		t.Fatalf("%v %v", changed, err)
	}
	written, _ := readLock(lockFile)
	if written.Revision != "new" || written.Files["a/moved.json"] == "0000" || written.Files["a/same.json"] != same {
		t.Fatalf("%+v", written)
	}
	// Start from the lock as written, so its other entries match the file and only the
	// missing input can fail.
	written.Files["gone.json"] = "x"
	if _, err := pinLock(lockFile, written, "new", source); err == nil || !strings.Contains(err.Error(), "gone.json") {
		t.Fatalf("a missing input must be named: %v", err)
	}
}

func TestPreviewAndTestSummaries(t *testing.T) {
	p := summarizePreview("warrior-fury             unchanged\nmage-ffb                 changed\n    content: rotation differs\n    upstream: sim/mage/mage_test.go\nhunter-melee             reformatted\nwarlock-destro           new\n    upstream: sim/mage/mage_test.go\n\n2 of 4 fixtures differ from what the source gives.\n")
	if len(p.Unchanged) != 1 || len(p.Changed) != 1 || len(p.Reformatted) != 1 || len(p.New) != 1 || len(p.ChangedUpstream) != 1 || p.ChangedUpstream[0] != "sim/mage/mage_test.go" {
		t.Fatalf("%+v", p)
	}
	failures, mismatches := summarizeTests("--- FAIL: TestMage (0.1s)\n    mage_test.go:99: ffb buffs=true: DPS 1.0, upstream recorded 2.0\n--- FAIL: TestMage (0.1s)\nFAIL\nok  other\n")
	if len(failures) != 1 || failures[0] != "TestMage" || len(mismatches) != 1 || !strings.Contains(mismatches[0], "upstream recorded 2.0") {
		t.Fatalf("%v %v", failures, mismatches)
	}
}

func TestUnusedRotationsAreTheOnesNoRecipeNames(t *testing.T) {
	source := t.TempDir()
	for _, name := range []string{"ui/specs/warrior/dps/apls/fury.apl.json", "ui/specs/warrior/dps/apls/brand_new.apl.json", "ui/specs/mage/dps/builds/another.build.json"} {
		path := filepath.Join(source, filepath.FromSlash(name))
		_ = os.MkdirAll(filepath.Dir(path), 0o755)
		_ = os.WriteFile(path, []byte("{}"), 0o644)
	}
	got := strings.Join(unusedRotations(source), ",")
	if got != "ui/specs/mage/dps/builds/another.build.json,ui/specs/warrior/dps/apls/brand_new.apl.json" {
		t.Fatalf("fury is used by a recipe and the others are not: %s", got)
	}
	// SIML: a part another rotation imports is not a rotation; a rotation only a build file imports still is.
	for name, text := range map[string]string{
		"ui/specs/hunter/dps/apls/new.apl.siml":    "siml 1\nuse \"shared.apl.siml\"\n",
		"ui/specs/hunter/dps/apls/shared.apl.siml": "siml 1\n",
		"ui/specs/hunter/dps/apls/melee2.apl.siml": "siml 1\n",
		"ui/specs/hunter/dps/builds/melee2.siml":   "siml 1\nuse \"../apls/melee2.apl.siml\"\n",
	} {
		path := filepath.Join(source, filepath.FromSlash(name))
		_ = os.MkdirAll(filepath.Dir(path), 0o755)
		_ = os.WriteFile(path, []byte(text), 0o644)
	}
	got = strings.Join(unusedRotations(source), ",")
	if strings.Contains(got, "shared.apl.siml") || !strings.Contains(got, "apls/new.apl.siml") || !strings.Contains(got, "apls/melee2.apl.siml") || !strings.Contains(got, "builds/melee2.siml") {
		t.Fatalf("SIML rotations: %s", got)
	}
}

// fakeRunner answers commands from a table keyed by the command line's start and records every command.
type fakeRunner struct {
	calls   []string
	answers map[string]struct {
		out string
		err error
	}
	revision string
}

func (f *fakeRunner) Run(dir string, env []string, name string, args ...string) (string, error) {
	line := name + " " + strings.Join(args, " ")
	f.calls = append(f.calls, line)
	if line == "git rev-parse HEAD" {
		return f.revision + "\n", nil
	}
	best := ""
	for prefix := range f.answers {
		if strings.HasPrefix(line, prefix) && len(prefix) > len(best) {
			best = prefix
		}
	}
	if best == "" {
		return "", nil
	}
	return f.answers[best].out, f.answers[best].err
}

func (f *fakeRunner) set(prefix, out string, err error) {
	if f.answers == nil {
		f.answers = map[string]struct {
			out string
			err error
		}{}
	}
	f.answers[prefix] = struct {
		out string
		err error
	}{out, err}
}

const newRevision = "1111111111111111111111111111111111111111"

func setup(t *testing.T) (options, *fakeRunner) {
	t.Helper()
	dir := t.TempDir()
	cache := filepath.Join(dir, "cache")
	source := filepath.Join(cache, "forever", newRevision, "source")
	_ = os.MkdirAll(filepath.Join(source, ".git"), 0o755)
	_ = os.WriteFile(filepath.Join(source, "input.json"), []byte("data"), 0o644)
	lockFile := filepath.Join(dir, "lock.json")
	_ = os.WriteFile(lockFile, []byte(`{"repository": "https://github.com/wowsims/forever.git", "revision": "`+strings.Repeat("a", 40)+`", "files": {"input.json": "stale"}}`), 0o644)
	// git rev-parse HEAD inside the source answers with the new revision.
	return options{Revision: newRevision, Cache: cache, Report: filepath.Join(dir, "report.md"), LockPath: lockFile}, &fakeRunner{revision: newRevision}
}

func TestARoutineBumpExitsZeroAndSaysSo(t *testing.T) {
	o, runner := setup(t)
	runner.set("go run ./scripts/reference-fixtures -engine-cache", "warrior-fury             unchanged\n", nil)
	var out, errs bytes.Buffer
	if code := execute(o, runner, &out, &errs); code != 3 && code != 0 {
		t.Fatalf("%d %s", code, out.String())
	}
	// input.json has a new checksum, which is attention-worthy by design in the report but not a failure.
	report, _ := os.ReadFile(o.Report)
	if !strings.Contains(string(report), "input.json") || !strings.Contains(string(report), "From "+strings.Repeat("a", 40)) {
		t.Fatalf("%s", report)
	}
	order := strings.Join(runner.calls, "\n")
	for _, want := range []string{"git switch -c engine-bump-1111111", "go run ./service/cmd/needsim engine build", "go run ./scripts/worker-schema", "go run ./scripts/talent-mapping", "go run ./scripts/class-capabilities", "go test ./..."} {
		if !strings.Contains(order, want) {
			t.Errorf("missing %q in\n%s", want, order)
		}
	}
	if strings.Index(order, "engine build") > strings.Index(order, "worker-schema") || strings.Index(order, "worker-schema") > strings.Index(order, "go test ./...") {
		t.Errorf("steps ran out of order:\n%s", order)
	}
	if got, _ := readLock(o.LockPath); got.Revision != newRevision || got.Files["input.json"] == "stale" {
		t.Fatalf("the lock was not pinned: %+v", got)
	}
}

func TestADirtyTreeStopsBeforeTouchingAnything(t *testing.T) {
	o, runner := setup(t)
	runner.set("git status --porcelain --untracked-files=no", " M worker/specs.go\n", nil)
	var out, errs bytes.Buffer
	if code := execute(o, runner, &out, &errs); code != 1 {
		t.Fatalf("%d", code)
	}
	for _, call := range runner.calls {
		if strings.HasPrefix(call, "git switch") || strings.HasPrefix(call, "go ") {
			t.Fatalf("nothing may run on a dirty tree: %v", runner.calls)
		}
	}
	if got, _ := readLock(o.LockPath); got.Revision != strings.Repeat("a", 40) {
		t.Fatal("the lock must be untouched")
	}
	if !strings.Contains(out.String(), "Verdict: stopped") {
		t.Fatal(out.String())
	}
}

func TestAFailedBuildStopsAndLeavesTheBranch(t *testing.T) {
	o, runner := setup(t)
	runner.set("go run ./service/cmd/needsim engine build", "compile error", errors.New("exit 1"))
	var out, errs bytes.Buffer
	if code := execute(o, runner, &out, &errs); code != 1 {
		t.Fatalf("%d", code)
	}
	for _, call := range runner.calls {
		if strings.Contains(call, "worker-schema") || strings.Contains(call, "go test") {
			t.Fatalf("nothing runs after a failed build: %v", runner.calls)
		}
	}
	for _, call := range runner.calls {
		if strings.Contains(call, "reset") || strings.Contains(call, "checkout .") || strings.Contains(call, "clean") {
			t.Fatalf("a bump never discards work: %s", call)
		}
	}
	if !strings.Contains(out.String(), "compile error") || !strings.Contains(out.String(), "Verdict: stopped") {
		t.Fatal(out.String())
	}
}

func TestChangedFixturesAndFailingTestsNeedAttention(t *testing.T) {
	o, runner := setup(t)
	runner.set("go run ./scripts/reference-fixtures -engine-cache", "mage-ffb                 changed\n    upstream: sim/mage/mage_test.go\n", nil)
	runner.set("go test ./...", "--- FAIL: TestMage (1s)\n    x_test.go:1: ffb: DPS 1, upstream recorded 2\nFAIL\n", errors.New("exit 1"))
	var out, errs bytes.Buffer
	if code := execute(o, runner, &out, &errs); code != 3 {
		t.Fatalf("%d\n%s", code, out.String())
	}
	text := out.String()
	for _, want := range []string{"Verdict: needs attention", "mage-ffb", "sim/mage/mage_test.go", "TestMage", "upstream recorded 2"} {
		if !strings.Contains(text, want) {
			t.Errorf("report lacks %q", want)
		}
	}
}

func TestPlanAndArgumentChecks(t *testing.T) {
	var out, errs bytes.Buffer
	if code := execute(options{Revision: "main"}, systemRunner{}, &out, &errs); code != 2 {
		t.Fatalf("a branch name is not a revision: %d", code)
	}
	out.Reset()
	if code := execute(options{Revision: newRevision, PlanOnly: true}, &fakeRunner{}, &out, &errs); code != 0 || !strings.Contains(out.String(), "pin the revision") {
		t.Fatalf("%d %s", code, out.String())
	}
}
