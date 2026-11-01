// Package talents turns the pinned engine's talent trees into the mapping the
// export adapter uses to convert a client's talent selections into the engine's
// positional talent string. The mapping is generated, never hand-written.
package talents

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// Classes lists the classes with talent trees at the pinned revision.
var Classes = []string{"druid", "hunter", "mage", "paladin", "priest", "rogue", "shaman", "warlock", "warrior"}

type Prerequisite struct {
	Row    int `json:"rowIdx"`
	Column int `json:"colIdx"`
}

type Node struct {
	DefinitionID int           `json:"definition_id"`
	SpellID      int           `json:"spell_id"`
	MaxRank      int           `json:"max_rank"`
	Row          int           `json:"row"`
	Column       int           `json:"column"`
	Prerequisite *Prerequisite `json:"prerequisite,omitempty"`
}

// Mapping is the generated file. Trees keep the engine's order: digit i of tree
// t in the engine's talent string is Trees[t][i].
type Mapping struct {
	Revision     string   `json:"engine_revision"`
	SourcePath   string   `json:"source_path"`
	SourceSHA256 string   `json:"source_sha256"`
	Trees        [][]Node `json:"trees"`
}

type sourceTalent struct {
	Location struct {
		Row    *int `json:"rowIdx"`
		Column *int `json:"colIdx"`
	} `json:"location"`
	PrereqLocation *Prerequisite `json:"prereqLocation"`
	SpellID        int           `json:"spellId"`
	DefinitionID   int           `json:"definitionId"`
	MaxPoints      int           `json:"maxPoints"`
}

// Generate reads ui/sim/talents/trees/<class>.json from an upstream checkout.
// It fails instead of emitting a table with a hole: every talent needs a
// definition ID, a spell ID, a location and a positive maximum rank, and no
// definition ID may repeat within a class.
func Generate(source, revision, class string) ([]byte, error) {
	relative := "ui/sim/talents/trees/" + class + ".json"
	data, err := os.ReadFile(filepath.Join(source, filepath.FromSlash(relative)))
	if err != nil {
		return nil, err
	}
	digest := sha256.Sum256(data)
	var trees []struct {
		Talents []sourceTalent `json:"talents"`
	}
	if err := json.Unmarshal(data, &trees); err != nil {
		return nil, fmt.Errorf("%s: %w", relative, err)
	}
	if len(trees) != 3 {
		return nil, fmt.Errorf("%s: expected three talent trees, found %d", relative, len(trees))
	}
	mapping := Mapping{Revision: revision, SourcePath: relative, SourceSHA256: hex.EncodeToString(digest[:])}
	seen := map[int]bool{}
	for t, tree := range trees {
		nodes := make([]Node, 0, len(tree.Talents))
		for i, talent := range tree.Talents {
			where := fmt.Sprintf("%s tree %d talent %d", relative, t, i)
			if talent.DefinitionID <= 0 || talent.SpellID <= 0 || talent.MaxPoints <= 0 || talent.Location.Row == nil || talent.Location.Column == nil {
				return nil, fmt.Errorf("%s lacks a definition ID, spell ID, location or maximum rank", where)
			}
			if seen[talent.DefinitionID] {
				return nil, fmt.Errorf("%s repeats definition ID %d", where, talent.DefinitionID)
			}
			seen[talent.DefinitionID] = true
			nodes = append(nodes, Node{DefinitionID: talent.DefinitionID, SpellID: talent.SpellID, MaxRank: talent.MaxPoints,
				Row: *talent.Location.Row, Column: *talent.Location.Column, Prerequisite: talent.PrereqLocation})
		}
		mapping.Trees = append(mapping.Trees, nodes)
	}
	encoded, err := json.MarshalIndent(mapping, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(encoded, '\n'), nil
}
