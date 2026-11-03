package worker

import (
	"context"
	"encoding/json"
	"math"
	"os"
	"testing"
	"time"

	"needsim/worker/fixtures"
)

// upstreamFullBuffs applies the buffs and debuffs upstream's test suite calls "FullBuffs"
// (sim/core/test_utils.go), valued entries included, as its settings generator does.
func upstreamFullBuffsInput(input map[string]any) {
	raid := input["raid"].(map[string]any)
	party := raid["parties"].([]any)[0].(map[string]any)
	player := party["players"].([]any)[0].(map[string]any)
	truthy := func(names ...string) map[string]any {
		out := map[string]any{}
		for _, name := range names {
			out[name] = true
		}
		return out
	}
	raidBuffs := truthy("arcaneIntellect", "powerWordFortitude", "prayerOfSpirit", "markOfTheWild", "shadowProtection",
		"windfuryTotem", "trueshotAura", "leaderOfThePack", "moonkinAura")
	for _, name := range []string{"battleShout", "graceOfAirTotem", "strengthOfEarthTotem"} {
		raidBuffs[name] = 1
	}
	partyBuffs := truthy("bloodPact", "devotionAura", "retributionAura", "concentrationAura")
	for _, name := range []string{"atieshDruid", "atieshMage", "atieshPriest", "atieshWarlock", "manaTideTotems"} {
		partyBuffs[name] = 1
	}
	partyBuffs["manaSpringTotem"] = "TristateEffectImproved"
	raid["buffs"], party["buffs"] = raidBuffs, partyBuffs
	individual := truthy("greaterBlessingOfKings", "thorns")
	individual["greaterBlessingOfWisdom"], individual["greaterBlessingOfMight"] = 1, 1
	player["buffs"] = individual
	raid["debuffs"] = truthy("judgementOfWisdom", "judgementOfLight", "judgementOfTheCrusader", "curseOfElements", "giftOfArthas", "exposeArmor", "faerieFire",
		"sunderArmor", "curseOfRecklessness", "huntersMark", "demoralizingRoar", "thunderClap", "insectSwarm", "scorpidSting")
	input["encounter"].(map[string]any)["executeProportion35"] = 0.35
}

// Each template's consumables, with upstream's full buffs, reproduce the DPS upstream recorded for the
// FullBuffs ShortSingleTarget run of that setup (20 iterations, 60 s, seed 101): the consumables are
// the part no no-buffs line could check.
func TestReferenceConsumablesReproduceUpstreamFullBuffsRuns(t *testing.T) {
	cache := os.Getenv("NEEDSIM_ENGINE_CACHE")
	if cache == "" {
		t.Skip("set NEEDSIM_ENGINE_CACHE to compare with upstream's recorded full-buffs results")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	runner, failure := New(ctx, Config{CacheDir: cache})
	if failure != nil {
		t.Fatal(failure)
	}
	for name, tt := range map[string]struct {
		fixture string
		dps     float64
	}{
		"rogue (Orc, p1_muti, default talents)": {fixtures.Rogue(), 673.99581},
		"hunter default APL":                    {fixtures.Hunter("default"), 709.07935},
		"warrior arms":                          {fixtures.WarriorArms(), 527.02261},
		"mage arcane":                           {fixtures.Mage("arcane"), 890.65956},
		"mage ffb":                              {fixtures.Mage("ffb"), 836.90361},
		"mage deepFire":                         {fixtures.Mage("deepFire"), 888.917},
		"mage frost":                            {fixtures.Mage("frost"), 808.88656},
		"balance druid (Night Elf, p1)":         {fixtures.DruidBalance(), 891.84846},
		"warlock aff_wrack":                     {fixtures.Warlock("aff_wrack"), 598.40083},
		"warlock demo_fire_brand":               {fixtures.Warlock("demo_fire_brand"), 764.29581},
		"warlock demo_shadow_brand":             {fixtures.Warlock("demo_shadow_brand"), 747.41967},
		"warlock destro":                        {fixtures.Warlock("destro"), 701.83113},
		"warlock sm_ruin":                       {fixtures.Warlock("sm_ruin"), 681.75397},
	} {
		var job Job
		if err := json.Unmarshal([]byte(tt.fixture), &job); err != nil {
			t.Fatal(err)
		}
		var input map[string]any
		_ = json.Unmarshal(job.Input, &input)
		upstreamFullBuffsInput(input)
		input["simOptions"].(map[string]any)["iterations"] = 20
		job.Input, _ = json.Marshal(input)
		result, failure := runner.Run(ctx, &job)
		if failure != nil {
			t.Fatalf("%s: %+v", name, failure)
		}
		if math.Abs(result.DPS-tt.dps) > 0.00001 {
			t.Errorf("%s: DPS %.5f, upstream recorded %.5f", name, result.DPS, tt.dps)
		}
	}
}
