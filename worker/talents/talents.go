// Package talents turns the pinned engine's talent trees into the mapping the
// export adapter uses to convert a client's talent selections into the engine's
// positional talent string. The mapping is generated, never hand-written.
package talents

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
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
	Name         string        `json:"name,omitempty"`
	Icon         string        `json:"icon,omitempty"`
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
	TreeNames    []string `json:"tree_names,omitempty"`
	Trees        [][]Node `json:"trees"`
}

type sourceTalent struct {
	FancyName string `json:"fancyName"`
	Location  struct {
		Row    *int `json:"rowIdx"`
		Column *int `json:"colIdx"`
	} `json:"location"`
	PrereqLocation *Prerequisite `json:"prereqLocation"`
	SpellID        int           `json:"spellId"`
	DefinitionID   int           `json:"definitionId"`
	MaxPoints      int           `json:"maxPoints"`
}

func loadSpellIcons(source string) (map[int]string, error) {
	icons := map[int]string{}
	for _, relative := range []string{"assets/database/db.json", "assets/database/leftover_db.json"} {
		data, err := os.ReadFile(filepath.Join(source, filepath.FromSlash(relative)))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		var db struct {
			SpellIcons []struct {
				ID   int    `json:"id"`
				Icon string `json:"icon"`
			} `json:"spellIcons"`
		}
		if err := json.Unmarshal(data, &db); err != nil {
			return nil, fmt.Errorf("%s: %w", relative, err)
		}
		for _, entry := range db.SpellIcons {
			if entry.ID <= 0 || icons[entry.ID] != "" {
				continue
			}
			if icon := strings.ToLower(strings.TrimSpace(entry.Icon)); icon != "" {
				icons[entry.ID] = icon
			}
		}
	}
	return icons, nil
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
	spellIcons, err := loadSpellIcons(source)
	if err != nil {
		return nil, err
	}
	digest := sha256.Sum256(data)
	var trees []struct {
		Name    string         `json:"name"`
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
		mapping.TreeNames = append(mapping.TreeNames, strings.TrimSpace(tree.Name))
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
			nodes = append(nodes, Node{
				DefinitionID: talent.DefinitionID,
				SpellID:      talent.SpellID,
				Name:         strings.TrimSpace(talent.FancyName),
				Icon:         spellIcons[talent.SpellID],
				MaxRank:      talent.MaxPoints,
				Row:          *talent.Location.Row,
				Column:       *talent.Location.Column,
				Prerequisite: talent.PrereqLocation,
			})
		}
		mapping.Trees = append(mapping.Trees, nodes)
	}
	encoded, err := json.MarshalIndent(mapping, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(encoded, '\n'), nil
}
