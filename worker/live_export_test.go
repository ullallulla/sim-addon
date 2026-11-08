package worker

import (
	"bytes"
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"testing"

	"needsim/protocol"
)

// A real export copied from the live Forever client (1.60.1, build 70790), with
// the character GUID replaced. See fixtures/live/README.md.
const liveExport = "../fixtures/live/forever-1.60.1-70790-warrior-level13.json"

// The level-13 export must be refused for its level, never for its links.
func TestLiveForeverExportLinksAreAccepted(t *testing.T) {
	data, err := os.ReadFile(liveExport)
	if err != nil {
		t.Fatal(err)
	}
	if _, failure := protocol.ReadRequest(bytes.NewReader(data)); failure != nil {
		for _, issue := range failure.Issues {
			if strings.HasSuffix(issue.Path, ".link") {
				t.Fatalf("live link refused: %+v", issue)
			}
		}
	}
	var raw struct {
		Character struct {
			Level     int `json:"level"`
			Equipment map[string]struct {
				Status string        `json:"status"`
				Item   protocol.Item `json:"item"`
			} `json:"equipment"`
		} `json:"character"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	equipped := 0
	for slot, entry := range raw.Character.Equipment {
		if entry.Status != "equipped" {
			continue
		}
		equipped++
		// Links carry the viewer's level in field 8; a level-60 character's say 60.
		prefix, payload, found := strings.Cut(entry.Item.Link, "|Hitem:")
		fields := strings.SplitN(payload, ":", 10)
		if !found || len(fields) < 10 || fields[8] != strconv.Itoa(raw.Character.Level) {
			t.Fatalf("%s: unexpected live link layout %q", slot, entry.Item.Link)
		}
		fields[8] = "60"
		item := entry.Item
		item.Link = prefix + "|Hitem:" + strings.Join(fields, ":")
		spec, failure := convertItem(item, slot)
		if failure != nil {
			t.Fatalf("%s: %s refused: %v", slot, item.Link, failure)
		}
		if spec["id"] != item.ID || spec["enchant"] != 0 || spec["randomSuffix"] != 0 {
			t.Fatalf("%s: %v", slot, spec)
		}
	}
	if equipped != 11 {
		t.Fatalf("only %d equipped items in the live export", equipped)
	}
}
