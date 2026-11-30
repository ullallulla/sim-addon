// Package items holds what the dashboard shows about an item that the engine's simulation database does not carry:
// its quality (rare, epic, ...), which players read an item name by, and its icon name, which identifies its game icon.
// The engine keeps these only in its UI database (assets/database/db.json and leftover_db.json), which releases do not
// ship, so this package keeps a small table generated from it at the pinned revision, the way the talent mapping is:
// never hand-written, regenerated on an engine bump (scripts/item-quality).
package items

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// Sources are the upstream files the table is read from, in the order the engine's loader reads them: the first row
// for an item ID wins, as it does in the engine.
var Sources = []string{"assets/database/db.json", "assets/database/leftover_db.json"}

// qualityNames are the engine's ItemQuality values (proto/common.proto) as the dashboard names them.
var qualityNames = map[int]string{0: "poor", 1: "common", 2: "uncommon", 3: "rare", 4: "epic", 5: "legendary", 6: "artifact", 7: "heirloom"}

// Table is the generated file: item IDs grouped by quality name and by icon name, each list sorted.
type Table struct {
	Revision     string            `json:"engine_revision"`
	SourceSHA256 map[string]string `json:"source_sha256"`
	Quality      map[string][]int  `json:"quality"`
	Icons        map[string][]int  `json:"icons,omitempty"`
}

// Generate reads the UI databases from an upstream checkout and returns the table file. An item with a quality the
// engine does not name fails the run instead of being dropped.
func Generate(source, revision string) ([]byte, error) {
	table := Table{
		Revision:     revision,
		SourceSHA256: map[string]string{},
		Quality:      map[string][]int{},
		Icons:        map[string][]int{},
	}
	seenQuality := map[int]bool{}
	seenIcon := map[int]bool{}
	for _, relative := range Sources {
		data, err := os.ReadFile(filepath.Join(source, filepath.FromSlash(relative)))
		if err != nil {
			return nil, err
		}
		digest := sha256.Sum256(data)
		table.SourceSHA256[relative] = hex.EncodeToString(digest[:])
		var database struct {
			Items []struct {
				ID      int    `json:"id"`
				Quality int    `json:"quality"`
				Icon    string `json:"icon"`
			} `json:"items"`
			ItemIcons []struct {
				ID   int    `json:"id"`
				Icon string `json:"icon"`
			} `json:"itemIcons"`
		}
		if err := json.Unmarshal(data, &database); err != nil {
			return nil, fmt.Errorf("%s: %w", relative, err)
		}
		for _, item := range database.Items {
			if item.ID <= 0 {
				continue
			}
			if !seenQuality[item.ID] {
				name, ok := qualityNames[item.Quality]
				if !ok {
					return nil, fmt.Errorf("%s: item %d has quality %d, which the engine does not name", relative, item.ID, item.Quality)
				}
				seenQuality[item.ID] = true
				table.Quality[name] = append(table.Quality[name], item.ID)
			}
			if icon := strings.ToLower(strings.TrimSpace(item.Icon)); icon != "" && !seenIcon[item.ID] {
				seenIcon[item.ID] = true
				table.Icons[icon] = append(table.Icons[icon], item.ID)
			}
		}
		for _, entry := range database.ItemIcons {
			if entry.ID <= 0 || seenIcon[entry.ID] {
				continue
			}
			if icon := strings.ToLower(strings.TrimSpace(entry.Icon)); icon != "" {
				seenIcon[entry.ID] = true
				table.Icons[icon] = append(table.Icons[icon], entry.ID)
			}
		}
	}
	if len(seenQuality) == 0 {
		return nil, fmt.Errorf("no items in %v", Sources)
	}
	for _, ids := range table.Quality {
		sort.Ints(ids)
	}
	for _, ids := range table.Icons {
		sort.Ints(ids)
	}
	return compactLists(table), nil
}

// compactLists puts each ID list on one line: the indented form gives every ID its own line, which makes a table of
// thousands of items needlessly long to diff.
func compactLists(table Table) []byte {
	var out bytes.Buffer
	revision, _ := json.Marshal(table.Revision)
	fmt.Fprintf(&out, "{\n  \"engine_revision\": %s,\n  \"source_sha256\": {\n", revision)
	for i, relative := range Sources {
		separator := ","
		if i == len(Sources)-1 {
			separator = ""
		}
		fmt.Fprintf(&out, "    %q: %q%s\n", relative, table.SourceSHA256[relative], separator)
	}
	out.WriteString("  },\n  \"quality\": {\n")
	writeGroupedIDs(&out, table.Quality)
	out.WriteString("  },\n  \"icons\": {\n")
	writeGroupedIDs(&out, table.Icons)
	out.WriteString("  }\n}\n")
	return out.Bytes()
}

func writeGroupedIDs(out *bytes.Buffer, groups map[string][]int) {
	names := make([]string, 0, len(groups))
	for name := range groups {
		names = append(names, name)
	}
	sort.Strings(names)
	for i, name := range names {
		ids := make([]string, len(groups[name]))
		for j, id := range groups[name] {
			ids[j] = strconv.Itoa(id)
		}
		separator := ","
		if i == len(names)-1 {
			separator = ""
		}
		fmt.Fprintf(out, "    %q: [%s]%s\n", name, joinIDs(ids), separator)
	}
}

func joinIDs(ids []string) string {
	var out bytes.Buffer
	for i, id := range ids {
		if i > 0 {
			out.WriteString(", ")
		}
		out.WriteString(id)
	}
	return out.String()
}

//go:embed quality.v1.json
var tableFile []byte

var (
	loadOnce  sync.Once
	byID      map[int]string
	iconByID  map[int]string
	revision  string
	loadError error
)

func load() {
	var table Table
	if loadError = json.Unmarshal(tableFile, &table); loadError != nil {
		return
	}
	revision, byID, iconByID = table.Revision, map[int]string{}, map[int]string{}
	for name, ids := range table.Quality {
		for _, id := range ids {
			byID[id] = name
		}
	}
	for icon, ids := range table.Icons {
		for _, id := range ids {
			iconByID[id] = icon
		}
	}
}

// Quality names an item's quality ("epic"), or "" when the table does not know the item.
func Quality(id int) string {
	loadOnce.Do(load)
	return byID[id]
}

// Icon names an item's icon ("inv_sword_39"), or "" when the table does not have one for the item.
func Icon(id int) string {
	loadOnce.Do(load)
	return iconByID[id]
}

// Revision is the engine revision the embedded table was generated from.
func Revision() (string, error) {
	loadOnce.Do(load)
	return revision, loadError
}
