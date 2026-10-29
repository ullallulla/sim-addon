package addon_test

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"needsim/protocol"
)

// Exercise the actual TOC modules and JSON encoder across the Lua/Go boundary.
// Lua is optional for Go-only service builds; addon development requires it.
func TestLuaExportContract(t *testing.T) {
	// Reads in the Go process make the test cache track the source files that
	// Lua executes in the child process (which cannot report cache inputs).
	for _, pattern := range []string{"NeedSim/*.lua", "NeedSim/*.toc", "tests/*.lua"} {
		paths, err := filepath.Glob(pattern)
		if err != nil || len(paths) == 0 {
			t.Fatalf("addon sources %s: %v", pattern, err)
		}
		for _, path := range paths {
			if _, err := os.ReadFile(path); err != nil {
				t.Fatal(err)
			}
		}
	}
	var lua string
	for _, name := range []string{"lua5.1", "luajit", "lua"} {
		if path, err := exec.LookPath(name); err == nil {
			lua = path
			break
		}
	}
	if lua == "" {
		t.Skip("Lua not installed; run lua5.1 addon/tests/run.lua to verify the addon")
	}
	if output, err := exec.Command(lua, "tests/run.lua").CombinedOutput(); err != nil {
		t.Fatalf("Lua fixtures: %v\n%s", err, output)
	}
	cmd := exec.Command(lua, "tests/run.lua", "--export")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	data, err := cmd.Output()
	if err != nil {
		t.Fatalf("Lua export: %v\n%s", err, stderr.String())
	}
	var request protocol.Request
	if err := protocol.DecodeObject(bytes.NewReader(data), &request); err != nil {
		t.Fatal(err)
	}
	if request.Snapshot.Complete || len(request.Snapshot.MissingFields) != 3 {
		t.Fatalf("step-7 inputs must remain explicitly missing: %+v", request.Snapshot)
	}
	if _, err := protocol.ReadRequest(bytes.NewReader(data)); err == nil || err.Code != "incomplete_snapshot" {
		t.Fatalf("basic export must be rejected as incomplete: %v", err)
	}
	head := request.Character.Equipment[protocol.Head].Item
	wantLink := "|cffa335ee|Hitem:12640:1508:0:0:0:0:-12:123456:60:0:0:2:7:9|h[Helm \"Élite\" \\ test]|h|r"
	if head == nil || head.Link != wantLink || head.EnchantID == nil || *head.EnchantID != 1508 ||
		head.RandomSuffixID == nil || *head.RandomSuffixID != -12 {
		t.Fatalf("item metadata did not survive JSON: %+v", head)
	}
	if request.Trigger.RollID == nil || *request.Trigger.RollID != 0 || request.Trigger.Type != "need" {
		t.Fatalf("manual test trigger: %+v", request.Trigger)
	}
	// Check every other semantic contract rule without claiming that the addon
	// collected the fields deliberately deferred to step 7.
	request.Snapshot.Complete = true
	request.Snapshot.MissingFields = []string{}
	if err := request.Validate(); err != nil {
		t.Fatalf("unexpected contract error beyond deferred inputs: %v", err)
	}
}
