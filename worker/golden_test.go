package worker

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// The reference export's native input is the contract the class-generalization
// refactor must not change. Regenerate deliberately with UPDATE_GOLDEN=1.
func TestReferenceExportNativeInputIsUnchanged(t *testing.T) {
	for _, preset := range []string{"unbuffed-v1", "fury-reference-v1"} {
		t.Run(preset, func(t *testing.T) {
			runner, request := importRunner(t)
			settings := ExportSettings{Rotation: "fury", Preset: preset}
			job, failure := runner.ConvertExport(request, settings)
			if failure != nil {
				t.Fatal(failure)
			}
			comparison, failure := runner.ComparisonFromExport(request, settings)
			if failure != nil {
				t.Fatal(failure)
			}
			prepared, failure := runner.preparePlacements(comparison)
			if failure != nil || len(prepared.variants) != 1 {
				t.Fatalf("%v %+v", failure, prepared)
			}
			for name, native := range map[string][]byte{"baseline": job.Input, "chest-candidate": prepared.variants[0].job.native} {
				path := filepath.Join("fixtures", "golden", "fury-"+preset+"."+name+".json")
				if os.Getenv("UPDATE_GOLDEN") != "" {
					if err := os.WriteFile(path, native, 0644); err != nil {
						t.Fatal(err)
					}
					continue
				}
				want, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				if !bytes.Equal(want, native) {
					t.Fatalf("%s native input changed; if intended, rerun with UPDATE_GOLDEN=1 and review the diff", path)
				}
			}
		})
	}
}
