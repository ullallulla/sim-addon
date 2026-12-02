package worker

import (
	"encoding/json"
	"fmt"

	"needsim/protocol"
)

// consumablesNeedEngineering reports whether a spec's reference consumables include
// an explosive that needs Engineering 300. presetPlayer is the player of the spec's
// reference template. Conversion refuses the reference preset without it, and the
// dashboard's menu says so, both from this one rule.
func consumablesNeedEngineering(spec specDefinition, presetPlayer map[string]any) bool {
	consumables, _ := presetPlayer["consumables"].(map[string]any)
	return consumables["explosiveId"] != nil && !spec.ExplosiveNeedsNoEngineering
}

// templatePlayer returns the single player of a spec's reference template.
func templatePlayer(spec specDefinition) (map[string]any, error) {
	var template Job
	if err := json.Unmarshal([]byte(spec.Template()), &template); err != nil {
		return nil, err
	}
	var input struct {
		Raid struct {
			Parties []struct {
				Players []map[string]any `json:"players"`
			} `json:"parties"`
		} `json:"raid"`
	}
	if err := json.Unmarshal(template.Input, &input); err != nil {
		return nil, err
	}
	if len(input.Raid.Parties) != 1 || len(input.Raid.Parties[0].Players) != 1 {
		return nil, fmt.Errorf("the %s template does not hold one player", spec.Key())
	}
	return input.Raid.Parties[0].Players[0], nil
}

// menuGroup is one group of the dashboard's rotation menu. The words are the
// dashboard's; which rotations exist, and everything said about their presets, come
// from the spec registry.
type menuGroup struct {
	label     string
	rotations []menuEntry
}

type menuEntry struct{ name, label string }

// rotationMenu is the dashboard's rotation menu, in its order. Every verified spec
// that can be simulated appears exactly once (a test holds this to the registry).
var rotationMenu = []menuGroup{
	{"Warrior", []menuEntry{{"fury", "Fury"}, {"fury_2h", "Fury 2H"}, {"arms", "Arms"}}},
	{"Hunter (ammunition, quiver and pet come from the game)", []menuEntry{
		{"default", "Hunter: default (melee weave max)"}, {"normal_weave", "Hunter: melee weave (normal)"}, {"clean_weave", "Hunter: clean weave"}, {"melee", "Hunter: melee"},
		{"turret", "Hunter: turret"}, {"turret_multi", "Hunter: turret (Multi-Shot)"}, {"turret_hawk", "Hunter: turret with Summon Hawk"}}},
	{"Mage", []menuEntry{
		{"arcane", "Mage: arcane"}, {"arcaneFireFill", "Mage: arcane, fire fill"}, {"ffb", "Mage: frostfire bolt"},
		{"deepFire", "Mage: deep fire"}, {"frost", "Mage: frost"}}},
	{"Balance Druid", []menuEntry{{"balance", "Balance Druid"}}},
	{"Retribution Paladin", []menuEntry{
		{"retribution", "Retribution Paladin: Unsealed Wrath (two-hander)"},
		{"uw_sor_sof", "Retribution Paladin: Unsealed Wrath SoR/SoF (two-hander)"},
		{"holy_shock", "Retribution Paladin: Holy Shock (its weapon swaps need a swap set)"}}},
	{"Shaman", []menuEntry{{"elemental", "Elemental Shaman"}, {"enhancement", "Enhancement Shaman (Windfury imbue assumed)"}}},
	{"Shadow Priest (Inner Fire and starting in Shadowform are assumed)", []menuEntry{
		{"shadow", "Shadow Priest"}}},
	{"Warlock (the demon, curse and shards are assumed from each build)", []menuEntry{
		{"aff_wrack", "Warlock: affliction, Wrack"}, {"sm_ruin", "Warlock: affliction, Shadow Mastery and Ruin"},
		{"demo_fire_brand", "Warlock: demonology, Fire Brand"}, {"demo_shadow_brand", "Warlock: demonology, Shadow Brand"},
		{"destro", "Warlock: destruction"}}},
	{"Feral Cat Druid", []menuEntry{{"feral_cat", "Feral Cat Druid"}}},
	{"Tank", []menuEntry{{"protection", "Protection Warrior"}, {"protection_paladin", "Protection Paladin"}, {"feral_bear", "Feral Bear Druid"}}},
	{"Rogue (one rotation for all three trees)", []menuEntry{
		{"assassination", "Rogue: assassination"}, {"combat", "Rogue: combat"}, {"subtlety", "Rogue: subtlety"}}},
}

