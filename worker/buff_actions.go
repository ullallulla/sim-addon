package worker

// BuffAction identifies the icon and tooltip for a run option. The simulator
// still receives the option's field name, never the display ID.
type BuffAction struct {
	SpellID int `json:"spell_id,omitempty"`
	ItemID  int `json:"item_id,omitempty"`
}

// From the pinned Forever UI's settings/model/buffs_debuffs{,_auto_gen}.ts.
// For ranked options, apply() writes state 1, the first entry in the rank list.
func buffActions() map[string]BuffAction {
	return map[string]BuffAction{
		"arcaneIntellect":       {SpellID: 10157},
		"prayerOfSpirit":        {SpellID: 27681},
		"markOfTheWild":         {SpellID: 9885},
		"powerWordFortitude":    {SpellID: 10938},
		"shadowProtection":      {SpellID: 10958},
		"fireResistanceAura":    {SpellID: 19900},
		"frostResistanceAura":   {SpellID: 19898},
		"shadowResistanceAura":  {SpellID: 19896},
		"fireResistanceTotem":   {SpellID: 10538},
		"frostResistanceTotem":  {SpellID: 10479},
		"natureResistanceTotem": {SpellID: 10601},
		"strengthOfEarthTotem":  {SpellID: 10442},
		"graceOfAirTotem":       {SpellID: 10627},
		"windfuryTotem":         {SpellID: 10614},
		"flametongueTotem":      {SpellID: 16387},
		"trueshotAura":          {SpellID: 20906},
		"furiousHowl":           {SpellID: 24597},
		"aspectOfTheWild":       {SpellID: 20190},
		"leaderOfThePack":       {SpellID: 17007},
		"moonkinAura":           {SpellID: 24858},

		"bloodPact":         {SpellID: 11767},
		"devotionAura":      {SpellID: 10293},
		"retributionAura":   {SpellID: 10301},
		"concentrationAura": {SpellID: 19746},
		"darkspear":         {SpellID: 16939},
		"admiralsHat":       {SpellID: 12022},
		"headmastersCharge": {ItemID: 13937},

		"greaterBlessingOfKings":     {SpellID: 25898},
		"greaterBlessingOfMight":     {SpellID: 25782},
		"greaterBlessingOfWisdom":    {SpellID: 25894},
		"greaterBlessingOfSalvation": {SpellID: 25895},
		"greaterBlessingOfLight":     {SpellID: 25890},
		"thorns":                     {SpellID: 9910},

		"huntersMark":            {SpellID: 14325},
		"judgementOfTheCrusader": {SpellID: 20308},
		"judgementOfLight":       {SpellID: 20349},
		"judgementOfWisdom":      {SpellID: 20357},
		"curseOfElements":        {SpellID: 1311680},
		"curseOfRecklessness":    {SpellID: 11717},
		"faerieFire":             {SpellID: 9907},
		"exposeArmor":            {SpellID: 11198},
		"sunderArmor":            {SpellID: 11597},
		"giftOfArthas":           {SpellID: 11374},
		"demoralizingRoar":       {SpellID: 9898},
		"demoralizingShout":      {SpellID: 11556},
		"thunderClap":            {SpellID: 11581},
		"insectSwarm":            {SpellID: 24977},
		"scorpidSting":           {SpellID: 3043},
		"hexOfWeakness":          {SpellID: 19285},
		"demoralizingScreech":    {SpellID: 24579},
		"curseOfWeakness":        {SpellID: 11708},
		"dustCloud":              {SpellID: 1265911},
		"armorShatter":           {SpellID: 16928},
		"vindication":            {SpellID: 9452},
		"thunderfury":            {SpellID: 21992},
	}
}
