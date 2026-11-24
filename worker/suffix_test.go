package worker

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"needsim/protocol"
)

func TestCheckSuffixRules(t *testing.T) {
	suffixed := catalogItem{ID: 1, HasRandomSuffix: true, RandomSuffixOptions: []int{12727, 12728}}
	plain := catalogItem{ID: 2}
	for name, tt := range map[string]struct {
		row    catalogItem
		suffix int
		ok     bool
	}{
		"an allowed suffix":             {suffixed, 12728, true},
		"a suffix the item cannot roll": {suffixed, 12729, false},
		"a suffix on a plain item":      {plain, 12728, false},
		"no suffix on a plain item":     {plain, 0, true},
		"no suffix on a suffixed item":  {suffixed, 0, false},
	} {
		if failure := checkSuffix(tt.row, tt.suffix, "p"); (failure == nil) != tt.ok {
			t.Errorf("%s: %+v", name, failure)
		}
	}
}

// withSeleniumLoop puts a Selenium Loop of Agility (11990, suffix 12728) on finger2: the Hunter reference gear has no
// random-suffix item since engine f6ef2e6, so the suffix checks wear one. Given a runner with a stub catalog, the stub
// learns the ring and the suffixes it can roll.
func withSeleniumLoop(request *protocol.Request, runner *Runner) {
	suffix := 12728
	request.Character.Equipment[protocol.Finger2] = protocol.EquipmentEntry{Status: "equipped",
		Item: &protocol.Item{ID: 11990, Link: "item:11990:0:0:0:0:0:12728:0:60", RandomSuffixID: &suffix}}
	if runner != nil {
		runner.catalog.items[11990] = catalogItem{ID: 11990, Name: "Selenium Loop", Type: "ItemTypeFinger", HasScaling: true,
			ArmorType: "ArmorTypeMail", HasRandomSuffix: true, RandomSuffixOptions: []int{12728, 12729}}
	}
}

func TestExportKeepsTheSuffixAndRefusesWhatTheEngineCannotTake(t *testing.T) {
	runner, request := hunterRunner(t)
	withSeleniumLoop(request, runner)
	job, failure := runner.ConvertExport(request, hunterSettings("default"))
	if failure != nil {
		t.Fatalf("%v %+v", failure, failure.Issues)
	}
	var native struct {
		Raid struct {
			Parties []struct {
				Players []struct {
					Equipment struct {
						Items []map[string]any `json:"items"`
					} `json:"equipment"`
				} `json:"players"`
			} `json:"parties"`
		} `json:"raid"`
	}
	if err := json.Unmarshal(job.Input, &native); err != nil {
		t.Fatal(err)
	}
	ring := native.Raid.Parties[0].Players[0].Equipment.Items[11]
	if ring["id"] != float64(11990) || ring["randomSuffix"] != float64(12728) {
		t.Fatalf("the ring's suffix did not reach the native job: %v", ring)
	}
	for name, change := range map[string]func(*protocol.Request){
		"a suffix the item cannot roll": func(r *protocol.Request) {
			item := r.Character.Equipment[protocol.Finger2].Item
			zero := 99999
			item.RandomSuffixID, item.Link = &zero, "item:11990:0:0:0:0:0:99999:0:60"
		},
		"a negative suffix": func(r *protocol.Request) {
			item := r.Character.Equipment[protocol.Finger2].Item
			value := -45
			item.RandomSuffixID, item.Link = &value, "item:11990:0:0:0:0:0:-45:0:60"
		},
		"no suffix on an item that needs one": func(r *protocol.Request) {
			item := r.Character.Equipment[protocol.Finger2].Item
			zero := 0
			item.RandomSuffixID, item.Link = &zero, "item:11990:0:0:0:0:0:0:0:60"
		},
	} {
		runner, request := hunterRunner(t)
		withSeleniumLoop(request, runner)
		change(request)
		if _, failure := runner.ConvertExport(request, hunterSettings("default")); failure == nil ||
			len(failure.Issues) != 1 || failure.Issues[0].Path != "character.equipment.finger2" {
			t.Fatalf("%s was not refused at finger2: %+v", name, failure)
		}
	}
}

