package worker

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"needsim/worker/fixtures"
)

type fixtureProvenance struct {
	FixtureSHA256 string            `json:"fixture_sha256"`
	Revision      string            `json:"engine_revision"`
	SourceFiles   map[string]string `json:"source_files"`
}

func readProvenance(t *testing.T, name string) fixtureProvenance {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("fixtures", name))
	if err != nil {
		t.Fatal(err)
	}
	var provenance fixtureProvenance
	if err := json.Unmarshal(data, &provenance); err != nil {
		t.Fatal(err)
	}
	return provenance
}

func TestArmsReferenceFixtureProvenanceAndShape(t *testing.T) {
	provenance := readProvenance(t, "warrior-arms.v1.provenance.json")
	digest := sha256.Sum256([]byte(fixtures.WarriorArms()))
	if provenance.FixtureSHA256 != hex.EncodeToString(digest[:]) {
		t.Fatal("the Arms fixture changed without its provenance")
	}
	var job Job
	if err := json.Unmarshal([]byte(fixtures.WarriorArms()), &job); err != nil {
		t.Fatal(err)
	}
	validated, failure := validateJob(&job)
	if failure != nil {
		t.Fatalf("the Arms reference job is not a valid native job: %+v", failure)
	}
	var native struct {
		Raid struct {
			Parties []struct {
				Players []struct {
					TalentsString string `json:"talentsString"`
					Equipment     struct {
						Items []map[string]any `json:"items"`
					} `json:"equipment"`
				} `json:"players"`
			} `json:"parties"`
		} `json:"raid"`
	}
	if err := json.Unmarshal(validated.native, &native); err != nil {
		t.Fatal(err)
	}
	player := native.Raid.Parties[0].Players[0]
	if player.TalentsString != "30325213132515201-0505-2" || len(player.Equipment.Items) != 17 || len(player.Equipment.Items[offHandIndex]) != 0 || player.Equipment.Items[mainHandIndex]["id"] != float64(12784) {
		t.Fatalf("the Arms reference is not a two-hander with an empty off hand: %+v", player)
	}
}

// The fixture was built from these exact upstream files; a changed copy must be noticed.
func TestArmsReferenceSourcesMatchThePinnedSource(t *testing.T) {
	cache := os.Getenv("NEEDSIM_ENGINE_CACHE")
	if cache == "" {
		t.Skip("set NEEDSIM_ENGINE_CACHE to check the Arms fixture sources")
	}
	runner, failure := New(context.Background(), Config{CacheDir: cache})
	if failure != nil {
		t.Fatal(failure)
	}
	provenance := readProvenance(t, "warrior-arms.v1.provenance.json")
	if provenance.Revision != runner.manifest.Revision {
		t.Fatal("Arms fixture was built for another engine revision")
	}
	for path, want := range provenance.SourceFiles {
		data, err := os.ReadFile(filepath.Join(runner.manifest.SourcePath, filepath.FromSlash(path)))
		if err != nil {
			t.Fatal(err)
		}
		digest := sha256.Sum256(data)
		if hex.EncodeToString(digest[:]) != want {
			t.Fatalf("%s changed since the Arms fixture was built", path)
		}
	}
}
