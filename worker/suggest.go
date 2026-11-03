package worker

import (
	"needsim/protocol"
	"needsim/worker/engine"
)

// RotationSuggestion is what an export's class and talents say about the rotation to
// run: the dashboard selects one of Rotations for the person, who can still choose
// any other. It needs no engine, only the talent mappings pinned with this build.
type RotationSuggestion struct {
	Class string `json:"class"`
	// TreePoints are the talent points spent in each of the class's three trees, in
	// the engine's tree order.
	TreePoints []int `json:"tree_points"`
	// Rotations are the simulatable rotations of the class whose talent tree is the
	// one most points went into, in the registry's order (its first is the usual
	// choice). With no single such tree it is every simulatable rotation of the
	// class; empty when the class or that tree has none (a healer build).
	Rotations []string `json:"rotations"`
	// ByTalents is false when no single talent tree dominates, so Rotations lists the
	// whole class.
	ByTalents bool `json:"by_talents"`
}

// SuggestRotations reads the class and talents of a validated export. Unknown
// talents are skipped rather than refused: conversion checks talents strictly, and a
// suggestion only has to be right about where the points went.
func SuggestRotations(request *protocol.Request) (*RotationSuggestion, *protocol.Error) {
	if request == nil {
		return nil, problem("invalid_request", "An addon export is required.")
	}
	class := request.Character.Class
	suggestion := &RotationSuggestion{Class: class, Rotations: []string{}}
	if len(specsOfClass(class)) == 0 {
		return suggestion, nil
	}
	lock, err := engine.Pinned()
	if err != nil {
		return nil, problem("worker_unavailable", err.Error())
	}
	mapping, failure := loadTalentMapping(class, lock.Revision)
	if failure != nil {
		return nil, failure
	}
	tree := map[int]int{} // definition ID -> tree index
	for index, nodes := range mapping.Trees {
		for _, node := range nodes {
			tree[node.DefinitionID] = index
		}
	}
	suggestion.TreePoints = make([]int, len(mapping.Trees))
	for _, selection := range request.Character.Talents {
		if selection.DefinitionID == nil || selection.Rank < 1 {
			continue
		}
		if index, known := tree[*selection.DefinitionID]; known {
			suggestion.TreePoints[index] += selection.Rank
		}
	}
	candidates := specsByTalents(class, suggestion.TreePoints)
	suggestion.ByTalents = len(candidates) > 0
	if !suggestion.ByTalents {
		candidates = specsOfClass(class)
	}
	for _, spec := range candidates {
		if spec.Verified && !spec.GearPlannerOnly() {
			suggestion.Rotations = append(suggestion.Rotations, spec.Name)
		}
	}
	return suggestion, nil
}