// A dropped item's suffix goes into the variant, the candidate and the displaced item are
// labelled unverified, and the same item with another suffix is still a different item.
func TestCandidateSuffixIsPlacedAndLabelled(t *testing.T) {
	runner, request := hunterRunner(t)
	withSeleniumLoop(request, runner)
	runner.catalog.items[900070] = catalogItem{ID: 900070, Name: "Ring of Tests", Type: "ItemTypeFinger", HasScaling: true,
		HasRandomSuffix: true, RandomSuffixOptions: []int{111, 112}}
	request.Candidate = protocol.Candidate{Item: protocol.Item{ID: 900070, Link: "item:900070:0:0:0:0:0:112:0:60"}, EquipLocation: "INVTYPE_FINGER"}
	comparison, failure := runner.ComparisonFromExport(request, hunterSettings("default"))
	if failure != nil {
		t.Fatalf("%v %+v", failure, failure.Issues)
	}
	if comparison.Candidate.RandomSuffix != 112 {
		t.Fatalf("the candidate lost its suffix: %+v", comparison.Candidate)
	}
	prepared, failure := runner.preparePlacements(comparison)
	if failure != nil || len(prepared.variants) == 0 {
		t.Fatalf("%+v %v", prepared, failure)
	}
	for _, variant := range prepared.variants {
		found, labelled := false, false
		for _, id := range nativeSuffixes(t, variant.job.native, variant.placement) {
			found = found || id == 112
		}
		for _, note := range variant.notes {
			labelled = labelled || (note.Status == SuffixUnverified && note.Role == "candidate" && note.RandomSuffixID == 112)
		}
		if !found || !labelled {
			t.Fatalf("%s: suffix placed %v, labelled %v", variant.placement, found, labelled)
		}
	}
	// A suffix the item cannot roll is a refused candidate, not a crashed simulation.
	request.Candidate.Item.Link = "item:900070:0:0:0:0:0:999:0:60"
	if _, failure := runner.ComparisonFromExport(request, hunterSettings("default")); failure == nil || failure.Code != "unsupported_candidate" {
		t.Fatalf("an impossible suffix must refuse the candidate: %+v", failure)
	}
	// The equipped Selenium Loop with its own suffix is the same item, so finger2 is skipped
	// (finger1 is still a real placement); with the other suffix finger2 is a real one too.
	for link, wantFinger2 := range map[string]bool{"item:11990:0:0:0:0:0:12728:0:60": false, "item:11990:0:0:0:0:0:12729:0:60": true} {
		request.Candidate = protocol.Candidate{Item: protocol.Item{ID: 11990, Link: link}, EquipLocation: "INVTYPE_FINGER"}
		comparison, failure := runner.ComparisonFromExport(request, hunterSettings("default"))
		if failure != nil {
			t.Fatalf("%s: %v %+v", link, failure, failure.Issues)
		}
		prepared, failure := runner.preparePlacements(comparison)
		if failure != nil {
			t.Fatal(failure)
		}
		hasFinger2 := false
		for _, variant := range prepared.variants {
			hasFinger2 = hasFinger2 || variant.placement == "finger2"
		}
		if hasFinger2 != wantFinger2 {
			t.Fatalf("%s: finger2 placement %v, want %v", link, hasFinger2, wantFinger2)
		}
	}
}

func nativeSuffixes(t *testing.T, native []byte, placement string) []int {
	t.Helper()
	var request nativeRequest
	_ = json.Unmarshal(native, &request)
	var gear struct {
		Items []struct {
			RandomSuffix int `json:"randomSuffix"`
		} `json:"items"`
	}
	_ = json.Unmarshal(request.Raid.Parties[0].Players[0].Equipment, &gear)
	var found []int
	for i, item := range gear.Items {
		if string(exportSlots[i]) == placement {
			found = append(found, item.RandomSuffix)
		}
	}
	return found
}

// The suffix reaches the engine and changes the item's stats: the same ring with two
// suffixes simulates differently, and an unknown one is refused before the engine panics.
func TestRealSuffixChangesTheSimulation(t *testing.T) {
	cache := os.Getenv("NEEDSIM_ENGINE_CACHE")
	if cache == "" {
		t.Skip("set NEEDSIM_ENGINE_CACHE to run the pinned native suffix check")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	runner, failure := New(ctx, Config{CacheDir: cache})
	if failure != nil {
		t.Fatal(failure)
	}
	dps := map[int]float64{}
	for _, suffix := range []int{12727, 12728} {
		request := hunterExportRequest(t)
		withSeleniumLoop(request, nil)
		item := request.Character.Equipment[protocol.Finger2].Item
		value := suffix
		item.RandomSuffixID, item.Link = &value, "item:11990:0:0:0:0:0:"+itoa(suffix)+":0:60"
		job, failure := runner.ConvertExport(request, hunterSettings("default"))
		if failure != nil {
			t.Fatalf("%d: %v %+v", suffix, failure, failure.Issues)
		}
		result, failure := runner.Run(ctx, job)
		if failure != nil {
			t.Fatalf("%d: %+v", suffix, failure)
		}
		dps[suffix] = result.DPS
	}
	if dps[12727] == dps[12728] {
		t.Fatalf("two different suffixes simulated identically (%.3f): the suffix is not reaching the engine", dps[12728])
	}
	t.Logf("Selenium Loop: of the Tiger (12727) %.3f, of Agility (12728) %.3f", dps[12727], dps[12728])
	request := hunterExportRequest(t)
	withSeleniumLoop(request, nil)
	item := request.Character.Equipment[protocol.Finger2].Item
	bad := 12999
	item.RandomSuffixID, item.Link = &bad, "item:11990:0:0:0:0:0:12999:0:60"
	if _, failure := runner.ConvertExport(request, hunterSettings("default")); failure == nil {
		t.Fatal("a suffix the item cannot roll reached the engine")
	}
}
