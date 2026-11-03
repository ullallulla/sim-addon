package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"needsim/worker/engine"
	"needsim/worker/refgen"
)

type options struct {
	Revision string
	Cache    string
	NoBranch bool
	Report   string
	PlanOnly bool
	// LockPath is the engine lock to rewrite; tests point it at a copy.
	LockPath string
}

// runner runs commands; tests replace it.
type runner interface {
	// Run returns the combined output and the command's error.
	Run(dir string, env []string, name string, args ...string) (string, error)
}

type systemRunner struct{}

func (systemRunner) Run(dir string, env []string, name string, args ...string) (string, error) {
	command := exec.Command(name, args...)
	command.Dir = dir
	command.Env = append(os.Environ(), env...)
	var out bytes.Buffer
	command.Stdout, command.Stderr = &out, &out
	err := command.Run()
	return out.String(), err
}

const defaultLockPath = "worker/engine/engine.lock.json"

var revisionPattern = regexp.MustCompile(`^[0-9a-f]{40}$`)

// result of one step.
type step struct {
	Name   string
	Failed bool
	Detail string
	Output string
}

type bump struct {
	options options
	run     runner
	out     io.Writer
	steps   []step
	// facts gathered for the report
	branch         string
	oldRevision    string
	lockChanged    []string
	preview        previewSummary
	generatedAreas map[string][]string
	testFailures   []string
	mismatches     []string
	unusedUpstream []string
	testsRan       bool
}

func (b *bump) record(name, detail, output string, err error) bool {
	s := step{Name: name, Detail: detail, Output: output, Failed: err != nil}
	if err != nil && s.Detail == "" {
		s.Detail = err.Error()
	}
	b.steps = append(b.steps, s)
	mark := "ok"
	if s.Failed {
		mark = "FAILED"
	}
	fmt.Fprintf(b.out, "  [%s] %s", mark, name)
	if s.Detail != "" {
		fmt.Fprintf(b.out, ": %s", firstLine(s.Detail))
	}
	fmt.Fprintln(b.out)
	return !s.Failed
}

func firstLine(text string) string {
	text = strings.TrimSpace(text)
	if i := strings.IndexByte(text, '\n'); i >= 0 {
		return text[:i]
	}
	return text
}

// planSteps is the order of work, for -plan and the report.
var planSteps = []string{
	"check the repository is clean and start a branch",
	"fetch the new upstream source",
	"pin the revision and its input checksums in " + defaultLockPath,
	"build the engine (needsim engine build)",
	"preview what the new source changes (reference-fixtures)",
	"regenerate the schema, talent mapping, class rules and item qualities",
	"rewrite the reference fixtures",
	"regenerate the golden files",
	"run every test against the new engine",
	"list upstream rotations no fixture uses",
	"write the report",
}

func execute(o options, r runner, stdout, stderr io.Writer) int {
	if !revisionPattern.MatchString(o.Revision) {
		fmt.Fprintln(stderr, "Give the commit to move to: -revision <40 lowercase hex characters>")
		return 2
	}
	if o.PlanOnly {
		fmt.Fprintf(stdout, "Moving to %s would:\n", o.Revision)
		for i, s := range planSteps {
			fmt.Fprintf(stdout, "  %d. %s\n", i+1, s)
		}
		return 0
	}
	if o.LockPath == "" {
		o.LockPath = defaultLockPath
	}
	b := &bump{options: o, run: r, out: stdout, generatedAreas: map[string][]string{}}
	code := b.perform()
	reportPath := o.Report
	if reportPath == "" {
		reportPath = filepath.Join(o.Cache, "bump-"+o.Revision[:7]+".md")
	}
	text := b.report()
	if err := os.MkdirAll(filepath.Dir(reportPath), 0o755); err == nil {
		if err := os.WriteFile(reportPath, []byte(text), 0o644); err == nil {
			fmt.Fprintf(stdout, "\nReport written to %s\n", reportPath)
		}
	}
	fmt.Fprintln(stdout)
	fmt.Fprint(stdout, text)
	return code
}

