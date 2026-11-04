package httpapi_test

import (
	"encoding/json"
	"net"
	"net/url"
	"os"
	"strings"
	"testing"

	"needsim/service/httpapi"
	"needsim/worker"
)

// biggestEncounter is the largest encounter the dashboard's editor can build: the engine's biggest preset target
// (Custom Boss), added until the editor's target limit.
func biggestEncounter(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile("../../worker/fixtures/encounters.v1.json")
	if err != nil {
		t.Fatal(err)
	}
	var presets []worker.EncounterPreset
	if err := json.Unmarshal(data, &presets); err != nil {
		t.Fatal(err)
	}
	var biggest json.RawMessage
	for _, preset := range presets {
		for _, target := range preset.Targets {
			if len(target) > len(biggest) {
				biggest = target
			}
		}
	}
	targets := make([]json.RawMessage, 10)
	for i := range targets {
		targets[i] = biggest
	}
	options, err := json.Marshal(worker.RunOptions{Encounter: &worker.EncounterOptions{Preset: "Custom", Targets: targets}})
	if err != nil {
		t.Fatal(err)
	}
	return string(options)
}

// The real server, with its header limit, accepts the largest encounter the editor allows. These options once
// exceeded an 8 KiB cap and were refused as a malformed request.
func TestLargestEditableEncounterIsAccepted(t *testing.T) {
	options := biggestEncounter(t)
	if len(options) <= 8*1024 || len(options) > worker.MaxOptionsBytes {
		t.Fatalf("the test encounter is %d bytes; it must exceed the old 8 KiB cap and fit the limit", len(options))
	}
	simulator := pinnedSimulator(t)
	server := httpapi.NewServer("127.0.0.1:0", "test", httpapi.Options{Worker: simulator})
	listener, err := net.Listen("tcp", server.Addr)
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	go server.Serve(listener)
	outcome := postImport(t, "http://"+listener.Addr().String(), importQuery+"&options="+url.QueryEscape(options), exportBody(t, nil))
	if outcome.status != 202 {
		t.Fatalf("the largest encounter was refused: %d %+v", outcome.status, outcome.failure)
	}
	if got := simulator.settings.Load(); got == nil || got.Options == nil || got.Options.Encounter == nil || len(got.Options.Encounter.Targets) != 10 {
		t.Fatalf("the worker did not receive the ten targets: %+v", got)
	}
}

// Options beyond the limit are refused with their own code, which the page explains, and nothing is queued.
func TestOversizedOptionsAreRefusedWithTheirOwnCode(t *testing.T) {
	simulator := pinnedSimulator(t)
	server := dashboardServer(t, simulator)
	names := strings.Repeat(`"arcaneIntellect",`, worker.MaxOptionsBytes/len(`"arcaneIntellect",`)+1)
	options := `{"raid_buffs":[` + strings.TrimSuffix(names, ",") + `]}`
	outcome := postImport(t, server.URL, importQuery+"&options="+url.QueryEscape(options), exportBody(t, nil))
	if outcome.status != 414 || outcome.failure == nil || outcome.failure.Code != "options_too_large" {
		t.Fatalf("oversized options: want 414 options_too_large, got %d %+v", outcome.status, outcome.failure)
	}
	if latestJob(t, server.URL) != nil || simulator.prepared.Load() != 0 {
		t.Fatal("oversized options must not queue or prepare anything")
	}
}
