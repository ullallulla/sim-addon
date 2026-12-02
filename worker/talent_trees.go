package worker

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"needsim/protocol"
	"needsim/worker/engine"
	"needsim/worker/talents"
)

// TalentNodeView describes one node in a class's talent tree for the dashboard selector.
type TalentNodeView struct {
	DefinitionID int                   `json:"definition_id"`
	SpellID      int                   `json:"spell_id"`
	Name         string                `json:"name"`
	Icon         string                `json:"icon,omitempty"`
	IconURL      string                `json:"icon_url"`
	MaxRank      int                   `json:"max_rank"`
	Row          int                   `json:"row"`
	Column       int                   `json:"column"`
	Prerequisite *talents.Prerequisite `json:"prerequisite,omitempty"`
}

// TalentTreeView describes one of the three talent trees of a class.
type TalentTreeView struct {
	Name    string           `json:"name"`
	Talents []TalentNodeView `json:"talents"`
}

// TalentPresetView is a reference talent build from a verified rotation template.
type TalentPresetView struct {
	Rotation   string `json:"rotation"`
	Label      string `json:"label"`
	Talents    string `json:"talents"`
	TreePoints [3]int `json:"tree_points"`
}

// ClassTalents is the complete talent tree layout and reference presets for one class.
type ClassTalents struct {
	Class     string             `json:"class"`
	MaxPoints int                `json:"max_points"`
	Trees     []TalentTreeView   `json:"trees"`
	Presets   []TalentPresetView `json:"presets"`
}

// TalentSpellMeta is the embedded fallback metadata for a talent spell ID.
type TalentSpellMeta struct {
	SpellID      int
	DefinitionID int
	Name         string
	Icon         string
	MaxRank      int
}

// ClassTalentsFor returns the pinned talent tree definition and reference presets for a class
// (e.g. "WARRIOR" or "warrior"). It needs no built engine binary, only the embedded mappings.
func ClassTalentsFor(class string) (*ClassTalents, *protocol.Error) {
	upper := strings.ToUpper(strings.TrimSpace(class))
	if upper == "" {
		return nil, &protocol.Error{Code: "invalid_query", Message: "Specify a class name."}
	}
	if len(specsOfClass(upper)) == 0 {
		return nil, &protocol.Error{Code: "unsupported_character", Message: "Unknown class " + upper + "."}
	}
	lock, err := engine.Pinned()
	if err != nil {
		return nil, problem("worker_unavailable", err.Error())
	}
	mapping, failure := loadTalentMapping(upper, lock.Revision)
	if failure != nil {
		return nil, failure
	}
	out := &ClassTalents{
		Class:     upper,
		MaxPoints: 51,
		Trees:     make([]TalentTreeView, 0, len(mapping.Trees)),
		Presets:   []TalentPresetView{},
	}
	for t, nodes := range mapping.Trees {
		treeName := fmt.Sprintf("Tree %d", t+1)
		if t < len(mapping.TreeNames) && mapping.TreeNames[t] != "" {
			treeName = mapping.TreeNames[t]
		}
		view := TalentTreeView{
			Name:    treeName,
			Talents: make([]TalentNodeView, 0, len(nodes)),
		}
		for _, node := range nodes {
			name := node.Name
			if name == "" {
				name = fmt.Sprintf("Spell #%d", node.SpellID)
			}
			view.Talents = append(view.Talents, TalentNodeView{
				DefinitionID: node.DefinitionID,
				SpellID:      node.SpellID,
				Name:         name,
				Icon:         node.Icon,
				IconURL:      fmt.Sprintf("/api/v1/spells/%d/icon", node.SpellID),
				MaxRank:      node.MaxRank,
				Row:          node.Row,
				Column:       node.Column,
				Prerequisite: node.Prerequisite,
			})
		}
		out.Trees = append(out.Trees, view)
	}
	seenTalents := map[string]bool{}
	for _, group := range rotationMenu {
		for _, entry := range group.rotations {
			spec, found := menuSpec(entry.name)
			if !found || spec.Class != upper {
				continue
			}
			player, err := templatePlayer(spec)
			if err != nil {
				continue
			}
			raw, _ := player["talentsString"].(string)
			canonical, synErr := canonicalizeTalentString(raw)
			if synErr != nil || canonical == "" || seenTalents[canonical] {
				continue
			}
			seenTalents[canonical] = true
			out.Presets = append(out.Presets, TalentPresetView{
				Rotation:   spec.Name,
				Label:      entry.label,
				Talents:    canonical,
				TreePoints: talentStringTreePoints(canonical),
			})
		}
	}
	return out, nil
}

var (
	talentSpellsOnce sync.Once
	talentSpellsByID map[int]TalentSpellMeta
)

func loadTalentSpellsIndex() {
	talentSpellsByID = map[int]TalentSpellMeta{}
	for _, class := range talents.Classes {
		data, err := talentMappings.ReadFile("mapping/" + class + ".v1.json")
		if err != nil {
			continue
		}
		var mapping talents.Mapping
		if json.Unmarshal(data, &mapping) != nil {
			continue
		}
		for _, tree := range mapping.Trees {
			for _, node := range tree {
				if node.SpellID <= 0 {
					continue
				}
				if _, exists := talentSpellsByID[node.SpellID]; !exists {
					talentSpellsByID[node.SpellID] = TalentSpellMeta{
						SpellID:      node.SpellID,
						DefinitionID: node.DefinitionID,
						Name:         node.Name,
						Icon:         node.Icon,
						MaxRank:      node.MaxRank,
					}
				}
			}
		}
	}
}

// TalentSpellInfo returns embedded display name and icon metadata for a talent spell ID.
func TalentSpellInfo(spellID int) (TalentSpellMeta, bool) {
	talentSpellsOnce.Do(loadTalentSpellsIndex)
	meta, ok := talentSpellsByID[spellID]
	return meta, ok
}
