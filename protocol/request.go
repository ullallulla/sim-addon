// Package protocol defines the versioned character export shared by the addon
// and local service. It deliberately does not depend on a WoWSims revision.
package protocol

const Version = 1

// MaxRequestBytes bounds one complete copied export document.
const MaxRequestBytes = 256 * 1024

type Slot string

const (
	Head     Slot = "head"
	Neck     Slot = "neck"
	Shoulder Slot = "shoulder"
	Shirt    Slot = "shirt"
	Chest    Slot = "chest"
	Waist    Slot = "waist"
	Legs     Slot = "legs"
	Feet     Slot = "feet"
	Wrist    Slot = "wrist"
	Hands    Slot = "hands"
	Finger1  Slot = "finger1"
	Finger2  Slot = "finger2"
	Trinket1 Slot = "trinket1"
	Trinket2 Slot = "trinket2"
	Back     Slot = "back"
	MainHand Slot = "main_hand"
	OffHand  Slot = "off_hand"
	Ranged   Slot = "ranged"
	Tabard   Slot = "tabard"
)

// Slots returns equipment slots in game inventory order, without exposing a
// mutable package-level slice. A request must include every slot explicitly.
func Slots() []Slot {
	return []Slot{Head, Neck, Shoulder, Shirt, Chest, Waist, Legs, Feet, Wrist,
		Hands, Finger1, Finger2, Trinket1, Trinket2, Back, MainHand, OffHand, Ranged, Tabard}
}

type Request struct {
	ProtocolVersion int       `json:"protocol_version"`
	RequestID       string    `json:"request_id"`
	SessionID       string    `json:"session_id"`
	AddonVersion    string    `json:"addon_version"`
	Client          Client    `json:"client"`
	CapturedAt      string    `json:"captured_at"`
	Trigger         Trigger   `json:"trigger"`
	Snapshot        Snapshot  `json:"snapshot"`
	Character       Character `json:"character"`
	Candidate       Candidate `json:"candidate"`
}

type Client struct {
	Product   string `json:"product"`
	Version   string `json:"version"`
	Build     int    `json:"build"`
	Interface int    `json:"interface"`
}

type Trigger struct {
	// New addon requests use sim. Legacy saved need exports remain readable;
	// accepting their data does not observe or initiate a game loot action.
	Type string `json:"type"`
	// A pointer distinguishes an absent roll ID from the valid integer zero.
	RollID *int64 `json:"roll_id"`
}

type Snapshot struct {
	Complete            bool     `json:"complete"`
	MissingFields       []string `json:"missing_fields"`
	UnsupportedFeatures []string `json:"unsupported_features"`
}

type Character struct {
	ID           string                  `json:"id"`
	Class        string                  `json:"class"`
	RaceID       int                     `json:"race_id"`
	Faction      string                  `json:"faction"`
	Level        int                     `json:"level"`
	Equipment    map[Slot]EquipmentEntry `json:"equipment"`
	// BagItems optionally lists equippable items found in the player's bags (/needsim bags),
	// preserving each item's real link, enchant, and random suffix for the Gear Optimizer.
	BagItems     []Item          `json:"bag_items,omitempty"`
	Talents      []Talent        `json:"talents"`
	Professions  []Profession    `json:"professions"`
	WeaponSkills []WeaponSkill   `json:"weapon_skills"`
	Warrior      *WarriorOptions `json:"warrior,omitempty"`
	Hunter       *HunterOptions  `json:"hunter,omitempty"`
}

// HunterOptions is what the client reports about a Hunter's ammunition, bags and
// pet. The worker, not the addon, decides which items are quivers and which pet
// families the engine knows. PetFamily is "" when no pet is summoned.
type HunterOptions struct {
	AmmoItemID *int    `json:"ammo_item_id"`
	BagItemIDs []int   `json:"bag_item_ids"`
	PetFamily  *string `json:"pet_family"`
	// PetTraining is what Beast Training taught the summoned pet. Absent, the pet is simulated
	// untrained and the result says so.
	PetTraining *PetTraining `json:"pet_training,omitempty"`
}

// PetTraining is read from the pet's spell book: whether Cobra Reflexes is taught, the
// highest Pet Aggression rank (0 for none) and the spell ID of the Faster or Slower Attack
// passive the tamed creature carries (0 for none).
type PetTraining struct {
	CobraReflexes      *bool `json:"cobra_reflexes"`
	PetAggression      *int  `json:"pet_aggression"`
	AttackSpeedSpellID *int  `json:"attack_speed_spell_id"`
}

// Learned character choices are distinct from the selected simulation preset.
type WarriorOptions struct {
	HasBattleShoutRank7 *bool `json:"has_battle_shout_rank_7"`
}

type EquipmentEntry struct {
	Status string `json:"status"` // equipped, empty, or unavailable
	Item   *Item  `json:"item,omitempty"`
	Reason string `json:"reason,omitempty"`
}

type Item struct {
	ID   int    `json:"id"`
	Link string `json:"link"`
	// Optional metadata preserves absence rather than inventing an enchant or
	// random suffix. The full item link remains available to the engine adapter.
	EnchantID      *int `json:"enchant_id,omitempty"`
	RandomSuffixID *int `json:"random_suffix_id,omitempty"`
}

type Candidate struct {
	Item          Item   `json:"item"`
	EquipLocation string `json:"equip_location"`
}

// Kind distinguishes the active class config from generic Legacy configs;
// tree/node/definition identifiers preserve the client's numeric selections.
type Talent struct {
	Kind         string `json:"kind,omitempty"` // class or legacy; older exports omit it
	DefinitionID *int   `json:"definition_id,omitempty"`
	TreeID       int    `json:"tree_id"`
	NodeID       int    `json:"node_id"`
	SpellID      int    `json:"spell_id"`
	Rank         int    `json:"rank"`
}

type Profession struct {
	ID   int `json:"id"`
	Rank int `json:"rank"`
}

type WeaponSkill struct {
	ID   int `json:"id"`
	Rank int `json:"rank"`
}

// ValidationResult is an acknowledgement of the export contract, not an
// acknowledgement that a simulation was queued or that an engine supports it.
type ValidationResult struct {
	Valid               bool   `json:"valid"`
	RequestID           string `json:"request_id"`
	ProtocolVersion     int    `json:"protocol_version"`
	SimulationAvailable bool   `json:"simulation_available"`
}

func Accepted(r *Request) ValidationResult {
	return ValidationResult{Valid: true, RequestID: r.RequestID, ProtocolVersion: Version}
}