func (b *bump) perform() int {
	fmt.Fprintf(b.out, "Moving to %s\n", b.options.Revision)
	cache, err := filepath.Abs(b.options.Cache)
	if err != nil {
		b.record("resolve the cache folder", "", "", err)
		return 1
	}
	b.options.Cache = cache
	// 1. A clean tree and a branch.
	status, err := b.run.Run(".", nil, "git", "status", "--porcelain", "--untracked-files=no")
	if err != nil || strings.TrimSpace(status) != "" {
		b.record("check the repository is clean", "tracked files have uncommitted changes; commit or stash them first", status, fmt.Errorf("dirty"))
		return 1
	}
	b.record("check the repository is clean", "", "", nil)
	if !b.options.NoBranch {
		b.branch = "engine-bump-" + b.options.Revision[:7]
		if out, err := b.run.Run(".", nil, "git", "switch", "-c", b.branch); err != nil {
			b.record("start branch "+b.branch, "could not create it (does it already exist?)", out, err)
			return 1
		}
		b.record("start branch "+b.branch, "", "", nil)
	}
	// 2-3. Source and lock.
	lock, err := readLock(b.options.LockPath)
	if err != nil {
		b.record("read the engine lock", "", "", err)
		return 1
	}
	b.oldRevision = lock.Revision
	source := filepath.Join(cache, "forever", b.options.Revision, "source")
	if out, err := fetchSource(b.run, source, lock.Repository, b.options.Revision); err != nil {
		b.record("fetch the new upstream source", "", out, err)
		return 1
	}
	b.record("fetch the new upstream source", source, "", nil)
	changed, err := pinLock(b.options.LockPath, lock, b.options.Revision, source)
	b.lockChanged = changed
	if err != nil {
		b.record("pin the revision and its input checksums", "", "", err)
		return 1
	}
	b.record("pin the revision and its input checksums", fmt.Sprintf("%d input file(s) have new checksums", len(changed)), "", nil)
	// 4. Build. The tools below are compiled with the new lock, which the binary embeds.
	if out, err := b.run.Run(".", nil, "go", "run", "./service/cmd/needsim", "engine", "build", "-cache-dir", cache); err != nil {
		b.record("build the engine", "the new source did not build with the pinned toolchain", out, err)
		return 1
	}
	b.record("build the engine", "", "", nil)
	// 5. Preview.
	out, previewErr := b.run.Run(".", nil, "go", "run", "./scripts/reference-fixtures", "-engine-cache", cache)
	b.preview = summarizePreview(out)
	// A nonzero exit alone only means something changed, which the summary says; no fixture lines at all means the
	// tool itself did not run.
	var previewFailure error
	if previewErr != nil && len(b.preview.Unchanged)+len(b.preview.Reformatted)+len(b.preview.Changed)+len(b.preview.New) == 0 {
		previewFailure = previewErr
	}
	if !b.record("preview what the new source changes", b.preview.oneLine(), out, previewFailure) {
		return 1
	}
	// 6. Generators.
	for _, generator := range []struct{ name, dir string }{
		{"worker-schema", "worker/schema"}, {"talent-mapping", "worker/mapping"}, {"class-capabilities", "worker/classes"}, {"item-quality", "worker/items"},
	} {
		out, err := b.run.Run(".", nil, "go", "run", "./scripts/"+generator.name, "-cache-dir", cache)
		if !b.record("regenerate "+generator.name, "", out, err) {
			return 1
		}
		b.generatedAreas[generator.dir] = b.changedFiles(generator.dir)
	}
	// 7. Fixtures and goldens.
	out, err = b.run.Run(".", nil, "go", "run", "./scripts/reference-fixtures", "-engine-cache", cache, "-write")
	if !b.record("rewrite the reference fixtures", "", out, ignoreChangedExit(err, out)) {
		return 1
	}
	b.generatedAreas["worker/fixtures"] = b.changedFiles("worker/fixtures")
	env := []string{"NEEDSIM_ENGINE_CACHE=" + cache}
	out, err = b.run.Run(".", append(env, "UPDATE_GOLDEN=1"), "go", "test", "./worker")
	b.record("regenerate the golden files", goldenDetail(err), out, nil)
	b.generatedAreas["worker/fixtures/golden"] = b.changedFiles("worker/fixtures/golden")
	// 8. Tests.
	out, err = b.run.Run(".", env, "go", "test", "./...")
	b.testsRan = true
	b.testFailures, b.mismatches = summarizeTests(out)
	b.record("run every test against the new engine", testsDetail(b.testFailures, err), out, nil)
	// 9. Unused upstream rotations.
	b.unusedUpstream = unusedRotations(source)
	b.record("list upstream rotations no fixture uses", fmt.Sprintf("%d", len(b.unusedUpstream)), "", nil)
	for _, s := range b.steps {
		if s.Failed {
			return 1
		}
	}
	if b.verdict() == verdictRoutine {
		return 0
	}
	return 3
}