// MenuPreset is one simulation preset a rotation offers.
type MenuPreset struct {
	Name  string `json:"name"`
	Label string `json:"label"`
	// Consumables marks the reference preset, which copies the template's consumables.
	Consumables bool `json:"consumables"`
	// NeedsEngineering marks reference consumables that only an Engineering 300
	// character may use; conversion refuses them otherwise.
	NeedsEngineering bool `json:"needs_engineering"`
	// Set is a consumables preset's actual consumables, which the dashboard's chooser shows ticked.
	Set *ConsumablesChoice `json:"set,omitempty"`
}

// MenuRotation is one rotation of the dashboard's menu.
type MenuRotation struct {
	Name  string `json:"name"`
	Label string `json:"label"`
	Class string `json:"class"`
	// Tank results carry threat and damage taken, and their buff set leaves out Salvation.
	Tank    bool         `json:"tank"`
	Presets []MenuPreset `json:"presets"`
}

// MenuGroup is one group of rotations.
type MenuGroup struct {
	Label     string         `json:"label"`
	Rotations []MenuRotation `json:"rotations"`
}

// RotationMenu is everything the dashboard shows about rotations and presets: so the
// page holds no copy of the registry's rules.
func RotationMenu() ([]MenuGroup, *protocol.Error) {
	groups := make([]MenuGroup, 0, len(rotationMenu))
	for _, group := range rotationMenu {
		out := MenuGroup{Label: group.label, Rotations: make([]MenuRotation, 0, len(group.rotations))}
		for _, entry := range group.rotations {
			spec, found := menuSpec(entry.name)
			if !found {
				return nil, problem("worker_unavailable", "The rotation menu names "+entry.name+", which is not a verified spec.")
			}
			player, err := templatePlayer(spec)
			if err != nil {
				return nil, problem("worker_unavailable", "Invalid embedded preset for "+spec.Key()+": "+err.Error())
			}
			rotation := MenuRotation{Name: spec.Name, Label: entry.label, Class: spec.Class, Tank: spec.Tank, Presets: make([]MenuPreset, 0, len(spec.Presets))}
			for _, preset := range spec.Presets {
				rotation.Presets = append(rotation.Presets, menuPreset(spec, preset, player))
			}
			out.Rotations = append(out.Rotations, rotation)
		}
		groups = append(groups, out)
	}
	return groups, nil
}

func menuPreset(spec specDefinition, preset preset, player map[string]any) MenuPreset {
	out := MenuPreset{Name: preset.Name, Consumables: preset.Consumables}
	switch {
	case !preset.Consumables:
		out.Label = "Unbuffed: works for any character"
	case spec.Class == "ROGUE":
		out.Label = "Reference consumables and poisons" // a Rogue's poisons are consumables, so it has no unbuffed preset
		native, _ := player["consumables"].(map[string]any)
		out.Set = choiceFrom(native)
	default:
		out.NeedsEngineering = consumablesNeedEngineering(spec, player)
		native, _ := player["consumables"].(map[string]any)
		out.Set = choiceFrom(native)
		out.Label = "Reference consumables"
		if out.NeedsEngineering {
			out.Label += ": needs Engineering 300"
		}
	}
	return out
}

// menuSpec finds the verified, simulatable spec a menu entry names.
func menuSpec(name string) (specDefinition, bool) {
	for _, spec := range specs {
		if spec.Name == name && spec.Verified && !spec.GearPlannerOnly() {
			return spec, true
		}
	}
	return specDefinition{}, false
}