func goldenDetail(err error) string {
	if err != nil {
		return "the tests did not all pass while rewriting; see the test step"
	}
	return ""
}

func testsDetail(failures []string, err error) string {
	if err == nil {
		return "all passed"
	}
	return fmt.Sprintf("%d failing test(s)", len(failures))
}

// ignoreChangedExit forgives the fixture tool's nonzero exit when it only reports changes.
func ignoreChangedExit(err error, output string) error {
	if err != nil && strings.Contains(output, "were rewritten from what the source gives") {
		return nil
	}
	return err
}

func readLock(path string) (engine.Lock, error) {
	var lock engine.Lock
	data, err := os.ReadFile(path)
	if err != nil {
		return lock, err
	}
	return lock, json.Unmarshal(data, &lock)
}

func fetchSource(r runner, source, repository, revision string) (string, error) {
	if _, err := os.Stat(filepath.Join(source, ".git")); err != nil {
		if err := os.MkdirAll(source, 0o755); err != nil {
			return "", err
		}
		for _, args := range [][]string{{"init"}, {"remote", "add", "origin", repository}} {
			if out, err := r.Run(source, nil, "git", args...); err != nil {
				return out, err
			}
		}
	}
	head, err := r.Run(source, nil, "git", "rev-parse", "HEAD")
	if err != nil || strings.TrimSpace(head) != revision {
		if out, err := r.Run(source, nil, "git", "fetch", "--depth", "1", repository, revision); err != nil {
			return out, err
		}
		if out, err := r.Run(source, nil, "git", "checkout", "--detach", "FETCH_HEAD"); err != nil {
			return out, err
		}
	}
	head, err = r.Run(source, nil, "git", "rev-parse", "HEAD")
	if err != nil || strings.TrimSpace(head) != revision {
		return head, fmt.Errorf("the fetched source is not at %s", revision)
	}
	return "", nil
}

// pinLock rewrites the lock for the new revision, with the checksums of the same input files in the new source. It
// edits the text in place so the file keeps its layout and key order. It returns the files whose checksum changed. A
// required file missing from the new source is an error.
func pinLock(path string, lock engine.Lock, revision, source string) ([]string, error) {
	text, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	updated := string(text)
	replace := func(old, replacement, what string) error {
		quoted := `"` + old + `"`
		if strings.Count(updated, quoted) != 1 {
			return fmt.Errorf("the lock does not hold %s exactly once, so it cannot be edited safely", what)
		}
		updated = strings.Replace(updated, quoted, `"`+replacement+`"`, 1)
		return nil
	}
	files := make([]string, 0, len(lock.Files))
	for file := range lock.Files {
		files = append(files, file)
	}
	sort.Strings(files) // missing inputs are reported before any edit, in a stable order
	contents := make(map[string][]byte, len(files))
	for _, file := range files {
		data, err := os.ReadFile(filepath.Join(source, filepath.FromSlash(file)))
		if err != nil {
			return nil, fmt.Errorf("the new source has no %s (upstream moved or renamed it; the lock's file list needs a decision): %w", file, err)
		}
		contents[file] = data
	}
	var changed []string
	for _, file := range files {
		old, data := lock.Files[file], contents[file]
		digest := sha256.Sum256(data)
		current := hex.EncodeToString(digest[:])
		if current != old {
			if err := replace(old, current, "the checksum of "+file); err != nil {
				return nil, err
			}
			changed = append(changed, file)
		}
	}
	sort.Strings(changed)
	if revision != lock.Revision {
		if err := replace(lock.Revision, revision, "the revision"); err != nil {
			return nil, err
		}
	}
	return changed, os.WriteFile(path, []byte(updated), 0o644)
}

// changedFiles lists tracked files under dir that differ from the last commit, and new files.
func (b *bump) changedFiles(dir string) []string {
	out, err := b.run.Run(".", nil, "git", "status", "--porcelain", "--", dir)
	if err != nil {
		return nil
	}
	var files []string
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if len(line) > 3 {
			files = append(files, strings.TrimSpace(line[3:]))
		}
	}
	sort.Strings(files)
	return files
}

type previewSummary struct {
	Unchanged, Reformatted, Changed, New []string
	ChangedUpstream                      []string
}

func (p previewSummary) oneLine() string {
	return fmt.Sprintf("%d unchanged, %d reformatted, %d changed, %d new; %d upstream file(s) differ", len(p.Unchanged), len(p.Reformatted), len(p.Changed), len(p.New), len(p.ChangedUpstream))
}

var previewLine = regexp.MustCompile(`^(\S+)\s+(unchanged|reformatted|changed|new)\s*$`)

// summarizePreview reads the fixture tool's report: a line per fixture ("name  status"), indented "content:" and
// "upstream:" lines under it, and a closing summary.
func summarizePreview(output string) previewSummary {
	var p previewSummary
	seen := map[string]bool{}
	for _, line := range strings.Split(output, "\n") {
		if m := previewLine.FindStringSubmatch(line); m != nil {
			switch m[2] {
			case "unchanged":
				p.Unchanged = append(p.Unchanged, m[1])
			case "reformatted":
				p.Reformatted = append(p.Reformatted, m[1])
			case "changed":
				p.Changed = append(p.Changed, m[1])
			case "new":
				p.New = append(p.New, m[1])
			}
			continue
		}
		if change, ok := strings.CutPrefix(strings.TrimSpace(line), "upstream: "); ok && !seen[change] {
			seen[change] = true
			p.ChangedUpstream = append(p.ChangedUpstream, change)
		}
	}
	return p
}

var failLine = regexp.MustCompile(`^--- FAIL: (\S+)`)
var recordedLine = regexp.MustCompile(`upstream recorded`)

// summarizeTests extracts the failing tests and the lines saying a recorded upstream result no longer matches.
func summarizeTests(output string) (failures, mismatches []string) {
	seen := map[string]bool{}
	for _, line := range strings.Split(output, "\n") {
		if m := failLine.FindStringSubmatch(line); m != nil && !seen[m[1]] {
			seen[m[1]] = true
			failures = append(failures, m[1])
		}
		if recordedLine.MatchString(line) {
			mismatches = append(mismatches, strings.TrimSpace(line))
		}
	}
	return
}

// unusedRotations lists the upstream APLs and build files that no reference recipe uses.
func unusedRotations(source string) []string {
	used := map[string]bool{}
	for _, recipe := range refgen.Recipes() {
		for _, path := range []string{recipe.Rotation, recipe.Build} {
			if path != "" {
				used[path] = true
			}
		}
	}
	var candidates, simlFiles []string
	for _, pattern := range []string{"ui/specs/*/*/apls/*.apl.json", "ui/specs/*/*/builds/*.build.json", "ui/specs/*/*/apls/*.apl.siml", "ui/specs/*/*/builds/*.siml"} {
		matches, _ := filepath.Glob(filepath.Join(source, filepath.FromSlash(pattern)))
		for _, match := range matches {
			relative, err := filepath.Rel(source, match)
			if err != nil {
				continue
			}
			relative = filepath.ToSlash(relative)
			candidates = append(candidates, relative)
			if refgen.IsSIML(relative) && strings.Contains(relative, "/apls/") {
				simlFiles = append(simlFiles, relative)
			}
		}
	}
	// A rotation file another rotation imports (Hunter's common.apl.siml) is a shared part, not a rotation. Only
	// rotations' imports count: a build file imports the whole rotation it runs (sv_melee.siml uses melee.apl.siml).
	imported := refgen.Imported(source, simlFiles)
	var unused []string
	for _, relative := range candidates {
		if !used[relative] && !imported[relative] {
			unused = append(unused, relative)
		}
	}
	sort.Strings(unused)
	return unused
}

type verdictKind int

const (
	verdictRoutine verdictKind = iota
	verdictAttention
	verdictFailed
)

// verdict: routine means nothing that needs a person: no changed fixtures, no failing test, no changed schema, talent
// or class data (apart from the revision recorded in them), and no rotation upstream that no fixture covers.
func (b *bump) verdict() verdictKind {
	for _, s := range b.steps {
		if s.Failed {
			return verdictFailed
		}
	}
	if len(b.preview.Changed) > 0 || len(b.preview.New) > 0 || len(b.testFailures) > 0 || len(b.unusedUpstream) > 0 {
		return verdictAttention
	}
	for _, area := range []string{"worker/schema", "worker/mapping", "worker/classes"} {
		if len(b.generatedAreas[area]) > 0 {
			return verdictAttention
		}
	}
	return verdictRoutine
}

func (b *bump) report() string {
	var w strings.Builder
	fmt.Fprintf(&w, "# Engine bump to %s\n\n", b.options.Revision)
	fmt.Fprintf(&w, "From %s", b.oldRevision)
	if b.branch != "" {
		fmt.Fprintf(&w, " on branch `%s`", b.branch)
	}
	w.WriteString(". Nothing is committed.\n\n")
	switch b.verdict() {
	case verdictFailed:
		w.WriteString("## Verdict: stopped\n\nA step failed, so the bump did not finish. The steps below say which and why.\n\n")
	case verdictAttention:
		w.WriteString("## Verdict: needs attention\n\nThe items below need a person before this is released.\n\n")
	default:
		w.WriteString("## Verdict: routine\n\nNo fixture changed, every test passed, and the generated schema, talent and class data are unchanged apart from the revision. Review the diff and release.\n\n")
	}
	w.WriteString("## Steps\n\n")
	for _, s := range b.steps {
		mark := "ok"
		if s.Failed {
			mark = "FAILED"
		}
		fmt.Fprintf(&w, "- %s: %s", mark, s.Name)
		if s.Detail != "" {
			fmt.Fprintf(&w, " (%s)", firstLine(s.Detail))
		}
		w.WriteString("\n")
	}
	for _, s := range b.steps {
		if s.Failed && strings.TrimSpace(s.Output) != "" {
			fmt.Fprintf(&w, "\n### Output of the failed step: %s\n\n```\n%s\n```\n", s.Name, tail(s.Output, 60))
		}
	}
	list := func(title string, items []string, advice string) {
		if len(items) == 0 {
			return
		}
		fmt.Fprintf(&w, "\n## %s (%d)\n\n%s\n\n", title, len(items), advice)
		for _, item := range items {
			fmt.Fprintf(&w, "- %s\n", item)
		}
	}
	list("Input files whose checksum changed", b.lockChanged, "These are the files the engine lock pins (the database, the Fury gear and APL). Changed data usually means the adapter needs a look before releasing.")
	list("Fixtures that changed", b.preview.Changed, "Upstream changed the gear, rotation or a consumable behind these. The fixtures were rewritten; check the recorded lines in the test results below, and the provenance text.")
	list("New fixtures", b.preview.New, "A recipe has no committed fixture yet.")
	list("Upstream files that differ from what the provenance recorded", b.preview.ChangedUpstream, "When one is a test file (for example sim/mage/mage_test.go), open it and update the recipe's constants in worker/refgen/recipes.go.")
	list("Failing tests", b.testFailures, "Run them with NEEDSIM_ENGINE_CACHE set to see the output.")
	list("Recorded upstream lines that no longer match", b.mismatches, "Upstream's setup changed in a way a recipe does not follow yet.")
	for _, area := range []string{"worker/schema", "worker/mapping", "worker/classes"} {
		list("Changed generated files in "+area, b.generatedAreas[area], "Changed schema, talent or class data means the adapter needs attention.")
	}
	list("Upstream rotations no fixture uses", b.unusedUpstream, "New or never-used APLs and build files: decide whether any should become a rotation (a recipe in worker/refgen/recipes.go).")
	if !b.testsRan {
		w.WriteString("\nThe tests did not run.\n")
	}
	w.WriteString("\n## Next\n\nReview `git diff`, fix what is listed above, run `NEEDSIM_ENGINE_CACHE=<cache> go test ./...` again, then commit and release (docs/RELEASING.md). To abandon: `git switch main` and delete the branch; the cache keeps the new source for later.\n")
	return w.String()
}

func tail(text string, lines int) string {
	parts := strings.Split(strings.TrimRight(text, "\n"), "\n")
	if len(parts) > lines {
		parts = parts[len(parts)-lines:]
	}
	return strings.Join(parts, "\n")
}
